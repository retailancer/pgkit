package query

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrInvalidPointer is returned when the scan destination is not a non-nil pointer.
	ErrInvalidPointer = errors.New("pgkit: destination must be a non-nil pointer")

	// ErrDataCannotBeScanned is returned when the query result shape does not match
	// the scan destination structure.
	ErrDataCannotBeScanned = errors.New("pgkit: data cannot be scanned")

	// ErrColumnNotFound is returned when a column referenced by a query is not
	// present on the target table. Typical causes: soft-deleting a table without
	// the configured soft-delete column, or explicitly requesting updated_at on a
	// table that has no updated_at column.
	ErrColumnNotFound = errors.New("pgkit: column not found on table")

	// ErrTableNotFound is returned when the target table does not exist in the
	// configured schema.
	ErrTableNotFound = errors.New("pgkit: table not found")

	// ErrSoftDeleteNotConfigured is returned when a soft delete is requested but no
	// SoftDeleteColumn was set in Options.
	ErrSoftDeleteNotConfigured = errors.New("pgkit: soft delete column not configured")

	// ErrResolverRequired is returned when a query needs column introspection but
	// no resolver is available. Queries using Omit or Include/Join without a
	// Selection require a live DB handle.
	ErrResolverRequired = errors.New("pgkit: column resolver required")

	// ErrSelectionConflict is returned when Selection and Omit are both set on the
	// same Get or Join. They are mutually exclusive.
	ErrSelectionConflict = errors.New("pgkit: Selection and Omit are mutually exclusive")

	// ErrAllColumnsOmitted is returned when Omit would remove every column from a
	// table, which would produce an invalid SELECT.
	ErrAllColumnsOmitted = errors.New("pgkit: selection would omit every column")

	// ErrJoinConditionMissing is returned when a Join has an empty On map.
	ErrJoinConditionMissing = errors.New("pgkit: join requires at least one On condition")

	// ErrEmptyData is returned when a write query has no fields to write.
	ErrEmptyData = errors.New("pgkit: no fields provided")

	// ErrEmptyConflictOn is returned when an Upsert has no conflict target.
	ErrEmptyConflictOn = errors.New("pgkit: ConflictOn requires at least one column")

	// ErrEmptyValues is returned when an InsertMany has no rows.
	ErrEmptyValues = errors.New("pgkit: no values provided")

	// ErrRowLengthMismatch is returned when an InsertMany row has fewer values
	// than there are fields.
	ErrRowLengthMismatch = errors.New("pgkit: row has fewer values than fields")

	// ErrIndexOutOfBounds is returned when a scan index falls outside the result set.
	ErrIndexOutOfBounds = errors.New("pgkit: index out of bounds")

	// ErrUnsupportedQuery is returned when an unrecognised query type is built.
	ErrUnsupportedQuery = errors.New("pgkit: unsupported query type")

	// ErrColumnLookupFailed is returned when column introspection fails — for example
	// when the information_schema query fails or the caller lacks privileges.
	ErrColumnLookupFailed = errors.New("pgkit: column lookup failed")
)

// SchemaError describes a schema-related failure (missing table or column) and
// carries the context needed to report it usefully.
//
//	if errors.Is(err, pgkit.ErrColumnNotFound) {
//	    var se *query.SchemaError
//	    if errors.As(err, &se) {
//	        log.Printf("%s.%s has no column %q", se.Schema, se.Table, se.Column)
//	    }
//	}
type SchemaError struct {
	Err    error
	Schema string
	Table  string
	Column string
	Field  string
}

func (e *SchemaError) Error() string {
	var b strings.Builder
	if e.Err != nil {
		b.WriteString(e.Err.Error())
	} else {
		b.WriteString("pgkit: schema error")
	}

	var parts []string
	if e.Schema != "" || e.Table != "" {
		qualified := e.Table
		if e.Schema != "" {
			qualified = e.Schema + "." + e.Table
		}
		parts = append(parts, "table "+qualified)
	}
	if e.Column != "" {
		parts = append(parts, "column "+e.Column)
	}
	if e.Field != "" {
		parts = append(parts, "while building "+e.Field)
	}
	if len(parts) > 0 {
		b.WriteString(" (")
		b.WriteString(strings.Join(parts, ", "))
		b.WriteString(")")
	}
	return b.String()
}

// Unwrap returns the sentinel error, enabling errors.Is.
func (e *SchemaError) Unwrap() error { return e.Err }

func NewSchemaError(sentinel error, schema, table, column, field string) *SchemaError {
	return &SchemaError{Err: sentinel, Schema: schema, Table: table, Column: column, Field: field}
}

func NewFieldError(sentinel error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", sentinel, fmt.Sprintf(format, args...))
}
