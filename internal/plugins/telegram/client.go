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
	MaxDownload  = 20 << 20
	MessageLimit = 4096

	defaultBase   = "https://api.telegram.org"
	defaultPoll   = 50 * time.Second
	pollGrace     = 10 * time.Second
	callTimeout   = 30 * time.Second
	fileTimeout   = 2 * time.Minute
	maxRetryAfter = 30 * time.Second
	maxBody       = 8 << 20
	maxCallback   = 64
)

var (
	ErrConflict     = errors.New("bot token in use elsewhere")
	ErrUnauthorized = errors.New("bot token wrong or revoked")
)

type Config struct {
	Token       string
	BaseURL     string
	PollTimeout time.Duration
	HTTPClient  *http.Client
}

type Client struct {
	token, base string
	poll        time.Duration
	http        *http.Client
}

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

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type PhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int64  `json:"file_size"`
}

type Document struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

type Message struct {
	MessageID     int64           `json:"message_id"`
	From          *User           `json:"from"`
	Chat          Chat            `json:"chat"`
	Date          int64           `json:"date"`
	Text          string          `json:"text"`
	Caption       string          `json:"caption"`
	Photo         []PhotoSize     `json:"photo"`
	Document      *Document       `json:"document"`
	ForwardOrigin json.RawMessage `json:"forward_origin,omitempty"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	CallbackQuery *CallbackQuery `json:"callback_query"`
}

type Button struct{ Text, Data string }

type File struct {
	FileID   string `json:"file_id"`
	FilePath string `json:"file_path"`
	FileSize int64  `json:"file_size"`
}

func (c *Client) GetMe(ctx context.Context) (User, error) {
	var u User
	err := c.call(ctx, "getMe", struct{}{}, callTimeout, &u)
	return u, err
}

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

type inlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type markup struct {
	InlineKeyboard [][]inlineButton `json:"inline_keyboard"`
}

type textParams struct {
	ChatID      int64   `json:"chat_id"`
	MessageID   int64   `json:"message_id,omitempty"`
	Text        string  `json:"text"`
	ReplyMarkup *markup `json:"reply_markup,omitempty"`
}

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

func (c *Client) GetFile(ctx context.Context, fileID string) (File, error) {
	if fileID == "" {
		return File{}, errors.New("telegram getFile: empty file id")
	}
	var f File
	err := c.call(ctx, "getFile", map[string]string{"file_id": fileID}, callTimeout, &f)
	return f, err
}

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

type response struct {
	status      int
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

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
	if err := json.Unmarshal(raw, r); err != nil && resp.StatusCode/100 == 2 {
		return nil, fmt.Errorf("telegram %s: undecodable answer: %w", method, err)
	}
	return r, nil
}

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

func stripURL(method string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("telegram %s: %w", method, err)
}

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

func only(s, extra string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		alnum := ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')
		return !alnum && !strings.ContainsRune(extra, r)
	}) < 0
}
