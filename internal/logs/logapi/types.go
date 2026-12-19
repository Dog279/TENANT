package logapi

import (
	"time"

	"tenant/internal/lifecycle"
	"tenant/internal/logs/event"
	"tenant/internal/logs/store"
	"tenant/internal/runtrace"
)

type EventsPage struct {
	Events    []event.Event `json:"events"`
	Next      string        `json:"next"`
	Restarted bool          `json:"restarted"`
	Count     *int64        `json:"count,omitempty"`
}

type EventDetail struct {
	Event event.Event `json:"event"`
	Spec  *Spec       `json:"spec,omitempty"`
	Help  string      `json:"help,omitempty"`
	Stats *IDStats    `json:"stats,omitempty"`
}

type IDStats struct {
	Count int64      `json:"count"`
	First *time.Time `json:"first,omitempty"`
	Last  *time.Time `json:"last,omitempty"`
	Trend [7]int64   `json:"trend"`
}

type Spec struct {
	Provider  string   `json:"provider"`
	Log       string   `json:"log"`
	ID        uint32   `json:"id"`
	Level     string   `json:"level"`
	Channel   string   `json:"channel"`
	Task      string   `json:"task,omitempty"`
	Template  string   `json:"template"`
	Fields    []string `json:"fields,omitempty"`
	Sensitive []string `json:"sensitive,omitempty"`
	Keywords  []string `json:"keywords,omitempty"`
	Meaning   string   `json:"meaning,omitempty"`
	Cause     string   `json:"cause,omitempty"`
	Action    string   `json:"action,omitempty"`
	Retired   bool     `json:"retired,omitempty"`
	Filter    string   `json:"filter"`
}

type Stats struct {
	Buckets []Bucket `json:"buckets"`
}

type Bucket struct {
	Start *time.Time `json:"start,omitempty"`
	Log   string     `json:"log"`
	Level string     `json:"level"`
	N     int64      `json:"n"`
}

type Top struct {
	Top []IDCount `json:"top"`
}

type IDCount = store.IDCount

type Timeline struct {
	ID      string        `json:"id"`
	Events  []event.Event `json:"events"`
	Run     *runtrace.Run `json:"run,omitempty"`
	RunNote string        `json:"run_note,omitempty"`
}

type Policy struct {
	MaxBytes int64  `json:"max_bytes"`
	MaxAgeS  int64  `json:"max_age_s"`
	OnFull   string `json:"on_full"`
	MinLevel string `json:"min_level"`
	Enabled  bool   `json:"enabled"`
}

type Log struct {
	Name       string     `json:"name"`
	Group      []string   `json:"group"`
	Events     int64      `json:"events"`
	Bytes      int64      `json:"bytes"`
	Policy     Policy     `json:"policy"`
	LastWrite  *time.Time `json:"last_write,omitempty"`
	Dropped    int64      `json:"dropped"`
	Suppressed int64      `json:"suppressed"`
	DebugUntil *time.Time `json:"debug_until,omitempty"`
	Cleared    *time.Time `json:"cleared,omitempty"`
}

type Logs struct {
	Logs []Log `json:"logs"`
}

type PolicyChange struct {
	MaxBytes *int64  `json:"max_bytes,omitempty"`
	MaxAgeS  *int64  `json:"max_age_s,omitempty"`
	OnFull   *string `json:"on_full,omitempty"`
	MinLevel *string `json:"min_level,omitempty"`
	Enabled  *bool   `json:"enabled,omitempty"`
	DebugFor *string `json:"debug_for,omitempty"`
	Reset    bool    `json:"reset,omitempty"`
}

type Cleared struct {
	Log     string `json:"log"`
	Cleared int64  `json:"cleared"`
}

type View struct {
	Name    string `json:"name"`
	Filter  string `json:"filter"`
	Builtin bool   `json:"builtin,omitempty"`
}

type Views struct {
	Views []View `json:"views"`
}

type Catalog struct {
	Version  string `json:"version"`
	Specs    []Spec `json:"specs"`
	Markdown string `json:"markdown"`
}

type Component = lifecycle.Component

type Components struct {
	Components []Component `json:"components"`
}

type Verify struct {
	Log      string   `json:"log,omitempty"`
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
	Chain    *Chain   `json:"chain,omitempty"`
	Note     string   `json:"note,omitempty"`
}

type Chain struct {
	Records    int64    `json:"records"`
	Head       int64    `json:"head"`
	Archives   int      `json:"archives"`
	Tombstones int64    `json:"tombstones"`
	Restores   int      `json:"restores"`
	Notes      []string `json:"notes,omitempty"`
	Break      string   `json:"break,omitempty"`
}

type Recovered struct {
	File      string `json:"file"`
	Recovered int    `json:"recovered"`
	Problems  string `json:"problems,omitempty"`
}

type Accepted struct {
	Accepted int `json:"accepted"`
}

type ExportHeader struct {
	Schema    int       `json:"schema"`
	Catalog   string    `json:"catalog"`
	Tenant    string    `json:"tenant"`
	Filter    string    `json:"filter"`
	Exported  time.Time `json:"exported"`
	Host      string    `json:"host"`
	Sensitive bool      `json:"sensitive"`
}
