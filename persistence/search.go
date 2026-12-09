package persistence

import (
	"fmt"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/shared"
)

// PredicateOp identifies a filter operator in SearchQuerySpec / library queries.
type PredicateOp = shared.PredicateOp

const (
	OpEq          = shared.OpEq
	OpEqEq        = shared.OpEqEq
	OpNe          = shared.OpNe
	OpNeq         = shared.OpNeq
	OpNeqExc      = shared.OpNeqExc
	OpNeqLtGt     = shared.OpNeqLtGt
	OpGt          = shared.OpGt
	OpLte         = shared.OpLte
	OpGte         = shared.OpGte
	OpLt          = shared.OpLt
	OpIn          = shared.OpIn
	OpInSubquery  = shared.OpInSubquery
	OpExists      = shared.OpExists
	OpNotExists   = shared.OpNotExists
	OpEqSubquery  = shared.OpEqSubquery
	OpIsNull      = shared.OpIsNull
	OpIsNullUS    = shared.OpIsNullUS
	OpIsNotNull   = shared.OpIsNotNull
	OpIsNotNullUS = shared.OpIsNotNullUS
	OpLike        = shared.OpLike
	OpIlike       = shared.OpIlike
)

// BuildSearchQuery generates a SQL SELECT statement based on a Go-field-based query specification.
// rootAlias is the alias for the primary entity in the FROM clause.
// spec is a dict-of-dicts describing projections, joins, and predicates using Go struct field names.
func (e *RepositoryEngine) BuildSearchQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any) (string, []any, error) {
	sql, args, _, err := e.BuildSearchQueryWithColumns(registry, rootAlias, spec)
	return sql, args, err
}

// BuildSearchQueryWithColumns generates a SQL SELECT statement along with canonical GridColumn metadata.
func (e *RepositoryEngine) BuildSearchQueryWithColumns(registry *dmodelcore.Schema, rootAlias string, spec map[string]any) (string, []any, []shared.GridColumn, error) {
	sq, err := normalizeSearchQuery(registry, rootAlias, spec)
	if err != nil {
		return "", nil, nil, core.AsErr(ErrNormalizationFail, fmt.Sprintf("normalization failed: %v", err), nil)
	}

	return e.compileSearchSQLWithColumns(sq)
}

// BuildSearchWindowQuery generates a windowed SQL SELECT statement with sorting, limit, and offset.
func (e *RepositoryEngine) BuildSearchWindowQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any, sort string, limit int, offset int) (string, []any, error) {
	sql, args, _, err := e.BuildSearchWindowQueryWithColumns(registry, rootAlias, spec, sort, limit, offset)
	return sql, args, err
}

// BuildSearchWindowQueryWithColumns generates a windowed SQL SELECT statement along with canonical GridColumn metadata.
func (e *RepositoryEngine) BuildSearchWindowQueryWithColumns(registry *dmodelcore.Schema, rootAlias string, spec map[string]any, sort string, limit int, offset int) (string, []any, []shared.GridColumn, error) {
	sq, err := normalizeSearchQuery(registry, rootAlias, spec)
	if err != nil {
		return "", nil, nil, core.AsErr(ErrNormalizationFail, fmt.Sprintf("normalization failed: %v", err), nil)
	}
	sq.Sort = sort
	sq.Limit = limit
	sq.Offset = offset

	return e.compileSearchSQLWithColumns(sq)
}

// BuildSearchCountQuery generates a SQL SELECT COUNT(*) statement based on the query specification.
func (e *RepositoryEngine) BuildSearchCountQuery(registry *dmodelcore.Schema, rootAlias string, spec map[string]any) (string, []any, error) {
	sq, err := normalizeSearchQuery(registry, rootAlias, spec)
	if err != nil {
		return "", nil, core.AsErr(ErrNormalizationFail, fmt.Sprintf("normalization failed: %v", err), nil)
	}

	return e.compileSearchCountSQL(sq)
}

