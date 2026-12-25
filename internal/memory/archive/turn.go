package archive

import "time"

const (
	KindMidTask    = "mid_task"
	KindJudgeNudge = "judge_nudge"
)

const turnWindow = time.Minute

type TaskStarts struct{ trace string }

func (s *TaskStarts) Next(role, kind, traceID string) bool {
	if role != "user" || kind == KindMidTask || kind == KindJudgeNudge || traceID != "" && traceID == s.trace {
		return false
	}
	s.trace = traceID
	return true
}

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
	start, end := -1, len(events)
	var tasks TaskStarts
	for i, ev := range events {
		kind, _ := ev.Metadata["kind"].(string)
		if !tasks.Next(ev.Role, kind, ev.TraceID) {
			continue
		}
		if ev.Content == prompt && !ev.Timestamp.After(at.Add(turnWindow)) {
			start, end = i, len(events)
		} else if start >= 0 && end == len(events) {
			end = i
		}
	}
	if start < 0 {
		return nil, nil
	}
	return events[start:end], nil
}
