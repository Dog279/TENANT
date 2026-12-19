package soul_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"tenant/internal/memory/soul"
)

func TestSoul_CloneIsolation(t *testing.T) {
	orig := soul.NewDefault("main")
	orig.User.Facts = []string{"a", "b"}
	orig.Instructions.Items = []string{"x"}

	c := orig.Clone()
	c.User.Facts[0] = "MUTATED"
	c.User.Facts = append(c.User.Facts, "c")
	c.Instructions.Items = append(c.Instructions.Items, "y")

	if orig.User.Facts[0] != "a" {
		t.Fatalf("clone aliased the original's slice: %q", orig.User.Facts[0])
	}
	if len(orig.User.Facts) != 2 || len(orig.Instructions.Items) != 1 {
		t.Fatalf("clone append leaked into original: facts=%v instr=%v", orig.User.Facts, orig.Instructions.Items)
	}
}

func TestLive_ConcurrentReadDuringEdits(t *testing.T) {
	live := soul.NewLive(soul.NewDefault("main"))

	const (
		readers   = 16
		writers   = 4
		perReader = 4000
		perWriter = 2000
	)
	var wg sync.WaitGroup

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perReader; i++ {
				s := live.Load()
				if s == nil {
					t.Errorf("Load returned nil")
					return
				}
				n := len(s.User.Facts)
				body := s.Render()
				for _, f := range s.User.Facts {
					if f != "" && !strings.Contains(body, f) {
						t.Errorf("torn read: fact %q (of %d) missing from its own render", f, n)
						return
					}
				}
			}
		}()
	}

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				live.Edit(func(s *soul.Soul) {
					s.User.Facts = append(s.User.Facts, fmt.Sprintf("w%d-fact-%d", id, i))
					if len(s.User.Facts) > 32 {
						s.User.Facts = s.User.Facts[1:]
					}
				})
			}
		}(w)
	}

	wg.Wait()

	if live.Load() == nil {
		t.Fatal("live soul nil after stress")
	}
}
