package imessage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

type chatReader struct {
	db       *sql.DB
	contacts *contacts
}

type InboundMessage struct {
	Message
	RowID       int64
	ChatGUID    string
	Service     string
	Attachments []Attachment
}

const macEpochOffset = 978307200

func macTime(date int64) string {
	if date <= 0 {
		return ""
	}
	var sec int64
	if date < 1e11 {
		sec = date + macEpochOffset
	} else {
		sec = date/1e9 + macEpochOffset
	}
	return time.Unix(sec, 0).Format("2006-01-02 15:04")
}

func decodeMessageText(text sql.NullString, attributedBody []byte) string {
	if text.Valid {
		if s := strings.TrimRight(text.String, "\x00"); s != "" {
			return s
		}
	}
	if len(attributedBody) > 0 {
		return decodeAttributedBody(attributedBody)
	}
	return ""
}

func rowToMessage(guid string, text sql.NullString, attributedBody []byte, isFromMe bool, date int64, handleID sql.NullString) Message {
	from := ""
	if isFromMe {
		from = "me"
	} else if handleID.Valid {
		from = handleID.String
	}
	return Message{
		GUID:     guid,
		Text:     decodeMessageText(text, attributedBody),
		From:     from,
		IsFromMe: isFromMe,
		Date:     macTime(date),
	}
}

func (r *chatReader) ListChats(ctx context.Context, limit int) ([]Chat, error) {
	if limit <= 0 {
		limit = 25
	}
	const q = `
SELECT c.ROWID, c.guid, c.chat_identifier, COALESCE(c.display_name, ''),
       (SELECT cmj.message_id FROM chat_message_join cmj
          JOIN message m ON m.ROWID = cmj.message_id
         WHERE cmj.chat_id = c.ROWID
         ORDER BY m.date DESC LIMIT 1) AS last_msg_id,
       (SELECT MAX(m2.date) FROM chat_message_join cmj2
          JOIN message m2 ON m2.ROWID = cmj2.message_id
         WHERE cmj2.chat_id = c.ROWID) AS last_date
  FROM chat c
 ORDER BY last_date DESC NULLS LAST
 LIMIT ?`
	rows, err := r.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, fmt.Errorf("imessage: list chats: %w", err)
	}
	defer rows.Close()

	type chatRow struct {
		rowID     int64
		guid      string
		ident     string
		display   string
		lastMsgID sql.NullInt64
	}
	var crs []chatRow
	var chatIDs []int64
	var msgIDs []int64
	for rows.Next() {
		var cr chatRow
		var lastDate sql.NullInt64
		if err := rows.Scan(&cr.rowID, &cr.guid, &cr.ident, &cr.display, &cr.lastMsgID, &lastDate); err != nil {
			return nil, fmt.Errorf("imessage: scan chat: %w", err)
		}
		crs = append(crs, cr)
		chatIDs = append(chatIDs, cr.rowID)
		if cr.lastMsgID.Valid {
			msgIDs = append(msgIDs, cr.lastMsgID.Int64)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imessage: list chats: %w", err)
	}

	parts, err := r.participants(ctx, chatIDs)
	if err != nil {
		return nil, err
	}
	previews, err := r.messageTexts(ctx, msgIDs)
	if err != nil {
		return nil, err
	}

	out := make([]Chat, 0, len(crs))
	for _, cr := range crs {
		c := Chat{GUID: cr.guid, Name: strings.TrimSpace(cr.display), Participants: parts[cr.rowID]}
		if c.Name == "" {
			if len(c.Participants) > 0 {
				labels := make([]string, len(c.Participants))
				for i, p := range c.Participants {
					labels[i] = r.contacts.label(p)
				}
				c.Name = strings.Join(labels, ", ")
			} else {
				c.Name = cr.ident
			}
		}
		if cr.lastMsgID.Valid {
			c.LastMessage = previews[cr.lastMsgID.Int64]
		}
		out = append(out, c)
	}
	return out, nil
}

func (r *chatReader) participants(ctx context.Context, chatIDs []int64) (map[int64][]string, error) {
	out := map[int64][]string{}
	if len(chatIDs) == 0 {
		return out, nil
	}
	ph, args := inClause(chatIDs)
	q := `SELECT chj.chat_id, h.id
            FROM chat_handle_join chj
            JOIN handle h ON h.ROWID = chj.handle_id
           WHERE chj.chat_id IN (` + ph + `)`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("imessage: participants: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var chatID int64
		var id string
		if err := rows.Scan(&chatID, &id); err != nil {
			return nil, fmt.Errorf("imessage: scan participant: %w", err)
		}
		if id != "" {
			out[chatID] = append(out[chatID], id)
		}
	}
	return out, rows.Err()
}

func (r *chatReader) messageTexts(ctx context.Context, msgIDs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(msgIDs) == 0 {
		return out, nil
	}
	ph, args := inClause(msgIDs)
	q := `SELECT ROWID, text, attributedBody FROM message WHERE ROWID IN (` + ph + `)`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("imessage: message texts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var text sql.NullString
		var attr []byte
		if err := rows.Scan(&id, &text, &attr); err != nil {
			return nil, fmt.Errorf("imessage: scan message text: %w", err)
		}
		out[id] = decodeMessageText(text, attr)
	}
	return out, rows.Err()
}

func (r *chatReader) ChatMessages(ctx context.Context, chatGUID string, limit int) ([]Message, error) {
	if strings.TrimSpace(chatGUID) == "" {
		return nil, fmt.Errorf("imessage: chat guid required")
	}
	if limit <= 0 {
		limit = 25
	}
	const q = `
SELECT m.guid, m.text, m.attributedBody, m.is_from_me, m.date, h.id
  FROM message m
  JOIN chat_message_join cmj ON cmj.message_id = m.ROWID
  JOIN chat c ON c.ROWID = cmj.chat_id
  LEFT JOIN handle h ON h.ROWID = m.handle_id
 WHERE c.guid = ?
 ORDER BY m.date DESC
 LIMIT ?`
	rows, err := r.db.QueryContext(ctx, q, chatGUID, limit)
	if err != nil {
		return nil, fmt.Errorf("imessage: chat messages: %w", err)
	}
	defer rows.Close()
	return r.scanMessages(rows)
}

func (r *chatReader) SearchMessages(ctx context.Context, text string, limit int) ([]Message, error) {
	term := strings.TrimSpace(text)
	if term == "" {
		return nil, fmt.Errorf("imessage: search text required")
	}
	if limit <= 0 {
		limit = 25
	}
	scan := limit * 50
	if scan < 2000 {
		scan = 2000
	}
	const q = `
SELECT m.guid, m.text, m.attributedBody, m.is_from_me, m.date, h.id
  FROM message m
  LEFT JOIN handle h ON h.ROWID = m.handle_id
 ORDER BY m.date DESC
 LIMIT ?`
	rows, err := r.db.QueryContext(ctx, q, scan)
	if err != nil {
		return nil, fmt.Errorf("imessage: search: %w", err)
	}
	defer rows.Close()
	all, err := r.scanMessages(rows)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(term)
	out := make([]Message, 0, limit)
	for _, m := range all {
		if strings.Contains(strings.ToLower(m.Text), needle) {
			out = append(out, m)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (r *chatReader) MessagesSince(ctx context.Context, afterRowID int64, limit int) ([]InboundMessage, error) {
	if limit <= 0 {
		limit = 100
	}
	const q = `
SELECT m.ROWID, c.guid, m.guid, m.text, m.attributedBody, m.is_from_me, m.date, h.id, m.service
  FROM message m
  JOIN chat_message_join cmj ON cmj.message_id = m.ROWID
  JOIN chat c ON c.ROWID = cmj.chat_id
  LEFT JOIN handle h ON h.ROWID = m.handle_id
 WHERE m.ROWID > ?
 ORDER BY m.ROWID ASC
 LIMIT ?`
	rows, err := r.db.QueryContext(ctx, q, afterRowID, limit)
	if err != nil {
		return nil, fmt.Errorf("imessage: messages since: %w", err)
	}
	defer rows.Close()
	var out []InboundMessage
	for rows.Next() {
		var (
			rowID    int64
			chatGUID string
			guid     string
			text     sql.NullString
			attr     []byte
			isFromMe bool
			date     int64
			handleID sql.NullString
			service  sql.NullString
		)
		if err := rows.Scan(&rowID, &chatGUID, &guid, &text, &attr, &isFromMe, &date, &handleID, &service); err != nil {
			return nil, fmt.Errorf("imessage: scan since: %w", err)
		}
		msg := rowToMessage(guid, text, attr, isFromMe, date, handleID)
		msg.Name = r.contacts.name(msg.From)
		out = append(out, InboundMessage{
			Message:  msg,
			RowID:    rowID,
			ChatGUID: chatGUID,
			Service:  service.String,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]int64, len(out))
	for i, m := range out {
		ids[i] = m.RowID
	}
	if atts := r.attachmentsFor(ctx, ids); atts != nil {
		for i := range out {
			out[i].Attachments = atts[out[i].RowID]
		}
	}
	return out, nil
}

func (r *chatReader) LatestRowID(ctx context.Context) (int64, error) {
	var max sql.NullInt64
	if err := r.db.QueryRowContext(ctx, `SELECT MAX(ROWID) FROM message`).Scan(&max); err != nil {
		return 0, fmt.Errorf("imessage: latest rowid: %w", err)
	}
	return max.Int64, nil
}

func (r *chatReader) scanMessages(rows *sql.Rows) ([]Message, error) {
	var out []Message
	for rows.Next() {
		var (
			guid     string
			text     sql.NullString
			attr     []byte
			isFromMe bool
			date     int64
			handleID sql.NullString
		)
		if err := rows.Scan(&guid, &text, &attr, &isFromMe, &date, &handleID); err != nil {
			return nil, fmt.Errorf("imessage: scan message: %w", err)
		}
		msg := rowToMessage(guid, text, attr, isFromMe, date, handleID)
		msg.Name = r.contacts.name(msg.From)
		out = append(out, msg)
	}
	return out, rows.Err()
}

func inClause(ids []int64) (string, []any) {
	if len(ids) == 0 {
		return "", nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return ph, args
}

func normalizeHandle(h string) string {
	h = strings.TrimSpace(h)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "@") {
		return strings.ToLower(h)
	}
	var b strings.Builder
	for _, ch := range h {
		if ch >= '0' && ch <= '9' {
			b.WriteRune(ch)
		}
	}
	return b.String()
}
