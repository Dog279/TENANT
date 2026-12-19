package approval

import (
	"context"
	"sync"
	"sync/atomic"
)

var asking atomic.Int64

func Asking() int { return int(asking.Load()) }

var asked atomic.Int64

func Asked() int64 { return asked.Load() }

var explicitOnly sync.Map

func RequireExplicit(action string) { explicitOnly.Store(action, true) }

func requiresExplicit(action string) bool {
	_, ok := explicitOnly.Load(action)
	return ok
}

func IsExplicit(action string) bool { return requiresExplicit(action) }

var scopedAlways sync.Map

func OnAlways(action string, save func(ctx context.Context)) { scopedAlways.Store(action, save) }

func saveScoped(ctx context.Context, action string) bool {
	f, ok := scopedAlways.Load(action)
	if ok && ctx.Value(hostKey{}) == nil {
		f.(func(context.Context))(ctx)
	}
	return ok
}
