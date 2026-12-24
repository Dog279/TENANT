package desktop

import (
	"context"
	"time"
)

const (
	AccessScreen = "screen"
	AccessInput  = "input"
	accessPasses = 600
)

type Requester interface {
	Request(ctx context.Context, what string) error
}

func Missing(st State) string {
	switch {
	case !st.Screen:
		return AccessScreen
	case !st.Input:
		return AccessInput
	}
	return ""
}

func AwaitAccess(ctx context.Context, drv Driver, every time.Duration, seen func(st State, asked string, err error) (again bool)) (State, error) {
	req, ok := drv.(Requester)
	if !ok {
		return State{}, ErrUnsupported
	}
	var last State
	lastAsked, again := "", false
	for range accessPasses {
		if ctx.Err() != nil {
			return last, ctx.Err()
		}
		st, err := drv.State(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return last, ctx.Err()
			}
			return last, failed(err)
		}
		last = st
		missing := Missing(st)
		if missing == "" {
			return st, nil
		}
		asked, reqErr := "", error(nil)
		if missing != lastAsked || again {
			asked, lastAsked = missing, missing
			reqErr = req.Request(ctx, missing)
		}
		again = seen != nil && seen(st, asked, reqErr)
		wait := time.NewTimer(every)
		select {
		case <-ctx.Done():
			wait.Stop()
			return last, ctx.Err()
		case <-wait.C:
		}
	}
	return last, context.DeadlineExceeded
}
