package rows

import (
	"fmt"
	"strings"
)

// NestRelations processes flat map rows and moves them into nested maps.
func NestRelations(rows []map[string]any) []map[string]any {
	for _, r := range rows {
		NestRow(r)
	}
	return rows
}

// NestRow performs the same transformation as NestRelations for a single row,
// mutating it in place.
func NestRow(r map[string]any) {
	var toDelete []string
	for k, v := range r {
		if !strings.Contains(k, "__") {
			continue
		}
		parts := strings.SplitN(k, "__", 2)
		alias := parts[0]
		field := parts[1]

		if _, ok := r[alias]; !ok {
			r[alias] = map[string]any{}
		}

		if nestedMap, ok := r[alias].(map[string]any); ok {
			nestedMap[field] = v
		}
		toDelete = append(toDelete, k)
	}
	for _, k := range toDelete {
		delete(r, k)
	}
}

// AggregateRows merges multiple duplicate parent rows resulting from one-to-many joins
// and groups child records into slices under the joined table's alias.
func AggregateRows(rows []map[string]any, manyAliases []string) []map[string]any {
	if len(rows) == 0 {
		return rows
	}

	manyFields := map[string]bool{}
	for _, alias := range manyAliases {
		manyFields[alias] = true
	}

	groupedMap := map[string]map[string]any{}
	seenMap := make(map[string]map[string]map[string]bool)
	var result []map[string]any

	for _, row := range rows {
		idVal, ok := row["id"]
		if !ok {
			result = append(result, row)
			continue
		}
		id := fmt.Sprintf("%v", idVal)

		mainEntry, exists := groupedMap[id]
		if !exists {
			mainEntry = make(map[string]any)
			seenMap[id] = make(map[string]map[string]bool)
			for k, v := range row {
				if isMany := manyFields[k]; isMany {
					mainEntry[k] = []any{}
					seenMap[id][k] = make(map[string]bool)
					if vMap, ok := v.(map[string]any); ok && len(vMap) > 0 {
						if childIDVal, ok := vMap["id"]; ok && childIDVal != nil {
							childKey := fmt.Sprintf("%v", childIDVal)
							mainEntry[k] = append(mainEntry[k].([]any), vMap)
							seenMap[id][k][childKey] = true
						}
					}
				} else {
					mainEntry[k] = v
				}
			}
			groupedMap[id] = mainEntry
			result = append(result, mainEntry)
		} else {
			for field := range manyFields {
				val := row[field]
				if vMap, ok := val.(map[string]any); ok && len(vMap) > 0 {
					childIDVal, ok := vMap["id"]
					if !ok || childIDVal == nil {
						continue
					}
					childKey := fmt.Sprintf("%v", childIDVal)

					if seenMap[id][field] == nil {
						seenMap[id][field] = make(map[string]bool)
					}

					if !seenMap[id][field][childKey] {
						list, ok := mainEntry[field].([]any)
						if !ok {
							list = []any{}
						}
						mainEntry[field] = append(list, vMap)
						seenMap[id][field][childKey] = true
					}
				}
			}
		}
	}

	return result
}
