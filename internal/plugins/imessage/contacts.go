package imessage

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"
)

const contactsTTL = 10 * time.Minute

type contacts struct {
	load func() map[string]string

	mu    sync.Mutex
	names map[string]string
	at    time.Time
}

func (c *contacts) name(handle string) string {
	k := contactKey(handle)
	if c == nil || c.load == nil || k == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.names == nil || time.Since(c.at) > contactsTTL {
		c.names, c.at = c.load(), time.Now()
	}
	return c.names[k]
}

func (c *contacts) label(handle string) string {
	if n := c.name(handle); n != "" {
		return n + " (" + handle + ")"
	}
	return handle
}

func contactKey(h string) string {
	k := normalizeHandle(h)
	if !strings.Contains(k, "@") && len(k) > 10 {
		k = k[len(k)-10:]
	}
	return k
}

const contactName = `COALESCE(NULLIF(TRIM(COALESCE(r.ZFIRSTNAME, '') || ' ' || COALESCE(r.ZLASTNAME, '')), ''), NULLIF(r.ZNICKNAME, ''), r.ZORGANIZATION)`

func readContacts(ctx context.Context, db *sql.DB, into map[string]string) error {
	rows, err := db.QueryContext(ctx, `SELECT `+contactName+`, p.ZFULLNUMBER FROM ZABCDPHONENUMBER p JOIN ZABCDRECORD r ON r.Z_PK = p.ZOWNER
UNION ALL
SELECT `+contactName+`, e.ZADDRESS FROM ZABCDEMAILADDRESS e JOIN ZABCDRECORD r ON r.Z_PK = e.ZOWNER`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, addr sql.NullString
		if err := rows.Scan(&name, &addr); err != nil {
			return err
		}
		k, n := contactKey(addr.String), strings.TrimSpace(name.String)
		if _, seen := into[k]; k != "" && n != "" && !seen {
			into[k] = n
		}
	}
	return rows.Err()
}
