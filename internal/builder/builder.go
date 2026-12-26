package builder

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/retailancer/pgkit/internal/sqlutil"
	"github.com/retailancer/pgkit/query"
)

// ColumnResolver resolves column names for a table. Used when a Join has no Selection
// to automatically select all columns from the joined table.
type ColumnResolver func(ctx context.Context, table string) ([]string, error)

// ParamTracker tracks the query parameters to bind placeholders ($1, $2, etc.) deterministically.
type ParamTracker struct {
	Params []any
}

func (pt *ParamTracker) Next(v any) string {
	pt.Params = append(pt.Params, v)
	return fmt.Sprintf("$%d", len(pt.Params))
}

func Build(
	ctx context.Context,
	q query.Query,
	pt *ParamTracker,
	searchPath string,
	softDeleteCol string,
	autoUpdatedAt bool,
	resolveColumns ColumnResolver,
) (string, error) {
	switch queryObj := q.(type) {
	case *query.Get:
		return buildGet(ctx, queryObj, pt, searchPath, softDeleteCol, resolveColumns)
	case *query.Insert:
		return buildInsert(ctx, queryObj, pt, searchPath, autoUpdatedAt, resolveColumns)
	case *query.InsertMany:
		return buildInsertMany(ctx, queryObj, pt, searchPath, autoUpdatedAt, resolveColumns)
	case *query.Upsert:
		return buildUpsert(ctx, queryObj, pt, searchPath, autoUpdatedAt, resolveColumns)
	case *query.Update:
		return buildUpdate(ctx, queryObj, pt, searchPath, autoUpdatedAt, resolveColumns)
	case *query.Delete:
		return buildDelete(ctx, queryObj, pt, searchPath, softDeleteCol, resolveColumns)
	case *query.Aggregate:
		return buildAggregate(ctx, queryObj, pt, searchPath, softDeleteCol, resolveColumns)
	default:
		return "", query.NewFieldError(query.ErrUnsupportedQuery, "unsupported query type: %T", q)
	}
}

func shouldFilterSoftDelete(includeDeleted *bool, softDeleteCol string) bool {
	if softDeleteCol == "" {
		return false
	}
	if includeDeleted != nil {
		return !*includeDeleted
	}
	return true
}

func shouldSetUpdatedAt(setUpdatedAt *bool, autoUpdatedAt bool) bool {
	if setUpdatedAt != nil {
		return *setUpdatedAt
	}
	return autoUpdatedAt
}

const updatedAtColumn = "updated_at"

func shouldApplyUpdatedAt(ctx context.Context, setUpdatedAt *bool, autoUpdatedAt bool, schema, table string, resolveColumns ColumnResolver) (bool, error) {
	if !shouldSetUpdatedAt(setUpdatedAt, autoUpdatedAt) {
		return false, nil
	}
	explicit := setUpdatedAt != nil && *setUpdatedAt
	exists, err := columnExists(ctx, resolveColumns, table, updatedAtColumn)
	if err != nil {
		return false, err
	}
	if !exists {
		if explicit {
			return false, query.NewSchemaError(query.ErrColumnNotFound, schema, table, updatedAtColumn, "SetUpdatedAt")
		}
		return false, nil
	}
	return true, nil
}

func columnExists(ctx context.Context, resolveColumns ColumnResolver, table, col string) (bool, error) {
	if resolveColumns == nil {
		return true, nil
	}
	cols, err := resolveColumns(ctx, table)
	if err != nil {
		return false, err
	}
	if len(cols) == 0 {
		return true, nil
	}
	return slices.Contains(cols, col), nil
}

func shouldApplySoftDelete(ctx context.Context, includeDeleted *bool, table, softDeleteCol string, resolveColumns ColumnResolver) (bool, error) {
	if !shouldFilterSoftDelete(includeDeleted, softDeleteCol) {
		return false, nil
	}
	return columnExists(ctx, resolveColumns, table, softDeleteCol)
}

func joinAlias(j query.Join) string {
	if j.Alias != "" {
		return j.Alias
	}
	return j.From
}

func validateJoinType(jt query.JoinType) (string, error) {
	if jt == "" {
		return string(query.LeftJoin), nil
	}
	upper := strings.ToUpper(strings.TrimSpace(string(jt)))
	switch query.JoinType(upper) {
	case query.LeftJoin, query.InnerJoin, query.RightJoin, query.FullJoin:
		return upper, nil
	default:
		return "", fmt.Errorf("pgkit: invalid join type %q", jt)
	}
}

func validateOrderDir(dir string) (string, error) {
	upper := strings.ToUpper(strings.TrimSpace(dir))
	switch upper {
	case "ASC", "DESC", "ASC NULLS FIRST", "ASC NULLS LAST", "DESC NULLS FIRST", "DESC NULLS LAST":
		return upper, nil
	default:
		return "", fmt.Errorf("pgkit: invalid order direction %q", dir)
	}
}

func buildGet(
	ctx context.Context,
	q *query.Get,
	pt *ParamTracker,
	schema string,
	softDeleteCol string,
	resolveColumns ColumnResolver,
) (string, error) {
	var queryStr strings.Builder

	queryStr.WriteString("SELECT ")

	if len(q.DistinctOn) > 0 {
		queryStr.WriteString("DISTINCT ON (")
		parts := make([]string, len(q.DistinctOn))
		for i, v := range q.DistinctOn {
			parts[i] = sqlutil.QuoteColumn(q.From, v)
		}
		queryStr.WriteString(strings.Join(parts, ", "))
		queryStr.WriteString(") ")
	}

	var selectionParts []string
	if len(q.Omit) > 0 && len(q.Selection) > 0 {
		return "", query.NewSchemaError(query.ErrSelectionConflict, schema, q.From, "", "Get.Selection/Omit")
	}
	if len(q.Omit) > 0 {
		if resolveColumns == nil {
			return "", query.NewFieldError(query.ErrResolverRequired, "Omit on %q requires a column resolver (use DB.Client for queries)", q.From)
		}
		allCols, err := resolveColumns(ctx, q.From)
		if err != nil {
			return "", fmt.Errorf("%w: table %q: %w", query.ErrColumnLookupFailed, q.From, err)
		}
		omitSet := make(map[string]bool, len(q.Omit))
		for _, ex := range q.Omit {
			omitSet[ex] = true
		}
		for _, col := range allCols {
			if !omitSet[col] {
				selectionParts = append(selectionParts, sqlutil.QuoteIdent(q.From, col))
			}
		}
		if len(selectionParts) == 0 {
			return "", query.NewSchemaError(query.ErrAllColumnsOmitted, schema, q.From, "", "Get.Omit")
		}
	} else {
		for _, v := range q.Selection {
			selectionParts = append(selectionParts, sqlutil.QuoteIdent(q.From, v))
		}
		if len(selectionParts) == 0 {
			selectionParts = append(selectionParts, sqlutil.QuoteIdent(q.From)+".*")
		}
	}

	if len(q.Expressions) > 0 {
		for _, alias := range sqlutil.SortedKeys(q.Expressions) {
			expr := q.Expressions[alias]
			selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", string(expr), sqlutil.QuoteIdent(alias)))
		}
	}

	for _, v := range q.Include {
		alias := v.Alias
		if alias == "" {
			alias = v.From
		}
		if len(v.Omit) > 0 && len(v.Selection) > 0 {
			return "", query.NewSchemaError(query.ErrSelectionConflict, schema, v.From, "", "Join.Selection/Omit")
		}
		if len(v.Omit) > 0 {
			if resolveColumns == nil {
				return "", query.NewFieldError(query.ErrResolverRequired, "Omit on join table %q requires a column resolver (use DB.Client for queries)", v.From)
			}
			cols, err := resolveColumns(ctx, v.From)
			if err != nil {
				return "", fmt.Errorf("%w: join table %q: %w", query.ErrColumnLookupFailed, v.From, err)
			}
			omitSet := make(map[string]bool, len(v.Omit))
			for _, ex := range v.Omit {
				omitSet[ex] = true
			}
			var filtered []string
			for _, col := range cols {
				if !omitSet[col] {
					filtered = append(filtered, col)
				}
			}
			if len(filtered) == 0 {
				return "", query.NewSchemaError(query.ErrAllColumnsOmitted, schema, v.From, "", "Join.Omit")
			}
			for _, col := range filtered {
				selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, col), sqlutil.QuoteIdent(alias+"__"+col)))
			}
		} else if len(v.Selection) == 0 {
			if resolveColumns != nil {
				cols, err := resolveColumns(ctx, v.From)
				if err != nil {
					return "", fmt.Errorf("%w: join table %q: %w", query.ErrColumnLookupFailed, v.From, err)
				}
				if len(cols) == 0 {
					selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, "id"), sqlutil.QuoteIdent(alias+"__id")))
				} else {
					for _, col := range cols {
						selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, col), sqlutil.QuoteIdent(alias+"__"+col)))
					}
				}
			} else {
				selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, "id"), sqlutil.QuoteIdent(alias+"__id")))
			}
		} else {
			for _, s := range v.Selection {
				selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, s), sqlutil.QuoteIdent(alias+"__"+s)))
			}
		}

		if len(v.Expressions) > 0 {
			for _, exprAlias := range sqlutil.SortedKeys(v.Expressions) {
				expr := v.Expressions[exprAlias]
				selectionParts = append(selectionParts, fmt.Sprintf("%s AS %s", string(expr), sqlutil.QuoteIdent(alias+"__"+exprAlias)))
			}
		}
	}

	queryStr.WriteString(strings.Join(selectionParts, ", "))
	queryStr.WriteString(" FROM ")
	queryStr.WriteString(sqlutil.QuoteIdent(schema, q.From))

	for _, v := range q.Include {
		alias := joinAlias(v)
		if len(v.On) == 0 {
			return "", query.NewSchemaError(query.ErrJoinConditionMissing, schema, v.From, "", "Join.On")
		}
		joinType, err := validateJoinType(v.Type)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&queryStr, " %s JOIN %s AS %s ON ", joinType, sqlutil.QuoteIdent(schema, v.From), sqlutil.QuoteIdent(alias))

		var condParts []string
		condKeys := sqlutil.SortedKeys(v.On)
		for _, t := range condKeys {
			c := v.On[t]
			condParts = append(condParts, fmt.Sprintf("%s = %s", sqlutil.QuoteColumn(q.From, t), sqlutil.QuoteIdent(alias, c)))
		}
		queryStr.WriteString(strings.Join(condParts, " AND "))
	}

	var whereParts []string

	applySoftDelete, err := shouldApplySoftDelete(ctx, q.IncludeDeleted, q.From, softDeleteCol, resolveColumns)
	if err != nil {
		return "", err
	}
	if applySoftDelete {
		whereParts = append(whereParts, fmt.Sprintf("%s IS NULL", sqlutil.QuoteIdent(schema, q.From, softDeleteCol)))
	}

	if q.Where != nil {
		cStr, err := BuildFilter(q.Where, q.From, pt, q.Types)
		if err != nil {
			return "", err
		}
		if cStr != "" {
			whereParts = append(whereParts, "("+cStr+")")
		}
	}

	for _, v := range q.Include {
		if v.Where != nil {
			alias := joinAlias(v)
			cStr, err := BuildFilter(v.Where, alias, pt, v.Types)
			if err != nil {
				return "", err
			}
			if cStr != "" {
				whereParts = append(whereParts, "("+cStr+")")
			}
		}
	}

	if len(whereParts) > 0 {
		queryStr.WriteString(" WHERE ")
		queryStr.WriteString(strings.Join(whereParts, " AND "))
	}

	var groupByParts []string
	if len(q.GroupBy) > 0 {
		for _, v := range q.GroupBy {
			groupByParts = append(groupByParts, sqlutil.QuoteIdent(q.From, v))
		}
	}
	for _, v := range q.Include {
		if len(v.GroupBy) > 0 {
			alias := v.Alias
			if alias == "" {
				alias = v.From
			}
			for _, vv := range v.GroupBy {
				groupByParts = append(groupByParts, sqlutil.QuoteIdent(alias, vv))
			}
		}
	}
	if len(groupByParts) > 0 {
		queryStr.WriteString(" GROUP BY ")
		queryStr.WriteString(strings.Join(groupByParts, ", "))
	}

	if q.ShuffleOn != "" {
		seed := time.Now().Format("2006-01-02-15")
		queryStr.WriteString(fmt.Sprintf(` ORDER BY md5(%s || '%s')`, sqlutil.QuoteIdent(q.From, q.ShuffleOn), seed))
	} else {
		var orderByParts []string
		if len(q.Order) > 0 {
			orderKeys := sqlutil.SortedKeys(q.Order)
			for _, k := range orderKeys {
				dir, err := validateOrderDir(q.Order[k])
				if err != nil {
					return "", err
				}
				orderByParts = append(orderByParts, fmt.Sprintf("%s %s", sqlutil.QuoteIdent(q.From, k), dir))
			}
		}
		for _, v := range q.Include {
			if len(v.Order) > 0 {
				alias := joinAlias(v)
				orderKeys := sqlutil.SortedKeys(v.Order)
				for _, k := range orderKeys {
					dir, err := validateOrderDir(v.Order[k])
					if err != nil {
						return "", err
					}
					orderByParts = append(orderByParts, fmt.Sprintf("%s %s", sqlutil.QuoteIdent(alias, k), dir))
				}
			}
		}
		if len(orderByParts) > 0 {
			queryStr.WriteString(" ORDER BY ")
			queryStr.WriteString(strings.Join(orderByParts, ", "))
		}
	}

	if q.Limit > 0 {
		queryStr.WriteString(fmt.Sprintf(" LIMIT %d", q.Limit))
	}
	if q.Offset > 0 {
		queryStr.WriteString(fmt.Sprintf(" OFFSET %d", q.Offset))
	}

	if q.ForUpdate {
		queryStr.WriteString(" FOR UPDATE")
	}

	return queryStr.String(), nil
}

func writeReturning(b *strings.Builder, cols []string, extra ...string) {
	b.WriteString(" RETURNING ")
	var parts []string
	if len(cols) > 0 {
		for _, col := range cols {
			parts = append(parts, sqlutil.QuoteIdent(col))
		}
	} else {
		parts = append(parts, "*")
	}
	parts = append(parts, extra...)
	b.WriteString(strings.Join(parts, ", "))
}

func buildInsert(ctx context.Context, q *query.Insert, pt *ParamTracker, schema string, autoUpdatedAt bool, resolveColumns ColumnResolver) (string, error) {
	var queryStr strings.Builder
	queryStr.WriteString("INSERT INTO ")
	queryStr.WriteString(sqlutil.QuoteIdent(schema, q.Into))
	queryStr.WriteString(" (")

	keys := sqlutil.SortedKeys(q.Data)
	var colParts []string
	var valParts []string

	for _, k := range keys {
		v := q.Data[k]
		colParts = append(colParts, sqlutil.QuoteIdent(k))

		if expr, ok := v.(query.Expr); ok {
			valParts = append(valParts, string(expr))
			continue
		}

		placeholder := pt.Next(v)
		if t, ok := q.Types[k]; ok {
			placeholder += "::" + t
		}
		valParts = append(valParts, placeholder)
	}

	applyUpdatedAt, err := shouldApplyUpdatedAt(ctx, q.SetUpdatedAt, autoUpdatedAt, schema, q.Into, resolveColumns)
	if err != nil {
		return "", err
	}
	if applyUpdatedAt {
		colParts = append(colParts, sqlutil.QuoteIdent(updatedAtColumn))
		placeholder := pt.Next(time.Now())
		if t, ok := q.Types[updatedAtColumn]; ok {
			placeholder += "::" + t
		} else {
			placeholder += "::timestamptz"
		}
		valParts = append(valParts, placeholder)
	}

	queryStr.WriteString(strings.Join(colParts, ", "))
	queryStr.WriteString(") VALUES (")
	queryStr.WriteString(strings.Join(valParts, ", "))
	queryStr.WriteString(")")
	writeReturning(&queryStr, q.Returning)

	return queryStr.String(), nil
}

func buildInsertMany(ctx context.Context, q *query.InsertMany, pt *ParamTracker, schema string, autoUpdatedAt bool, resolveColumns ColumnResolver) (string, error) {
	if len(q.Values) == 0 {
		return "", query.NewFieldError(query.ErrEmptyValues, "no values provided for insert many")
	}

	var queryStr strings.Builder
	queryStr.WriteString("INSERT INTO ")
	queryStr.WriteString(sqlutil.QuoteIdent(schema, q.Into))
	queryStr.WriteString(" (")

	var colParts []string
	for _, col := range q.Fields {
		colParts = append(colParts, sqlutil.QuoteIdent(col))
	}

	hasUpdatedAt := slices.Contains(q.Fields, updatedAtColumn)

	applyUpdatedAt, err := shouldApplyUpdatedAt(ctx, q.SetUpdatedAt, autoUpdatedAt, schema, q.Into, resolveColumns)
	if err != nil {
		return "", err
	}
	// An explicit updated_at in Fields always wins — the caller supplied the values.
	setUpdate := applyUpdatedAt && !hasUpdatedAt
	if setUpdate {
		colParts = append(colParts, sqlutil.QuoteIdent(updatedAtColumn))
	}

	queryStr.WriteString(strings.Join(colParts, ", "))
	queryStr.WriteString(") VALUES ")

	var rowParts []string
	for idx, row := range q.Values {
		if len(row) < len(q.Fields) {
			return "", query.NewFieldError(query.ErrRowLengthMismatch, "row %d has fewer values (%d) than fields (%d)", idx, len(row), len(q.Fields))
		}
		var valParts []string
		for i, col := range q.Fields {
			val := row[i]
			if expr, ok := val.(query.Expr); ok {
				valParts = append(valParts, string(expr))
				continue
			}
			placeholder := pt.Next(val)
			if t, ok := q.Types[col]; ok {
				placeholder += "::" + t
			}
			valParts = append(valParts, placeholder)
		}

		if setUpdate && !hasUpdatedAt {
			placeholder := pt.Next(time.Now())
			if t, ok := q.Types["updated_at"]; ok {
				placeholder += "::" + t
			} else {
				placeholder += "::timestamptz"
			}
			valParts = append(valParts, placeholder)
		}

		rowParts = append(rowParts, "("+strings.Join(valParts, ", ")+")")
	}

	queryStr.WriteString(strings.Join(rowParts, ", "))
	queryStr.WriteString(" RETURNING *")

	return queryStr.String(), nil
}

func buildUpsert(ctx context.Context, q *query.Upsert, pt *ParamTracker, schema string, autoUpdatedAt bool, resolveColumns ColumnResolver) (string, error) {
	if len(q.ConflictOn) == 0 {
		return "", query.NewFieldError(query.ErrEmptyConflictOn, "upsert requires at least one field in ConflictOn")
	}

	var queryStr strings.Builder
	queryStr.WriteString("INSERT INTO ")
	queryStr.WriteString(sqlutil.QuoteIdent(schema, q.Into))
	queryStr.WriteString(" (")

	keys := sqlutil.SortedKeys(q.Data)
	var colParts []string
	var valParts []string

	for _, k := range keys {
		v := q.Data[k]
		colParts = append(colParts, sqlutil.QuoteIdent(k))

		if expr, ok := v.(query.Expr); ok {
			valParts = append(valParts, string(expr))
			continue
		}

		placeholder := pt.Next(v)
		if t, ok := q.Types[k]; ok {
			placeholder += "::" + t
		}
		valParts = append(valParts, placeholder)
	}

	applyUpdatedAt, err := shouldApplyUpdatedAt(ctx, q.SetUpdatedAt, autoUpdatedAt, schema, q.Into, resolveColumns)
	if err != nil {
		return "", err
	}
	if applyUpdatedAt {
		colParts = append(colParts, sqlutil.QuoteIdent(updatedAtColumn))
		placeholder := pt.Next(time.Now())
		if t, ok := q.Types[updatedAtColumn]; ok {
			placeholder += "::" + t
		} else {
			placeholder += "::timestamptz"
		}
		valParts = append(valParts, placeholder)
	}

	queryStr.WriteString(strings.Join(colParts, ", "))
	queryStr.WriteString(") VALUES (")
	queryStr.WriteString(strings.Join(valParts, ", "))
	queryStr.WriteString(") ON CONFLICT (")

	var conflictParts []string
	for _, col := range q.ConflictOn {
		conflictParts = append(conflictParts, sqlutil.QuoteIdent(col))
	}
	queryStr.WriteString(strings.Join(conflictParts, ", "))
	queryStr.WriteString(") ")

	conflictMap := make(map[string]bool)
	for _, col := range q.ConflictOn {
		conflictMap[col] = true
	}

	var updateParts []string
	for _, k := range keys {
		if k == "id" || conflictMap[k] {
			continue
		}
		updateParts = append(updateParts, fmt.Sprintf("%s = EXCLUDED.%s", sqlutil.QuoteIdent(k), sqlutil.QuoteIdent(k)))
	}

	if applyUpdatedAt {
		updateParts = append(updateParts, fmt.Sprintf("%s = EXCLUDED.%s", sqlutil.QuoteIdent(updatedAtColumn), sqlutil.QuoteIdent(updatedAtColumn)))
	}

	if len(updateParts) == 0 {
		queryStr.WriteString("DO NOTHING")
	} else {
		queryStr.WriteString("DO UPDATE SET ")
		queryStr.WriteString(strings.Join(updateParts, ", "))
		if q.Where != nil {
			cStr, err := BuildFilter(q.Where, q.Into, pt, q.Types)
			if err != nil {
				return "", err
			}
			if cStr != "" {
				queryStr.WriteString(" WHERE ")
				queryStr.WriteString(cStr)
			}
		}
	}

	writeReturning(&queryStr, q.Returning, "(xmax = 0) AS _pgkit_created")

	return queryStr.String(), nil
}

func buildUpdate(ctx context.Context, q *query.Update, pt *ParamTracker, schema string, autoUpdatedAt bool, resolveColumns ColumnResolver) (string, error) {
	if len(q.Data) == 0 {
		return "", query.NewFieldError(query.ErrEmptyData, "update requires at least one field in Data")
	}
	var queryStr strings.Builder
	queryStr.WriteString("UPDATE ")
	queryStr.WriteString(sqlutil.QuoteIdent(schema, q.Table))
	queryStr.WriteString(" SET ")

	keys := sqlutil.SortedKeys(q.Data)
	var setParts []string

	for _, k := range keys {
		v := q.Data[k]
		if expr, ok := v.(query.Expr); ok {
			setParts = append(setParts, fmt.Sprintf("%s = %s", sqlutil.QuoteIdent(k), string(expr)))
			continue
		}
		placeholder := pt.Next(v)
		if t, ok := q.Types[k]; ok {
			placeholder += "::" + t
		}
		setParts = append(setParts, fmt.Sprintf("%s = %s", sqlutil.QuoteIdent(k), placeholder))
	}

	applyUpdatedAt, err := shouldApplyUpdatedAt(ctx, q.SetUpdatedAt, autoUpdatedAt, schema, q.Table, resolveColumns)
	if err != nil {
		return "", err
	}
	if applyUpdatedAt {
		placeholder := pt.Next(time.Now())
		if t, ok := q.Types[updatedAtColumn]; ok {
			placeholder += "::" + t
		} else {
			placeholder += "::timestamptz"
		}
		setParts = append(setParts, fmt.Sprintf("%s = %s", sqlutil.QuoteIdent("updated_at"), placeholder))
	}

	queryStr.WriteString(strings.Join(setParts, ", "))

	if q.Where != nil {
		cStr, err := BuildFilter(q.Where, q.Table, pt, q.Types)
		if err != nil {
			return "", err
		}
		if cStr != "" {
			queryStr.WriteString(" WHERE ")
			queryStr.WriteString(cStr)
		}
	}

	writeReturning(&queryStr, q.Returning)

	return queryStr.String(), nil
}

func buildDelete(ctx context.Context, q *query.Delete, pt *ParamTracker, schema string, softDeleteCol string, resolveColumns ColumnResolver) (string, error) {
	var queryStr strings.Builder
	if q.Soft {
		if softDeleteCol == "" {
			return "", query.NewFieldError(query.ErrSoftDeleteNotConfigured, "cannot perform soft delete on %q: no soft delete column configured in Options", q.From)
		}
		exists, err := columnExists(ctx, resolveColumns, q.From, softDeleteCol)
		if err != nil {
			return "", err
		}
		if !exists {
			return "", query.NewSchemaError(query.ErrColumnNotFound, schema, q.From, softDeleteCol, "Delete.Soft")
		}
		queryStr.WriteString("UPDATE ")
		queryStr.WriteString(sqlutil.QuoteIdent(schema, q.From))
		queryStr.WriteString(" SET ")
		queryStr.WriteString(sqlutil.QuoteIdent(softDeleteCol))
		queryStr.WriteString(" = ")
		queryStr.WriteString(pt.Next(time.Now()))
	} else {
		queryStr.WriteString("DELETE FROM ")
		queryStr.WriteString(sqlutil.QuoteIdent(schema, q.From))
	}

	var whereParts []string
	if q.Soft && shouldFilterSoftDelete(q.IncludeDeleted, softDeleteCol) {
		whereParts = append(whereParts, fmt.Sprintf("%s IS NULL", sqlutil.QuoteIdent(schema, q.From, softDeleteCol)))
	}

	if q.Where != nil {
		cStr, err := BuildFilter(q.Where, q.From, pt, nil)
		if err != nil {
			return "", err
		}
		if cStr != "" {
			whereParts = append(whereParts, cStr)
		}
	}

	if len(whereParts) > 0 {
		queryStr.WriteString(" WHERE ")
		queryStr.WriteString(strings.Join(whereParts, " AND "))
	}

	writeReturning(&queryStr, q.Returning)

	return queryStr.String(), nil
}

func buildAggregate(ctx context.Context, q *query.Aggregate, pt *ParamTracker, schema string, softDeleteCol string, resolveColumns ColumnResolver) (string, error) {
	var queryStr strings.Builder
	queryStr.WriteString("SELECT ")

	var selectParts []string
	for _, v := range q.Fields {
		selectParts = append(selectParts, sqlutil.QuoteIdent(q.From, v))
	}

	for _, v := range q.Avg {
		selectParts = append(selectParts, fmt.Sprintf("COALESCE(AVG(%s), 0)::float AS %s", sqlutil.QuoteIdent(q.From, v), sqlutil.QuoteIdent(v+"__avg")))
	}

	for _, v := range q.Count {
		selectParts = append(selectParts, fmt.Sprintf("COALESCE(COUNT(%s), 0)::float AS %s", sqlutil.QuoteIdent(q.From, v), sqlutil.QuoteIdent(v+"__count")))
	}

	for _, v := range q.Max {
		selectParts = append(selectParts, fmt.Sprintf("COALESCE(MAX(%s), 0)::float AS %s", sqlutil.QuoteIdent(q.From, v), sqlutil.QuoteIdent(v+"__max")))
	}

	for _, v := range q.Min {
		selectParts = append(selectParts, fmt.Sprintf("COALESCE(MIN(%s), 0)::float AS %s", sqlutil.QuoteIdent(q.From, v), sqlutil.QuoteIdent(v+"__min")))
	}

	for _, v := range q.Sum {
		selectParts = append(selectParts, fmt.Sprintf("COALESCE(SUM(%s), 0)::float AS %s", sqlutil.QuoteIdent(q.From, v), sqlutil.QuoteIdent(v+"__sum")))
	}

	for _, v := range q.Include {
		alias := v.Alias
		if alias == "" {
			alias = v.From
		}
		if len(v.Omit) > 0 && len(v.Selection) > 0 {
			return "", query.NewSchemaError(query.ErrSelectionConflict, schema, v.From, "", "Join.Selection/Omit")
		}
		if len(v.Omit) > 0 {
			if resolveColumns == nil {
				return "", query.NewFieldError(query.ErrResolverRequired, "Omit on join table %q requires a column resolver (use DB.Client for queries)", v.From)
			}
			cols, err := resolveColumns(ctx, v.From)
			if err != nil {
				return "", fmt.Errorf("%w: join table %q: %w", query.ErrColumnLookupFailed, v.From, err)
			}
			omitSet := make(map[string]bool, len(v.Omit))
			for _, ex := range v.Omit {
				omitSet[ex] = true
			}
			var filtered []string
			for _, col := range cols {
				if !omitSet[col] {
					filtered = append(filtered, col)
				}
			}
			if len(filtered) == 0 {
				return "", query.NewSchemaError(query.ErrAllColumnsOmitted, schema, v.From, "", "Join.Omit")
			}
			for _, col := range filtered {
				selectParts = append(selectParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, col), sqlutil.QuoteIdent(alias+"__"+col)))
			}
		} else if len(v.Selection) == 0 {
			if resolveColumns != nil {
				cols, err := resolveColumns(ctx, v.From)
				if err != nil {
					return "", fmt.Errorf("%w: join table %q: %w", query.ErrColumnLookupFailed, v.From, err)
				}
				if len(cols) == 0 {
					selectParts = append(selectParts, fmt.Sprintf("COUNT(%s)::float AS %s", sqlutil.QuoteIdent(alias, "id"), sqlutil.QuoteIdent(alias+"__count")))
				} else {
					for _, col := range cols {
						selectParts = append(selectParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, col), sqlutil.QuoteIdent(alias+"__"+col)))
					}
				}
			} else {
				selectParts = append(selectParts, fmt.Sprintf("COUNT(%s)::float AS %s", sqlutil.QuoteIdent(alias, "id"), sqlutil.QuoteIdent(alias+"__count")))
			}
		} else {
			for _, s := range v.Selection {
				selectParts = append(selectParts, fmt.Sprintf("%s AS %s", sqlutil.QuoteIdent(alias, s), sqlutil.QuoteIdent(alias+"__"+s)))
			}
		}
	}

	queryStr.WriteString(strings.Join(selectParts, ", "))
	queryStr.WriteString(" FROM ")
	queryStr.WriteString(sqlutil.QuoteIdent(schema, q.From))

	for _, v := range q.Include {
		alias := joinAlias(v)
		if len(v.On) == 0 {
			return "", query.NewSchemaError(query.ErrJoinConditionMissing, schema, v.From, "", "Join.On")
		}
		joinType, err := validateJoinType(v.Type)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&queryStr, " %s JOIN %s AS %s ON ", joinType, sqlutil.QuoteIdent(schema, v.From), sqlutil.QuoteIdent(alias))

		var condParts []string
		condKeys := sqlutil.SortedKeys(v.On)
		for _, t := range condKeys {
			c := v.On[t]
			condParts = append(condParts, fmt.Sprintf("%s = %s", sqlutil.QuoteColumn(q.From, t), sqlutil.QuoteIdent(alias, c)))
		}
		queryStr.WriteString(strings.Join(condParts, " AND "))
	}

	var whereParts []string
	applySoftDelete, err := shouldApplySoftDelete(ctx, q.IncludeDeleted, q.From, softDeleteCol, resolveColumns)
	if err != nil {
		return "", err
	}
	if applySoftDelete {
		whereParts = append(whereParts, fmt.Sprintf("%s IS NULL", sqlutil.QuoteIdent(schema, q.From, softDeleteCol)))
	}

	if q.Where != nil {
		cStr, err := BuildFilter(q.Where, q.From, pt, nil)
		if err != nil {
			return "", err
		}
		if cStr != "" {
			whereParts = append(whereParts, "("+cStr+")")
		}
	}

	for _, v := range q.Include {
		if v.Where != nil {
			alias := joinAlias(v)
			cStr, err := BuildFilter(v.Where, alias, pt, nil)
			if err != nil {
				return "", err
			}
			if cStr != "" {
				whereParts = append(whereParts, "("+cStr+")")
			}
		}
	}

	if len(whereParts) > 0 {
		queryStr.WriteString(" WHERE ")
		queryStr.WriteString(strings.Join(whereParts, " AND "))
	}

	var groupByParts []string
	if len(q.GroupBy) > 0 {
		for _, v := range q.GroupBy {
			groupByParts = append(groupByParts, sqlutil.QuoteIdent(q.From, v))
		}
	}
	for _, v := range q.Include {
		if len(v.GroupBy) > 0 {
			alias := v.Alias
			if alias == "" {
				alias = v.From
			}
			for _, vv := range v.GroupBy {
				groupByParts = append(groupByParts, sqlutil.QuoteIdent(alias, vv))
			}
		}
	}
	if len(groupByParts) > 0 {
		queryStr.WriteString(" GROUP BY ")
		queryStr.WriteString(strings.Join(groupByParts, ", "))
	}

	if len(q.Order) > 0 {
		queryStr.WriteString(" ORDER BY ")
		var orderParts []string
		orderKeys := sqlutil.SortedKeys(q.Order)
		for _, k := range orderKeys {
			dir, err := validateOrderDir(q.Order[k])
			if err != nil {
				return "", err
			}
			orderParts = append(orderParts, fmt.Sprintf("%s %s", sqlutil.QuoteIdent(k), dir))
		}
		queryStr.WriteString(strings.Join(orderParts, ", "))
	}

	if q.Limit > 0 {
		queryStr.WriteString(fmt.Sprintf(" LIMIT %d", q.Limit))
	}
	if q.Offset > 0 {
		queryStr.WriteString(fmt.Sprintf(" OFFSET %d", q.Offset))
	}

	return queryStr.String(), nil
}
