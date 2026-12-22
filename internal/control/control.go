package control

import (
	"context"

	"tenant/internal/logs/event"
)

type ToolInfo struct {
	Name    string
	Plugin  string
	Enabled bool
	Gated   bool
	Note    string
	Gate    string
}

type ApprovalDecision int

const (
	DenyOnce ApprovalDecision = iota
	ApproveOnce
	ApproveSession
	ApproveAlways
	Expired
	DenyShutdown
)

type ApprovalRequest struct {
	ID             string
	Category       string
	Action         string
	Detail         string
	Note, KeptNote string
	Reply          chan ApprovalDecision
	Host, HostName string
	Once           bool
}

type PendingApproval struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Action    string `json:"action"`
	Detail    string `json:"detail"`
	Note      string `json:"note,omitempty"`
	AgeSecs   int    `json:"age_secs"`
	Origin    string `json:"origin,omitempty"`
	SessionOK bool   `json:"session_ok,omitempty"`
	Host      string `json:"host,omitempty"`
	HostName  string `json:"host_name,omitempty"`
}

type PermissionInfo struct {
	Category string
	Mode     string
	Desc     string
	Title    string
	Can      string
	New      bool
	Session  bool
}

type ToolRuleInfo struct {
	Pattern string
	Mode    string
	Kind    string
}

type LogsControl interface {
	Query(ctx context.Context, filter string, limit int) (evs []event.Event, cursor string, err error)
	Follow(ctx context.Context, filter, cursor string) <-chan event.Event
	Event(ctx context.Context, seq uint64) (string, error)
	Timeline(ctx context.Context, id string) (head string, evs []event.Event, err error)
}
