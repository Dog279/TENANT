package archive

import "time"

const turnWindow = time.Minute

func (r *Reader) Turn(sessionID, prompt string, at time.Time) ([]Event, error) {
	if sessionID == "" {
		return nil, nil
	}
	var events []Event
	for ev, err := range r.Stream(Filter{SessionID: sessionID}) {
		if err != nil {
			continue
		}
		events = append(events, ev)
	}
	start := -1
	for i, ev := range events {
		if ev.Role == "user" && ev.Content == prompt && !ev.Timestamp.After(at.Add(turnWindow)) {
			start = i
		}
	}
	if start < 0 {
		return nil, nil
	}
	end := len(events)
	for i := start + 1; i < len(events); i++ {
		if events[i].Role == "user" {
			end = i
			break
		}
	}
	return events[start:end], nil
}
