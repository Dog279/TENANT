//go:build !darwin && !(windows && (amd64 || arm64))

package desktop

import "context"

// Built reports whether Native is a real Driver on this operating system.
const Built = false

// Native returns this machine's Driver. None is built for this operating
// system yet (the package comment says how each will be): every call
// answers ErrUnsupported.
func Native() Driver { return unbuilt{} }

type unbuilt struct{}

func (unbuilt) State(context.Context) (State, error)          { return State{}, ErrUnsupported }
func (unbuilt) Capture(context.Context, Rect) ([]byte, error) { return nil, ErrUnsupported }
func (unbuilt) Aim(context.Context, *Point) (Target, error)   { return Target{}, ErrUnsupported }
func (unbuilt) Send(context.Context, Target, []Step) error    { return ErrUnsupported }
