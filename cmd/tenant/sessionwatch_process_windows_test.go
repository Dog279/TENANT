//go:build windows

package main

import (
	"bufio"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func childrenOf(t *testing.T, parent uint32) (pids []uint32) {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ParentProcessID == parent {
			pids = append(pids, pe.ProcessID)
		}
	}
	return pids
}

func loadedModules(pid uint32) ([]string, error) {
	var snap windows.Handle
	for asked := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		var err error
		snap, err = windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPMODULE|windows.TH32CS_SNAPMODULE32, pid)
		if err == nil {
			break
		}
		if err != windows.ERROR_BAD_LENGTH || time.Since(asked) > 10*time.Second {
			return nil, err
		}
	}
	defer windows.CloseHandle(snap)
	var out []string
	me := windows.ModuleEntry32{Size: uint32(unsafe.Sizeof(windows.ModuleEntry32{}))}
	for err := windows.Module32First(snap, &me); err == nil; err = windows.Module32Next(snap, &me) {
		out = append(out, strings.ToLower(windows.UTF16ToString(me.Module[:])))
	}
	return out, nil
}

func threadsOf(t *testing.T, pid uint32) (ids []uint32) {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	te := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID == pid {
			ids = append(ids, te.ThreadID)
		}
	}
	return ids
}

func TestServeStopsThroughItsHelpersWindow(t *testing.T) {
	first, second := forcedControls(t)
	bin := protectTestBinary(t)
	const loaded = "a window hook on every thread of serve"
	for _, how := range []string{"a stop asked for by a command (WM_CLOSE)", "the end of the session (WM_ENDSESSION)", loaded} {
		t.Run(how, func(t *testing.T) {
			force := first + "=forced by the test"
			if how == loaded {
				force += ";" + second + "=forced by the test"
			}
			u := newTenantUnderTest(t, bin)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			cmd := u.command(ctx, []string{"TENANT_TEST_TERMINAL=1", "TENANT_TEST_FORCE_FAIL=" + force}, u.startArgs("serve")...)
			var errb, said syncBuffer
			cmd.Stdin, cmd.Stderr = strings.NewReader("y\n"), &errb
			pipe, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			up, ended := make(chan bool, 1), make(chan struct{})
			var exit error
			go func() {
				sc := bufio.NewScanner(pipe)
				told := false
				for sc.Scan() {
					_, _ = said.Write([]byte(sc.Text() + "\n"))
					if !told && strings.Contains(sc.Text(), "running 24/7") {
						told = true
						up <- true
					}
				}
				if !told {
					up <- false
				}
				exit = cmd.Wait()
				close(ended)
			}()
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				<-ended
			})
			if !<-up {
				t.Fatalf("serve did not come up:\nstdout:\n%s\nstderr:\n%s", said.String(), errb.String())
			}
			serve := uint32(cmd.Process.Pid)

			hwnd := findWindow(t, u.data)
			if hwnd == 0 {
				t.Fatal("no window for serve's data dir")
			}
			var owner uint32
			_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
			if owner == serve || !slices.Contains(childrenOf(t, serve), owner) {
				t.Fatalf("the window belongs to process %d; want a child of serve (%d), not serve itself", owner, serve)
			}

			switch {
			case how == loaded:
				const lib = "dbghelp.dll"
				before, err := loadedModules(serve)
				if err != nil || len(before) < 5 {
					t.Fatalf("serve's libraries could not be listed: %v %v", before, err)
				}
				if slices.Contains(before, lib) {
					t.Fatalf("serve already has %s loaded: pick another library for this test", lib)
				}
				mod, err := windows.LoadLibrary(lib)
				if err != nil {
					t.Fatal(err)
				}
				hook, err := windows.GetProcAddress(mod, "SymGetOptions")
				if err != nil {
					t.Fatal(err)
				}
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				threads, set := threadsOf(t, serve), 0
				for _, tid := range threads {
					hh, _, _ := user32.NewProc("SetWindowsHookExW").Call(3, hook, uintptr(mod), uintptr(tid))
					if hh == 0 {
						continue
					}
					set++
					defer user32.NewProc("UnhookWindowsHookEx").Call(hh)
					_, _, _ = user32.NewProc("PostThreadMessageW").Call(uintptr(tid), 0, 0, 0)
				}
				time.Sleep(1500 * time.Millisecond)
				after, err := loadedModules(serve)
				if err != nil {
					t.Fatal(err)
				}
				if slices.Contains(after, lib) {
					t.Errorf("a window hook loaded %s into serve", lib)
				}
				t.Logf("serve has %d threads; Windows took a hook on %d of them; none ran (user32.dll is in serve: %v)",
					len(threads), set, slices.Contains(after, "user32.dll"))
				if !askServeToStop(u.data, 60*time.Second) {
					t.Fatal("serve did not stop when asked through the window")
				}
			case strings.Contains(how, "WM_CLOSE"):
				if !askServeToStop(u.data, 60*time.Second) {
					t.Fatal("serve did not stop when asked through the window")
				}
			default:
				if r := sendWindow(hwnd, wmQueryEndSession, 0); r != 1 {
					t.Errorf("WM_QUERYENDSESSION answered %d, want 1", r)
				}
				sendWindow(hwnd, wmEndSession, 1)
			}
			select {
			case <-ended:
				if exit != nil {
					t.Errorf("serve ended with %v, want a clean exit\nstdout:\n%s\nstderr:\n%s", exit, said.String(), errb.String())
				}
			case <-time.After(60 * time.Second):
				t.Fatalf("serve is still running\nstdout:\n%s\nstderr:\n%s", said.String(), errb.String())
			}
			if book := logBookText(t, filepath.Join(u.data, "logs")); strings.Contains(book, "ended unexpectedly") {
				t.Errorf("the log says a run ended unexpectedly:\n%s", book)
			}
			for deadline := time.Now().Add(10 * time.Second); findWindow(t, u.data) != 0; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the helper's window is still there after serve ended")
				}
			}
		})
	}
}

func bornSince(pid uint32, t time.Time) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return false
	}
	return !time.Unix(0, created.Nanoseconds()).Before(t)
}

func processTree(t *testing.T, root uint32, since time.Time) map[uint32]string {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	parent, name := map[uint32]uint32{}, map[uint32]string{}
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		parent[pe.ProcessID], name[pe.ProcessID] = pe.ParentProcessID, strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
	}
	tree := map[uint32]string{root: name[root]}
	for grew := true; grew; {
		grew = false
		for pid, p := range parent {
			if _, in := tree[p]; !in || pid == p {
				continue
			}
			if _, seen := tree[pid]; !seen && bornSince(pid, since) {
				tree[pid], grew = name[pid], true
			}
		}
	}
	return tree
}

func visibleWindows(tree map[uint32]string) (shown []string) {
	each := windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		if v, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); v == 0 {
			return 1
		}
		var pid uint32
		_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if program, in := tree[pid]; in {
			class := make([]uint16, 128)
			_, _, _ = user32.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
			shown = append(shown, fmt.Sprintf("%s of %s (%d)", windows.UTF16ToString(class), program, pid))
		}
		return 1
	})
	_, _, _ = user32.NewProc("EnumWindows").Call(each, 0)
	return shown
}

func TestAServeWithNoConsoleShowsNoWindow(t *testing.T) {
	first, _ := forcedControls(t)
	bin := protectTestBinary(t)
	u := newTenantUnderTest(t, bin)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := u.command(ctx, []string{"TENANT_TEST_TERMINAL=1", "TENANT_TEST_FORCE_FAIL=" + first + "=forced by the test"}, u.startArgs("serve")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	var errb syncBuffer
	cmd.Stdin, cmd.Stderr = strings.NewReader("y\n"), &errb
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Second)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	serve := uint32(cmd.Process.Pid)
	ended := make(chan struct{})
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-ended
	})
	var mu sync.Mutex
	shown, started := map[string]bool{}, map[string]bool{}
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		for {
			tree := processTree(t, serve, before)
			mu.Lock()
			for _, w := range visibleWindows(tree) {
				shown[w] = true
			}
			for pid, program := range tree {
				if pid != serve {
					started[program] = true
				}
			}
			mu.Unlock()
			select {
			case <-ended:
				return
			case <-time.After(15 * time.Millisecond):
			}
		}
	}()
	up := make(chan bool, 1)
	go func() {
		defer close(ended)
		told := false
		for sc := bufio.NewScanner(pipe); sc.Scan(); {
			if !told && strings.Contains(sc.Text(), "running 24/7") {
				told = true
				up <- true
			}
		}
		if !told {
			up <- false
		}
		_ = cmd.Wait()
	}()
	if !<-up {
		t.Fatalf("serve did not come up:\n%s", errb.String())
	}
	if hosts := processTree(t, serve, before); hosts[serve] == "" {
		t.Fatal("serve is not in the process list")
	}
	hwnd := findWindow(t, u.data)
	if hwnd == 0 {
		t.Fatal("no window for serve's data dir")
	}
	var helper uint32
	_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&helper)))
	if !slices.Contains(childrenOf(t, serve), helper) {
		t.Fatalf("the window belongs to process %d, which is not a child of serve (%d)", helper, serve)
	}
	time.Sleep(time.Second)
	if !askServeToStop(u.data, 60*time.Second) {
		t.Fatal("serve did not stop when asked through the window")
	}
	select {
	case <-ended:
	case <-time.After(60 * time.Second):
		t.Fatal("serve is still running")
	}
	<-watching
	mu.Lock()
	defer mu.Unlock()
	if len(shown) != 0 {
		t.Errorf("a serve with no console showed windows on the desktop: %v", slices.Sorted(maps.Keys(shown)))
	}
	if !started[strings.ToLower(filepath.Base(bin))] {
		t.Errorf("the watch saw none of serve's own helper among what it started (%v): it proves nothing", slices.Sorted(maps.Keys(started)))
	}
	t.Logf("serve had no console and started %v; no window of theirs was shown", slices.Sorted(maps.Keys(started)))
}
