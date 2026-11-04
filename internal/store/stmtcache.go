package store

import (
	"context"
	"database/sql"
	"sync"
)

// maxCachedStmts bounds the statement cache. The queries are sqlc's
// constant texts (about a hundred); anything past the bound (dynamic SQL
// passed through Tx.DB) runs unprepared, as before.
const maxCachedStmts = 512

// stmtCache keeps one prepared statement per SQL text on the writer pool
// (WP P5-perf). Preparing a statement costs far more than running it with
// the pure-Go SQLite (about 25 µs of a 30 µs upsert-and-get), and every
// sqlc call used to prepare its statement again. The writer has a single
// connection that a transaction holds, so a parent statement cannot be
// prepared inside one: a text first seen in a transaction is prepared on
// the transaction only, and its parent is prepared on the pool after the
// transaction ends ([stmtCache.flush]). Later transactions bind the parent
// with Tx.StmtContext, which reuses the statement already prepared on the
// connection. It is safe for concurrent use.
type stmtCache struct {
	db *sql.DB

	mu     sync.Mutex
	stmts  map[string]*sql.Stmt
	wanted map[string]bool
}

func newStmtCache(db *sql.DB) *stmtCache {
	return &stmtCache{db: db, stmts: map[string]*sql.Stmt{}, wanted: map[string]bool{}}
}

// parent returns the pool statement for query, or nil (and remembers to
// prepare it) when there is none yet.
func (c *stmtCache) parent(query string) *sql.Stmt {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.stmts[query]; s != nil {
		return s
	}
	if len(c.stmts)+len(c.wanted) < maxCachedStmts {
		c.wanted[query] = true
	}
	return nil
}

// flush prepares the statements first seen since the last flush. Call it
// only when no transaction holds the writer connection (it would wait for
// it). A text that fails to prepare is dropped; its calls stay unprepared.
func (c *stmtCache) flush(ctx context.Context) {
	c.mu.Lock()
	if len(c.wanted) == 0 {
		c.mu.Unlock()
		return
	}
	queries := make([]string, 0, len(c.wanted))
	for q := range c.wanted {
		queries = append(queries, q)
	}
	clear(c.wanted)
	c.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	for _, q := range queries {
		s, err := c.db.PrepareContext(ctx, q)
		if err != nil {
			continue
		}
		c.mu.Lock()
		if c.stmts[q] == nil {
			c.stmts[q], s = s, nil
		}
		c.mu.Unlock()
		if s != nil {
			_ = s.Close()
		}
	}
}

// close closes every cached statement.
func (c *stmtCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for q, s := range c.stmts {
		_ = s.Close()
		delete(c.stmts, q)
	}
}

// tx returns the cached [db.DBTX] view of tx.
func (c *stmtCache) tx(tx *sql.Tx) *txStmts {
	return &txStmts{tx: tx, cache: c, stmts: map[string]*sql.Stmt{}}
}

// txStmts is a db.DBTX over one transaction that runs every query as a
// prepared statement: bound from the pool's parent statement when there is
// one, else prepared on the transaction; either way once per text per
// transaction. Like the transaction, it is used by one goroutine at a time.
type txStmts struct {
	tx    *sql.Tx
	cache *stmtCache
	stmts map[string]*sql.Stmt
}

func (t *txStmts) stmt(ctx context.Context, query string) (*sql.Stmt, error) {
	if s := t.stmts[query]; s != nil {
		return s, nil
	}
	var s *sql.Stmt
	if p := t.cache.parent(query); p != nil {
		s = t.tx.StmtContext(ctx, p)
	} else {
		var err error
		if s, err = t.tx.PrepareContext(ctx, query); err != nil {
			return nil, err
		}
	}
	if len(t.stmts) < maxCachedStmts {
		t.stmts[query] = s
	}
	return s, nil
}

// ExecContext implements db.DBTX.
func (t *txStmts) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s, err := t.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return s.ExecContext(ctx, args...)
}

// PrepareContext implements db.DBTX.
func (t *txStmts) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return t.tx.PrepareContext(ctx, query)
}

// QueryContext implements db.DBTX.
func (t *txStmts) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	s, err := t.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return s.QueryContext(ctx, args...)
}

// QueryRowContext implements db.DBTX. A statement that does not prepare
// runs unprepared, so the *sql.Row carries the error.
func (t *txStmts) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	s, err := t.stmt(ctx, query)
	if err != nil {
		return t.tx.QueryRowContext(ctx, query, args...)
	}
	return s.QueryRowContext(ctx, args...)
}
