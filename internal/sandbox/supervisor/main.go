//go:build linux

package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"tenant/internal/procprotect"
)

const (
	lostTenant = 117
	broken     = 125
)

const (
	maxFrame   = 2 << 20
	maxPending = 1 << 20
)

func say(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "tenant supervisor: "+format+"\n", a...)
}

func main() { os.Exit(run(os.Args[1:])) }

type frame struct {
	kind byte
	data []byte
}

func run(args []string) int {
	if len(args) < 4 {
		say("usage: supervisor ANCHOR SECONDS MISSES JOB-ARGV...")
		return broken
	}
	last, err := hex.DecodeString(args[0])
	secs, err2 := strconv.ParseFloat(args[1], 64)
	misses, err3 := strconv.Atoi(args[2])
	if err != nil || err2 != nil || err3 != nil || len(last) != sha256.Size || secs <= 0 || misses < 1 {
		say("bad arguments")
		return broken
	}
	every := time.Duration(secs * float64(time.Second))
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		say("could not make itself non-dumpable: %v", err)
		return broken
	}
	signal.Ignore(syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU)
	children := make(chan os.Signal, 8)
	signal.Notify(children, syscall.SIGCHLD)

	job := exec.Command(args[3], args[4:]...)
	job.Stdout, job.Stderr = os.Stdout, os.Stderr
	procprotect.Child(job)
	var toJob *os.File
	procprotect.Ordinary(func() {
		var r *os.File
		if r, toJob, err = os.Pipe(); err != nil {
			return
		}
		job.Stdin = r
		err = job.Start()
		r.Close()
	})
	if err != nil {
		say("could not start the job: %v", err)
		return 127
	}
	pid := job.Process.Pid
	lost := func(why string, a ...any) int {
		say(why, a...)
		_ = syscall.Kill(pid, syscall.SIGKILL)
		return lostTenant
	}

	frames := make(chan frame, 64)
	go readFrames(os.Stdin, frames)
	input := make(chan []byte, 1)
	go feedJob(toJob, input)

	var pending [][]byte
	var pendingBytes int
	closing := false
	beat, missed := false, 0
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		var send chan []byte
		var next []byte
		if len(pending) > 0 {
			send, next = input, pending[0]
		} else if closing && input != nil {
			close(input)
			input = nil
		}
		select {
		case send <- next:
			pendingBytes -= len(next)
			pending = pending[1:]
		case <-children:
			for {
				var ws syscall.WaitStatus
				wpid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
				if err != nil || wpid <= 0 {
					break
				}
				if wpid == pid {
					if ws.Signaled() {
						return 128 + int(ws.Signal())
					}
					return ws.ExitStatus()
				}
			}
		case <-tick.C:
			if beat {
				missed = 0
			} else {
				missed++
			}
			beat = false
			if missed >= misses {
				return lost("lost contact with Tenant: %d heartbeats missed", missed)
			}
		case f := <-frames:
			switch f.kind {
			case 0:
				return lost("Tenant is gone: its stream closed")
			case 'H':
				if sum := sha256.Sum256(f.data); bytes.Equal(sum[:], last) {
					last, beat = f.data, true
				}
			case 'D':
				if !closing && pendingBytes+len(f.data) <= maxPending {
					pending = append(pending, f.data)
					pendingBytes += len(f.data)
				}
			case 'E':
				closing = true
			}
		}
	}
}

func readFrames(r io.Reader, out chan<- frame) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := readLine(br)
		if err != nil {
			out <- frame{}
			return
		}
		switch {
		case len(line) > 2 && line[0] == 'H' && line[1] == ' ':
			if v, err := hex.DecodeString(string(line[2:])); err == nil && len(v) == sha256.Size {
				out <- frame{kind: 'H', data: v}
			}
		case len(line) > 2 && line[0] == 'D' && line[1] == ' ':
			if v, err := base64.StdEncoding.DecodeString(string(line[2:])); err == nil {
				out <- frame{kind: 'D', data: v}
			}
		case string(line) == "E":
			out <- frame{kind: 'E'}
		}
	}
}

func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	over := false
	for {
		part, isPrefix, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		if !over {
			line = append(line, part...)
			if len(line) > maxFrame {
				line, over = nil, true
			}
		}
		if !isPrefix {
			return line, nil
		}
	}
}

func feedJob(w *os.File, in <-chan []byte) {
	defer w.Close()
	for b := range in {
		if _, err := w.Write(b); err != nil {
			for range in {
			}
			return
		}
	}
}
