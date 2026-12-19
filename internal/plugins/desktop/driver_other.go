//go:build !darwin && !(windows && (amd64 || arm64))

package desktop

import "context"

const Built = false

func Native() Driver { return unbuilt{} }

type unbuilt struct{}

func (unbuilt) State(context.Context) (State, error)          { return State{}, ErrUnsupported }
func (unbuilt) Capture(context.Context, Rect) ([]byte, error) { return nil, ErrUnsupported }
func (unbuilt) Aim(context.Context, *Point) (Target, error)   { return Target{}, ErrUnsupported }
func (unbuilt) Send(context.Context, Target, []Step) error    { return ErrUnsupported }
