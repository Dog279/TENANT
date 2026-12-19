package shadow

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

var errMemLost = errors.New("shadow: the in-memory database lost its connection")

const memDSN = ":memory:?_pragma=foreign_keys(1)&_pragma=temp_store(2)&_pragma=trusted_schema(0)"

const memPragmas = "PRAGMA secure_delete = ON; PRAGMA cache_size = -512"

var sqliteDriver = func() driver.Driver {
	db, err := sql.Open("sqlite", "")
	if err != nil {
		panic(err)
	}
	defer db.Close()
	return db.Driver()
}()

type memDB struct {
	*sql.DB
	conn *memConnector
}

func openMem(ctx context.Context, image []byte, check bool) (*memDB, error) {
	c := &memConnector{image: image}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	m := &memDB{DB: db, conn: c}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if check {
		if err := integrityCheck(ctx, db); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return m, nil
}

func (m *memDB) serialize(ctx context.Context) (image []byte, changes int64, err error) {
	conn, err := m.DB.Conn(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	if err := conn.QueryRowContext(ctx, "SELECT total_changes()").Scan(&changes); err != nil {
		return nil, 0, err
	}
	image, err = m.conn.serialize()
	return image, changes, err
}

func (m *memDB) changes(ctx context.Context) (n int64, err error) {
	err = m.DB.QueryRowContext(ctx, "SELECT total_changes()").Scan(&n)
	return n, err
}

func integrityCheck(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("%w: integrity check: %v", ErrDamaged, err)
	}
	defer rows.Close()
	var issues []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("%w: integrity check: %v", ErrDamaged, err)
		}
		if line != "ok" && len(issues) < 3 {
			issues = append(issues, line)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: integrity check: %v", ErrDamaged, err)
	}
	if len(issues) > 0 {
		return fmt.Errorf("%w: integrity check: %s", ErrDamaged, strings.Join(issues, "; "))
	}
	return nil
}

type memConnector struct {
	mu    sync.Mutex
	image []byte
	used  bool
	raw   driver.Conn
}

func (c *memConnector) Driver() driver.Driver { return sqliteDriver }

func (c *memConnector) Connect(ctx context.Context) (driver.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.used {
		return nil, errMemLost
	}
	c.used = true
	raw, err := sqliteDriver.Open(memDSN)
	if err != nil {
		return nil, err
	}
	if len(c.image) > 0 {
		err = raw.(interface{ Deserialize([]byte) error }).Deserialize(c.image)
		c.image = nil
	}
	if err == nil {
		_, err = raw.(driver.ExecerContext).ExecContext(ctx, memPragmas, nil)
	}
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	c.raw = raw
	return memConn{
		Conn:               raw,
		ExecerContext:      raw.(driver.ExecerContext),
		QueryerContext:     raw.(driver.QueryerContext),
		ConnPrepareContext: raw.(driver.ConnPrepareContext),
		ConnBeginTx:        raw.(driver.ConnBeginTx),
	}, nil
}

func (c *memConnector) serialize() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.raw == nil {
		return nil, errMemLost
	}
	return c.raw.(interface{ Serialize() ([]byte, error) }).Serialize()
}

type memConn struct {
	driver.Conn
	driver.ExecerContext
	driver.QueryerContext
	driver.ConnPrepareContext
	driver.ConnBeginTx
}
