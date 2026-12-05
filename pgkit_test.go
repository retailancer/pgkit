package pgkit

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/retailancer/pgkit/internal/identifier"
	"github.com/retailancer/pgkit/query"
)

func TestClientIDUniquenessWithIgnoreGenerator(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
		clients: make(map[string]*Client),
	}

	cl1 := db.Client()
	cl2 := db.Client()

	if cl1.id == "" || cl2.id == "" {
		t.Error("expected client IDs to be non-empty strings")
	}

	if cl1.id == cl2.id {
		t.Errorf("expected client IDs to be unique, got matching ID %q", cl1.id)
	}

	if err := cl1.Close(); err != nil {
		t.Errorf("unexpected error closing client 1: %v", err)
	}
	if err := cl2.Close(); err != nil {
		t.Errorf("unexpected error closing client 2: %v", err)
	}
}

func TestSkipCountIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dsn := os.Getenv("PG_DSN")
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable"
	}
	db, err := New(ctx, dsn, Options{
		IDGenerator: identifier.NewCUID2Generator(),
	})
	if err != nil {
		t.Skipf("skipping integration test, postgres offline: %v", err)
		return
	}
	defer db.Close()

	_, err = db.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS test_skip_count (
			id TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatalf("failed to create test table: %v", err)
	}
	defer func() {
		_, _ = db.Exec(ctx, "DROP TABLE test_skip_count;")
	}()

	client := db.Client()
	defer client.Close()

	_, err = client.Insert(ctx, &query.Insert{
		Into: "test_skip_count",
		Data: map[string]any{"value": "row1"},
	})
	if err != nil {
		t.Fatalf("insert failed: %v", err)
	}
	_, err = client.Insert(ctx, &query.Insert{
		Into: "test_skip_count",
		Data: map[string]any{"value": "row2"},
	})
	if err != nil {
		t.Fatalf("insert failed: %v", err)
	}

	type Row struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}

	var rowsWithSkip []Row
	totalWithSkip, err := client.Many(ctx, &query.Get{
		From:      "test_skip_count",
		SkipCount: Bool(true),
	}, &rowsWithSkip)
	if err != nil {
		t.Fatalf("Many with SkipCount failed: %v", err)
	}

	if len(rowsWithSkip) != 2 {
		t.Errorf("expected 2 rows, got %d", len(rowsWithSkip))
	}
	if totalWithSkip != 0 {
		t.Errorf("expected count to be 0 (skipped), got %d", totalWithSkip)
	}

	var rowsWithCount []Row
	totalWithCount, err := client.Many(ctx, &query.Get{
		From:      "test_skip_count",
		SkipCount: Bool(false),
	}, &rowsWithCount)
	if err != nil {
		t.Fatalf("Many with counting failed: %v", err)
	}

	if len(rowsWithCount) != 2 {
		t.Errorf("expected 2 rows, got %d", len(rowsWithCount))
	}
	if totalWithCount != 2 {
		t.Errorf("expected count to be 2, got %d", totalWithCount)
	}
}

type mockRows struct {
	fields []pgconn.FieldDescription
	data   [][]any
	idx    int
}

func (r *mockRows) Close()                                       {}
func (r *mockRows) Err() error                                   { return nil }
func (r *mockRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *mockRows) FieldDescriptions() []pgconn.FieldDescription { return r.fields }
func (r *mockRows) Next() bool {
	if r.idx < len(r.data) {
		r.idx++
		return true
	}
	return false
}
func (r *mockRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	for i := range dest {
		if ptr, ok := dest[i].(*any); ok {
			*ptr = row[i]
		}
	}
	return nil
}
func (r *mockRows) Values() ([]any, error) { return nil, nil }
func (r *mockRows) RawValues() [][]byte    { return nil }
func (r *mockRows) Conn() *pgx.Conn        { return nil }

type mockRunner struct {
	rows pgx.Rows
}

func (m *mockRunner) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return m.rows, nil
}
func (m *mockRunner) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row { return nil }
func (m *mockRunner) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func TestUpdateRequireMatch(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
	}

	ctx := context.Background()

	// No rows matched + RequireMatch: false -> succeeds with nil error.
	res, err := db.execWrite(ctx, &mockRunner{rows: &mockRows{}}, &query.Update{
		Table: "users",
		Data:  map[string]any{"name": "Alice"},
		Where: &query.Filter{Eq: map[string]any{"id": "missing"}},
	})
	if err != nil {
		t.Fatalf("expected nil error when RequireMatch is false, got %v", err)
	}
	if res.Data != nil {
		t.Errorf("expected nil result data, got %v", res.Data)
	}

	// No rows matched + RequireMatch: true -> returns ErrNotFound.
	_, err = db.execWrite(ctx, &mockRunner{rows: &mockRows{}}, &query.Update{
		Table:        "users",
		Data:         map[string]any{"name": "Alice"},
		Where:        &query.Filter{Eq: map[string]any{"id": "missing"}},
		RequireMatch: true,
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when RequireMatch is true and no rows match, got %v", err)
	}

	// Row matched + RequireMatch: true -> succeeds and returns updated row.
	matchedRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "name"}},
		data:   [][]any{{"u1", "Alice"}},
	}
	res, err = db.execWrite(ctx, &mockRunner{rows: matchedRows}, &query.Update{
		Table:        "users",
		Data:         map[string]any{"name": "Alice"},
		Where:        &query.Filter{Eq: map[string]any{"id": "u1"}},
		RequireMatch: true,
	})
	if err != nil {
		t.Fatalf("expected nil error when row matches, got %v", err)
	}
	m, ok := res.Data.(map[string]any)
	if !ok || m["id"] != "u1" {
		t.Errorf("expected updated row with id u1, got %v", res.Data)
	}
}

func TestUpsertWithStatus(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
	}

	ctx := context.Background()

	// Inserted row (_pgkit_created = true)
	createdRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}, {Name: "_pgkit_created"}},
		data:   [][]any{{"u1", "a@example.com", true}},
	}
	res, err := db.execWrite(ctx, &mockRunner{rows: createdRows}, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice"},
	})
	if err != nil {
		t.Fatalf("expected nil error on insert upsert, got %v", err)
	}
	if !res.Created || res.LastInsertID() != "u1" {
		t.Errorf("expected Created=true and ID=u1, got Created=%v ID=%q", res.Created, res.LastInsertID())
	}
	if m, ok := res.Data.(map[string]any); ok {
		if _, exists := m["_pgkit_created"]; exists {
			t.Errorf("expected _pgkit_created to be stripped from Result.Data")
		}
	}

	// Updated row (_pgkit_created = false)
	updatedRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}, {Name: "_pgkit_created"}},
		data:   [][]any{{"u1", "a@example.com", false}},
	}
	res, err = db.execWrite(ctx, &mockRunner{rows: updatedRows}, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice2"},
	})
	if err != nil {
		t.Fatalf("expected nil error on update upsert, got %v", err)
	}
	if res.Created || res.LastInsertID() != "u1" {
		t.Errorf("expected Created=false and ID=u1, got Created=%v ID=%q", res.Created, res.LastInsertID())
	}

	// Skipped row (conditional Where false -> 0 rows returned)
	res, err = db.execWrite(ctx, &mockRunner{rows: &mockRows{}}, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice3"},
		Where:      &query.Filter{Neq: map[string]any{"status": "banned"}},
	})
	if err != nil {
		t.Fatalf("expected nil error on skipped upsert, got %v", err)
	}
	if res.Created || res.LastInsertID() != "" {
		t.Errorf("expected Created=false and empty ID, got Created=%v ID=%q", res.Created, res.LastInsertID())
	}
}
