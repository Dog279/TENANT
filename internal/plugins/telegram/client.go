// Package telegram is the Telegram Bot API client behind Tenant's Telegram
// relay (docs/plans/gap2-channels-plan.md §3): long-poll getUpdates, plain-text
// messages, inline-keyboard approval cards and file downloads, over net/http.
// No webhook, so nothing listens.
//
// The bot token is in every URL (/bot<token>/<method>, /file/bot<token>/...).
// It never appears in an error or an event: transport errors are stripped of
// their URL, and Telegram's own descriptions of the token.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tenant/internal/logs/event"
)

const (
	// MaxDownload is the Bot API's getFile ceiling.
	MaxDownload = 20 << 20
	// MessageLimit is sendMessage's per-message character cap.
	MessageLimit = 4096

	defaultBase   = "https://api.telegram.org"
	defaultPoll   = 50 * time.Second
	pollGrace     = 10 * time.Second // a poll's deadline past its timeout
	callTimeout   = 30 * time.Second // any other method
	fileTimeout   = 2 * time.Minute  // one download of up to MaxDownload
	maxRetryAfter = 30 * time.Second // a longer 429 wait fails the call
	maxBody       = 8 << 20          // an API answer read past this is cut, and fails to decode
	maxCallback   = 64               // callback_data's limit, in bytes
)

var (
	// ErrConflict is HTTP 409 from getUpdates: another client polls this
	// token, or a webhook is set for the bot.
	ErrConflict = errors.New("bot token in use elsewhere")
	// ErrUnauthorized is HTTP 401: the token is wrong or revoked.
	ErrUnauthorized = errors.New("bot token wrong or revoked")
)

// Config configures a Client.
type Config struct {
	Token       string        // the bot token from BotFather
	BaseURL     string        // "" = "https://api.telegram.org"; tests use an httptest URL
	PollTimeout time.Duration // getUpdates long-poll timeout; 0 = 50s
	HTTPClient  *http.Client  // nil = &http.Client{} with no Timeout (a client timeout would cut every long poll)
}

// Client calls the Bot API for one bot. It is safe for concurrent use.
type Client struct {
	token, base string
	poll        time.Duration
	http        *http.Client
}

// New checks cfg and returns its client. The token must be non-empty and made
// of the characters a BotFather token has, so it cannot change the URL's shape.
func New(cfg Config) (*Client, error) {
	if cfg.Token == "" || !only(cfg.Token, ":_-") {
		return nil, errors.New("telegram: the bot token is empty or malformed")
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultBase
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("telegram: the base URL is not an http(s) URL")
	}
	c := &Client{token: cfg.Token, base: base, poll: cfg.PollTimeout, http: cfg.HTTPClient}
	if c.poll <= 0 {
		c.poll = defaultPoll
	}
	if c.http == nil {
		c.http = &http.Client{}
	}
	return c, nil
}

// User is a Telegram user or bot.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

// Chat is the chat a message belongs to.
type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"` // "private" | "group" | "supergroup" | "channel"
}

// PhotoSize is one size of a photo; a message carries several.
type PhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int64  `json:"file_size"`
}

// Document is a file sent as a file.
type Document struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

// Message is the part of a Telegram message the relay reads.
type Message struct {
	MessageID int64       `json:"message_id"`
	From      *User       `json:"from"`
	Chat      Chat        `json:"chat"`
	Date      int64       `json:"date"`
	Text      string      `json:"text"`
	Caption   string      `json:"caption"`
	Photo     []PhotoSize `json:"photo"`
	Document  *Document   `json:"document"`
	// ForwardOrigin is set on a forwarded message: who first wrote it. Only
	// its presence is read.
	ForwardOrigin json.RawMessage `json:"forward_origin,omitempty"`
}

// CallbackQuery is a click on an inline-keyboard button.
type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

// Update is one item of getUpdates.
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	CallbackQuery *CallbackQuery `json:"callback_query"`
}

// Button is one inline-keyboard button: its text and its callback_data.
type Button struct{ Text, Data string }

// File is getFile's answer: FilePath is what Download takes.
type File struct {
	FileID   string `json:"file_id"`
	FilePath string `json:"file_path"`
	FileSize int64  `json:"file_size"`
}

// GetMe returns the bot's own user: the cheapest check of the token.
func (c *Client) GetMe(ctx context.Context) (User, error) {
	var u User
	err := c.call(ctx, "getMe", struct{}{}, callTimeout, &u)
	return u, err
}

// GetUpdates long-polls for the updates from offset on, waiting up to the
// poll timeout for one to arrive. The request's deadline is the poll timeout
// plus a grace, inside ctx's.
func (c *Client) GetUpdates(ctx context.Context, offset int64) ([]Update, error) {
	params := map[string]any{
		"offset":          offset,
		"timeout":         int(c.poll / time.Second),
		"allowed_updates": []string{"message", "callback_query"},
	}
	var ups []Update
	err := c.call(ctx, "getUpdates", params, c.poll+pollGrace, &ups)
	return ups, err
}

// inlineButton and markup are reply_markup's wire shape.
type inlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type markup struct {
	InlineKeyboard [][]inlineButton `json:"inline_keyboard"`
}

// textParams is sendMessage's and editMessageText's body. No parse_mode: the
// agent's answers hold code and underscores that Telegram's Markdown rejects.
type textParams struct {
	ChatID      int64   `json:"chat_id"`
	MessageID   int64   `json:"message_id,omitempty"`
	Text        string  `json:"text"`
	ReplyMarkup *markup `json:"reply_markup,omitempty"`
}

// keyboard builds reply_markup from rows: nil for nil rows (no field), an
// explicit empty keyboard for empty ones.
func keyboard(rows [][]Button) (*markup, error) {
	if rows == nil {
		return nil, nil
	}
	m := &markup{InlineKeyboard: make([][]inlineButton, 0, len(rows))}
	for _, row := range rows {
		out := make([]inlineButton, 0, len(row))
		for _, b := range row {
			if b.Text == "" || b.Data == "" || len(b.Data) > maxCallback {
				return nil, fmt.Errorf("telegram: a button needs text and 1-%d bytes of data", maxCallback)
			}
			out = append(out, inlineButton{Text: b.Text, CallbackData: b.Data})
		}
		m.InlineKeyboard = append(m.InlineKeyboard, out)
	}
	return m, nil
}

// SendMessage posts text, as plain text, to a chat. rows == nil sends no
// keyboard; otherwise each row is a line of callback buttons. Every send is a
// Delivery activity, so a message that never arrived is recorded with its error.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string, rows [][]Button) (_ Message, err error) {
	ctx, act := event.Start(ctx, Delivery, "channel", chatID, "bytes", len(text))
	defer act.End(&err)
	if text == "" {
		return Message{}, errors.New("telegram sendMessage: empty text")
	}
	kb, err := keyboard(rows)
	if err != nil {
		return Message{}, err
	}
	var m Message
	err = c.call(ctx, "sendMessage", textParams{ChatID: chatID, Text: text, ReplyMarkup: kb}, callTimeout, &m)
	return m, err
}

// EditMessageText rewrites a message in place. rows == nil leaves reply_markup
// out; empty non-nil rows send an explicit empty keyboard, which removes the
// buttons.
func (c *Client) EditMessageText(ctx context.Context, chatID, messageID int64, text string, rows [][]Button) error {
	if text == "" {
		return errors.New("telegram editMessageText: empty text")
	}
	kb, err := keyboard(rows)
	if err != nil {
		return err
	}
	return c.call(ctx, "editMessageText", textParams{ChatID: chatID, MessageID: messageID, Text: text, ReplyMarkup: kb}, callTimeout, nil)
}

// AnswerCallbackQuery acknowledges a button click, with text shown to the
// clicker ("" for none).
func (c *Client) AnswerCallbackQuery(ctx context.Context, callbackID, text string) error {
	if callbackID == "" {
		return errors.New("telegram answerCallbackQuery: empty callback id")
	}
	params := map[string]any{"callback_query_id": callbackID}
	if text != "" {
		params["text"] = text
	}
	return c.call(ctx, "answerCallbackQuery", params, callTimeout, nil)
}

// GetFile resolves a file id to the path Download takes.
func (c *Client) GetFile(ctx context.Context, fileID string) (File, error) {
	if fileID == "" {
		return File{}, errors.New("telegram getFile: empty file id")
	}
	var f File
	err := c.call(ctx, "getFile", map[string]string{"file_id": fileID}, callTimeout, &f)
	return f, err
}

// Download copies the file at filePath (from GetFile) into w, at most max
// bytes. A longer file is an error, not a silent truncation; w then holds the
// first max bytes, for the caller to discard.
func (c *Client) Download(ctx context.Context, filePath string, w io.Writer, max int64) (int64, error) {
	if max <= 0 {
		return 0, errors.New("telegram download: the size cap must be positive")
	}
	if filePath == "" || strings.HasPrefix(filePath, "/") || strings.Contains(filePath, "..") || !only(filePath, "._/-") {
		return 0, errors.New("telegram download: malformed file path")
	}
	ctx, cancel := context.WithTimeout(ctx, fileTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/file/bot"+c.token+"/"+filePath, nil)
	if err != nil {
		return 0, stripURL("download", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, stripURL("download", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("telegram download: HTTP %d", resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max))
	if err != nil {
		return n, stripURL("download", err)
	}
	if extra, _ := io.CopyN(io.Discard, resp.Body, 1); extra > 0 {
		return n, fmt.Errorf("telegram download: the file is over the %d-byte cap", max)
	}
	return n, nil
}

// response is every Bot API answer's envelope.
type response struct {
	status      int
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// call posts params to method and decodes its result into out (nil: ignore
// it). A 429 asking for at most maxRetryAfter is waited out and sent once more.
func (c *Client) call(ctx context.Context, method string, params any, timeout time.Duration, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("telegram %s: encode: %w", method, err)
	}
	var r *response
	for attempt := range 2 {
		if r, err = c.post(ctx, method, body, timeout); err != nil {
			return err
		}
		if r.status != http.StatusTooManyRequests {
			break
		}
		wait := time.Duration(r.Parameters.RetryAfter) * time.Second
		RateLimited.Log(ctx, "method", method, "retry_after", wait)
		if attempt > 0 || wait > maxRetryAfter {
			break
		}
		if err := sleep(ctx, wait); err != nil {
			return fmt.Errorf("telegram %s: %w", method, err)
		}
	}
	return c.decode(method, r, out)
}

// post sends one request and reads its envelope, at most maxBody of it.
func (c *Client) post(ctx context.Context, method string, body []byte, timeout time.Duration) (*response, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, stripURL(method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, stripURL(method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, stripURL(method, err)
	}
	r := &response{status: resp.StatusCode}
	// A non-2xx answer need not be JSON (a proxy's page): decode maps its status.
	if err := json.Unmarshal(raw, r); err != nil && resp.StatusCode/100 == 2 {
		return nil, fmt.Errorf("telegram %s: undecodable answer: %w", method, err)
	}
	return r, nil
}

// decode turns an envelope into out, or into the error it reports.
func (c *Client) decode(method string, r *response, out any) error {
	desc := strings.ReplaceAll(r.Description, c.token, "<token>")
	if desc == "" {
		desc = http.StatusText(r.status)
	}
	switch {
	case r.status == http.StatusUnauthorized:
		return fmt.Errorf("telegram %s: %w", method, ErrUnauthorized)
	case r.status == http.StatusConflict:
		return fmt.Errorf("telegram %s: %w: %s", method, ErrConflict, desc)
	case r.status/100 != 2 || !r.OK:
		return fmt.Errorf("telegram %s: %s (HTTP %d)", method, desc, r.status)
	case out == nil:
		return nil
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return fmt.Errorf("telegram %s: decode result: %w", method, err)
	}
	return nil
}

// stripURL drops the URL from a transport error: *url.Error prints it, and
// the URL carries the bot token.
func stripURL(method string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("telegram %s: %w", method, err)
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// only reports whether s is all ASCII letters, digits and characters of extra.
func only(s, extra string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		alnum := ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')
		return !alnum && !strings.ContainsRune(extra, r)
	}) < 0
}
