package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func workChild(mode, seen string) {
	dir, err := os.Getwd()
	must(err)
	put := func(path, body string) {
		must(os.MkdirAll(filepath.Dir(path), 0o700))
		must(os.WriteFile(path, []byte(body), 0o600))
	}
	if mode == "sleep" {
		time.Sleep(5 * time.Minute)
		return
	}
	put(filepath.Join(seen, "argv"), strings.Join(os.Args[1:], "\n"))
	put(filepath.Join(seen, "pwd"), dir)
	switch mode {
	case "deliver":
		for path, body := range map[string]string{"scratch.py": "helper\n", "sub/keep.md": "changed\n", "outputs/memo.md": "new\n", ".cache/x": "x", "__pycache__/x": "x"} {
			put(filepath.FromSlash(path), body)
		}
		_ = os.Symlink("/etc/passwd", filepath.Join("outputs", "link.txt"))
		fmt.Print("progress\n\n=== FINAL ANSWER ===\nnot this\n\n=== FINAL ANSWER ===\nThe memo\nis done.\n")
		fmt.Fprint(os.Stderr, "note\n")
	case "out":
		put(filepath.Join("out", "a.txt"), "x\n")
	case "skills":
		files, err := filepath.Glob(filepath.Join(os.Args[slices.Index(os.Args, "--data")+1], "skills.db*"))
		must(err)
		for _, f := range files {
			workChildCopy(f, filepath.Join(seen, filepath.Base(f)))
		}
	case "soul":
		if _, err := os.Stat("skills"); err == nil {
			must(os.CopyFS(filepath.Join(seen, "skills"), os.DirFS("skills")))
		}
		if i := slices.Index(os.Args, "--soul-instructions"); i > 0 {
			workChildCopy(os.Args[i+1], filepath.Join(seen, "soul"))
			put(filepath.Join(seen, "soul-dir"), filepath.Dir(os.Args[i+1]))
		}
		put(filepath.Join("outputs", "memo.md"), "x\n")
	case "hang":
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "TENANT_WORK_CHILD=sleep")
		must(cmd.Start())
		put(filepath.Join(seen, "child.tmp"), strconv.Itoa(cmd.Process.Pid))
		must(os.Rename(filepath.Join(seen, "child.tmp"), filepath.Join(seen, "child")))
		_ = cmd.Wait()
	case "fail":
		for i := range 30 {
			fmt.Fprintf(os.Stderr, "line %d.\n", i+1)
		}
		os.Exit(3)
	case "half":
		put(filepath.Join("outputs", "memo.md"), "half\n")
		os.Exit(3)
	}
}

func workChildCopy(from, to string) {
	data, err := os.ReadFile(from)
	must(err)
	must(os.WriteFile(to, data, 0o600))
}
