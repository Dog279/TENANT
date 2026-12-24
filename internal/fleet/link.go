package fleet

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tenant/internal/mcp"
	"tenant/internal/mcp/transport"
	"tenant/internal/model"
)

const (
	LinkVersion = 1
	LinkPath    = "/fleet/link"
	wipesQuery  = "wipes=1"

	methodHello     = "fleet/hello"
	methodPing      = mcp.MethodPing
	methodUpdate    = "fleet/update"
	methodToolsList = "tools/list"
	methodToolsCall = "tools/call"
	methodResult    = "fleet/result"
	methodAddresses = "fleet/addresses"
	methodDesktop   = "fleet/desktop"
	methodConfirm   = "fleet/confirm"
	noticeRevoked   = "fleet/revoked"
)

const (
	codeIncompatible = -32001
	codeBusy         = -32002
	codeNoCall       = -32003
	codeTooMany      = -32004
	codeUnavailable  = -32005
	codeDuplicate    = -32006

	codeUnread = -32099
)

const (
	statusWaiting     = http.StatusTooEarly
	statusPaused      = http.StatusLocked
	statusRevoked     = http.StatusGone
	statusRemoved     = http.StatusResetContent
	statusUnknown     = http.StatusForbidden
	statusUnavailable = http.StatusServiceUnavailable
)

const (
	MaxUpdateChunk = 2 << 20
	maxUpdateSize  = 1 << 30

	defaultInFlight = 8
	defaultCallTime = 15 * time.Minute
	maxCallTime     = 30 * time.Minute
	callGrace       = time.Second
	requestTime     = 30 * time.Second
	helloTime       = 10 * time.Second
	maxLinkVersion  = 1 << 20

	maxResultText   = 1 << 20
	frameReserve    = 1 << 10
	maxCallIDLen    = 64
	maxActionLen    = 64
	maxDetailLen    = 8<<10 - utf8.UTFMax
	maxNoteLen      = 1 << 10
	maxNoteShown    = 600
	maxConfirmFrame = 64 << 10
	maxConfirms     = 16
	maxTools        = 2048
	maxToolDesc     = 8 << 10

	resultsKept     = 32
	resultBytesKept = 2 << 20
	resultKeep      = 10 * time.Minute

	requestBurst   = 256
	requestsPerSec = 32
	maxStrikes     = 16
	maxPreUpgrade  = 128
)

var (
	ErrOffline              = errors.New("fleet: the machine is offline")
	ErrBusy                 = errors.New("fleet: too many calls in flight to the machine")
	ErrOutcomeUnknown       = errors.New("fleet: the link dropped during the call: outcome unknown")
	ErrAnswerUnread   error = answerUnread{}
	ErrIncompatible         = errors.New("fleet: the link versions do not go together")
	ErrCallRunning          = errors.New("fleet: the call is still running")
	ErrCallUnknown          = errors.New("fleet: the machine has no record of the call")
)

type answerUnread struct{}

func (answerUnread) Error() string {
	return "fleet: the machine's answer came while fleet.json could not be read, and was not read: outcome unknown"
}

func (answerUnread) Is(target error) bool { return target == ErrOutcomeUnknown }

type OfflineError struct {
	Machine string
	Since   time.Time
	Started time.Time
}

func (e *OfflineError) Error() string {
	if e.Since.IsZero() {
		return fmt.Sprintf("fleet: machine %s is offline: not seen since this master started at %s", e.Machine, e.Started.Format(time.DateTime))
	}
	return fmt.Sprintf("fleet: machine %s is offline since %s", e.Machine, e.Since.Format(time.DateTime))
}

func (e *OfflineError) Is(target error) bool { return target == ErrOffline }

type CallError struct {
	Machine string
	CallID  string
	Err     error
}

func (e *CallError) Error() string {
	return fmt.Sprintf("fleet: call %s to machine %s: %v", e.CallID, e.Machine, e.Err)
}

func (e *CallError) Unwrap() error { return e.Err }

type Tools interface {
	All() []model.ToolSpec
	Dispatch(ctx context.Context, call model.ToolCall) (result string, isError bool, err error)
}

type Call struct {
	Tool      string
	Arguments json.RawMessage
	Confirm   func(ctx context.Context, action, detail string) bool
	By        string
}

type Result struct {
	CallID   string
	Text     string
	IsError  bool
	Clipped  bool
	Audit    string
	Pictures []Picture
	Unsent   bool
}

type Update struct {
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Offset    int64  `json:"offset"`
	Data      []byte `json:"data"`
	Asset     string `json:"asset,omitempty"`
	Checksums []byte `json:"checksums,omitempty"`
	Signature []byte `json:"signature,omitempty"`
}

const (
	MaxReleaseChecksums = 64 << 10
	MaxReleaseSignature = 128
	maxAssetLen         = 128
)

type UpdateAck struct {
	Received int64  `json:"received"`
	Applying bool   `json:"applying"`
	Rule     string `json:"rule,omitempty"`
	Verified string `json:"verified,omitempty"`
}

const (
	VerifiedProjectKey = "project_key"
	VerifiedPublished  = "published"
)

const (
	UpdateTrial      = "trial"
	UpdateDone       = "done"
	UpdateRolledBack = "rolled_back"
)

type UpdateReport struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

const maxUpdateReason = 512

func (r *UpdateReport) check() *UpdateReport {
	if r == nil || len(r.From) > maxReportedLen || len(r.To) > maxReportedLen || !printable(r.From) || !printable(r.To) || r.To == "" {
		return nil
	}
	switch r.State {
	case UpdateTrial, UpdateDone, UpdateRolledBack:
	default:
		return nil
	}
	out := *r
	out.Reason, _ = cut(out.Reason, maxUpdateReason)
	out.Reason = strings.Map(func(c rune) rune {
		if unicode.IsPrint(c) {
			return c
		}
		return ' '
	}, out.Reason)
	return &out
}

var knownArch = map[string]bool{"amd64": true, "arm64": true}

func Served(link int) bool { return speaks(LinkVersion, link) }

func (u Update) validate() error {
	if _, err := parseDigest(u.SHA256, sha256.Size); err != nil || len(u.Version) == 0 || len(u.Version) > maxReportedLen || !printable(u.Version) ||
		u.Size < 1 || u.Size > maxUpdateSize || u.Offset < 0 || len(u.Data) > MaxUpdateChunk || u.Offset+int64(len(u.Data)) > u.Size ||
		len(u.Checksums) > MaxReleaseChecksums || len(u.Signature) > MaxReleaseSignature || !validAsset(u.Asset) {
		return errors.New("fleet: not a valid piece of an update")
	}
	return nil
}

func validAsset(s string) bool {
	return s == "" || len(s) <= maxAssetLen && printable(s) && !strings.ContainsAny(s, `/\: `) && !strings.HasPrefix(s, ".")
}

type helloParams struct {
	Link int `json:"link"`
}

type helloResult struct {
	Link int `json:"link"`
	Reported
	Arch   string        `json:"arch,omitempty"`
	Update *UpdateReport `json:"update,omitempty"`
}

type desktopParams struct {
	Set    *bool `json:"set,omitempty"`
	Access bool  `json:"access,omitempty"`
	Ask    bool  `json:"ask,omitempty"`
}

type desktopResult struct {
	Built  bool           `json:"built"`
	On     bool           `json:"on"`
	Access *DesktopAccess `json:"access,omitempty"`
}

type toolsResult struct {
	Tools []model.ToolSpec `json:"tools"`
}

type callParams struct {
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	TimeoutMS int64           `json:"timeout_ms"`
	Pictures  int             `json:"pictures,omitempty"`
	By        string          `json:"by,omitempty"`
}

const maxByLen = 64

func CallerName(s string) string {
	b := []byte(s[max(0, len(s)-maxByLen):])
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == ':', c == '@':
		default:
			b[i] = '_'
		}
	}
	return string(b)
}

type callResult struct {
	Text     string    `json:"text"`
	IsError  bool      `json:"is_error,omitempty"`
	Clipped  bool      `json:"clipped,omitempty"`
	Audit    string    `json:"audit,omitempty"`
	Pictures []Picture `json:"pictures,omitempty"`
	Unsent   bool      `json:"pictures_unsent,omitempty"`
}

type resultParams struct {
	CallID string `json:"call_id"`
}

const (
	callDone    = "done"
	callRunning = "running"
	callUnknown = "unknown"
)

type resultResult struct {
	State string `json:"state"`
	callResult
}

type addressParams struct {
	Addresses []string `json:"addresses"`
}

type confirmParams struct {
	CallID string  `json:"call_id"`
	Action string  `json:"action"`
	Detail string  `json:"detail"`
	Note   string  `json:"note,omitempty"`
	Kept   *string `json:"kept,omitempty"`
}

type confirmResult struct {
	Allow bool `json:"allow"`
}

const tooLongToAsk = "the request is over 8,188 bytes, too long to be shown whole for approval: make it shorter, for example by putting the script in a file first and running that"

var emptyObject = json.RawMessage(`{}`)

func encode(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func speaks(mine, peer int) bool { return peer >= 1 && peer >= mine-1 }

func incompatible(side string, mine, peer int) string {
	if peer == 0 {
		return "fleet: no hello yet: " + side + " does not know which link version its partner speaks"
	}
	return fmt.Sprintf("fleet: %s speaks link version %d and its partner %d: only the hello, ping and fleet/update pass until the older side is updated", side, mine, peer)
}

func newCallID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validCallID(s string) bool {
	if len(s) == 0 || len(s) > maxCallIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func validAction(s string) bool {
	if len(s) == 0 || len(s) > maxActionLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}

func validToolName(s string) bool {
	return len(s) > 0 && len(s) <= maxToolLen && printable(s) && !strings.ContainsFunc(s, unicode.IsSpace)
}

func cut(s string, n int) (string, bool) {
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

func cutNote(note string) string {
	note, clipped := cut(note, maxNoteLen)
	if clipped {
		note += "…"
	}
	return note
}

var blanks = regexp.MustCompile(`[\p{Zs}\t\x{2800}]{9,}`)

func machineNote(note string) string {
	note = strings.TrimSpace(strings.NewReplacer("\r\n", "⏎", "\n", "⏎", "\r", "⏎").Replace(cutNote(note)))
	note = blanks.ReplaceAllStringFunc(note, func(run string) string {
		return fmt.Sprintf("⟨%d spaces⟩", utf8.RuneCountInString(run))
	})
	if note == "" {
		return ""
	}
	if r := []rune(note); len(r) > maxNoteShown {
		note = string(r[:maxNoteShown]) + "…"
	}
	return "The machine says: " + note
}

func fit(res callResult, frameMax int) (callResult, json.RawMessage) {
	var clipped bool
	if res.Text, clipped = cut(res.Text, maxResultText); clipped {
		res.Clipped = true
	}
	for {
		raw, err := encode(res)
		if err == nil && len(raw) <= frameMax-frameReserve {
			return res, raw
		}
		switch {
		case res.Text != "":
			res.Text, _ = cut(res.Text, len(res.Text)/2)
			res.Clipped = true
		case len(res.Pictures) > 0:
			res.Pictures, res.Unsent, res.IsError, res.Text = nil, true, true, noPicture(lostNoFrame)
		default:
			return res, emptyObject
		}
	}
}

func frameMax(cfg transport.WSConfig) int {
	if cfg.MaxFrameSize > 0 {
		return cfg.MaxFrameSize
	}
	return transport.DefaultMaxFrameSize
}

func withDeadline(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}
