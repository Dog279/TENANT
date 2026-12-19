package dashboard

import "time"

type MemoryControl interface {
	Soul() (SoulView, error)
	SoulEdit(op SoulEditOp) error

	Facts(q string, limit int, cursor string) (facts []FactView, nextCursor string, err error)
	FactProvenance(id int64) ([]EpisodeView, error)
	ResolveFacts(keepID, discardID int64) error
	DeleteFact(id int64) error
	RestoreFact(id int64) error
	RemovedFacts(limit int) ([]FactView, error)

	TemporalFacts() ([]TemporalFactView, MemStats, error)

	WorkingCount() int

	UserProfile() (string, error)
	ResyncUserProfile() error

	CompactionProvenance() (*CompactionProvenanceView, error)
}

type SoulView struct {
	Persona      string     `json:"persona"`
	UserFacts    []SoulItem `json:"user_facts"`
	Instructions []SoulItem `json:"instructions"`
}

type SoulItem struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

const (
	SoulSectionUserFact    = "user_fact"
	SoulSectionInstruction = "instruction"
)

const (
	SoulActionAdd    = "add"
	SoulActionEdit   = "edit"
	SoulActionRemove = "remove"
)

type SoulEditOp struct {
	Section string `json:"section"`
	Action  string `json:"action"`
	ID      string `json:"id,omitempty"`
	Text    string `json:"text,omitempty"`
}

type FactView struct {
	ID             int64   `json:"id"`
	Text           string  `json:"text"`
	Confidence     float64 `json:"confidence"`
	SourceEpisodes []int64 `json:"source_episodes,omitempty"`
}

type TemporalFactView struct {
	ID                  int64   `json:"id"`
	Text                string  `json:"text"`
	Confidence          float64 `json:"confidence"`
	EffectiveConfidence float64 `json:"effective_confidence"`
	FirstSeen           int64   `json:"first_seen"`
	LastConfirmed       int64   `json:"last_confirmed"`
	SupersededBy        int64   `json:"superseded_by,omitempty"`
	Tombstoned          bool    `json:"tombstoned"`
	Status              string  `json:"status"`
}

const (
	FactStatusLive       = "live"
	FactStatusSuperseded = "superseded"
	FactStatusTombstoned = "tombstoned"
)

type MemStats struct {
	Total      int `json:"total"`
	Live       int `json:"live"`
	Superseded int `json:"superseded"`
	Tombstoned int `json:"tombstoned"`
}

type CompactionProvenanceView struct {
	HasSummary bool
	Summary    string
	SessionID  string
	After      time.Time
	Before     time.Time
	MsgCount   int
	Origin     string
	Events     []ProvenanceEventView
}

type ProvenanceEventView struct {
	When    time.Time
	Role    string
	Content string
}

type EpisodeView struct {
	ID        int64     `json:"id"`
	Prompt    string    `json:"prompt,omitempty"`
	Response  string    `json:"response,omitempty"`
	Timestamp time.Time `json:"timestamp,omitempty"`
	Missing   bool      `json:"missing,omitempty"`
}
