package soul

import "sync/atomic"

type Live struct {
	ptr atomic.Pointer[Soul]
}

func NewLive(s *Soul) *Live {
	l := &Live{}
	l.ptr.Store(s)
	return l
}

func (l *Live) Load() *Soul {
	if l == nil {
		return nil
	}
	return l.ptr.Load()
}

func (l *Live) Store(sl *Soul) {
	if l == nil {
		return
	}
	l.ptr.Store(sl)
}

func (l *Live) Edit(mutate func(*Soul)) *Soul {
	if l == nil {
		return nil
	}
	next := l.ptr.Load().Clone()
	mutate(next)
	l.ptr.Store(next)
	return next
}

func (s *Soul) Clone() *Soul {
	if s == nil {
		return &Soul{}
	}
	c := *s
	c.Values.Items = cloneStrings(s.Values.Items)
	c.User.Preferences = cloneStrings(s.User.Preferences)
	c.User.Facts = cloneStrings(s.User.Facts)
	c.Instructions.Items = cloneStrings(s.Instructions.Items)
	return &c
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
