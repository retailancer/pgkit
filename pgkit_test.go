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

func TestUpdateReturningAndOptionalDest(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
	}

	ctx := context.Background()

	type Attachment struct {
		AttachmentID string `json:"attachment_id"`
	}

	// Multiple rows returned with Returning option.
	multiRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "attachment_id"}},
		data:   [][]any{{"att1"}, {"att2"}},
	}
	var updated []Attachment
	err := db.execUpdate(ctx, &mockRunner{rows: multiRows}, &query.Update{
		Table: "sm_pitch_attachment",
		Data:  map[string]any{"message_id": "msg1"},
		Where: &query.Filter{
			Eq:     map[string]any{"pitch_id": "pitch1"},
			IsNull: []string{"message_id"},
		},
		Returning: []string{"attachment_id"},
	}, Returning(&updated), nil)
	if err != nil {
		t.Fatalf("expected nil error on update returning, got %v", err)
	}
	if len(updated) != 2 || updated[0].AttachmentID != "att1" || updated[1].AttachmentID != "att2" {
		t.Errorf("expected [att1 att2], got %+v", updated)
	}

	// Returning option without q.Returning still scans all returned rows.
	allRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "attachment_id"}},
		data:   [][]any{{"att3"}, {"att4"}},
	}
	var allUpdated []Attachment
	err = db.execUpdate(ctx, &mockRunner{rows: allRows}, &query.Update{
		Table: "sm_pitch_attachment",
		Data:  map[string]any{"message_id": "msg2"},
	}, Returning(&allUpdated))
	if err != nil {
		t.Fatalf("expected nil error on update with dest and no Returning, got %v", err)
	}
	if len(allUpdated) != 2 || allUpdated[0].AttachmentID != "att3" || allUpdated[1].AttachmentID != "att4" {
		t.Errorf("expected [att3 att4], got %+v", allUpdated)
	}

	// RequireMatch: true + 0 rows + Returning -> returns ErrNotFound.
	var empty []Attachment
	err = db.execUpdate(ctx, &mockRunner{rows: &mockRows{}}, &query.Update{
		Table:        "sm_pitch_attachment",
		Data:         map[string]any{"message_id": "msg3"},
		Returning:    []string{"attachment_id"},
		RequireMatch: true,
	}, Returning(&empty))
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestUpsertOptionalStatus(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
	}

	ctx := context.Background()

	// Inserted row with Status option (and nil option ignored).
	createdRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}, {Name: "_pgkit_created"}},
		data:   [][]any{{"u1", "a@example.com", true}},
	}
	var status WriteStatus
	id, err := db.execUpsert(ctx, &mockRunner{rows: createdRows}, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice"},
	}, Status(&status), nil)
	if err != nil {
		t.Fatalf("expected nil error on upsert insert, got %v", err)
	}
	if id != "u1" || !status.Created {
		t.Errorf("expected id=u1 status={u1 true}, got id=%q status=%+v", id, status)
	}

	// Updated row with Status option.
	updatedRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}, {Name: "_pgkit_created"}},
		data:   [][]any{{"u1", "a@example.com", false}},
	}
	id, err = db.execUpsert(ctx, &mockRunner{rows: updatedRows}, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice2"},
	}, Status(&status))
	if err != nil {
		t.Fatalf("expected nil error on upsert update, got %v", err)
	}
	if id != "u1" || status.Created {
		t.Errorf("expected id=u1 status={u1 false}, got id=%q status=%+v", id, status)
	}
}

func TestInsertUpsertDeleteReturning(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
	}

	ctx := context.Background()

	type UserRow struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}

	// Insert with Returning
	insRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}},
		data:   [][]any{{"u1", "a@example.com"}},
	}
	var inserted []UserRow
	id, err := db.execInsert(ctx, &mockRunner{rows: insRows}, &query.Insert{
		Into:      "users",
		Data:      map[string]any{"email": "a@example.com"},
		Returning: []string{"id", "email"},
	}, Returning(&inserted))
	if err != nil {
		t.Fatalf("execInsert failed: %v", err)
	}
	if id != "u1" || len(inserted) != 1 || inserted[0].Email != "a@example.com" {
		t.Errorf("unexpected insert result: id=%q rows=%+v", id, inserted)
	}

	// Upsert with both Status and Returning
	upsRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}, {Name: "_pgkit_created"}},
		data:   [][]any{{"u1", "a@example.com", true}},
	}
	var upserted []UserRow
	var status WriteStatus
	id, err = db.execUpsert(ctx, &mockRunner{rows: upsRows}, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice"},
		Returning:  []string{"id", "email"},
	}, Status(&status), Returning(&upserted))
	if err != nil {
		t.Fatalf("execUpsert failed: %v", err)
	}
	if id != "u1" || !status.Created || len(upserted) != 1 || upserted[0].ID != "u1" {
		t.Errorf("unexpected upsert result: id=%q status=%+v rows=%+v", id, status, upserted)
	}

	// Delete with Returning
	delRows := &mockRows{
		fields: []pgconn.FieldDescription{{Name: "id"}, {Name: "email"}},
		data:   [][]any{{"u1", "a@example.com"}, {"u2", "b@example.com"}},
	}
	var deleted []UserRow
	err = db.execDelete(ctx, &mockRunner{rows: delRows}, &query.Delete{
		From:      "users",
		Returning: []string{"id", "email"},
	}, Returning(&deleted))
	if err != nil {
		t.Fatalf("execDelete failed: %v", err)
	}
	if len(deleted) != 2 || deleted[1].ID != "u2" {
		t.Errorf("unexpected delete rows: %+v", deleted)
	}
}

func TestExecWriteDoesNotMutateCallerData(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewCUID2Generator(),
		},
	}

	ctx := context.Background()
	data := map[string]any{"email": "a@example.com"}
	q := &query.Insert{
		Into: "users",
		Data: data,
	}

	_, err := db.execInsert(ctx, &mockRunner{rows: &mockRows{}}, q)
	if err != nil {
		t.Fatalf("execInsert failed: %v", err)
	}
	if _, exists := data["id"]; exists {
		t.Errorf("expected caller's Data map not to be mutated with generated id, got %+v", data)
	}

	fields := []string{"email"}
	values := [][]any{{"a@example.com"}}
	mq := &query.InsertMany{
		Into:   "users",
		Fields: fields,
		Values: values,
	}
	_, err = db.execWrite(ctx, &mockRunner{rows: &mockRows{}}, mq)
	if err != nil {
		t.Fatalf("execWrite InsertMany failed: %v", err)
	}
	if len(mq.Fields) != 1 || len(mq.Values[0]) != 1 {
		t.Errorf("expected caller's InsertMany Fields/Values not to be mutated, got fields=%v values=%v", mq.Fields, mq.Values)
	}
}

func TestGetWithExpressionsScansIntoStruct(t *testing.T) {
	db := &DB{
		opts: Options{
			IDGenerator: identifier.NewIgnoreGenerator(),
		},
	}

	rows := &mockRows{
		fields: []pgconn.FieldDescription{
			{Name: "id"},
			{Name: "plan"},
			{Name: "org__tier"},
		},
		data: [][]any{
			{"u1", "pro", "enterprise"},
		},
	}

	res, err := db.execGet(context.Background(), &mockRunner{rows: rows}, &query.Get{
		From:      "users",
		Selection: []string{"id"},
		Expressions: map[string]query.Expr{
			"plan": "metadata->>'plan'",
		},
		Include: []query.Join{
			{
				From:      "orgs",
				Alias:     "org",
				Selection: []string{"id"},
				Expressions: map[string]query.Expr{
					"tier": "org.settings->>'tier'",
				},
				On: map[string]string{"org_id": "id"},
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("execGet failed: %v", err)
	}

	var out struct {
		ID   string `json:"id"`
		Plan string `json:"plan"`
		Org  struct {
			Tier string `json:"tier"`
		} `json:"org"`
	}
	if err := res.Scan(&out); err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if out.ID != "u1" || out.Plan != "pro" || out.Org.Tier != "enterprise" {
		t.Errorf("unexpected scanned struct: %+v", out)
	}
}
