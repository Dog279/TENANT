package approval

import (
	"context"
	"sync"
	"sync/atomic"
)

// asking counts the requests waiting for an operator's answer right now.
var asking atomic.Int64

// Asking is how many requests are waiting for an operator's answer right
// now, on every broker and every surface of this process. The screen tools
// send nothing while one is: the button that answers it may be on the
// screen they are about to click.
func Asking() int { return int(asking.Load()) }

// asked counts every request put to an operator since the process started.
var asked atomic.Int64

// Asked is how many requests have been put to an operator since the process
// started, on every broker and every surface. A caller that reads it before
// and after its own request learns whether somebody was asked, or a rule
// answered: the screen tools hand the keyboard back to the window an answer
// was typed in, and a rule is typed nowhere.
func Asked() int64 { return asked.Load() }

// explicitOnly holds the actions only a live decision or an exact tool rule may
// approve (RequireExplicit). Process-wide, like the tool rules: which actions
// are too consequential for a blanket grant is about the action, not the
// surface.
var explicitOnly sync.Map

// RequireExplicit marks action as explicit-only: a category allow and a
// session grant no longer approve it, so turning on "destructive: allow" for
// one reason can't approve it silently. The plugin that raises the action
// declares it at init (e.g. github_merge, TEN-432).
func RequireExplicit(action string) { explicitOnly.Store(action, true) }

func requiresExplicit(action string) bool {
	_, ok := explicitOnly.Load(action)
	return ok
}

// IsExplicit reports whether action is explicit-only (RequireExplicit), for a
// caller that shows what Confirm would answer without asking it.
func IsExplicit(action string) bool { return requiresExplicit(action) }

// scopedAlways holds, per action, what "approve always" on its prompt saves
// instead of a blanket grant (OnAlways).
var scopedAlways sync.Map // action → func(context.Context)

// OnAlways makes "approve always" on action's prompt approve this request and
// call save, never turning its category (or a matching tool rule) to allow. For
// an action whose approval can be narrowed to what it asked for: a sandbox
// escalation saves the refused folder as an exception (TEN-347). save gets the
// asking call's ctx, which carries what to save; it records the outcome itself.
func OnAlways(action string, save func(ctx context.Context)) { scopedAlways.Store(action, save) }

// saveScoped runs action's OnAlways hook and reports whether it has one. A
// hook saves on this computer (a folder its sandbox may write to), so for a
// fleet machine's action it does not run: "always" there approves the one
// request, and still never opens the category.
func saveScoped(ctx context.Context, action string) bool {
	f, ok := scopedAlways.Load(action)
	if ok && ctx.Value(hostKey{}) == nil {
		f.(func(context.Context))(ctx)
	}
	return ok
}
