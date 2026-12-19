//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows/svc"

	"tenant/internal/procprotect"
)

func runWindowsService() bool {
	if ok, _ := svc.IsWindowsService(); !ok {
		return false
	}
	h := &tenantService{budget: 120 * time.Second, run: func(ctx context.Context) error {
		if len(os.Args) < 2 || (os.Args[1] != "serve" && os.Args[1] != "child") {
			return errors.New("the service's command line must be `tenant serve …` or `tenant child run …`")
		}
		holdDataDir = lockDataDirForProcess
		runningCommand = "serve"
		killChildrenOnExit()
		var err error
		procprotect.Ordinary(func() {
			if os.Args[1] == "child" {
				err = cmdChild(ctx, os.Args[2:])
				return
			}
			err = cmdServe(ctx, os.Args[2:])
		})
		return err
	}}
	if err := svc.Run("Tenant", h); err != nil {
		os.Exit(1)
	}
	return true
}

const svcFailed = 1

type tenantService struct {
	run    func(ctx context.Context) error
	budget time.Duration
}

func (t *tenantService) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- t.run(ctx) }()
	cur := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown}
	s <- cur
	for {
		select {
		case err := <-done:
			if err != nil {
				return true, svcFailed
			}
			s <- svc.Status{State: svc.Stopped}
			return false, 0
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				s <- cur
			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				cur = svc.Status{State: svc.StopPending, WaitHint: uint32(t.budget / time.Millisecond)}
				s <- cur
				cancel()
				select {
				case <-done:
				case <-time.After(t.budget + 5*time.Second):
				}
				s <- svc.Status{State: svc.Stopped}
				return false, 0
			}
		}
	}
}
