//go:build linux

// Command supervisor is a background job's process 1 in its container
// (TEN-575, docs/plans/exec-depth-plan.md). Tenant mounts it read-only into
// the container and the job is its child. It ends the container, by exiting,
// when Tenant is gone: when its standard input closes (Tenant's process, or
// the engine client Tenant started, has ended), or when Tenant's heartbeats
// stop arriving (Tenant hangs, or a remote engine's connection died silently).
//
// The job runs as the same user and is treated as hostile. As process 1 it
// cannot be killed or stopped by a signal sent from inside the container. It
// is not dumpable, so the job cannot trace it or open its descriptors through
// /proc. A heartbeat is the next value of a one-way hash chain whose end alone
// was given at start: only Tenant, which holds the seed, can make the next.
//
// Usage: supervisor ANCHOR SECONDS MISSES JOB-ARGV...
// Standard input, one frame per line: "H <hex>" a heartbeat, "D <base64>"
// bytes for the job's standard input, "E" closes the job's standard input.
//
// It is built for Linux only, by `go generate ./internal/sandbox`, and never
// runs on the host.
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

// Exit statuses Tenant reads (sandbox.JobEndedWhy).
const (
	lostTenant = 117 // Tenant is gone
	broken     = 125 // the supervisor could not do its job: fail closed
)

const (
	maxFrame   = 2 << 20 // no frame is longer: a garbage line is dropped
	maxPending = 1 << 20 // input queued for a job that does not read it
)

func say(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "tenant supervisor: "+format+"\n", a...)
}

func main() { os.Exit(run(os.Args[1:])) }

// frame is one parsed line of standard input, or the end of it.
type frame struct {
	kind byte // 'H', 'D', 'E', or 0 for the end of the stream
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
	// A job-control stop sent from inside is ignored, as SIGSTOP is for
	// process 1. A SIGTERM, SIGINT or SIGHUP ends the supervisor and so the
	// container: the job can end itself, never keep itself alive.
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
		_ = syscall.Kill(pid, syscall.SIGKILL) // as process 1 exiting ends it anyway; this covers the tests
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
	tick := time.NewTicker(every) // a ticker drops ticks it could not deliver: a long sleep counts as one
	defer tick.Stop()
	for {
		// Hand the job's input to the feeder one piece at a time; a job that
		// reads nothing fills the queue, and then input is dropped, never the
		// supervisor blocked.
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

// readFrames parses standard input into frames and sends a last frame of kind
// 0 when it ends. A line it cannot parse is skipped.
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

// readLine is one line without its newline; a line longer than maxFrame is
// read to its end and returned empty, so it parses as nothing.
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

// feedJob writes the job's input to its standard input and closes it when
// in is closed. A write that fails (the job closed its end) ends it.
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
