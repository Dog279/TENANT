package privacy

import (
	"time"
)

type Class string

const (
	Episodes      Class = "episodes"
	Facts         Class = "facts"
	Archive       Class = "archive"
	Usage         Class = "usage"
	Research      Class = "research"
	Screenshots   Class = "screenshots"
	RelayInbox    Class = "relay_inbox"
	EvalArtifacts Class = "eval_artifacts"
)

var Classes = []Class{Episodes, Facts, Archive, Usage, Research, Screenshots, RelayInbox, EvalArtifacts}

type Retention map[Class]int

type Reason string

const (
	ReasonForget    Reason = "forget"
	ReasonRetention Reason = "retention"
)

type Selector struct {
	Sessions      []string
	Episodes      []int64
	Runs          []string
	Facts         []int64
	Skills        []string
	Match         string
	Before        time.Time
	ArchiveMonths []string
	Agent         string
}

func (s Selector) Empty() bool {
	return len(s.Sessions) == 0 && len(s.Episodes) == 0 && len(s.Runs) == 0 && len(s.Facts) == 0 && len(s.Skills) == 0 &&
		s.Match == "" && s.Before.IsZero() && len(s.ArchiveMonths) == 0
}
