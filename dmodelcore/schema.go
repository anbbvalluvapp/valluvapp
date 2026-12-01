package dmodelcore

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"valluvapp/core"
)

// RegisterTypes take a variadic types and walks the graph to register the schema into the schema registry
// the registry is registered with the type mapped to a TableSchema
// the type has to be struct
func (s *Schema) RegisterTypes(ctx context.Context, types ...reflect.Type) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, thisType := range types {
		if err := s.registerTypeLocked(ctx, thisType, nil); err != nil {
			return err
		}
	}
	seen := make(map[*Table]bool, len(s.tables))
	for _, tbl := range s.tables {
		if tbl == nil || seen[tbl] || len(tbl.SearchParams) == 0 {
			continue
		}
		seen[tbl] = true
		if err := s.validateSearchParams(tbl); err != nil {
			return err
		}
	}
	return nil
}

// GetTables returns a snapshot slice of all registered TableSchemas.
func (s *Schema) GetTables() []*Table {
	s.mu.RLock()
	defer s.mu.RUnlock()

	schemas := make([]*Table, 0, len(s.tables))
	for _, schema := range s.tables {
		schemas = append(schemas, schema)
	}

	return schemas
}

func (s *Schema) GetTableForType(ctx context.Context, m reflect.Type) *Table {
	// t, _ := s.GetTableForName(m.Name())
	_, _, tqn := core.GetQualifiedName(m)
	t, _ := s.GetTableForName(tqn)
	return t
}

func (s *Schema) NewTracker(ctx context.Context, m any) *Tracker {
	return &Tracker{snapshot: s.captureState(ctx, m)}
}

func (t *Tracker) HasSnapshot(m any) bool {
	return t != nil && len(t.snapshot) > 0
}

func (t *Tracker) Diff(ctx context.Context, r *Schema, current any) map[string]any {
	changed := make(map[string]any)
	currState := r.captureState(ctx, current)

	for col, newVal := range currState {
		if IsInsertableOnlyColumn(col) {
			continue
		}
		if oldVal, ok := t.snapshot[col]; ok {
			if !reflect.DeepEqual(oldVal, newVal) {
				changed[col] = newVal
			}
		} else {
			changed[col] = newVal
		}
	}
	return changed
}

func (s *Schema) GetTableForName(qualifiedEntityName string) (t *Table, found bool) {
	// Guard against nil schema receivers (e.g., schema-less modules like olapagent).
	if s == nil {
		return nil, false
	}
	t = s.tables[qualifiedEntityName]
	if t == nil {
		key := s.Name + "model." + ToPascalCase(qualifiedEntityName)
		t = s.tables[key]
	}
	if t != nil {
		return t, true
	}
	cleanTarget := strings.ReplaceAll(strings.ToLower(qualifiedEntityName), "_", "")
	if strings.Contains(cleanTarget, ".") {
		parts := strings.SplitN(cleanTarget, ".", 2)
		cleanTarget = parts[1]
	}
	for _, table := range s.tables {
		cleanType := strings.ReplaceAll(strings.ToLower(table.TypeName), "_", "")
		cleanTable := strings.ReplaceAll(strings.ToLower(table.TableName), "_", "")
		if cleanTarget == cleanType || cleanTarget == cleanTable {
			return table, true
		}
	}
	return nil, false
}

// MarshalJSON allows encoding unexported fields into JSON
func (s *Schema) MarshalJSON() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Convert reflect.Type keys to readable string keys for JSON compliance
	tablesMap := make(map[string]*Table, len(s.tables))
	maps.Copy(tablesMap, s.tables)
	// for tqn, table := range s.tables {
	// 	t, ok := tqn.(reflect.Type)
	// 	if ok {
	// 		tablesMap[t.String()] = table
	// 	}
	// 	n, ok := tqn.(string)
	// 	if ok {
	// 		tablesMap[n] = table
	// 	}
	// }

	// Define a custom DTO containing exported fields
	dto := struct {
		DefaultSchema string            `json:"default_schema"`
		ModelName     string            `json:"model_name"`
		Tables        map[string]*Table `json:"tables"`
	}{
		DefaultSchema: s.Name,
		ModelName:     s.ModelName,
		Tables:        tablesMap,
	}

	return json.Marshal(dto)
}
