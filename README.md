# pgkit

[![Go Reference](https://pkg.go.dev/badge/github.com/retailancer/pgkit.svg)](https://pkg.go.dev/github.com/retailancer/pgkit)

`pgkit` is a PostgreSQL toolkit for Go, built natively on top of [`pgx/v5`](https://github.com/jackc/pgx). It provides a type-safe, ergonomic query builder, automatic JSON/JSONB scanning, savepoint-based nested transactions, and a resilient self-healing `LISTEN/NOTIFY` client, without an ORM or code generation.

---

## Table of Contents

- [Installation](#installation)
- [Quick Start](#quick-start)
- [Configuration & Options](#configuration--options)
- [Client & Lifecycle](#client--lifecycle)
- [Reading Data](#reading-data)
  - [One (fetch single record)](#one-fetch-single-record)
  - [Many (fetch list with pagination)](#many-fetch-list-with-pagination)
  - [Each (stream rows without buffering)](#each-stream-rows-without-buffering)
  - [Large result sets](#large-result-sets)
  - [Count (count matching records)](#count-count-matching-records)
  - [Exec (generic query runner)](#exec-generic-query-runner)
- [Writing Data](#writing-data)
  - [Insert](#insert)
  - [InsertMany (batch insert)](#insertmany-batch-insert)
  - [Upsert](#upsert)
  - [Update](#update)
  - [Delete](#delete)
  - [Soft Delete](#soft-delete)
- [Filtering (query.Filter)](#filtering-queryfilter)
  - [Operators](#operators)
  - [Logical operators (Op)](#logical-operators-op)
  - [Filter Groups (nested logic)](#filter-groups-nested-logic)
- [Joins & Relations](#joins--relations)
  - [One-to-One join](#one-to-one-join)
  - [Auto-select all joined columns](#auto-select-all-joined-columns)
  - [One-to-Many join](#one-to-many-join)
  - [Join-level filters & ordering](#join-level-filters--ordering)
- [Aggregates](#aggregates)
- [Advanced Get Options](#advanced-get-options)
  - [Ordering](#ordering)
  - [Pagination (Limit & Offset)](#pagination-limit--offset)
  - [Group By](#group-by)
  - [Distinct On](#distinct-on)
  - [Shuffle (random order)](#shuffle-random-order)
  - [FOR UPDATE locking](#for-update-locking)
  - [Include deleted rows](#include-deleted-rows)
  - [Omit columns](#omit-columns)
  - [Query logging](#query-logging)
- [Type Casting](#type-casting)
- [Transactions](#transactions)
  - [WithTx (automatic commit/rollback)](#withtx-automatic-commitrollback)
  - [Manual transaction control](#manual-transaction-control)
  - [Nested transactions (Savepoints)](#nested-transactions-savepoints)
- [LISTEN / NOTIFY](#listen--notify)
- [Raw SQL Escape Hatch](#raw-sql-escape-hatch)
- [ID Generation](#id-generation)
- [Errors](#errors)
- [Result Scanning](#result-scanning)
- [Query Types Reference](#query-types-reference)
  - [query.Get](#queryget)
  - [query.Join](#queryjoin)
  - [query.Insert](#queryinsert)
  - [query.InsertMany](#queryinsertmany)
  - [query.Upsert](#queryupsert)
  - [query.Update](#queryupdate)
  - [query.Delete](#querydelete)
  - [query.Aggregate](#queryaggregate)
  - [query.Filter](#queryfilter)

---

## Installation

```bash
go get github.com/retailancer/pgkit
```

Requires Go 1.21+ and PostgreSQL 13+.

---

## Quick Start

```go
package main

import (
    "context"
    "fmt"
    "log"

    "github.com/retailancer/pgkit"
    "github.com/retailancer/pgkit/query"
)

type User struct {
    ID    string `json:"id"`
    Name  string `json:"name"`
    Email string `json:"email"`
}

func main() {
    ctx := context.Background()

    db, err := pgkit.New(ctx, "postgres://user:pass@localhost:5432/mydb", pgkit.Options{
        SoftDeleteColumn: "deleted_at",
        AutoUpdatedAt:    true,
    })
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()

    client := db.Client()
    defer client.Close()

    id, err := client.Insert(ctx, &query.Insert{
        Into: "users",
        Data: map[string]any{"name": "Alice", "email": "alice@example.com"},
    })

    var user User
    err = client.One(ctx, &query.Get{
        From:  "users",
        Where: &query.Filter{Eq: map[string]any{"id": id}},
    }, &user)

    fmt.Printf("User: %+v\n", user)
}
```

---

## Configuration & Options

```go
db, err := pgkit.New(ctx, dsn, pgkit.Options{
    // Connection pool
    MaxConns:          25,
    MinConns:          2,
    MaxConnLifetime:   5 * time.Minute,
    MaxConnIdleTime:   10 * time.Minute,
    HealthCheckPeriod: 30 * time.Second,

    // Database conventions
    Schema:           "public",        // default: "public"
    SoftDeleteColumn: "deleted_at",    // enables soft-delete support globally
    AutoUpdatedAt:    true,            // auto-sets updated_at on writes

    // Read performance
    SkipCount:            false,          // default for Get.SkipCount (Many() total)
    EstimateCount:        false,          // use planner stats instead of exact COUNT(*)

    // Column introspection cache
    ColumnCacheTTL:         5 * time.Minute, // default; negative disables caching
    ColumnCacheMaxEntries:  1000,            // default cap on cached tables

    // Observability
    Logger: myLogger, // implements pgkit.Logger interface

    // ID generation
    IDGenerator: myIDGen, // implements identifier.Generator; default: IgnoreGenerator
})
```

**`pgkit.Logger` interface:**

```go
type Logger interface {
    Info(msg string, args ...any)
    Error(msg string, args ...any)
}
```

### Optional columns: `SoftDeleteColumn` and `AutoUpdatedAt`

You do **not** need every table in your schema to carry `deleted_at` or `updated_at`. pgkit checks each table before applying either convention:

| Situation | Behaviour |
| --- | --- |
| `Get` / `Aggregate` on a table **without** the soft-delete column | Filter is skipped silently; the query runs normally |
| `Delete{Soft: true}` on a table **without** the soft-delete column | Returns `pgkit.ErrColumnNotFound` — an explicit soft delete is never silently downgraded to a hard delete |
| `Delete{Soft: true}` with no `SoftDeleteColumn` configured | Returns `pgkit.ErrSoftDeleteNotConfigured` |
| Write query inheriting `AutoUpdatedAt` on a table **without** `updated_at` | Column is skipped silently |
| Write query with `SetUpdatedAt: pgkit.Bool(true)` on a table **without** `updated_at` | Returns `pgkit.ErrColumnNotFound` |

So a single `SoftDeleteColumn` setting works across a schema where only some tables are soft-deletable.

### Column cache and migrations

When pgkit needs a table's column list it reads `information_schema` and caches the result per `schema.table`. Entries expire after `ColumnCacheTTL` (default 5 minutes), and the cache is capped at `ColumnCacheMaxEntries` (default 1000) with oldest-first eviction.

After a migration that adds, drops, or renames columns, invalidate the cache so the change is picked up immediately instead of after the TTL:

```go
if _, err := db.Exec(ctx, migrationSQL); err != nil {
    return err
}
db.InvalidateColumnCache()
```

Not needed for ordinary DML.

---

## Client & Lifecycle

A `Client` is the primary handle for executing queries. Obtain one per request/goroutine.

```go
client := db.Client()
defer client.Close() // rolls back any uncommitted tx and releases the client
```

`client.Close()` is always safe to call. `client.CloseSilently()` is a convenience wrapper that discards the error.

---

## Reading Data

### One (fetch single record)

Fetches exactly one row and scans it into `dest`. Returns `pgkit.ErrNotFound` if no rows match, and `pgkit.ErrMultipleRecords` if more than one row is returned.

```go
var user User
err := client.One(ctx, &query.Get{
    From:  "users",
    Where: &query.Filter{Eq: map[string]any{"id": "abc123"}},
}, &user)
```

### Many (fetch list with pagination)

Fetches all matching rows and returns the total record count (ignoring limit/offset) for pagination. Set `SkipCount: pgkit.Bool(true)` to bypass the total record count query for optimal performance when counting is not needed.

```go
var users []User
total, err := client.Many(ctx, &query.Get{
    From:      "users",
    Order:     map[string]string{"created_at": "DESC"},
    Limit:     20,
    Offset:    0,
    SkipCount: pgkit.Bool(true), // Optional: bypasses the COUNT(*) query for optimal performance
}, &users)

fmt.Printf("page has %d users, total is %d\n", len(users), total)
```

`SkipCount` is a `*bool` so it can inherit the global default:

| Value | Behaviour |
| --- | --- |
| `nil` (unset) | Inherit `Options.SkipCount` (default `false`, meaning the count runs) |
| `pgkit.Bool(true)` | Never run the count; `Total` is reported as `0` |
| `pgkit.Bool(false)` | Always run the count, even if `Options.SkipCount` is `true` |

### Each (stream rows without buffering)

`Each` runs a `Get` and invokes a callback for each row as it arrives. Unlike `Many`, the full result set is never held in memory, so memory usage stays constant no matter how many rows match. Use it for large exports, batch processing, or piping rows elsewhere.

```go
n, err := client.Each(ctx, &query.Get{
    From:  "events",
    Where: &query.Filter{Gte: map[string]any{"created_at": lastRun}},
}, func(row map[string]any) error {
    var e Event
    if err := query.ScanRow(row, &e); err != nil {
        return err
    }
    return handle(e)
})
```

If the callback returns an error, iteration stops and that error is returned along with the number of rows already processed.

Joins are supported and nested relations arrive as nested maps. One-to-many joins (`Join.Many`) are **not** supported (aggregating children into their parent requires buffering) and return `pgkit.ErrUnsupportedQuery`. Use `Many` for those.

### Large result sets

Two knobs help when a query returns a lot of rows:

- **`client.Each`** streams rows instead of materialising them.
- **`Options.EstimateCount`** makes `Many()` read the total from PostgreSQL's planner statistics (`pg_class.reltuples`) instead of running an exact `COUNT(*)`. This removes a full extra scan of the result set, which is usually the dominant cost.

  ```go
  db, err := pgkit.New(ctx, dsn, pgkit.Options{
      EstimateCount: true,
  })
  ```

  The value is an estimate: it ignores `WHERE` clauses and joins, and is only exact after `ANALYZE`. If no estimate is available pgkit falls back to an exact count. Leave it off when you need an exact total.

### Count (count matching records)

Counts records matching the filter without fetching rows.

```go
count, err := client.Count(ctx, &query.Get{
    From:  "users",
    Where: &query.Filter{Eq: map[string]any{"status": "active"}},
})
```

### Exec (generic query runner)

Runs any `query.Query` type and returns a raw `*query.Result`.

```go
result, err := client.Exec(ctx, &query.Get{From: "users"})
```

---

## Writing Data

### Insert

Inserts a single row. The `id` field is auto-generated (CUID2) if not provided. Returns the inserted record's ID.

```go
id, err := client.Insert(ctx, &query.Insert{
    Into: "products",
    Data: map[string]any{
        "name":  "Widget",
        "price": 9.99,
    },
})
```

To supply your own ID, include `"id"` in `Data`:

```go
id, err := client.Insert(ctx, &query.Insert{
    Into: "products",
    Data: map[string]any{"id": "my-custom-id", "name": "Widget"},
})
```

`SetUpdatedAt` overrides the global `AutoUpdatedAt` setting for this query only:

```go
&query.Insert{
    Into:         "events",
    Data:         map[string]any{"name": "signup"},
    SetUpdatedAt: pgkit.Bool(false), // suppress updated_at for this insert
}
```

### InsertMany (batch insert)

Inserts multiple rows in a single round trip. IDs are auto-generated per row. Returns a slice of generated IDs.

```go
ids, err := client.InsertMany(ctx, &query.InsertMany{
    Into:   "tags",
    Fields: []string{"name", "color"},
    Values: [][]any{
        {"Go",     "#00ADD8"},
        {"Rust",   "#CE422B"},
        {"Python", "#3776AB"},
    },
})
```

If `"id"` is listed in `Fields`, you may include it per row. Omit it from a row's values to auto-generate.

### Upsert

Atomically inserts or updates via `INSERT ... ON CONFLICT DO UPDATE`. All fields in `ConflictOn` must correspond to a unique constraint. The `id` field and conflict columns are never overwritten on conflict.

```go
id, err := client.Upsert(ctx, &query.Upsert{
    Into:       "users",
    ConflictOn: []string{"email"},
    Data: map[string]any{
        "id":    "abc123",
        "email": "alice@example.com",
        "name":  "Alice Updated",
    },
})
```

**Upsert with `Where` filter (conditional update on conflict):**

You can supply a `Where` filter to perform a conditional update when a conflict occurs:

```go
_, err := client.Upsert(ctx, &query.Upsert{
    Into:       "users",
    ConflictOn: []string{"email"},
    Data: map[string]any{
        "email":  "alice@example.com",
        "status": "active",
    },
    Where: &query.Filter{
        Neq: map[string]any{"status": "banned"},
    },
})
```

**Composite unique constraint:**

```go
ConflictOn: []string{"user_id", "organization_id"},
```

**Distinguishing insert vs. update (`pgkit.Status` option):**

`Upsert` returns the record ID whether the row was newly inserted or updated on conflict (or `""` if skipped by a conditional `Where`). If you also need to know whether the record was created or updated, pass `pgkit.Status(&status)` (you can also combine it with `pgkit.Returning(&rows)`):

```go
var status pgkit.WriteStatus
id, err := client.Upsert(ctx, &query.Upsert{
    Into:       "users",
    ConflictOn: []string{"email"},
    Data: map[string]any{
        "email": "alice@example.com",
        "name":  "Alice",
    },
}, pgkit.Status(&status))
// id / status.ID -> the record ID (or "" if skipped by Where)
// status.Created -> true if a new record was inserted, false if updated or skipped
```

### Update

Updates rows matching the filter. Requires at least one field in `Data`. By default, an update matching zero rows succeeds with `nil` error; set `RequireMatch: true` to return `pgkit.ErrNotFound` when no rows match.

```go
err := client.Update(ctx, &query.Update{
    Table:        "users",
    Data:         map[string]any{"name": "Bob"},
    Where:        &query.Filter{Eq: map[string]any{"id": "abc123"}},
    RequireMatch: true,
})
```

**Returning affected rows (`pgkit.Returning` option):**

`pgkit.Returning(&rows)` is a shared, type-safe option supported across `Insert`, `Upsert`, `Update`, and `Delete`. Set `Returning` on the query struct to restrict columns, or omit it to return all columns (`RETURNING *`):

```go
var updated []struct {
    ID   string `json:"id"`
    Name string `json:"name"`
}
err := client.Update(ctx, &query.Update{
    Table:     "users",
    Data:      map[string]any{"status": "active"},
    Where:     &query.Filter{IsNull: []string{"status"}},
    Returning: []string{"id", "name"},
}, pgkit.Returning(&updated))
```

### Delete

Hard deletes rows matching the filter:

```go
err := client.Delete(ctx, &query.Delete{
    From:  "users",
    Where: &query.Filter{Eq: map[string]any{"id": "abc123"}},
    Soft:  false,
})
```

### Soft Delete

Sets `deleted_at` to the current timestamp instead of removing the row. Requires `SoftDeleteColumn` to be configured in `Options`.

```go
err := client.Delete(ctx, &query.Delete{
    From:  "users",
    Where: &query.Filter{Eq: map[string]any{"id": "abc123"}},
    Soft:  true,
})
```

By default, all `Get` and `Aggregate` queries automatically exclude soft-deleted rows (`WHERE deleted_at IS NULL`). See [Include deleted rows](#include-deleted-rows) to override.

### Server-Side Expressions (query.Expr)

For fields that need to be evaluated on the PostgreSQL server (such as column increments or server-side functions), use `query.Expr` to bypass standard parameter binding and write raw expressions.

```go
err := client.Update(ctx, &query.Update{
    Table: "retries",
    Data: map[string]any{
        "attempts":   query.Expr("attempts + 1"),
        "updated_at": query.Expr("NOW()"),
    },
    Where: &query.Filter{Eq: map[string]any{"id": jobID}},
})
```

> [!WARNING]
> **SQL Injection Risk**: `query.Expr` outputs the provided string directly into the SQL query without any parameter binding or sanitization.
>
> - **Only use `query.Expr` with static, trusted string expressions.**
> - **Never** construct `query.Expr` dynamically using untrusted user input.

---

## Filtering (query.Filter)

`query.Filter` builds the `WHERE` clause. All map keys are sorted alphabetically at build time for deterministic SQL and prepared-statement reuse.

### Operators

```go
&query.Filter{
    Eq:        map[string]any{"status": "active"},          // col = $1
    Neq:       map[string]any{"role": "guest"},             // col != $1
    Gt:        map[string]any{"age": 18},                   // col > $1
    Gte:       map[string]any{"score": 100},                // col >= $1
    Lt:        map[string]any{"attempts": 5},               // col < $1
    Lte:       map[string]any{"price": 99.99},              // col <= $1
    In:        map[string][]any{"id": {"a", "b", "c"}},    // col IN ($1,$2,$3)
    NotIn:     map[string][]any{"status": {"banned"}},      // col NOT IN ($1)
    Like:      map[string]string{"name": "%Alice%"},        // col LIKE $1
    ILike:     map[string]string{"name": "%alice%"},        // col ILIKE $1
    Regexp:    map[string]string{"email": "@example\\.com$"}, // col ~* $1
    IsNull:    []string{"deleted_at"},                      // col IS NULL
    IsNotNull: []string{"verified_at"},                     // col IS NOT NULL
    Contains:  map[string]any{"metadata": map[string]any{"status": "active"}}, // col @> $1::jsonb
}
```

**Notes:**

- `Eq` with a `nil` value generates `col IS NULL`.
- `Neq` with a `nil` value generates `col IS NOT NULL`.
- `In` with an empty slice generates `FALSE` (safe no-op preventing invalid SQL).
- `NotIn` with an empty slice generates `TRUE`.
- `Like` uses case-sensitive `LIKE`.
- `ILike` uses case-insensitive `ILIKE`.
- `Regexp` uses PostgreSQL's case-insensitive `~*` operator.
- `Contains` uses PostgreSQL's containment operator `@>`. The value is marshaled to JSON. The type cast is dynamic:
  - If a type is provided in `Types` (e.g. `{"tags": "text[]"}`), that cast is used.
  - If the value is a `map[string]any`, it defaults to `::jsonb`.
  - Otherwise, no cast is applied.
  - Supports JSONB containment, ARRAY containment, and other types.

### Logical operators (Op)

By default, all conditions in a single `Filter` are joined with `AND`. Use `Op` to switch to `OR`:

```go
&query.Filter{
    Op:    query.Or,
    ILike: map[string]string{"name": "%alice%", "email": "%alice%"},
}
// -> name ILIKE $1 OR email ILIKE $2
```

Constants: `query.And`, `query.Or`.

### Filter Groups (nested logic)

`Groups` allows composing arbitrarily nested AND/OR logic. Each group is wrapped in parentheses and appended to the parent filter's conditions.

```go
// WHERE organization_id = $1 AND (email = $2 OR name = $3)
&query.Filter{
    Op: query.And,
    Eq: map[string]any{"organization_id": orgID},
    Groups: []query.FilterGroup{
        {
            Name: "search",
            Filter: &query.Filter{
                Op:   query.Or,
                Like: map[string]string{
                    "email": "%alice%",
                    "name":  "%alice%",
                },
            },
        },
    },
}
```

Groups can be nested recursively to any depth. The parent filter's `Op` controls how the group result is joined to the rest of the conditions.

---

## Joins & Relations

Joins are declared via `Include []query.Join` on a `Get` query. By default, joins are compiled as `LEFT JOIN`, but you can specify custom join types using the `Type` field (e.g., `query.InnerJoin`, `query.RightJoin`, `query.FullJoin`).

### One-to-One join

```go
var order OrderWithCustomer

err := client.One(ctx, &query.Get{
    From:      "orders",
    Selection: []string{"id", "total", "status"},
    Where:     &query.Filter{Eq: map[string]any{"id": orderID}},
    Include: []query.Join{
        {
            Type:      query.InnerJoin, // Optional: defaults to LeftJoin
            From:      "users",
            Alias:     "customer",
            Selection: []string{"name", "email"},
            On:        map[string]string{"customer_id": "id"},
        },
    },
}, &order)
```

The `On` map keys are columns on the **parent** table (or `"parentTable.col"` for explicit qualification), and values are columns on the **joined** table's alias. Joined columns are automatically nested into `{"customer": {"name": "...", "email": "..."}}` by the row scanner.

At least one `On` condition is required or the build will error.

### Auto-select all joined columns

When `Selection` is omitted from a `Join`, pgkit automatically queries `information_schema.columns` to discover all columns on the joined table. This is cached per table for the lifetime of the `DB` instance.

```go
var order OrderWithCustomer

err := client.One(ctx, &query.Get{
    From:      "orders",
    Selection: []string{"id", "total"},
    Where:     &query.Filter{Eq: map[string]any{"id": orderID}},
    Include: []query.Join{
        {
            From:  "users",
            Alias: "customer",
            On:    map[string]string{"customer_id": "id"},
            // Selection omitted -> all columns from "users" are selected
        },
    },
}, &order)
// order.Customer will contain all user fields (id, name, email, etc.)
```

If you need explicit control over which columns are returned, provide `Selection` as before.

### One-to-Many join

Set `Many: true` on a join to aggregate child rows into a slice per parent row.

```go
type PostWithComments struct {
    ID       string    `json:"id"`
    Title    string    `json:"title"`
    Comments []Comment `json:"comments"`
}

var posts []PostWithComments
total, err := client.Many(ctx, &query.Get{
    From: "posts",
    Include: []query.Join{
        {
            From:  "comments",
            Alias: "comments",
            On:    map[string]string{"id": "post_id"},
            Many:  true,
        },
    },
}, &posts)
```

When `Many: true`, duplicate parent rows from the join are deduplicated and children are aggregated by matching `id`.

When `Selection` is omitted on a `Many: true` join, all columns from the joined table are auto-discovered and included in the result.

### Join-level filters & ordering

Each join supports its own `Where`, `Order`, and `GroupBy`:

```go
Include: []query.Join{
    {
        From:  "comments",
        Alias: "comments",
        On:    map[string]string{"id": "post_id"},
        Many:  true,
        Where: &query.Filter{
            Eq: map[string]any{"approved": true},
        },
        Order: map[string]string{"created_at": "ASC"},
    },
},
```

---

## Aggregates

`query.Aggregate` computes aggregate functions across rows with optional grouping and joins.

```go
type Stats struct {
    Category    string  `json:"category"`
    PriceAvg    float64 `json:"price__avg"`
    PriceMax    float64 `json:"price__max"`
    PriceMin    float64 `json:"price__min"`
    TotalSum    float64 `json:"total__sum"`
    OrdersCount float64 `json:"id__count"`
}

result, err := client.Exec(ctx, &query.Aggregate{
    From:    "orders",
    Fields:  []string{"category"},          // plain SELECT columns
    Avg:     []string{"price"},             // -> COALESCE(AVG(price), 0)::float AS price__avg
    Max:     []string{"price"},             // -> COALESCE(MAX(price), 0)::float AS price__max
    Min:     []string{"price"},             // -> COALESCE(MIN(price), 0)::float AS price__min
    Sum:     []string{"total"},             // -> COALESCE(SUM(total), 0)::float AS total__sum
    Count:   []string{"id"},                // -> COALESCE(COUNT(id), 0)::float AS id__count
    GroupBy: []string{"category"},
    Order:   map[string]string{"category": "ASC"},
    Where:   &query.Filter{Eq: map[string]any{"status": "completed"}},
})

var stats []Stats
err = result.Scan(&stats)
```

`Aggregate` also supports `Include` joins with the same `Join` struct, `Limit`, `Offset`, `IncludeDeleted`, and `Log`.

When a joined table has no `Selection`, all columns from the joined table are auto-discovered and selected (same behavior as `Get` joins).

---

## Advanced Get Options

### Ordering

```go
Order: map[string]string{
    "created_at": "DESC",
    "name":       "ASC",
},
```

### Pagination (Limit & Offset)

```go
Limit:  25,
Offset: 50, // page 3
```

### Group By

```go
GroupBy: []string{"status", "role"},
```

### Distinct On

Selects only the first row from each group of `DISTINCT ON` expressions. The leftmost `ORDER BY` key should match `DistinctOn` per PostgreSQL rules.

```go
DistinctOn: []string{"user_id"},
Order:       map[string]string{"user_id": "ASC", "created_at": "DESC"},
```

### Shuffle (random order)

Produces a daily-stable pseudo-random order, useful for discovery feeds. Uses `md5(col || 'YYYY-MM-DD-HH')` as the sort key.

```go
ShuffleOn: "id", // randomised ORDER BY seeded on the current hour
```

`ShuffleOn` takes precedence over `Order`. Both cannot be used together.

### FOR UPDATE locking

Locks selected rows for the duration of the enclosing transaction, preventing concurrent updates.

```go
ForUpdate: true,
```

### Include deleted rows

Override the global soft-delete filter for a specific query. By default all queries with a `SoftDeleteColumn` configured will exclude soft-deleted rows.

```go
IncludeDeleted: pgkit.Bool(true),  // include soft-deleted rows
IncludeDeleted: pgkit.Bool(false), // force-exclude even if global default changes
IncludeDeleted: nil,               // inherit global default (default behaviour)
```

`pgkit.Bool(v bool) *bool` is a convenience helper.

### Omit columns

Omit specific columns from the result instead of listing every column to include. Useful when a table has many columns and you only want to skip a few (e.g., large JSONB blobs, sensitive fields).

**Primary table omit:**

```go
var user User
err := client.One(ctx, &query.Get{
    From:  "users",
    Omit:  []string{"email", "status"}, // select all columns except these
    Where: &query.Filter{Eq: map[string]any{"id": userID}},
}, &user)
```

**Join omit:**

```go
err := client.One(ctx, &query.Get{
    From:      "orders",
    Omit:      []string{"id", "total"},
    Include: []query.Join{
        {
            From:    "users",
            Alias:   "customer",
            Omit:    []string{"email", "status", "created_at"},
            On:      map[string]string{"customer_id": "id"},
        },
    },
}, &order)
```

`Selection` and `Omit` are mutually exclusive — providing both on the same `Get` or `Join` returns an error.

### Query logging

Log the interpolated SQL for a specific query to the configured `Logger`:

```go
Log: true,
```

---

## Type Casting

All write query types (`Insert`, `InsertMany`, `Upsert`, `Update`) and `Filter` accept a `Types map[string]string` for appending PostgreSQL type casts to parameter placeholders.

```go
&query.Insert{
    Into: "events",
    Data: map[string]any{
        "metadata": `{"key":"value"}`,
        "tags":     []string{"a", "b"},
    },
    Types: map[string]string{
        "metadata": "jsonb",
        "tags":     "text[]",
    },
}
// -> INSERT INTO ... VALUES ($1::jsonb, $2::text[])
```

The same `Types` map works on `Filter` conditions:

```go
&query.Get{
    From:  "events",
    Where: &query.Filter{Eq: map[string]any{"status": "active"}},
    Types: map[string]string{"status": "text"},
}
// -> WHERE "status" = $1::text
```

---

## Transactions

### WithTx (automatic commit/rollback)

The cleanest pattern. Commits on success, rolls back automatically if the function returns an error.

**On `DB` (creates its own client internally):**

```go
err := db.WithTx(ctx, func(tx *pgkit.Tx) error {
    id, err := tx.Insert(ctx, &query.Insert{
        Into: "orders",
        Data: map[string]any{"user_id": userID, "total": 99.99},
    })
    if err != nil {
        return err
    }
    return tx.Update(ctx, &query.Update{
        Table: "users",
        Data:  map[string]any{"last_order_id": id},
        Where: &query.Filter{Eq: map[string]any{"id": userID}},
    })
})
```

**On an existing `Client` (shares the client's lifecycle):**

```go
err := client.WithTx(ctx, func(tx *pgkit.Tx) error {
    // ...
})
```

`Tx` exposes the same methods as `Client`: `One`, `Many`, `Count`, `Insert`, `InsertMany`, `Upsert`, `Update`, `Delete`, `Exec`.

### Manual transaction control

For cases where you need explicit control:

```go
client := db.Client()
defer client.Close()

if err := client.StartTx(ctx); err != nil {
    return err
}

_, err := client.Insert(ctx, /* ... */)
if err != nil {
    _ = client.RollbackTx(ctx)
    return err
}

return client.CommitTx(ctx)
```

### Nested transactions (Savepoints)

`Tx.WithTx` creates a child transaction using a PostgreSQL `SAVEPOINT`. Rollback on the child rolls back to the savepoint without affecting the outer transaction.

```go
err := db.WithTx(ctx, func(tx *pgkit.Tx) error {
    // outer transaction work...
    _, err := tx.Insert(ctx, &query.Insert{Into: "orders", Data: orderData})
    if err != nil {
        return err
    }

    // nested transaction (uses SAVEPOINT)
    nestedErr := tx.WithTx(ctx, func(inner *pgkit.Tx) error {
        return inner.Insert(ctx, &query.Insert{Into: "audit_log", Data: logData})
    })
    if nestedErr != nil {
        // only the nested savepoint is rolled back, outer tx continues
        log.Println("audit log failed, continuing:", nestedErr)
    }

    return nil
})
```

Nesting depth is tracked automatically; savepoint names are `pgkit_sp_1`, `pgkit_sp_2`, etc.

---

## LISTEN / NOTIFY

`pgkit` provides a resilient, self-healing listener that automatically reconnects and re-subscribes on connection loss.

```go
listener, err := db.Listen(ctx, "order_created")
if err != nil {
    log.Fatal(err)
}
defer listener.Close()

for {
    select {
    case n, ok := <-listener.C():
        if !ok {
            return // listener was closed
        }
        fmt.Printf("channel=%s payload=%s\n", n.Channel, n.Payload)
    case <-ctx.Done():
        return
    }
}
```

`listener.C()` returns a `<-chan pgkit.Notification`. The internal loop:

- Blocks on `WaitForNotification` with a cancellable context.
- On connection drop, closes the old connection and reconnects with exponential backoff.
- On `Close()`, cancels the context, drains the connection, and closes the channel cleanly.

```go
type Notification struct {
    Channel string
    Payload string
}
```

---

## Raw SQL Escape Hatch

For queries that fall outside the builder's scope, you can execute raw SQL.

### Execute Raw SQL on Client/Transaction

To execute raw SQL queries that participate in client transactions and nested savepoints, use `client.Query`. It returns a raw `pgx.Rows` result:

```go
rows, err := client.Query(ctx, "SELECT id, name FROM users WHERE age > $1", 18)
if err != nil {
    return err
}
defer rows.Close()
for rows.Next() {
    // scan rows using pgx.Rows standard scanning
}
```

### Execute Raw DDL/SQL directly on the Pool

To run schema migrations or DDL statements directly on the database pool (bypassing any transaction state):

```go
tag, err := db.Exec(ctx, `
    CREATE TABLE IF NOT EXISTS sessions (
        id TEXT PRIMARY KEY,
        user_id TEXT NOT NULL,
        expires_at TIMESTAMPTZ NOT NULL
    )
`)
```

This runs directly against the `pgxpool.Pool` and bypasses the query builder entirely.

---

## ID Generation

By default, `pgkit` delegates ID generation entirely to the database (e.g., `SERIAL`, `BIGSERIAL`, `IDENTITY`, or database-level defaults). It does not inject an `"id"` column on the client side, allowing the database to assign it natively.

You can configure client-side ID generation or plug in a custom generator via the `IDGenerator` option:

### 1. Database-Side ID Generation (Default)

Rely on database-side sequences, identity columns, or defaults. No client-side values are injected:

```go
db, err := pgkit.New(ctx, dsn, pgkit.Options{
    IDGenerator: identifier.NewIgnoreGenerator(), // default: ignore client-side ID generation
})
```

### 2. Client-Side CUID2 Generation

Generate CUID2 identifiers on the client side before inserting records:

```go
db, err := pgkit.New(ctx, dsn, pgkit.Options{
    IDGenerator: identifier.NewCUID2Generator(),
})
```

### 3. Custom ID Generator

Plug in any generator by implementing the `identifier.Generator` interface:

```go
type Generator interface {
    Generate() string
}
```

Example (UUID v4):

```go
import "github.com/google/uuid"

type uuidGen struct{}
func (u uuidGen) Generate() string { return uuid.NewString() }

db, err := pgkit.New(ctx, dsn, pgkit.Options{
    IDGenerator: uuidGen{},
})
```

---

## Errors

All sentinel errors can be tested with `errors.Is`:

| Error                          | When returned                                |
| ------------------------------ | -------------------------------------------- |
| `pgkit.ErrNotFound`            | `One` finds no matching rows                 |
| `pgkit.ErrMultipleRecords`     | `One` finds more than one row                |
| `pgkit.ErrUniqueViolation`     | PostgreSQL code `23505`                      |
| `pgkit.ErrForeignKeyViolation` | PostgreSQL code `23503`                      |
| `pgkit.ErrCheckViolation`      | PostgreSQL code `23514`                      |
| `pgkit.ErrNullViolation`       | PostgreSQL code `23502`                      |
| `pgkit.ErrTxClosed`            | Operation on a committed/rolled-back `Tx`    |
| `pgkit.ErrTxAlreadyStarted`    | `StartTx` called when a tx is already active |
| `pgkit.ErrConnectionFailed`    | Initial pool connection fails                |

Query-building errors are also sentinel-based, so they can be checked the same way:

| Error                              | When returned                                                        |
| ---------------------------------- | -------------------------------------------------------------------- |
| `pgkit.ErrColumnNotFound`          | Soft delete / explicit `SetUpdatedAt` on a table missing the column; PG code `42703` |
| `pgkit.ErrTableNotFound`           | Target table missing; PG code `42P01`                                |
| `pgkit.ErrSoftDeleteNotConfigured` | `Delete{Soft: true}` with no `SoftDeleteColumn` set                  |
| `pgkit.ErrResolverRequired`        | `Omit`, or a join without `Selection`, used without a live DB handle |
| `pgkit.ErrSelectionConflict`       | Both `Selection` and `Omit` set on the same `Get` or `Join`          |
| `pgkit.ErrAllColumnsOmitted`       | `Omit` would remove every column                                     |
| `pgkit.ErrJoinConditionMissing`    | A `Join` has an empty `On` map                                       |
| `pgkit.ErrEmptyData`               | `Update` with no fields in `Data`                                    |
| `pgkit.ErrEmptyConflictOn`         | `Upsert` with no `ConflictOn`                                        |
| `pgkit.ErrEmptyValues`             | `InsertMany` with no rows                                            |
| `pgkit.ErrRowLengthMismatch`       | An `InsertMany` row is shorter than `Fields`                         |
| `pgkit.ErrIndexOutOfBounds`        | A scan index falls outside the result set                            |
| `pgkit.ErrColumnLookupFailed`      | `information_schema` introspection failed                            |
| `pgkit.ErrUnsupportedQuery`        | Unrecognised query type                                              |

Schema-related failures carry the table and column involved, retrievable with `errors.As`:

```go
if errors.Is(err, pgkit.ErrColumnNotFound) {
    var se *pgkit.SchemaError
    if errors.As(err, &se) {
        log.Printf("%s.%s has no column %q (while building %s)",
            se.Schema, se.Table, se.Column, se.Field)
    }
}
```

`MapError` wraps `*pgconn.PgError` using `%w` chaining, so both the sentinel **and** the original database error are inspectable:

```go
if errors.Is(err, pgkit.ErrUniqueViolation) {
    // high-level check
}

var pgErr *pgconn.PgError
if errors.As(err, &pgErr) {
    fmt.Println("constraint:", pgErr.ConstraintName)
}
```

`pgkit.IsPgErrorCode(err, "23505")` checks for a specific PostgreSQL error code directly.

---

## Result Scanning

`client.One` and `client.Many` scan results directly via JSON round-trip mapping. For raw `*query.Result` from `client.Exec`, use:

| Method                                      | Purpose                                                     |
| ------------------------------------------- | ----------------------------------------------------------- |
| `result.Scan(dest)`                         | Scan entire result into dest (struct or slice)              |
| `result.ScanAt(dest, index)`                | Scan row at index from a multi-row result                   |
| `result.ScanIncluded(dest, alias)`          | Scan a joined relation from a single-row result             |
| `result.ScanIncludedAt(dest, index, alias)` | Scan a joined relation at row index from a multi-row result |
| `result.LastInsertID()`                     | Get the string ID from an Insert result                     |
| `result.LastInsertIDs()`                    | Get all string IDs from an InsertMany result                |
| `result.Total`                              | Total count from a Many query (ignoring limit/offset)       |

`dest` must always be a non-nil pointer. For collections it must be a pointer to a slice.

---

## Query Types Reference

Detailed field-level documentation for all query types.

### query.Get

Fetches rows from a table with filtering, ordering, pagination, and joins.

| Field | Type | Description |
| --- | --- | --- |
| `From` | `string` | **Required.** The primary table to query (e.g. `"users"`). |
| `Selection` | `[]string` | Columns to select from the primary table. If empty/nil, selects all columns (`"table".*`). Cannot be used with `Omit`. |
| `Expressions` | `map[string]Expr` | Map of output alias → raw SQL expression (e.g. `{"plan": "metadata->>'plan'"}`). Rendered as `<expr> AS "<alias>"` for clean struct scanning. |
| `Omit` | `[]string` | Columns to omit from the primary table. All other columns are selected. Cannot be used with `Selection`. |
| `Where` | `*Filter` | WHERE clause filter. `nil` means no filter (all rows). |
| `Order` | `map[string]string` | ORDER BY clauses. Keys are column names, values are `"ASC"` or `"DESC"`. Sorted alphabetically at build time. Cannot be used with `ShuffleOn`. |
| `GroupBy` | `[]string` | GROUP BY columns from the primary table. |
| `DistinctOn` | `[]string` | DISTINCT ON expressions. Supports `"table.col"` dot notation. |
| `Limit` | `int` | Maximum number of rows to return. `0` means no limit. |
| `Offset` | `int` | Number of rows to skip. `0` means no offset. |
| `Include` | `[]Join` | JOIN definitions for related tables. |
| `Types` | `map[string]string` | Type cast overrides for WHERE parameters (e.g. `{"status": "text"}` -> `$1::text`). |
| `IncludeDeleted` | `*bool` | Override the global soft-delete filter. `nil` = inherit default, `true` = include deleted, `false` = force exclude. |
| `Log` | `bool` | If `true`, log the interpolated SQL to the configured Logger. |
| `ForUpdate` | `bool` | If `true`, appends `FOR UPDATE` to lock selected rows within the transaction. |
| `ShuffleOn` | `string` | Column name for daily-stable pseudo-random ordering via `md5(col \|\| 'YYYY-MM-DD-HH')`. Overrides `Order`. |
| `SkipCount` | `*bool` | Controls the `COUNT(*)` query in `Many()`. `nil` inherits `Options.SkipCount` (default `false`); `pgkit.Bool(true)` skips the count and reports `Total` as 0. |

**Example (full query):**

```go
client.Many(ctx, &query.Get{
    From:      "orders",
    Selection: []string{"id", "total", "status"},
    Where: &query.Filter{
        Eq:  map[string]any{"status": "completed"},
        Gte: map[string]any{"total": 100},
    },
    Order:    map[string]string{"created_at": "DESC"},
    Limit:    25,
    Offset:   0,
    Include: []query.Join{
        {
            From:      "users",
            Alias:     "customer",
            Selection: []string{"name", "email"},
            On:        map[string]string{"customer_id": "id"},
        },
    },
}, &orders)
```

### query.Join

Defines a JOIN to a related table. Used within `Get.Include` or `Aggregate.Include`.

| Field | Type | Description |
| --- | --- | --- |
| `Type` | `JoinType` | Join type: `query.LeftJoin` (default), `query.InnerJoin`, `query.RightJoin`, or `query.FullJoin`. |
| `From` | `string` | **Required.** The table to join (e.g. `"users"`). |
| `Alias` | `string` | SQL alias for the joined table. Defaults to `From` if empty. Used as the key in nested result maps. |
| `Selection` | `[]string` | Columns to select from the joined table. If empty/nil, all columns are auto-discovered from `information_schema`. Cannot be used with `Omit`. |
| `Expressions` | `map[string]Expr` | Map of output alias → raw SQL expression for the joined table (aliased as `<alias>__<key>` so it nests into the joined object). |
| `Omit` | `[]string` | Columns to omit from the joined table. All other columns are auto-discovered and selected. Cannot be used with `Selection`. |
| `Many` | `bool` | If `true`, treats the join as one-to-many: duplicate parent rows are deduplicated and child rows are aggregated into a slice. |
| `On` | `map[string]string` | **Required.** Join conditions. Keys are parent table columns (or `"table.col"` for explicit qualification), values are joined table columns. At least one condition required. |
| `Where` | `*Filter` | Join-level WHERE filter, appended to the main WHERE clause with `AND`. |
| `Types` | `map[string]string` | Type cast overrides for join-level filter parameters. |
| `Order` | `map[string]string` | Join-level ORDER BY clauses. |
| `GroupBy` | `[]string` | Join-level GROUP BY columns. |

**Example (one-to-many with filter):**

```go
Include: []query.Join{
    {
        From:  "comments",
        Alias: "comments",
        Many:  true,
        On:    map[string]string{"id": "post_id"},
        Where: &query.Filter{Eq: map[string]any{"approved": true}},
        Order: map[string]string{"created_at": "ASC"},
    },
},
```

### query.Insert

Inserts a single row.

| Field | Type | Description |
| --- | --- | --- |
| `Into` | `string` | **Required.** The target table name. |
| `Data` | `map[string]any` | **Required.** Column-value pairs to insert. Supports `query.Expr` for server-side expressions. |
| `Types` | `map[string]string` | Type cast overrides (e.g. `{"metadata": "jsonb"}`). |
| `SetUpdatedAt` | `*bool` | Override the global `AutoUpdatedAt` setting for this query. |

**Notes:**
- If `"id"` is not present in `Data`, it is auto-generated based on the configured `IDGenerator`.
- Returns the inserted row's ID as a string.

**Example:**

```go
id, err := client.Insert(ctx, &query.Insert{
    Into: "users",
    Data: map[string]any{"name": "Alice", "email": "alice@example.com"},
})
```

### query.InsertMany

Inserts multiple rows in a single round trip.

| Field | Type | Description |
| --- | --- | --- |
| `Into` | `string` | **Required.** The target table name. |
| `Fields` | `[]string` | **Required.** Column names defining the order of values in each row. |
| `Values` | `[][]any` | **Required.** Each inner slice corresponds to one row, with values matching `Fields` order. |
| `Types` | `map[string]string` | Type cast overrides. |
| `SetUpdatedAt` | `*bool` | Override the global `AutoUpdatedAt` setting. |

**Notes:**
- If `"id"` is in `Fields`, IDs are auto-generated for rows where the value is `nil` or missing.
- If `"id"` is not in `Fields`, it is appended automatically with generated IDs.
- Returns a slice of all inserted IDs.

**Example:**

```go
ids, err := client.InsertMany(ctx, &query.InsertMany{
    Into:   "tags",
    Fields: []string{"name", "color"},
    Values: [][]any{
        {"Go",     "#00ADD8"},
        {"Rust",   "#CE422B"},
        {"Python", "#3776AB"},
    },
})
```

### query.Upsert

Atomically inserts or updates via `INSERT ... ON CONFLICT DO UPDATE`.

| Field | Type | Description |
| --- | --- | --- |
| `Into` | `string` | **Required.** The target table name. |
| `ConflictOn` | `[]string` | **Required.** Column(s) that must have a unique constraint. Used as the `ON CONFLICT` target. |
| `Data` | `map[string]any` | **Required.** Column-value pairs. The `id` field and conflict columns are never overwritten on conflict. Supports `query.Expr`. |
| `Where` | `*Filter` | Conditional update filter. If set, the `DO UPDATE SET` clause includes a `WHERE` condition. |
| `Types` | `map[string]string` | Type cast overrides. |
| `SetUpdatedAt` | `*bool` | Override the global `AutoUpdatedAt` setting. |

**Notes:**
- On conflict, only non-`id`, non-conflict columns are updated.
- `Where` makes the update conditional (e.g., only update if not banned).

**Example:**

```go
id, err := client.Upsert(ctx, &query.Upsert{
    Into:       "users",
    ConflictOn: []string{"email"},
    Data: map[string]any{
        "email": "alice@example.com",
        "name":  "Alice Updated",
    },
})
```

### query.Update

Updates rows matching the filter.

| Field | Type | Description |
| --- | --- | --- |
| `Table` | `string` | **Required.** The target table name. |
| `Data` | `map[string]any` | **Required.** Column-value pairs to set. At least one field required. Supports `query.Expr`. |
| `Where` | `*Filter` | WHERE clause filter. `nil` updates all rows (use with caution). |
| `Types` | `map[string]string` | Type cast overrides. |
| `SetUpdatedAt` | `*bool` | Override the global `AutoUpdatedAt` setting. |
| `RequireMatch` | `bool` | Return `pgkit.ErrNotFound` if no rows match `Where`. Default `false`. |
| `Returning` | `[]string` | Columns to include in `RETURNING`. When empty, defaults to `RETURNING *`. |

**Notes:**
- By default (`RequireMatch: false`), updating zero rows succeeds without error. Set `RequireMatch: true` to return `pgkit.ErrNotFound` when no rows match.
- Always include a `Where` filter unless you intend to update all rows.

**Example:**

```go
err := client.Update(ctx, &query.Update{
    Table: "users",
    Data:  map[string]any{"name": "Bob"},
    Where: &query.Filter{Eq: map[string]any{"id": "abc123"}},
})
```

### query.Delete

Deletes rows matching the filter.

| Field | Type | Description |
| --- | --- | --- |
| `From` | `string` | **Required.** The target table name. |
| `Where` | `*Filter` | WHERE clause filter. `nil` deletes all rows (use with caution). |
| `Soft` | `bool` | If `true`, performs a soft delete (sets `deleted_at` column). Requires `SoftDeleteColumn` in `Options`. If `false`, performs a hard delete. |
| `IncludeDeleted` | `*bool` | Override the global soft-delete filter for the WHERE clause. |

**Notes:**
- Hard delete (`Soft: false`) permanently removes rows.
- Soft delete (`Soft: true`) sets `deleted_at` to the current timestamp.
- Always include a `Where` filter unless you intend to delete all rows.

**Example:**

```go
// Hard delete
err := client.Delete(ctx, &query.Delete{
    From:  "users",
    Where: &query.Filter{Eq: map[string]any{"id": "abc123"}},
    Soft:  false,
})

// Soft delete
err := client.Delete(ctx, &query.Delete{
    From:  "users",
    Where: &query.Filter{Eq: map[string]any{"id": "abc123"}},
    Soft:  true,
})
```

### query.Aggregate

Computes aggregate functions across rows with optional grouping and joins.

| Field | Type | Description |
| --- | --- | --- |
| `From` | `string` | **Required.** The primary table to aggregate. |
| `Fields` | `[]string` | Plain SELECT columns (typically the `GROUP BY` columns). |
| `Avg` | `[]string` | Columns to compute `COALESCE(AVG(col), 0)::float` on. Result alias: `col__avg`. |
| `Count` | `[]string` | Columns to compute `COALESCE(COUNT(col), 0)::float` on. Result alias: `col__count`. |
| `Max` | `[]string` | Columns to compute `COALESCE(MAX(col), 0)::float` on. Result alias: `col__max`. |
| `Min` | `[]string` | Columns to compute `COALESCE(MIN(col), 0)::float` on. Result alias: `col__min`. |
| `Sum` | `[]string` | Columns to compute `COALESCE(SUM(col), 0)::float` on. Result alias: `col__sum`. |
| `GroupBy` | `[]string` | GROUP BY columns. |
| `Where` | `*Filter` | WHERE clause filter. |
| `Include` | `[]Join` | JOIN definitions. When a join has no `Selection`, all columns are auto-discovered. |
| `Order` | `map[string]string` | ORDER BY clauses. |
| `Limit` | `int` | Maximum number of rows. `0` means no limit. |
| `Offset` | `int` | Number of rows to skip. |
| `Log` | `bool` | If `true`, log the interpolated SQL. |
| `IncludeDeleted` | `*bool` | Override the global soft-delete filter. |

**Notes:**
- All aggregate functions return `float64` via `COALESCE(..., 0)::float` for consistent scanning.
- Result aliases use the double-underscore convention (`col__avg`, `col__sum`, etc.) which map to JSON tags.
- When using joins without `Selection`, all joined columns are auto-selected.

**Example:**

```go
type CategoryStats struct {
    Category string  `json:"category"`
    AvgPrice float64 `json:"price__avg"`
    TotalSum float64 `json:"total__sum"`
    Count    float64 `json:"id__count"`
}

result, err := client.Exec(ctx, &query.Aggregate{
    From:    "orders",
    Fields:  []string{"category"},
    Avg:     []string{"price"},
    Sum:     []string{"total"},
    Count:   []string{"id"},
    GroupBy: []string{"category"},
    Where:   &query.Filter{Eq: map[string]any{"status": "completed"}},
})

var stats []CategoryStats
err = result.Scan(&stats)
```

### query.Filter

Builds WHERE clause conditions. All map keys are sorted alphabetically for deterministic SQL generation.

| Field | Type | Description |
| --- | --- | --- |
| `Eq` | `map[string]any` | `col = $1`. `nil` value generates `col IS NULL`. |
| `Neq` | `map[string]any` | `col != $1`. `nil` value generates `col IS NOT NULL`. |
| `Gt` | `map[string]any` | `col > $1`. |
| `Gte` | `map[string]any` | `col >= $1`. |
| `Lt` | `map[string]any` | `col < $1`. |
| `Lte` | `map[string]any` | `col <= $1`. |
| `In` | `map[string][]any` | `col IN ($1, $2, ...)`. Empty slice generates `FALSE`. |
| `NotIn` | `map[string][]any` | `col NOT IN ($1, $2, ...)`. Empty slice generates `TRUE`. |
| `Like` | `map[string]string` | `col LIKE $1` (case-sensitive). |
| `ILike` | `map[string]string` | `col ILIKE $1` (case-insensitive). |
| `Regexp` | `map[string]string` | `col ~* $1` (PostgreSQL case-insensitive regex). |
| `IsNull` | `[]string` | `col IS NULL` for each column. |
| `IsNotNull` | `[]string` | `col IS NOT NULL` for each column. |
| `Contains` | `map[string]any` | `col @> $1` (PostgreSQL containment operator). Value is marshaled to JSON. Cast is dynamic: defaults to `::jsonb` for map values; use `Types` to override (e.g. `"tags": "text[]"` for arrays). |
| `Op` | `FilterOp` | Logical operator joining conditions: `query.And` (default) or `query.Or`. |
| `Groups` | `[]FilterGroup` | Nested filter groups for arbitrarily nested AND/OR logic. Each group is wrapped in parentheses. |
| `Types` | `map[string]string` | Type cast overrides for filter parameters (e.g. `{"status": "text"}`). |

**Example (complex filter):**

```go
&query.Filter{
    Op: query.And,
    Eq: map[string]any{"organization_id": orgID},
    Groups: []query.FilterGroup{
        {
            Name: "search",
            Filter: &query.Filter{
                Op:   query.Or,
                ILike: map[string]string{"name": "%" + searchTerm + "%"},
                Like:  map[string]string{"email": "%" + searchTerm + "%"},
            },
        },
    },
}
```

---

## License

MIT © Retailancer.
