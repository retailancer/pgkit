package builder

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/retailancer/pgkit/internal/sqlutil"
	"github.com/retailancer/pgkit/query"
)

func castSuffix(types map[string]string, col string) string {
	if t, ok := types[col]; ok && t != "" {
		return "::" + t
	}
	return ""
}

// BuildFilter builds the WHERE clause substring for a given query.Filter recursively.
// It returns a deterministic SQL string and registers bound parameters to the ParamTracker.
func BuildFilter(c *query.Filter, table string, pt *ParamTracker, types map[string]string) (string, error) {
	if c == nil {
		return "", nil
	}

	op := c.Op
	if op == "" {
		op = query.And
	}
	opStr := " " + strings.TrimSpace(string(op)) + " "

	var parts []string

	if c.Eq != nil {
		for _, k := range sqlutil.SortedKeys(c.Eq) {
			v := c.Eq[k]
			if v == nil {
				parts = append(parts, fmt.Sprintf("%s IS NULL", sqlutil.QuoteColumn(table, k)))
			} else {
				parts = append(parts, fmt.Sprintf("%s = %s%s", sqlutil.QuoteColumn(table, k), pt.Next(v), castSuffix(types, k)))
			}
		}
	}

	if c.Neq != nil {
		for _, k := range sqlutil.SortedKeys(c.Neq) {
			v := c.Neq[k]
			if v == nil {
				parts = append(parts, fmt.Sprintf("%s IS NOT NULL", sqlutil.QuoteColumn(table, k)))
			} else {
				parts = append(parts, fmt.Sprintf("%s != %s%s", sqlutil.QuoteColumn(table, k), pt.Next(v), castSuffix(types, k)))
			}
		}
	}

	if c.Gt != nil {
		for _, k := range sqlutil.SortedKeys(c.Gt) {
			parts = append(parts, fmt.Sprintf("%s > %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.Gt[k]), castSuffix(types, k)))
		}
	}

	if c.Gte != nil {
		for _, k := range sqlutil.SortedKeys(c.Gte) {
			parts = append(parts, fmt.Sprintf("%s >= %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.Gte[k]), castSuffix(types, k)))
		}
	}

	if c.Lt != nil {
		for _, k := range sqlutil.SortedKeys(c.Lt) {
			parts = append(parts, fmt.Sprintf("%s < %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.Lt[k]), castSuffix(types, k)))
		}
	}

	if c.Lte != nil {
		for _, k := range sqlutil.SortedKeys(c.Lte) {
			parts = append(parts, fmt.Sprintf("%s <= %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.Lte[k]), castSuffix(types, k)))
		}
	}

	if c.In != nil {
		for _, k := range sqlutil.SortedKeys(c.In) {
			v := c.In[k]
			if len(v) == 0 {
				// PostgreSQL doesn't allow empty IN (), so force a false condition.
				parts = append(parts, "FALSE")
				continue
			}
			castStr := castSuffix(types, k)
			placeholders := make([]string, len(v))
			for i, vv := range v {
				placeholders[i] = pt.Next(vv) + castStr
			}
			parts = append(parts, fmt.Sprintf("%s IN (%s)", sqlutil.QuoteColumn(table, k), strings.Join(placeholders, ", ")))
		}
	}

	if c.NotIn != nil {
		for _, k := range sqlutil.SortedKeys(c.NotIn) {
			v := c.NotIn[k]
			if len(v) == 0 {
				parts = append(parts, "TRUE")
				continue
			}
			castStr := castSuffix(types, k)
			placeholders := make([]string, len(v))
			for i, vv := range v {
				placeholders[i] = pt.Next(vv) + castStr
			}
			parts = append(parts, fmt.Sprintf("%s NOT IN (%s)", sqlutil.QuoteColumn(table, k), strings.Join(placeholders, ", ")))
		}
	}

	if c.Like != nil {
		for _, k := range sqlutil.SortedKeys(c.Like) {
			parts = append(parts, fmt.Sprintf("%s LIKE %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.Like[k]), castSuffix(types, k)))
		}
	}

	if c.ILike != nil {
		for _, k := range sqlutil.SortedKeys(c.ILike) {
			parts = append(parts, fmt.Sprintf("%s ILIKE %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.ILike[k]), castSuffix(types, k)))
		}
	}

	if c.Regexp != nil {
		for _, k := range sqlutil.SortedKeys(c.Regexp) {
			parts = append(parts, fmt.Sprintf("%s ~* %s%s", sqlutil.QuoteColumn(table, k), pt.Next(c.Regexp[k]), castSuffix(types, k)))
		}
	}

	if len(c.IsNotNull) > 0 {
		sortedFields := make([]string, len(c.IsNotNull))
		copy(sortedFields, c.IsNotNull)
		sort.Strings(sortedFields)
		for _, k := range sortedFields {
			parts = append(parts, fmt.Sprintf("%s IS NOT NULL", sqlutil.QuoteColumn(table, k)))
		}
	}

	if len(c.IsNull) > 0 {
		sortedFields := make([]string, len(c.IsNull))
		copy(sortedFields, c.IsNull)
		sort.Strings(sortedFields)
		for _, k := range sortedFields {
			parts = append(parts, fmt.Sprintf("%s IS NULL", sqlutil.QuoteColumn(table, k)))
		}
	}

	if c.Contains != nil {
		for _, k := range sqlutil.SortedKeys(c.Contains) {
			v := c.Contains[k]
			jsonBytes, err := json.Marshal(v)
			if err != nil {
				return "", fmt.Errorf("pgkit: failed to marshal contains value for %q: %w", k, err)
			}
			castStr := castSuffix(types, k)
			if castStr == "" {
				switch v.(type) {
				case map[string]any, map[any]any:
					castStr = "::jsonb"
				}
			}
			parts = append(parts, fmt.Sprintf("%s @> %s%s", sqlutil.QuoteColumn(table, k), pt.Next(string(jsonBytes)), castStr))
		}
	}

	if len(c.Groups) > 0 {
		for _, group := range c.Groups {
			subQuery, err := BuildFilter(group.Filter, table, pt, types)
			if err != nil {
				return "", err
			}
			if subQuery != "" {
				parts = append(parts, "("+subQuery+")")
			}
		}
	}

	if len(parts) == 0 {
		return "", nil
	}

	return strings.Join(parts, opStr), nil
}
