package agent

import "time"

func (a *Agent) WaitTitles() {
	for range 5000 {
		a.titles.mu.Lock()
		running := a.titles.stop != nil
		a.titles.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(time.Millisecond)
	}
	panic("a title call is still running after 5 seconds")
}
