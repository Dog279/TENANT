package w

import "fixture/internal/p"

func asks() { _ = p.Prove(1) }

func sneaks() { _ = p.Prove(2) }

// A field of the same name on another value is another thing.
func other(q struct{ Prove func(int) int }) { _ = q.Prove(1) }
