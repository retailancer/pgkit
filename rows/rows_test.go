package rows

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type stubRows struct {
	fields      []pgconn.FieldDescription
	rows        [][]any
	pos         int
	scanErr     error
	lastCount   int
	firstWasPtr bool
}

func (s *stubRows) Close()                                       {}
func (s *stubRows) Err() error                                   { return nil }
func (s *stubRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (s *stubRows) FieldDescriptions() []pgconn.FieldDescription { return s.fields }
func (s *stubRows) Conn() *pgx.Conn                              { return nil }

func (s *stubRows) Next() bool {
	if s.pos >= len(s.rows) {
		return false
	}
	s.pos++
	return true
}

func (s *stubRows) Scan(dest ...any) error {
	s.lastCount = len(dest)
	if len(dest) > 0 {
		p, ok := dest[0].(*any)
		s.firstWasPtr = ok && p != nil
	} else {
		s.firstWasPtr = false
	}
	if s.scanErr != nil {
		return s.scanErr
	}
	row := s.rows[s.pos-1]
	for i, d := range dest {
		if i >= len(row) {
			continue
		}
		if p, ok := d.(*any); ok {
			*p = row[i]
		}
	}
	return nil
}

func (s *stubRows) Values() ([]any, error) {
	row := s.rows[s.pos-1]
	out := make([]any, len(row))
	copy(out, row)
	return out, nil
}

func (s *stubRows) RawValues() [][]byte { return nil }

func fieldsOf(names ...string) []pgconn.FieldDescription {
	f := make([]pgconn.FieldDescription, len(names))
	for i, n := range names {
		f[i] = pgconn.FieldDescription{Name: n}
	}
	return f
}

func TestRowScannerScansRealValues(t *testing.T) {
	// regression test: RowScanner must hand pgx pointer destinations. Passing a
	// []any of nils spreads into variadic nil destinations, which silently scan
	// every column as NULL
	r := &stubRows{
		fields: fieldsOf("id", "email", "name"),
		rows:   [][]any{{"abc123", "a@b.c", "Alice"}},
	}

	sc := NewRowScanner(r)
	if !sc.Next() {
		t.Fatal("expected one row")
	}

	var m map[string]any
	if err := sc.Row(&m); err != nil {
		t.Fatalf("Row: %v", err)
	}

	want := map[string]any{"id": "abc123", "email": "a@b.c", "name": "Alice"}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("row = %#v, want %#v", m, want)
	}
	if !r.firstWasPtr {
		t.Error("first Scan destination was not a non-nil pointer; pgx requires pointers")
	}
	if r.lastCount != 3 {
		t.Errorf("Scan received %d destinations, want 3", r.lastCount)
	}
	if err := sc.Err(); err != nil {
		t.Errorf("Err: %v", err)
	}
}

func TestScanRowsMultipleRows(t *testing.T) {
	r := &stubRows{
		fields: fieldsOf("id", "n"),
		rows: [][]any{
			{"a", int32(1)},
			{"b", int32(2)},
		},
	}

	got, err := ScanRows(r)
	if err != nil {
		t.Fatalf("ScanRows: %v", err)
	}
	want := []map[string]any{
		{"id": "a", "n": int32(1)},
		{"id": "b", "n": int32(2)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ScanRows = %#v, want %#v", got, want)
	}
}

func TestScanRowsParsesJSONB(t *testing.T) {
	r := &stubRows{
		fields: fieldsOf("id", "metadata"),
		rows: [][]any{
			{"a", []byte(`{"status":"active"}`)},
		},
	}

	got, err := ScanRows(r)
	if err != nil {
		t.Fatalf("ScanRows: %v", err)
	}

	meta, ok := got[0]["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("metadata = %#v, want a decoded map", got[0]["metadata"])
	}
	if meta["status"] != "active" {
		t.Errorf("metadata[status] = %v, want active", meta["status"])
	}
}

func TestScanRowsPropagatesScanError(t *testing.T) {
	r := &stubRows{
		fields:  fieldsOf("id"),
		rows:    [][]any{{"a"}},
		scanErr: errStub,
	}
	if _, err := ScanRows(r); err != errStub {
		t.Errorf("ScanRows error = %v, want %v", err, errStub)
	}
}

func TestRowScannerHandlesNull(t *testing.T) {
	r := &stubRows{
		fields: fieldsOf("id", "deleted_at"),
		rows:   [][]any{{"a", nil}},
	}

	sc := NewRowScanner(r)
	sc.Next()

	var m map[string]any
	if err := sc.Row(&m); err != nil {
		t.Fatalf("Row: %v", err)
	}
	if v, ok := m["deleted_at"]; !ok || v != nil {
		t.Errorf("deleted_at = %#v, want present-and-nil", v)
	}
}

var errStub = errStubType{}

type errStubType struct{}

func (errStubType) Error() string { return "stub scan error" }

var _ pgx.Rows = (*stubRows)(nil)

func TestAggregateRowsWithoutIDAndUnhashableChildID(t *testing.T) {
	input := []map[string]any{
		{"email": "no-id-1@example.com"},
		{"email": "no-id-2@example.com"},
		{"id": "p1", "items": map[string]any{"id": []byte("c1"), "name": "one"}},
		{"id": "p1", "items": map[string]any{"id": []byte("c1"), "name": "dup"}},
		{"id": "p1", "items": map[string]any{"id": []byte("c2"), "name": "two"}},
	}

	got := AggregateRows(input, []string{"items"})
	if len(got) != 3 {
		t.Fatalf("expected 3 rows (2 without id + 1 grouped parent), got %d: %+v", len(got), got)
	}
	items, ok := got[2]["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("expected 2 deduplicated child items, got %#v", got[2]["items"])
	}
}
