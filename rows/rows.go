package rows

import (
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
)

// RowScanner converts a pgx.Rows cursor into row-by-row maps, parsing JSON/JSONB
// values on the way. It holds the column metadata and a reusable values buffer so
// that streaming iteration does not reallocate per row.
//
// A RowScanner is not safe for concurrent use.
type RowScanner struct {
	rows    pgx.Rows
	columns []string
	// values holds the destinations handed to Rows.Scan; each element is a *any
	// pointing into raw. Both slices are reused across rows to avoid per-row
	// allocation. Values must be []any (not []*any) so it can be spread into
	// Rows.Scan's variadic dest parameter.
	values []any
	raw    []any
}

// NewRowScanner prepares a scanner for the given cursor.
func NewRowScanner(rows pgx.Rows) *RowScanner {
	fields := rows.FieldDescriptions()
	columns := make([]string, len(fields))
	for i, f := range fields {
		columns[i] = f.Name
	}
	raw := make([]any, len(fields))
	values := make([]any, len(fields))
	for i := range raw {
		values[i] = &raw[i]
	}
	return &RowScanner{
		rows:    rows,
		columns: columns,
		values:  values,
		raw:     raw,
	}
}

// Next advances to the next row. It returns false when the cursor is exhausted.
func (s *RowScanner) Next() bool {
	return s.rows.Next()
}

// Row scans the current row into dest, which must be a map[string]any or a
// pointer to one. The map is cleared first, so reusing one map across rows is safe.
func (s *RowScanner) Row(dest *map[string]any) error {
	if err := s.rows.Scan(s.values...); err != nil {
		return err
	}

	if *dest == nil {
		*dest = make(map[string]any, len(s.columns))
	} else {
		clear(*dest)
	}
	m := *dest

	for i, col := range s.columns {
		if i >= len(s.raw) {
			m[col] = nil
			continue
		}

		val := s.raw[i]
		if val == nil {
			m[col] = nil
			continue
		}

		// handle JSON/JSONB fields that are scanned as raw []byte
		if b, ok := val.([]byte); ok {
			strVal := string(b)
			if (strings.HasPrefix(strVal, "{") && strings.HasSuffix(strVal, "}")) ||
				(strings.HasPrefix(strVal, "[") && strings.HasSuffix(strVal, "]")) {
				var jsonParsed any
				if err := json.Unmarshal(b, &jsonParsed); err == nil {
					m[col] = jsonParsed
					continue
				}
			}
			m[col] = strVal
		} else {
			m[col] = val
		}
	}
	return nil
}

// Err returns any error encountered while iterating.
func (s *RowScanner) Err() error {
	return s.rows.Err()
}

// ScanRows converts a pgx.Rows result set into a slice of maps, automatically parsing
// common database types like JSON/JSONB and arrays.
//
// The whole result set is held in memory. For large result sets prefer Each, which
// streams row by row.
func ScanRows(rows pgx.Rows) ([]map[string]any, error) {
	scanner := NewRowScanner(rows)

	results := make([]map[string]any, 0, 64)

	for scanner.Next() {
		var rowMap map[string]any
		if err := scanner.Row(&rowMap); err != nil {
			return nil, err
		}
		results = append(results, rowMap)
	}

	return results, scanner.Err()
}
