package pgkit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nrednav/cuid2"
	"github.com/retailancer/pgkit/internal/builder"
	"github.com/retailancer/pgkit/internal/identifier"
	"github.com/retailancer/pgkit/internal/sqlutil"
	"github.com/retailancer/pgkit/query"
	"github.com/retailancer/pgkit/rows"
)

// Logger is the interface for structured logging. Any logger that exposes Info and Error
// methods can be passed via Options.Logger. Defaults to slog.Default().
type Logger interface {
	// Info logs a structured informational message (e.g. query execution).
	Info(msg string, args ...any)
	// Error logs a structured error message.
	Error(msg string, args ...any)
}

type defaultLogger struct {
	l *slog.Logger
}

func (d *defaultLogger) Info(msg string, args ...any) {
	d.l.Info(msg, args...)
}

func (d *defaultLogger) Error(msg string, args ...any) {
	d.l.Error(msg, args...)
}

// Options configures the database connection pool and global behavior.
type Options struct {
	// MaxConns is the maximum number of connections in the pool. Defaults to pgxpool default (_cap).
	MaxConns int32

	// MinConns is the minimum number of idle connections maintained in the pool. Defaults to pgxpool default (2).
	MinConns int32

	// MaxConnLifetime is the maximum lifetime of any connection in the pool.
	// After this duration, the connection is closed and replaced. Defaults to 5 minutes.
	MaxConnLifetime time.Duration

	// MaxConnIdleTime is the maximum time a connection can sit idle in the pool before
	// being closed. Defaults to pgxpool default (5 minutes).
	MaxConnIdleTime time.Duration

	// HealthCheckPeriod is how often the pool checks connection health. Defaults to pgxpool default (0, disabled).
	HealthCheckPeriod time.Duration

	// Schema is the PostgreSQL schema to use for all queries (e.g. "public", "app").
	// Used to qualify table names in generated SQL. Defaults to "public" if empty.
	Schema string

	// SoftDeleteColumn is the column name used for soft-delete support (e.g. "deleted_at").
	//
	// When set, Get and Aggregate queries automatically exclude soft-deleted rows by
	// appending "<table>.<column> IS NULL" to the WHERE clause but only for tables
	// that actually have the column. Tables without it are queried normally, so a single
	// SoftDeleteColumn setting works across a schema where only some tables are
	// soft-deletable.
	//
	// Leave empty to disable soft-delete support globally.
	SoftDeleteColumn string

	// IDGenerator generates client-side IDs for Insert and InsertMany when the "id" field
	// is not provided in Data. Defaults to identifier.NewIgnoreGenerator() which relies on
	// database-side ID generation (e.g. SERIAL, IDENTITY, or column defaults).
	// Use identifier.NewCUID2Generator() for client-side CUID2 generation.
	IDGenerator identifier.Generator

	// AutoUpdatedAt automatically sets the "updated_at" column to NOW() on all write
	// operations (Insert, InsertMany, Upsert, Update) when the column is present.
	//
	// Can be overridden per-query using SetUpdatedAt on each query type. Setting
	// SetUpdatedAt explicitly to true on a table with no updated_at column returns
	// ErrColumnNotFound.
	AutoUpdatedAt bool

	// Logger receives structured log messages for query execution and errors.
	// Must implement the pgkit.Logger interface (Info and Error methods).
	// Defaults to slog.Default() if nil.
	Logger Logger

	// SkipCount sets the default for Get.SkipCount. When false (the default), Many()
	// runs a COUNT(*) query to populate Result.Total for pagination. When true, Many()
	// skips that query and Total is reported as 0.
	//
	// Individual queries override this via Get.SkipCount.
	SkipCount bool

	// EstimateCount makes Many() obtain its total from PostgreSQL's planner statistics
	// (pg_class.reltuples) instead of an exact COUNT(*). This removes a full extra scan
	// of the result set, which is the dominant cost on large tables.
	//
	// The value is an estimate: it is approximate on a freshly-populated table and
	// exact only after ANALYZE. Leave false for exact counts.
	EstimateCount bool

	// ColumnCacheTTL is how long a resolved column list stays cached before pgkit
	// re-reads it from information_schema. Defaults to 5 minutes.
	//
	// Call DB.InvalidateColumnCache after migrations that add, drop, or rename columns
	// to pick them up immediately instead of waiting out the TTL. A negative value
	// disables caching entirely.
	ColumnCacheTTL time.Duration

	// ColumnCacheMaxEntries caps the number of cached tables. Defaults to 1000.
	// Once the cap is reached, the oldest entry is evicted to make room. Only relevant
	// when many distinct tables are queried (for example schema-per-tenant deployments).
	ColumnCacheMaxEntries int
}

type DB struct {
	pool    *pgxpool.Pool
	opts    Options
	mu      sync.RWMutex
	clients map[string]*Client
	columns *columnCache
}

type dbRunner interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Bool is a convenience helper that returns a pointer to the given boolean value.
//
//go:fix inline
func Bool(v bool) *bool {
	return new(v)
}

func (db *DB) columnResolver(ctx context.Context, table string) ([]string, error) {
	key := db.opts.Schema + "." + table

	if cols, ok := db.columns.get(key); ok {
		return cols, nil
	}

	cols, err, _ := db.columns.group.Do(key, func() (any, error) {
		if c, ok := db.columns.get(key); ok {
			return c, nil
		}
		lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		resolved, err := sqlutil.GetTableColumns(lookupCtx, db.pool, db.opts.Schema, table)
		if err != nil {
			return nil, fmt.Errorf("%w: table %q: %w", query.ErrColumnLookupFailed, table, err)
		}
		db.columns.put(key, resolved)
		return resolved, nil
	})
	if err != nil {
		return nil, err
	}
	resolved, _ := cols.([]string)
	return resolved, nil
}

// InvalidateColumnCache clears all cached table column lists.
//
// Call this after running migrations that add, drop, or rename columns so the change
// is visible immediately instead of after ColumnCacheTTL expires. Not needed for
// ordinary DML.
func (db *DB) InvalidateColumnCache() {
	db.columns.invalidate()
}

func New(ctx context.Context, dsn string, opts Options) (*DB, error) {
	if opts.Schema == "" {
		opts.Schema = "public"
	}
	if opts.IDGenerator == nil {
		opts.IDGenerator = identifier.NewIgnoreGenerator()
	}
	if opts.Logger == nil {
		opts.Logger = &defaultLogger{l: slog.Default()}
	}
	if opts.ColumnCacheTTL == 0 {
		opts.ColumnCacheTTL = 5 * time.Minute
	}
	if opts.ColumnCacheMaxEntries <= 0 {
		opts.ColumnCacheMaxEntries = 1000
	}

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("pgkit: failed to parse DSN: %w", err)
	}

	if opts.MaxConns > 0 {
		config.MaxConns = opts.MaxConns
	}
	if opts.MinConns > 0 {
		config.MinConns = opts.MinConns
	}
	if opts.MaxConnLifetime > 0 {
		config.MaxConnLifetime = opts.MaxConnLifetime
	} else {
		config.MaxConnLifetime = 5 * time.Minute
	}
	if opts.MaxConnIdleTime > 0 {
		config.MaxConnIdleTime = opts.MaxConnIdleTime
	}
	if opts.HealthCheckPeriod > 0 {
		config.HealthCheckPeriod = opts.HealthCheckPeriod
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, MapError(err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pgkit: connection test failed: %w", err)
	}

	return &DB{
		pool:    pool,
		opts:    opts,
		clients: make(map[string]*Client),
		columns: newColumnCache(opts.ColumnCacheTTL, opts.ColumnCacheMaxEntries),
	}, nil
}

// Close closes the DB client and releases all resources.
func (db *DB) Close() error {
	db.mu.Lock()
	clientsToClose := make([]*Client, 0, len(db.clients))
	for _, cl := range db.clients {
		clientsToClose = append(clientsToClose, cl)
	}
	db.mu.Unlock()

	for _, cl := range clientsToClose {
		_ = cl.Close()
	}

	db.pool.Close()
	return nil
}

// Client creates a Client instance to interface with the database.
func (db *DB) Client() *Client {
	cl := &Client{
		id: cuid2.Generate(),
		db: db,
	}
	db.mu.Lock()
	db.clients[cl.id] = cl
	db.mu.Unlock()
	return cl
}

// Listen creates a Listener subscribing to a PostgreSQL NOTIFY channel.
func (db *DB) Listen(ctx context.Context, channel string) (*Listener, error) {
	return NewListener(ctx, db.pool.Config().ConnConfig, channel)
}

// Exec executes raw SQL directly against the connection pool.
func (db *DB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := db.pool.Exec(ctx, sql, args...)
	return tag, MapError(err)
}

// WithTx runs the function fn inside a transaction.
func (db *DB) WithTx(ctx context.Context, fn func(tx *Tx) error) error {
	client := db.Client()
	defer client.Close()

	if err := client.StartTx(ctx); err != nil {
		return err
	}

	defer func() {
		if client.activeTx != nil {
			_ = client.RollbackTx(ctx)
		}
	}()

	if err := fn(client.activeTx); err != nil {
		return err
	}

	return client.CommitTx(ctx)
}

func (db *DB) execGet(ctx context.Context, runner dbRunner, q *query.Get, many bool) (*query.Result, error) {
	pt := &builder.ParamTracker{}
	sqlStr, err := builder.Build(
		ctx,
		q,
		pt,
		db.opts.Schema,
		db.opts.SoftDeleteColumn,
		db.opts.AutoUpdatedAt,
		db.columnResolver,
	)
	if err != nil {
		return nil, err
	}

	if q.Log && db.opts.Logger != nil {
		db.opts.Logger.Info("pgkit: executing query", "sql", sqlutil.Interpolate(sqlStr, pt.Params))
	}

	pgRows, err := runner.Query(ctx, sqlStr, pt.Params...)
	if err != nil {
		return nil, MapError(err)
	}
	defer pgRows.Close()

	data, err := rows.ScanRows(pgRows)
	if err != nil {
		return nil, MapError(err)
	}

	data = rows.NestRelations(data)

	hasManyInclude := false
	for _, inc := range q.Include {
		if inc.Many {
			hasManyInclude = true
			break
		}
	}

	if hasManyInclude {
		var manyAliases []string
		for _, inc := range q.Include {
			if inc.Many {
				alias := inc.Alias
				if alias == "" {
					alias = inc.From
				}
				manyAliases = append(manyAliases, alias)
			}
		}
		data = rows.AggregateRows(data, manyAliases)
	}

	result := &query.Result{}
	if many {
		result.Data = data

		if !db.shouldSkipCount(q.SkipCount) {
			total, err := db.count(ctx, runner, q)
			if err != nil {
				return nil, err
			}
			result.Total = total
		}
	} else {
		if len(data) == 0 {
			return nil, ErrNotFound
		}
		if len(data) > 1 {
			return nil, ErrMultipleRecords
		}
		result.Data = data[0]
	}

	return result, nil
}

func (db *DB) shouldSkipCount(queryVal *bool) bool {
	if queryVal != nil {
		return *queryVal
	}
	return db.opts.SkipCount
}

// each streams a Get query row by row, invoking fn for each row.
//
// Unlike execGet, the full result set is never held in memory. One row is decoded,
// handed to fn, and its map reused for the next row. This makes memory usage
// independent of the result size.
//
// One-to-many joins (Join.Many) are rejected. Aggregating children into their parent
// requires seeing every child of a parent before the parent can be emitted, which
// cannot be done without buffering. Use Many for those queries.
func (db *DB) each(ctx context.Context, runner dbRunner, q *query.Get, fn func(row map[string]any) error) (int64, error) {
	for _, inc := range q.Include {
		if inc.Many {
			alias := inc.Alias
			if alias == "" {
				alias = inc.From
			}
			return 0, query.NewFieldError(query.ErrUnsupportedQuery,
				"Each does not support one-to-many joins (found Many on join %q); use Many instead", alias)
		}
	}

	pt := &builder.ParamTracker{}
	sqlStr, err := builder.Build(ctx, q, pt, db.opts.Schema, db.opts.SoftDeleteColumn, db.opts.AutoUpdatedAt, db.columnResolver)
	if err != nil {
		return 0, err
	}

	if q.Log && db.opts.Logger != nil {
		db.opts.Logger.Info("pgkit: executing query", "sql", sqlutil.Interpolate(sqlStr, pt.Params))
	}

	pgRows, err := runner.Query(ctx, sqlStr, pt.Params...)
	if err != nil {
		return 0, MapError(err)
	}
	defer pgRows.Close()

	scanner := rows.NewRowScanner(pgRows)
	var rowMap map[string]any
	var count int64

	for scanner.Next() {
		if err := scanner.Row(&rowMap); err != nil {
			return count, MapError(err)
		}
		rows.NestRow(rowMap)

		row := maps.Clone(rowMap)
		if err := fn(row); err != nil {
			return count, err
		}
		count++
	}

	return count, MapError(scanner.Err())
}

func (db *DB) autoGenerateID(data map[string]any) map[string]any {
	if _, exists := data["id"]; exists {
		return data
	}
	if id := db.opts.IDGenerator.Generate(); id != "" {
		cloned := make(map[string]any, len(data)+1)
		maps.Copy(cloned, data)
		cloned["id"] = id
		return cloned
	}
	return data
}

func (db *DB) execWrite(ctx context.Context, runner dbRunner, q query.Query) (*query.Result, error) {
	return db.execWriteAll(ctx, runner, q, false)
}

func firstRowID(data any) string {
	switch v := data.(type) {
	case map[string]any:
		if id, ok := v["id"]; ok && id != nil {
			return fmt.Sprintf("%v", id)
		}
	case []map[string]any:
		if len(v) > 0 {
			if id, ok := v[0]["id"]; ok && id != nil {
				return fmt.Sprintf("%v", id)
			}
		}
	}
	return ""
}

func (db *DB) execInsert(ctx context.Context, runner dbRunner, q *query.Insert, opts ...InsertOption) (string, error) {
	var cfg insertConfig
	for _, opt := range opts {
		if opt != nil {
			opt.applyInsert(&cfg)
		}
	}
	res, err := db.execWriteAll(ctx, runner, q, cfg.dest != nil)
	if err != nil {
		return "", err
	}
	id := firstRowID(res.Data)
	if id == "" {
		if rawID, ok := q.Data["id"]; ok && rawID != nil && cfg.dest == nil {
			id = fmt.Sprintf("%v", rawID)
		}
	}
	if cfg.dest != nil {
		if err := res.Scan(cfg.dest); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (db *DB) execUpdate(ctx context.Context, runner dbRunner, q *query.Update, opts ...UpdateOption) error {
	var cfg updateConfig
	for _, opt := range opts {
		if opt != nil {
			opt.applyUpdate(&cfg)
		}
	}
	if cfg.dest == nil {
		_, err := db.execWrite(ctx, runner, q)
		return err
	}
	res, err := db.execWriteAll(ctx, runner, q, true)
	if err != nil {
		return err
	}
	return res.Scan(cfg.dest)
}

func (db *DB) execDelete(ctx context.Context, runner dbRunner, q *query.Delete, opts ...DeleteOption) error {
	var cfg deleteConfig
	for _, opt := range opts {
		if opt != nil {
			opt.applyDelete(&cfg)
		}
	}
	if cfg.dest == nil {
		_, err := db.execWrite(ctx, runner, q)
		return err
	}
	res, err := db.execWriteAll(ctx, runner, q, true)
	if err != nil {
		return err
	}
	return res.Scan(cfg.dest)
}

func (db *DB) execUpsert(ctx context.Context, runner dbRunner, q *query.Upsert, opts ...UpsertOption) (string, error) {
	var cfg upsertConfig
	for _, opt := range opts {
		if opt != nil {
			opt.applyUpsert(&cfg)
		}
	}
	res, err := db.execWriteAll(ctx, runner, q, cfg.dest != nil)
	if err != nil {
		return "", err
	}
	id := firstRowID(res.Data)
	if cfg.status != nil {
		*cfg.status = WriteStatus{
			Created: res.Created,
		}
	}
	if cfg.dest != nil {
		if err := res.Scan(cfg.dest); err != nil {
			return "", err
		}
	}
	return id, nil
}

func (db *DB) execWriteAll(ctx context.Context, runner dbRunner, q query.Query, returnAll bool) (*query.Result, error) {
	var manyIDs []string
	switch queryVal := q.(type) {
	case *query.Insert:
		cloned := *queryVal
		cloned.Data = db.autoGenerateID(queryVal.Data)
		q = &cloned
	case *query.Upsert:
		cloned := *queryVal
		cloned.Data = db.autoGenerateID(queryVal.Data)
		q = &cloned
	case *query.InsertMany:
		if len(queryVal.Values) > 0 {
			firstID := db.opts.IDGenerator.Generate()
			if firstID != "" {
				cloned := *queryVal
				cloned.Fields = append([]string(nil), queryVal.Fields...)
				cloned.Values = make([][]any, len(queryVal.Values))
				for i, row := range queryVal.Values {
					cloned.Values[i] = append([]any(nil), row...)
				}

				hasID := false
				idIdx := -1
				for idx, colName := range cloned.Fields {
					if colName == "id" {
						hasID = true
						idIdx = idx
						break
					}
				}
				if !hasID {
					cloned.Fields = append(cloned.Fields, "id")
				}

				manyIDs = make([]string, len(cloned.Values))
				for i, row := range cloned.Values {
					var id string
					if i == 0 {
						id = firstID
					} else {
						id = db.opts.IDGenerator.Generate()
					}
					manyIDs[i] = id
					if !hasID {
						cloned.Values[i] = append(row, id)
					} else {
						if idIdx < len(row) {
							if row[idIdx] != nil {
								manyIDs[i] = fmt.Sprintf("%v", row[idIdx])
							} else {
								cloned.Values[i][idIdx] = id
							}
						}
					}
				}
				q = &cloned
			}
		}
	}

	pt := &builder.ParamTracker{}
	sqlStr, err := builder.Build(ctx, q, pt, db.opts.Schema, db.opts.SoftDeleteColumn, db.opts.AutoUpdatedAt, db.columnResolver)
	if err != nil {
		return nil, err
	}

	rowsList, err := runner.Query(ctx, sqlStr, pt.Params...)
	if err != nil {
		return nil, MapError(err)
	}
	defer rowsList.Close()

	data, err := rows.ScanRows(rowsList)
	if err != nil {
		return nil, MapError(err)
	}

	result := &query.Result{}
	switch qType := q.(type) {
	case *query.Insert:
		if returnAll {
			result.Data = data
		} else if len(data) > 0 {
			result.Data = data[0]
		} else {
			result.Data = map[string]any{"id": qType.Data["id"]}
		}
	case *query.InsertMany:
		if db.opts.IDGenerator.Generate() == "" {
			manyIDs = make([]string, len(data))
			for i, rowMap := range data {
				if idVal, exists := rowMap["id"]; exists && idVal != nil {
					manyIDs[i] = fmt.Sprintf("%v", idVal)
				}
			}
		}
		result.Data = map[string]any{"ids": manyIDs}
	case *query.Upsert:
		if len(data) > 0 {
			if created, ok := data[0]["_pgkit_created"].(bool); ok {
				result.Created = created
			}
			delete(data[0], "_pgkit_created")
			if returnAll {
				result.Data = data
			} else {
				result.Data = data[0]
			}
		} else if returnAll {
			result.Data = data
		}
	case *query.Update:
		if qType.RequireMatch && len(data) == 0 {
			return nil, ErrNotFound
		}
		if returnAll || len(qType.Returning) > 0 {
			result.Data = data
		} else if len(data) > 0 {
			result.Data = data[0]
		}
	case *query.Delete:
		if returnAll || len(qType.Returning) > 0 {
			result.Data = data
		} else if len(data) > 0 {
			result.Data = data[0]
		}
	default:
		if len(data) > 0 {
			result.Data = data[0]
		}
	}

	return result, nil
}

func (db *DB) exec(ctx context.Context, runner dbRunner, q query.Query) (*query.Result, error) {
	switch queryVal := q.(type) {
	case *query.Get:
		return db.execGet(ctx, runner, queryVal, false)
	case *query.Aggregate:
		pt := &builder.ParamTracker{}
		sqlStr, err := builder.Build(ctx, q, pt, db.opts.Schema, db.opts.SoftDeleteColumn, db.opts.AutoUpdatedAt, db.columnResolver)
		if err != nil {
			return nil, err
		}
		rowsList, err := runner.Query(ctx, sqlStr, pt.Params...)
		if err != nil {
			return nil, MapError(err)
		}
		defer rowsList.Close()

		data, err := rows.ScanRows(rowsList)
		if err != nil {
			return nil, MapError(err)
		}
		data = rows.NestRelations(data)
		return &query.Result{Data: data}, nil
	default:
		return db.execWrite(ctx, runner, q)
	}
}

func copyGetQuery(q *query.Get) *query.Get {
	copyQ := *q
	if q.Selection != nil {
		copyQ.Selection = make([]string, len(q.Selection))
		copy(copyQ.Selection, q.Selection)
	}
	if q.Omit != nil {
		copyQ.Omit = make([]string, len(q.Omit))
		copy(copyQ.Omit, q.Omit)
	}
	if q.Expressions != nil {
		copyQ.Expressions = make(map[string]query.Expr, len(q.Expressions))
		maps.Copy(copyQ.Expressions, q.Expressions)
	}
	if q.DistinctOn != nil {
		copyQ.DistinctOn = make([]string, len(q.DistinctOn))
		copy(copyQ.DistinctOn, q.DistinctOn)
	}
	if q.GroupBy != nil {
		copyQ.GroupBy = make([]string, len(q.GroupBy))
		copy(copyQ.GroupBy, q.GroupBy)
	}
	if q.Include != nil {
		copyQ.Include = make([]query.Join, len(q.Include))
		copy(copyQ.Include, q.Include)
	}
	if q.Types != nil {
		copyQ.Types = make(map[string]string)
		maps.Copy(copyQ.Types, q.Types)
	}
	if q.Order != nil {
		copyQ.Order = make(map[string]string)
		maps.Copy(copyQ.Order, q.Order)
	}
	return &copyQ
}

func (db *DB) count(ctx context.Context, runner dbRunner, q *query.Get) (int64, error) {
	canEstimate := db.opts.EstimateCount && q.Where == nil
	if canEstimate {
		for _, inc := range q.Include {
			if inc.Where != nil {
				canEstimate = false
				break
			}
		}
	}
	if canEstimate {
		if total, ok, err := db.estimateCount(ctx, q); err != nil {
			return 0, err
		} else if ok {
			return total, nil
		}
	}

	countQ := copyGetQuery(q)
	countQ.Limit = 0
	countQ.Offset = 0
	countQ.ForUpdate = false
	if len(countQ.DistinctOn) == 0 {
		countQ.Order = nil
		countQ.ShuffleOn = ""
	}
	ptCount := &builder.ParamTracker{}
	countSQL, err := builder.Build(ctx, countQ, ptCount, db.opts.Schema, db.opts.SoftDeleteColumn, db.opts.AutoUpdatedAt, db.columnResolver)
	if err != nil {
		return 0, err
	}
	wrappedCountSQL := fmt.Sprintf("SELECT COUNT(*) FROM (%s) AS _pgkit_count", countSQL)
	var total int64
	err = runner.QueryRow(ctx, wrappedCountSQL, ptCount.Params...).Scan(&total)
	return total, MapError(err)
}

func (db *DB) estimateCount(ctx context.Context, q *query.Get) (int64, bool, error) {
	const sql = `SELECT COALESCE(reltuples, 0)::bigint FROM pg_class WHERE relname = $1 AND relnamespace = $2::regnamespace`

	var total int64
	err := db.pool.QueryRow(ctx, sql, q.From, db.opts.Schema).Scan(&total)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, MapError(err)
	}
	return total, true, nil
}
