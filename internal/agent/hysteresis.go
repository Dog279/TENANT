package agent

import "sync"

const (
	compactionHighFrac = 0.70
	compactionLowFrac  = 0.40
)

type hysteresis struct {
	mu        sync.Mutex
	high, low float64
	armed     bool
}

func newCompactionHysteresis() *hysteresis {
	return &hysteresis{high: compactionHighFrac, low: compactionLowFrac}
}

func (h *hysteresis) shouldCompact(workingFrac float64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.armed {
		if workingFrac <= h.low {
			h.armed = false
		}
	} else if workingFrac >= h.high {
		h.armed = true
	}
	return h.armed
}
