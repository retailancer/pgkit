package pgkit

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/retailancer/pgkit/query"
)

// Client represents a database session bound to a DB pool.
// If a transaction is started on the client, subsequent queries run inside
// that transaction until it is committed or rolled back.
type Client struct {
	id       string
	db       *DB
	activeTx *Tx
}

// Close rolls back any uncommitted transaction and removes the client from the DB registry.
func (c *Client) Close() error {
	if c.activeTx != nil {
		_ = c.RollbackTx(context.Background())
	}
	c.db.mu.Lock()
	delete(c.db.clients, c.id)
	c.db.mu.Unlock()
	return nil
}

// CloseSilently closes the client and discards any error.
func (c *Client) CloseSilently() {
	_ = c.Close()
}

// StartTx begins a transaction on the client. Returns ErrTxAlreadyStarted if one is already active.
func (c *Client) StartTx(ctx context.Context) error {
	if c.activeTx != nil {
		return ErrTxAlreadyStarted
	}

	pgxTx, err := c.db.pool.Begin(ctx)
	if err != nil {
		return MapError(err)
	}

	c.activeTx = &Tx{
		pgxTx: pgxTx,
		db:    c.db,
		depth: 0,
	}
	return nil
}

// CommitTx commits the active transaction on the client, rolling back on commit failure.
// It is a no-op if no transaction is active.
func (c *Client) CommitTx(ctx context.Context) error {
	if c.activeTx == nil {
		return nil
	}
	err := c.activeTx.Commit(ctx)
	if err != nil {
		_ = c.activeTx.Rollback(ctx)
	}
	c.activeTx = nil
	return err
}

// RollbackTx rolls back the active transaction on the client.
// It is a no-op if no transaction is active.
func (c *Client) RollbackTx(ctx context.Context) error {
	if c.activeTx == nil {
		return nil
	}
	err := c.activeTx.Rollback(ctx)
	c.activeTx = nil
	return err
}

// WithTx runs fn inside a transaction on the client, committing on nil error
// and rolling back on error or panic.
func (c *Client) WithTx(ctx context.Context, fn func(tx *Tx) error) error {
	if err := c.StartTx(ctx); err != nil {
		return err
	}

	defer func() {
		if c.activeTx != nil {
			_ = c.RollbackTx(ctx)
		}
	}()

	if err := fn(c.activeTx); err != nil {
		return err
	}

	return c.CommitTx(ctx)
}

// One fetches a single record matching q and scans it into dest.
// Returns ErrNotFound if zero rows match, or ErrMultipleRecords if more than one matches.
func (c *Client) One(ctx context.Context, q *query.Get, dest any) error {
	if c.activeTx != nil {
		return c.activeTx.One(ctx, q, dest)
	}
	res, err := c.db.execGet(ctx, c.db.pool, q, false)
	if err != nil {
		return err
	}
	return res.Scan(dest)
}

// Many fetches all records matching q into dest (a pointer to a slice) and returns
// the total matching count (unless SkipCount is enabled).
func (c *Client) Many(ctx context.Context, q *query.Get, dest any) (int64, error) {
	if c.activeTx != nil {
		return c.activeTx.Many(ctx, q, dest)
	}
	res, err := c.db.execGet(ctx, c.db.pool, q, true)
	if err != nil {
		return 0, err
	}
	if err := res.Scan(dest); err != nil {
		return 0, err
	}
	return res.Total, nil
}

// Count returns the number of records matching q (ignoring Limit and Offset).
func (c *Client) Count(ctx context.Context, q *query.Get) (int64, error) {
	if c.activeTx != nil {
		return c.activeTx.Count(ctx, q)
	}
	return c.db.count(ctx, c.db.pool, q)
}

// Each streams the query result row by row, invoking fn for each row.
//
// Unlike Many, the result set is never held in memory, so memory usage stays constant
// regardless of how many rows match. Use it for large exports, batch processing, or
// piping rows somewhere else.
//
//	fn receives one row as a map. Use query.ScanRow to decode it into a struct:
//
//	n, err := client.Each(ctx, &query.Get{From: "events"}, func(row map[string]any) error {
//	    var e Event
//	    if err := query.ScanRow(row, &e); err != nil {
//	        return err
//	    }
//	    return handle(e)
//	})
//
// If fn returns an error, iteration stops and that error is returned along with the
// number of rows processed so far.
//
// One-to-many joins (Join.Many) are not supported here because aggregating children
// into their parent requires buffering. Use Many for those queries.
func (c *Client) Each(ctx context.Context, q *query.Get, fn func(row map[string]any) error) (int64, error) {
	if c.activeTx != nil {
		return c.activeTx.Each(ctx, q, fn)
	}
	return c.db.each(ctx, c.db.pool, q, fn)
}

// Insert inserts a single row and returns the record ID.
// Optional InsertOptions (such as Returning) may be passed to scan returned rows.
func (c *Client) Insert(ctx context.Context, q *query.Insert, opts ...InsertOption) (string, error) {
	if c.activeTx != nil {
		return c.activeTx.Insert(ctx, q, opts...)
	}
	return c.db.execInsert(ctx, c.db.pool, q, opts...)
}

// InsertMany inserts multiple rows in a single round trip and returns their IDs.
func (c *Client) InsertMany(ctx context.Context, q *query.InsertMany) ([]string, error) {
	if c.activeTx != nil {
		return c.activeTx.InsertMany(ctx, q)
	}
	res, err := c.db.execWrite(ctx, c.db.pool, q)
	if err != nil {
		return nil, err
	}
	return res.LastInsertIDs(), nil
}

// Upsert inserts or updates a row on conflict and returns the record ID.
// Optional UpsertOptions (such as Status or Returning) may be passed.
func (c *Client) Upsert(ctx context.Context, q *query.Upsert, opts ...UpsertOption) (string, error) {
	if c.activeTx != nil {
		return c.activeTx.Upsert(ctx, q, opts...)
	}
	return c.db.execUpsert(ctx, c.db.pool, q, opts...)
}

// Update modifies rows matching the filter.
// Optional UpdateOptions (such as Returning) may be passed to scan returned rows.
func (c *Client) Update(ctx context.Context, q *query.Update, opts ...UpdateOption) error {
	if c.activeTx != nil {
		return c.activeTx.Update(ctx, q, opts...)
	}
	return c.db.execUpdate(ctx, c.db.pool, q, opts...)
}

// Delete removes rows matching the filter (hard or soft delete).
// Optional DeleteOptions (such as Returning) may be passed to scan returned rows.
func (c *Client) Delete(ctx context.Context, q *query.Delete, opts ...DeleteOption) error {
	if c.activeTx != nil {
		return c.activeTx.Delete(ctx, q, opts...)
	}
	return c.db.execDelete(ctx, c.db.pool, q, opts...)
}

// Exec executes any query.Query (such as Aggregate or write queries) and returns
// the raw *query.Result wrapper.
func (c *Client) Exec(ctx context.Context, q query.Query) (*query.Result, error) {
	if c.activeTx != nil {
		return c.activeTx.Exec(ctx, q)
	}
	return c.db.exec(ctx, c.db.pool, q)
}

// Query is a raw SQL escape hatch that executes sql directly against the active
// transaction (if any) or the underlying connection pool.
func (c *Client) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if c.activeTx != nil {
		return c.activeTx.pgxTx.Query(ctx, sql, args...)
	}
	return c.db.pool.Query(ctx, sql, args...)
}
