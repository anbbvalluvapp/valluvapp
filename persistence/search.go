package persistence

import (
	"fmt"
	"valluvapp/core"
	"valluvapp/dmodelcore"
)

// BuildSearchQuery generates a SQL SELECT statement based on a Go-field-based query specification.
// rootAlias is the alias for the primary entity in the FROM clause.
// spec is a dict-of-dicts describing projections, joins, and predicates using Go struct field names.
func (e *RepositoryEngine) BuildSearchQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any) (string, []any, error) {
	sq, err := normalizeSearchQuery(registry, rootAlias, spec)
	if err != nil {
		return "", nil, core.AsErr(ErrNormalizationFail, fmt.Sprintf("normalization failed: %v", err), nil)
	}

	return e.compileSearchSQL(sq)
}

// BuildSearchWindowQuery generates a windowed SQL SELECT statement with sorting, limit, and offset.
func (e *RepositoryEngine) BuildSearchWindowQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any, sort string, limit int, offset int) (string, []any, error) {
	sq, err := normalizeSearchQuery(registry, rootAlias, spec)
	if err != nil {
		return "", nil, core.AsErr(ErrNormalizationFail, fmt.Sprintf("normalization failed: %v", err), nil)
	}
	sq.Sort = sort
	sq.Limit = limit
	sq.Offset = offset

	return e.compileSearchSQL(sq)
}

// BuildSearchCountQuery generates a SQL SELECT COUNT(*) statement based on the query specification.
func (e *RepositoryEngine) BuildSearchCountQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any) (string, []any, error) {
	sq, err := normalizeSearchQuery(registry, rootAlias, spec)
	if err != nil {
		return "", nil, core.AsErr(ErrNormalizationFail, fmt.Sprintf("normalization failed: %v", err), nil)
	}

	return e.compileSearchCountSQL(sq)
}

