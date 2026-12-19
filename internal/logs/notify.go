package logs

func (h *Hub) Notify(line string) {
	h.lb.mu.Lock()
	fn := h.lb.alert
	h.lb.mu.Unlock()
	if fn != nil {
		fn(line)
	}
}
