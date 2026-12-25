package agent

import "time"

func (a *Agent) WaitTitles() {
	for range 5000 {
		a.titles.mu.Lock()
		n := len(a.titles.running)
		a.titles.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	panic("a title call is still running after 5 seconds")
}
