package builder

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/retailancer/pgkit/internal/sqlutil"
	"github.com/retailancer/pgkit/query"
)

func TestBuildInsertDeterministic(t *testing.T) {
	q := &query.Insert{
		Into: "users",
		Data: map[string]any{
			"email": "test@example.com",
			"name":  "Test User",
			"age":   30,
		},
		Types: map[string]string{
			"age": "integer",
		},
	}

	var expectedSQL string
	for i := 0; i < 20; i++ {
		pt := &ParamTracker{}
		sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
		if err != nil {
			t.Fatalf("failed to build SQL: %v", err)
		}

		if expectedSQL == "" {
			expectedSQL = sqlStr
			expectedPattern := `INSERT INTO "public"."users" ("age", "email", "name") VALUES ($1::integer, $2, $3) RETURNING *`
			if sqlStr != expectedPattern {
				t.Errorf("unexpected SQL string: got %q, want %q", sqlStr, expectedPattern)
			}
			if len(pt.Params) != 3 {
				t.Errorf("unexpected parameters length: got %d, want 3", len(pt.Params))
			}
		} else if sqlStr != expectedSQL {
			t.Errorf("non-deterministic SQL generated at iteration %d:\nrun 1: %s\nrun 2: %s", i, expectedSQL, sqlStr)
		}
	}
}

func TestBuildGetWithJoins(t *testing.T) {
	q := &query.Get{
		From:      "orders",
		Selection: []string{"id", "total"},
		Where: &query.Filter{
			Eq: map[string]any{"status": "pending"},
		},
		Include: []query.Join{
			{
				From:  "users",
				Alias: "customer",
				On: map[string]string{
					"customer_id": "id",
				},
				Selection: []string{"name", "email"},
			},
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, nil)
	if err != nil {
		t.Fatalf("failed to build SELECT: %v", err)
	}

	expectedSQL := `SELECT "orders"."id", "orders"."total", "customer"."name" AS "customer__name", "customer"."email" AS "customer__email" FROM "public"."orders" LEFT JOIN "public"."users" AS "customer" ON "orders"."customer_id" = "customer"."id" WHERE "public"."orders"."deleted_at" IS NULL AND ("orders"."status" = $1)`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildGetWithInnerJoin(t *testing.T) {
	q := &query.Get{
		From:      "orders",
		Selection: []string{"id", "total"},
		Include: []query.Join{
			{
				Type:  query.InnerJoin,
				From:  "users",
				Alias: "customer",
				On: map[string]string{
					"customer_id": "id",
				},
				Selection: []string{"name"},
			},
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build SELECT: %v", err)
	}

	expectedSQL := `SELECT "orders"."id", "orders"."total", "customer"."name" AS "customer__name" FROM "public"."orders" INNER JOIN "public"."users" AS "customer" ON "orders"."customer_id" = "customer"."id"`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildUpsert(t *testing.T) {
	q := &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"id":    "123",
			"email": "test@example.com",
			"name":  "Alice",
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build UPSERT: %v", err)
	}

	expectedSQL := `INSERT INTO "public"."users" ("email", "id", "name") VALUES ($1, $2, $3) ON CONFLICT ("email") DO UPDATE SET "name" = EXCLUDED."name" RETURNING *, (xmax = 0) AS _pgkit_created`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildUpsertWithWhere(t *testing.T) {
	q := &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"id":    "123",
			"email": "test@example.com",
			"name":  "Alice",
		},
		Where: &query.Filter{
			Neq: map[string]any{"status": "banned"},
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build UPSERT: %v", err)
	}

	expectedSQL := `INSERT INTO "public"."users" ("email", "id", "name") VALUES ($1, $2, $3) ON CONFLICT ("email") DO UPDATE SET "name" = EXCLUDED."name" WHERE "users"."status" != $4 RETURNING *, (xmax = 0) AS _pgkit_created`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestSqlutilInterpolate(t *testing.T) {
	queryStr := "SELECT * FROM users WHERE email = $1 AND age = $2"
	params := []any{"bob@example.com", 25}
	interpolated := sqlutil.Interpolate(queryStr, params)

	expected := "SELECT * FROM users WHERE email = 'bob@example.com' AND age = 25"
	if interpolated != expected {
		t.Errorf("unexpected interpolation result: got %q, want %q", interpolated, expected)
	}
}

func TestBuildDeleteHardNoSoftFilter(t *testing.T) {
	q := &query.Delete{
		From: "users",
		Where: &query.Filter{
			Eq: map[string]any{"id": "123"},
		},
		Soft: false,
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, nil)
	if err != nil {
		t.Fatalf("failed to build delete: %v", err)
	}

	expected := `DELETE FROM "public"."users" WHERE "users"."id" = $1 RETURNING *`
	if sqlStr != expected {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expected)
	}
}

func TestBuildUpdateEmptyDataError(t *testing.T) {
	q := &query.Update{
		Table: "users",
		Data:  nil,
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err == nil {
		t.Error("expected error for update with empty data map, got nil")
	}
}

func TestBuildGetEmptyJoinOnConditionError(t *testing.T) {
	q := &query.Get{
		From: "orders",
		Include: []query.Join{
			{
				From: "users",
				On:   nil,
			},
		},
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err == nil {
		t.Error("expected error for join with empty On map, got nil")
	}
}

func TestBuildAggregate(t *testing.T) {
	q := &query.Aggregate{
		From:    "orders",
		Fields:  []string{"category"},
		GroupBy: []string{"category"},
		Sum:     []string{"total"},
		Avg:     []string{"total"},
		Include: []query.Join{
			{
				From:      "users",
				Alias:     "customer",
				Selection: []string{"name"},
				On:        map[string]string{"customer_id": "id"},
			},
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, nil)
	if err != nil {
		t.Fatalf("failed to build aggregate query: %v", err)
	}

	expected := `SELECT "orders"."category", COALESCE(AVG("orders"."total"), 0)::float AS "total__avg", COALESCE(SUM("orders"."total"), 0)::float AS "total__sum", "customer"."name" AS "customer__name" FROM "public"."orders" LEFT JOIN "public"."users" AS "customer" ON "orders"."customer_id" = "customer"."id" WHERE "public"."orders"."deleted_at" IS NULL GROUP BY "orders"."category"`
	if sqlStr != expected {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expected)
	}
}

func TestBuildGetJoinWithResolver(t *testing.T) {
	q := &query.Get{
		From:      "orders",
		Selection: []string{"id", "total"},
		Include: []query.Join{
			{
				From:  "users",
				Alias: "customer",
				On: map[string]string{
					"customer_id": "id",
				},
			},
		},
	}

	resolver := func(_ context.Context, table string) ([]string, error) {
		if table == "users" {
			return []string{"id", "name", "email"}, nil
		}
		return nil, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, resolver)
	if err != nil {
		t.Fatalf("failed to build SELECT: %v", err)
	}

	expectedSQL := `SELECT "orders"."id", "orders"."total", "customer"."id" AS "customer__id", "customer"."name" AS "customer__name", "customer"."email" AS "customer__email" FROM "public"."orders" LEFT JOIN "public"."users" AS "customer" ON "orders"."customer_id" = "customer"."id"`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildGetJoinWithNilResolverFallsBackToID(t *testing.T) {
	q := &query.Get{
		From:      "orders",
		Selection: []string{"id"},
		Include: []query.Join{
			{
				From:  "users",
				Alias: "customer",
				On: map[string]string{
					"customer_id": "id",
				},
			},
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build SELECT: %v", err)
	}

	expectedSQL := `SELECT "orders"."id", "customer"."id" AS "customer__id" FROM "public"."orders" LEFT JOIN "public"."users" AS "customer" ON "orders"."customer_id" = "customer"."id"`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildGetWithOmit(t *testing.T) {
	q := &query.Get{
		From:  "users",
		Omit:  []string{"email", "status"},
		Where: &query.Filter{Eq: map[string]any{"id": "abc"}},
	}

	resolver := func(_ context.Context, table string) ([]string, error) {
		if table == "users" {
			return []string{"id", "name", "email", "status", "created_at"}, nil
		}
		return nil, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, resolver)
	if err != nil {
		t.Fatalf("failed to build SELECT: %v", err)
	}

	expectedSQL := `SELECT "users"."id", "users"."name", "users"."created_at" FROM "public"."users" WHERE ("users"."id" = $1)`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildGetWithJoinOmit(t *testing.T) {
	q := &query.Get{
		From:      "orders",
		Selection: []string{"id", "total"},
		Include: []query.Join{
			{
				From:  "users",
				Alias: "customer",
				Omit:  []string{"email", "status"},
				On:    map[string]string{"customer_id": "id"},
			},
		},
	}

	resolver := func(_ context.Context, table string) ([]string, error) {
		if table == "users" {
			return []string{"id", "name", "email", "status", "created_at"}, nil
		}
		return nil, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, resolver)
	if err != nil {
		t.Fatalf("failed to build SELECT: %v", err)
	}

	expectedSQL := `SELECT "orders"."id", "orders"."total", "customer"."id" AS "customer__id", "customer"."name" AS "customer__name", "customer"."created_at" AS "customer__created_at" FROM "public"."orders" LEFT JOIN "public"."users" AS "customer" ON "orders"."customer_id" = "customer"."id"`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildGetWithOmitAndSelectionError(t *testing.T) {
	q := &query.Get{
		From:      "users",
		Selection: []string{"id"},
		Omit:      []string{"email"},
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err == nil {
		t.Error("expected error for Get with both Selection and Omit, got nil")
	}
}

func TestBuildGetWithJoinOmitAndSelectionError(t *testing.T) {
	q := &query.Get{
		From: "orders",
		Include: []query.Join{
			{
				From:      "users",
				Alias:     "customer",
				Selection: []string{"name"},
				Omit:      []string{"email"},
				On:        map[string]string{"customer_id": "id"},
			},
		},
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err == nil {
		t.Error("expected error for Join with both Selection and Omit, got nil")
	}
}

func TestBuildGetWithOmitNilResolverError(t *testing.T) {
	q := &query.Get{
		From: "users",
		Omit: []string{"email"},
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err == nil {
		t.Error("expected error for Omit with nil resolver, got nil")
	}
}

func TestBuildExpr(t *testing.T) {
	uq := &query.Update{
		Table: "users",
		Data: map[string]any{
			"attempts": query.Expr("attempts + 1"),
			"name":     "Bob",
		},
		Where: &query.Filter{Eq: map[string]any{"id": "123"}},
	}
	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), uq, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build update: %v", err)
	}
	expectedUpdate := `UPDATE "public"."users" SET "attempts" = attempts + 1, "name" = $1 WHERE "users"."id" = $2 RETURNING *`
	if sqlStr != expectedUpdate {
		t.Errorf("unexpected SQL for update: got %q, want %q", sqlStr, expectedUpdate)
	}
	if len(pt.Params) != 2 {
		t.Errorf("unexpected parameters count: got %d, want 2", len(pt.Params))
	}

	iq := &query.Insert{
		Into: "users",
		Data: map[string]any{
			"created_at": query.Expr("NOW()"),
			"name":       "Alice",
		},
	}
	pt = &ParamTracker{}
	sqlStr, err = Build(context.Background(), iq, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build insert: %v", err)
	}
	expectedInsert := `INSERT INTO "public"."users" ("created_at", "name") VALUES (NOW(), $1) RETURNING *`
	if sqlStr != expectedInsert {
		t.Errorf("unexpected SQL for insert: got %q, want %q", sqlStr, expectedInsert)
	}

	usq := &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"email":    "test@example.com",
			"attempts": query.Expr("attempts + 1"),
		},
	}
	pt = &ParamTracker{}
	sqlStr, err = Build(context.Background(), usq, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build upsert: %v", err)
	}
	expectedUpsert := `INSERT INTO "public"."users" ("attempts", "email") VALUES (attempts + 1, $1) ON CONFLICT ("email") DO UPDATE SET "attempts" = EXCLUDED."attempts" RETURNING *, (xmax = 0) AS _pgkit_created`
	if sqlStr != expectedUpsert {
		t.Errorf("unexpected SQL for upsert: got %q, want %q", sqlStr, expectedUpsert)
	}
}

func TestBuildGetSoftDeleteSkippedWhenColumnAbsent(t *testing.T) {
	q := &query.Get{From: "audit_log"}

	resolver := func(_ context.Context, table string) ([]string, error) {
		// audit_log has no deleted_at column
		return []string{"id", "action", "created_at"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := `SELECT "audit_log".* FROM "public"."audit_log"`
	if sqlStr != expected {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, expected)
	}
}

func TestBuildGetSoftDeleteAppliedWhenColumnPresent(t *testing.T) {
	q := &query.Get{From: "users"}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "name", "deleted_at"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := `SELECT "users".* FROM "public"."users" WHERE "public"."users"."deleted_at" IS NULL`
	if sqlStr != expected {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, expected)
	}
}

func TestBuildGetSoftDeleteAppliedWithNilResolver(t *testing.T) {
	q := &query.Get{From: "users"}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := `SELECT "users".* FROM "public"."users" WHERE "public"."users"."deleted_at" IS NULL`
	if sqlStr != expected {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, expected)
	}
}

func TestBuildAggregateSoftDeleteSkippedWhenColumnAbsent(t *testing.T) {
	q := &query.Aggregate{From: "audit_log", Count: []string{"id"}}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "action"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := `SELECT COALESCE(COUNT("audit_log"."id"), 0)::float AS "id__count" FROM "public"."audit_log"`
	if sqlStr != expected {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, expected)
	}
}

func TestBuildSoftDeleteErrorsWhenColumnAbsent(t *testing.T) {
	q := &query.Delete{From: "audit_log", Soft: true}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "action"}, nil
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "deleted_at", false, resolver)
	if err == nil {
		t.Fatal("expected error when soft deleting a table without the soft-delete column")
	}
	if !errors.Is(err, query.ErrColumnNotFound) {
		t.Errorf("expected ErrColumnNotFound, got %v", err)
	}

	var se *query.SchemaError
	if !errors.As(err, &se) {
		t.Fatalf("expected *query.SchemaError, got %T", err)
	}
	if se.Table != "audit_log" || se.Column != "deleted_at" {
		t.Errorf("unexpected SchemaError context: table=%q column=%q", se.Table, se.Column)
	}
}

func TestBuildSoftDeleteSucceedsWhenColumnPresent(t *testing.T) {
	q := &query.Delete{From: "users", Soft: true}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "deleted_at"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "deleted_at", false, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(sqlStr, `UPDATE "public"."users" SET "deleted_at" = $1`) {
		t.Errorf("unexpected SQL: %s", sqlStr)
	}
}

func TestBuildSoftDeleteNotConfigured(t *testing.T) {
	q := &query.Delete{From: "users", Soft: true}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if !errors.Is(err, query.ErrSoftDeleteNotConfigured) {
		t.Errorf("expected ErrSoftDeleteNotConfigured, got %v", err)
	}
}

func TestBuildInsertSkipsUpdatedAtWhenColumnAbsent(t *testing.T) {
	q := &query.Insert{Into: "events", Data: map[string]any{"name": "signup"}}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "name"}, nil // no updated_at
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", true, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if strings.Contains(sqlStr, "updated_at") {
		t.Errorf("expected updated_at to be skipped, got: %s", sqlStr)
	}
}

func TestBuildInsertAppliesUpdatedAtWhenColumnPresent(t *testing.T) {
	q := &query.Insert{Into: "events", Data: map[string]any{"name": "signup"}}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "name", "updated_at"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", true, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(sqlStr, `"updated_at"`) {
		t.Errorf("expected updated_at to be applied, got: %s", sqlStr)
	}
}

func TestBuildInsertExplicitUpdatedAtErrorsWhenColumnAbsent(t *testing.T) {
	yes := true
	q := &query.Insert{
		Into:         "events",
		Data:         map[string]any{"name": "signup"},
		SetUpdatedAt: &yes,
	}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "name"}, nil // no updated_at
	}

	pt := &ParamTracker{}
	_, err := Build(context.Background(), q, pt, "public", "", false, resolver)
	if !errors.Is(err, query.ErrColumnNotFound) {
		t.Errorf("expected ErrColumnNotFound, got %v", err)
	}
}

func TestBuildUpdateSkipsUpdatedAtWhenColumnAbsent(t *testing.T) {
	q := &query.Update{Table: "events", Data: map[string]any{"name": "x"}}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "name"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", true, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(sqlStr, "updated_at") {
		t.Errorf("expected updated_at to be skipped, got: %s", sqlStr)
	}
}

func TestBuildUpsertSkipsUpdatedAtWhenColumnAbsent(t *testing.T) {
	q := &query.Upsert{
		Into:       "events",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@b.c"},
	}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "email"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", true, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(sqlStr, "updated_at") {
		t.Errorf("expected updated_at to be skipped, got: %s", sqlStr)
	}
}

func TestBuildInsertManySkipsUpdatedAtWhenColumnAbsent(t *testing.T) {
	q := &query.InsertMany{
		Into:   "events",
		Fields: []string{"name"},
		Values: [][]any{{"a"}, {"b"}},
	}

	resolver := func(_ context.Context, table string) ([]string, error) {
		return []string{"id", "name"}, nil
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", true, resolver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(sqlStr, "updated_at") {
		t.Errorf("expected updated_at to be skipped, got: %s", sqlStr)
	}
}

func TestTypedErrorsAreCheckable(t *testing.T) {
	cases := []struct {
		name string
		run  func() error
		want error
	}{
		{
			name: "selection conflict",
			run: func() error {
				_, err := Build(context.Background(),
					&query.Get{From: "users", Selection: []string{"id"}, Omit: []string{"email"}},
					&ParamTracker{}, "public", "", false, nil)
				return err
			},
			want: query.ErrSelectionConflict,
		},
		{
			name: "empty join On",
			run: func() error {
				_, err := Build(context.Background(),
					&query.Get{From: "orders", Include: []query.Join{{From: "users"}}},
					&ParamTracker{}, "public", "", false, nil)
				return err
			},
			want: query.ErrJoinConditionMissing,
		},
		{
			name: "empty update data",
			run: func() error {
				_, err := Build(context.Background(),
					&query.Update{Table: "users"},
					&ParamTracker{}, "public", "", false, nil)
				return err
			},
			want: query.ErrEmptyData,
		},
		{
			name: "empty conflict on",
			run: func() error {
				_, err := Build(context.Background(),
					&query.Upsert{Into: "users", Data: map[string]any{"a": 1}},
					&ParamTracker{}, "public", "", false, nil)
				return err
			},
			want: query.ErrEmptyConflictOn,
		},
		{
			name: "resolver required",
			run: func() error {
				_, err := Build(context.Background(),
					&query.Get{From: "users", Omit: []string{"email"}},
					&ParamTracker{}, "public", "", false, nil)
				return err
			},
			want: query.ErrResolverRequired,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("errors.Is(err, %v) = false; err = %v", tc.want, err)
			}
		})
	}
}

func TestBuildUpdateWithReturning(t *testing.T) {
	q := &query.Update{
		Table: "sm_pitch_attachment",
		Data:  map[string]any{"message_id": "msg1"},
		Where: &query.Filter{
			Eq:     map[string]any{"pitch_id": "pitch1"},
			IsNull: []string{"message_id"},
		},
		Returning: []string{"attachment_id", "message_id"},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build UPDATE with Returning: %v", err)
	}

	expectedSQL := `UPDATE "public"."sm_pitch_attachment" SET "message_id" = $1 WHERE "sm_pitch_attachment"."pitch_id" = $2 AND "sm_pitch_attachment"."message_id" IS NULL RETURNING "attachment_id", "message_id"`
	if sqlStr != expectedSQL {
		t.Errorf("unexpected SQL output:\ngot:  %s\nwant: %s", sqlStr, expectedSQL)
	}
}

func TestBuildInsertUpsertDeleteWithReturning(t *testing.T) {
	pt := &ParamTracker{}
	insSQL, err := Build(context.Background(), &query.Insert{
		Into:      "users",
		Data:      map[string]any{"email": "a@example.com"},
		Returning: []string{"id", "email"},
	}, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build INSERT with Returning: %v", err)
	}
	wantIns := `INSERT INTO "public"."users" ("email") VALUES ($1) RETURNING "id", "email"`
	if insSQL != wantIns {
		t.Errorf("unexpected INSERT SQL:\ngot:  %s\nwant: %s", insSQL, wantIns)
	}

	pt = &ParamTracker{}
	upsSQL, err := Build(context.Background(), &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data:       map[string]any{"email": "a@example.com", "name": "Alice"},
		Returning:  []string{"id", "name"},
	}, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build UPSERT with Returning: %v", err)
	}
	wantUps := `INSERT INTO "public"."users" ("email", "name") VALUES ($1, $2) ON CONFLICT ("email") DO UPDATE SET "name" = EXCLUDED."name" RETURNING "id", "name", (xmax = 0) AS _pgkit_created`
	if upsSQL != wantUps {
		t.Errorf("unexpected UPSERT SQL:\ngot:  %s\nwant: %s", upsSQL, wantUps)
	}

	pt = &ParamTracker{}
	delSQL, err := Build(context.Background(), &query.Delete{
		From:      "users",
		Where:     &query.Filter{Eq: map[string]any{"id": "u1"}},
		Returning: []string{"id"},
	}, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("failed to build DELETE with Returning: %v", err)
	}
	wantDel := `DELETE FROM "public"."users" WHERE "users"."id" = $1 RETURNING "id"`
	if delSQL != wantDel {
		t.Errorf("unexpected DELETE SQL:\ngot:  %s\nwant: %s", delSQL, wantDel)
	}
}

func TestBuildUpsertDoNothingWhenOnlyConflictCols(t *testing.T) {
	q := &query.Upsert{
		Into:       "memberships",
		ConflictOn: []string{"user_id", "org_id"},
		Data: map[string]any{
			"id":      "m1",
			"user_id": "u1",
			"org_id":  "o1",
		},
	}

	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), q, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `INSERT INTO "public"."memberships" ("id", "org_id", "user_id") VALUES ($1, $2, $3) ON CONFLICT ("user_id", "org_id") DO NOTHING RETURNING *, (xmax = 0) AS _pgkit_created`
	if sqlStr != want {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, want)
	}
}

func TestBuildGetValidationErrors(t *testing.T) {
	pt := &ParamTracker{}
	_, err := Build(context.Background(), &query.Get{
		From:  "users",
		Order: map[string]string{"name": "ASC; DROP TABLE users"},
	}, pt, "public", "", false, nil)
	if err == nil {
		t.Fatal("expected error for invalid order direction")
	}

	_, err = Build(context.Background(), &query.Get{
		From: "users",
		Include: []query.Join{
			{
				Type: query.JoinType("CROSS; --"),
				From: "orders",
				On:   map[string]string{"id": "user_id"},
			},
		},
	}, pt, "public", "", false, nil)
	if err == nil {
		t.Fatal("expected error for invalid join type")
	}
}

func TestSqlutilInterpolateTenPlusParams(t *testing.T) {
	got := sqlutil.Interpolate("SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11", []any{
		1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11,
	})
	want := "SELECT 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11"
	if got != want {
		t.Errorf("Interpolate got %q, want %q", got, want)
	}
}

func TestBuildGetWithExpressions(t *testing.T) {
	pt := &ParamTracker{}
	sqlStr, err := Build(context.Background(), &query.Get{
		From:      "users",
		Selection: []string{"id", "email"},
		Expressions: map[string]query.Expr{
			"plan":     "metadata->>'plan'",
			"nickname": "COALESCE(nickname, 'Anonymous')",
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
	}, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := `SELECT "users"."id", "users"."email", COALESCE(nickname, 'Anonymous') AS "nickname", metadata->>'plan' AS "plan", "org"."id" AS "org__id", org.settings->>'tier' AS "org__tier" FROM "public"."users" LEFT JOIN "public"."orgs" AS "org" ON "users"."org_id" = "org"."id"`
	if sqlStr != want {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, want)
	}

	// Empty Selection with Expressions still selects table.* plus expressions.
	pt = &ParamTracker{}
	sqlStr, err = Build(context.Background(), &query.Get{
		From: "users",
		Expressions: map[string]query.Expr{
			"plan": "metadata->>'plan'",
		},
	}, pt, "public", "", false, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantAll := `SELECT "users".*, metadata->>'plan' AS "plan" FROM "public"."users"`
	if sqlStr != wantAll {
		t.Errorf("unexpected SQL:\ngot:  %s\nwant: %s", sqlStr, wantAll)
	}
}
