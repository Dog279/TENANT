package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"

	"tenant/internal/procprotect"
	"tenant/internal/script"
)

var protection procprotect.Report

func main() {
	protection = procprotect.Protect()
	if afterProtect != nil {
		afterProtect(protection)
	}
	if len(os.Args) == 2 && os.Args[1] == script.RunnerArg {
		os.Exit(script.Serve(os.Stdin, os.Stdout))
	}
	if runWindowsService() {
		return
	}
	if was, code := runSessionWatcher(); was {
		os.Exit(code)
	}
	if len(os.Args) < 2 {
		writeBeginnerHelp(os.Stderr)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	holdDataDir = lockDataDirForProcess
	killChildrenOnExit()
	fillLoginPath()

	c := cliRegistry().Lookup(os.Args[1])
	if c == nil {
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		writeBeginnerHelp(os.Stderr)
		os.Exit(2)
	}
	runningCommand = c.Names[0]
	if n := c.Names[0]; n != "serve" && n != "tui" {
		openCommandLog = openOneShotLog
	}
	var err error
	procprotect.Ordinary(func() { err = c.Run(ctx, os.Args[2:]) })
	sessionEndFinished()
	closeCommandLog()
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if helpInstead(err, os.Args[2:]) {
			writeCommandHelp(os.Stdout, c)
			return
		}
		code := 1
		var ex exitError
		if errors.As(err, &ex) {
			code = ex.code
		}
		if err.Error() != "" {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		os.Exit(code)
	}
}

func helpInstead(err error, args []string) bool {
	return err != nil && !errors.Is(err, flag.ErrHelp) && len(args) > 0 &&
		slices.Contains([]string{"-h", "-help", "--help"}, args[0])
}
