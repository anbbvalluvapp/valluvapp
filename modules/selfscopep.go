package modules

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/persistence"
	"valluvapp/shared"
)

const (
	selfScopeCacheTTL = 30 * time.Second
	maxScopeBFSDepth  = 5
	maxCachedEntityID = 2000
)

var (
	selfGraphMu    sync.RWMutex
	selfGraphCache = make(map[string]*SelfCareGraph)

	defaultHiddenFields = map[string]bool{
		"passwordhash": true,
		"rawresponse":  true,
	}

	defaultCatalogChildren = map[string][]string{
		"Policy":           {"PolicyBenefit"},
		"TreatmentPackage": {"PackageComponent"},
	}

	internalNotePrefixes = []string{
		"[AI Triage]",
		"[Auto-Assign]",
		"[Queue]",
		"[Assignment]",
		"[Group Reroute]",
		"[Bulk Transfer]",
	}
)

func selfGraphCacheKey(mnemonic string, selfUserID uint64) string {
	return fmt.Sprintf("%s|%d", strings.ToLower(strings.TrimSpace(mnemonic)), selfUserID)
}

func normalizeEntityKey(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndex(s, "."); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.ToLower(strings.ReplaceAll(s, "_", ""))
}

func appendActiveWhere(where []any, tbl *dmodelcore.Table) []any {
	if HasActiveColumn(tbl) {
		return append(where, map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true})
	}
	return where
}

func polymorphicAliasesForTable(moduleName string, tbl *dmodelcore.Table) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		k := normalizeEntityKey(s)
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if tbl != nil {
		add(tbl.TypeName)
		add(tbl.TableName)
		if tbl.Type != nil {
			_, _, qn := core.GetQualifiedName(tbl.Type)
			add(qn)
		}
		add(moduleName + "model." + tbl.TypeName)
	}
	return out
}

func queryChildIDsByEdge(
	ctx context.Context,
	dbCtx *persistence.DBContext,
	schema *dmodelcore.Schema,
	tenantID uint64,
	edge ParentEdge,
	parentIDs []uint64,
) ([]uint64, bool) {
	if len(parentIDs) == 0 {
		return nil, false
	}
	var spec map[string]any
	limit := maxCachedEntityID + 1

	switch edge.Kind {
	case EdgeHasMany, EdgeOwnershipM2M:
		pWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: parentIDs},
		}, edge.ParentTable)
		cWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		}, edge.ChildTable)
		spec = map[string]any{
			shared.QueryKeyRoot: map[string]any{
				shared.QueryKeyType:       edge.ParentType,
				shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
				shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: pWhere},
				shared.QueryKeyJoins: map[string]any{
					edge.ParentRelName: map[string]any{
						shared.QueryKeyType:       edge.ChildType,
						shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
						shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: cWhere},
					},
				},
			},
		}
		qSQL, qArgs, err := dbCtx.Engine.BuildSearchWindowQuery(schema, shared.QueryKeyRoot, spec, "", limit, 0)
		if err != nil {
			return nil, false
		}
		rows, qerr := dbCtx.DB.QueryContext(ctx, qSQL, qArgs...)
		if qerr != nil {
			return nil, false
		}
		defer rows.Close()
		var out []uint64
		for rows.Next() {
			var pID, cID uint64
			if rows.Scan(&pID, &cID) == nil && cID > 0 {
				out = append(out, cID)
			}
		}
		return out, len(out) > maxCachedEntityID

	case EdgeReverseBelongsTo:
		cWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		}, edge.ChildTable)
		pWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: parentIDs},
		}, edge.ParentTable)
		spec = map[string]any{
			shared.QueryKeyRoot: map[string]any{
				shared.QueryKeyType:       edge.ChildType,
				shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
				shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: cWhere},
				shared.QueryKeyJoins: map[string]any{
					edge.ChildRelName: map[string]any{
						shared.QueryKeyType:       edge.ParentType,
						shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
						shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: pWhere},
					},
				},
			},
		}
		qSQL, qArgs, err := dbCtx.Engine.BuildSearchWindowQuery(schema, shared.QueryKeyRoot, spec, core.ID_ATTR_NAME, limit, 0)
		if err != nil {
			return nil, false
		}
		rows, qerr := dbCtx.DB.QueryContext(ctx, qSQL, qArgs...)
		if qerr != nil {
			return nil, false
		}
		defer rows.Close()
		var out []uint64
		for rows.Next() {
			var cID, pID uint64
			if rows.Scan(&cID, &pID) == nil && cID > 0 {
				out = append(out, cID)
			}
		}
		return out, len(out) > maxCachedEntityID
	}
	return nil, false
}

func queryTier2IDs(
	ctx context.Context,
	dbCtx *persistence.DBContext,
	schema *dmodelcore.Schema,
	tenantID uint64,
	src Tier2SourceEdge,
	srcIDs []uint64,
) []uint64 {
	if len(srcIDs) == 0 {
		return nil
	}
	srcTbl, _ := schema.GetTableForName(src.SourceType)
	sWhere := appendActiveWhere([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
		map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: srcIDs},
	}, srcTbl)
	tWhere := appendActiveWhere([]any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
	}, src.TargetTable)
	spec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       src.SourceType,
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: sWhere},
			shared.QueryKeyJoins: map[string]any{
				src.RelName: map[string]any{
					shared.QueryKeyType:       src.TargetType,
					shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
					shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: tWhere},
				},
			},
		},
	}
	qSQL, qArgs, err := dbCtx.Engine.BuildSearchWindowQuery(schema, shared.QueryKeyRoot, spec, "", maxCachedEntityID, 0)
	if err != nil {
		return nil
	}
	rows, qerr := dbCtx.DB.QueryContext(ctx, qSQL, qArgs...)
	if qerr != nil {
		return nil
	}
	defer rows.Close()
	var out []uint64
	for rows.Next() {
		var sID, tID uint64
		if rows.Scan(&sID, &tID) == nil && tID > 0 {
			out = append(out, tID)
		}
	}
	return out
}

func matchSingleChildByParent(
	ctx context.Context,
	dbCtx *persistence.DBContext,
	schema *dmodelcore.Schema,
	tenantID uint64,
	edge ParentEdge,
	childID uint64,
	parentIDs []uint64,
) bool {
	var spec map[string]any
	switch edge.Kind {
	case EdgeHasMany, EdgeOwnershipM2M:
		pWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: parentIDs},
		}, edge.ParentTable)
		cWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: childID},
		}, edge.ChildTable)
		spec = map[string]any{
			shared.QueryKeyRoot: map[string]any{
				shared.QueryKeyType:       edge.ParentType,
				shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
				shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: pWhere},
				shared.QueryKeyJoins: map[string]any{
					edge.ParentRelName: map[string]any{
						shared.QueryKeyType:       edge.ChildType,
						shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
						shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: cWhere},
					},
				},
			},
		}
	case EdgeReverseBelongsTo:
		cWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: childID},
		}, edge.ChildTable)
		pWhere := appendActiveWhere([]any{
			map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenantID},
			map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: parentIDs},
		}, edge.ParentTable)
		spec = map[string]any{
			shared.QueryKeyRoot: map[string]any{
				shared.QueryKeyType:       edge.ChildType,
				shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
				shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: cWhere},
				shared.QueryKeyJoins: map[string]any{
					edge.ChildRelName: map[string]any{
						shared.QueryKeyType:       edge.ParentType,
						shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
						shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: pWhere},
					},
				},
			},
		}
	default:
		return false
	}
	qSQL, qArgs, err := dbCtx.Engine.BuildSearchWindowQuery(schema, shared.QueryKeyRoot, spec, "", 1, 0)
	if err != nil {
		return false
	}
	var a, b uint64
	return dbCtx.DB.QueryRowContext(ctx, qSQL, qArgs...).Scan(&a, &b) == nil && a > 0 && b > 0
}
