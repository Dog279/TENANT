package dashboard

import "time"

type FactInspector interface {
	FactDetail(id int64) (*FactDetailView, error)
	EditFact(id int64, text string) (int64, error)
	InvalidateFact(id int64) error
	RevalidateFact(id int64) error
	RestoreFactVersion(versionID int64) (int64, error)
	FactTurns(id int64) ([]TurnView, error)
}

type FactDetailView struct {
	Fact           TemporalFactView    `json:"fact"`
	Origin         *OriginView         `json:"origin,omitempty"`
	Signals        SignalsView         `json:"signals"`
	Sources        []EpisodeView       `json:"sources"`
	SourceRuns     []string            `json:"source_runs,omitempty"`
	RemovedSources []RemovedSourceView `json:"removed_sources,omitempty"`
	Versions       []VersionView       `json:"versions"`
	Replaced       []VersionView       `json:"replaced,omitempty"`
	ReplacedBy     *VersionView        `json:"replaced_by,omitempty"`
	Downstream     DownstreamView      `json:"downstream"`
}

type OriginView struct {
	Job        string    `json:"job"`
	Model      string    `json:"model,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

type SignalsView struct {
	Importance   float64    `json:"importance"`
	Pinned       bool       `json:"pinned"`
	Protected    bool       `json:"protected"`
	AccessCount  int64      `json:"access_count"`
	LastAccessed *time.Time `json:"last_accessed,omitempty"`
	ValidFrom    *time.Time `json:"valid_from,omitempty"`
	ValidTo      *time.Time `json:"valid_to,omitempty"`
}

type RemovedSourceView struct {
	Kind      string    `json:"kind"`
	ID        string    `json:"id"`
	RemovedAt time.Time `json:"removed_at"`
	Reason    string    `json:"reason"`
}

type VersionView struct {
	ID        int64     `json:"id"`
	Text      string    `json:"text"`
	FirstSeen time.Time `json:"first_seen"`
	Status    string    `json:"status"`
	Job       string    `json:"job,omitempty"`
}

type DownstreamView struct {
	SMESections []string `json:"sme_sections,omitempty"`
	Retrievals  int64    `json:"retrievals"`
}

type TurnView struct {
	EpisodeID int64                 `json:"episode_id"`
	SessionID string                `json:"session_id,omitempty"`
	Events    []ProvenanceEventView `json:"events"`
	Missing   bool                  `json:"missing,omitempty"`
	Why       string                `json:"why,omitempty"`
}
