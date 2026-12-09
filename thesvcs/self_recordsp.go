package thesvcs

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/modules"
	"valluvapp/persistence"
	"valluvapp/shared"

	"github.com/gin-gonic/gin"
)

func colMatchesAnyAttr(col *dmodelcore.Column, attrs ...string) bool {
	if col == nil {
		return false
	}
	for _, attr := range attrs {
		if strings.EqualFold(col.FieldName, attr) || strings.EqualFold(col.ColumnName, core.ToSnakeCase(attr)) {
			return true
		}
	}
	return false
}

func isSelfSystemTextColumn(col *dmodelcore.Column) bool {
	return colMatchesAnyAttr(col,
		core.TYPE_NAME_ATTR_NAME,
		core.CREATED_BY_ATTR_NAME,
		core.LAST_UPDATED_BY_ATTR_NAME,
	)
}

func isSelfExcludedProjectionColumn(col *dmodelcore.Column) bool {
	if col == nil || col.IsFK {
		return true
	}
	return colMatchesAnyAttr(col,
		core.TYPE_NAME_ATTR_NAME,
		core.TYPE_VERSION_ATTR_NAME,
		core.DEACTIVATED_ON_ATTR_NAME,
		core.ACTIVE_ATTR_NAME,
		core.TENANT_ID_ATTR_NAME,
		core.CREATED_BY_ATTR_NAME,
		core.LAST_UPDATED_BY_ATTR_NAME,
		core.VERSION_ATTR_NAME,
	)
}

func buildSelfRootSummary(ctx context.Context, graph *modules.SelfCareGraph) map[string]any {
	if graph == nil || graph.Topology == nil {
		return nil
	}
	mod, err := modules.GetModule(graph.Topology.RootModule)
	if err != nil || mod == nil {
		return nil
	}
	resp := mod.Execute(ctx, &modules.Request{
		Path:         fmt.Sprintf("/%s/%d", graph.Topology.RootEntity, graph.Scope.RootID),
		Method:       http.MethodGet,
		Params:       map[string][]string{shared.ParamDepth: {"0"}},
		HydrateDepth: 0,
	})
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil
	}
	rawBytes, merr := json.Marshal(resp.Payload)
	if merr != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(rawBytes, &m) != nil {
		return nil
	}
	redacted := graph.RedactMap(graph.Topology.RootEntity, m)
	redacted["_displayLabel"] = formatEntityDisplayLabel(graph.Topology.RootTable, m, graph.Scope.RootID)
	redacted["_entity"] = graph.Topology.RootEntity
	redacted["_module"] = graph.Topology.RootModule
	return redacted
}

func formatEntityDisplayLabel(tbl *dmodelcore.Table, row map[string]any, id uint64) string {
	if tbl == nil || row == nil {
		return fmt.Sprintf("#%d", id)
	}
	if len(tbl.DisplayFields) > 0 {
		var vals []string
		for _, df := range tbl.DisplayFields {
			if v, ok := row[df]; ok && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
				vals = append(vals, strings.TrimSpace(fmt.Sprint(v)))
			}
		}
		if len(vals) > 0 {
			return strings.Join(vals, " · ")
		}
	}
	for _, k := range []string{"ClaimNumber", "BillNumber", "AuthNumber", "AccountNumber", "CertificateNumber", "AdmissionNumber", "VisitNumber", "PolicyNumber", "MemberNumber", "DependentNumber", "CIF", "MRN", "TreatmentName", "PlanName", "RequestNumber", "Title", "Name", "Code"} {
		if v, ok := row[k]; ok && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return fmt.Sprintf("%s #%d", tbl.TypeName, id)
}

func handleSelfListRecords(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	entParam := strings.TrimSpace(c.Param("entity"))
	modName, tbl, allowed := graph.ResolveAllowedTable("", entParam)
	if !allowed || tbl == nil || modName == "" {
		c.JSON(http.StatusNotFound, asErrorH("Entity not available"))
		return
	}
	if modName == "core" && tbl.TypeName != "Address" {
		c.JSON(http.StatusNotFound, asErrorH("Use /sr or /lookups for core operational entities"))
		return
	}

	scopeWhere, hasScope := graph.BuildScopeWherePredicate(modName, tbl.TypeName)
	if !hasScope {
		c.JSON(http.StatusNotFound, asErrorH("Entity not available"))
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery(shared.ParamPage, "1"))
	if page <= 0 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.DefaultQuery(shared.ParamPageSize, "20"))
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	sortExpr := strings.TrimSpace(c.DefaultQuery(shared.ParamSort, "-"+core.ID_ATTR_NAME))

	whereAnd := []any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: graph.TenantID},
		scopeWhere,
	}
	if modules.HasActiveColumn(tbl) {
		whereAnd = append(whereAnd, map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true})
	}

	// Optional parent filter (e.g. ?parentEntity=Dependent&parentId=5)
	parentEnt := strings.TrimSpace(c.Query("parentEntity"))
	parentIDStr := strings.TrimSpace(c.Query("parentId"))
	if parentEnt != "" && parentIDStr != "" {
		if pid, err := strconv.ParseUint(parentIDStr, 10, 64); err == nil && pid > 0 {
			for _, rel := range tbl.Relations {
				if rel.RelType == dmodelcore.BelongsTo && rel.ForeignKey != "" &&
					(strings.EqualFold(rel.TargetTypeName, parentEnt) || strings.EqualFold(rel.FieldName, parentEnt)) {
					whereAnd = append(whereAnd, map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: rel.ForeignKey, shared.QueryKeyValue: pid})
					break
				}
			}
		}
	}

	// Optional quick text search across searchable/string fields
	search := strings.TrimSpace(c.Query("search"))
	if search != "" {
		var searchOr []any
		for _, col := range tbl.Columns {
			if col.IsPK || col.IsFK || col.GoType == nil {
				continue
			}
			if col.GoType.Kind() == reflect.String &&
				!isSelfSystemTextColumn(&col) &&
				!graph.IsFieldHidden(tbl.TypeName, col.FieldName) {
				searchOr = append(searchOr, map[string]any{
					shared.QueryKeyOp: string(shared.OpLike), shared.QueryKeyField: col.FieldName, shared.QueryKeyValue: "%" + search + "%",
				})
				if len(searchOr) >= 6 {
					break
				}
			}
		}
		if len(searchOr) > 0 {
			whereAnd = append(whereAnd, map[string]any{shared.QueryKeyOr: searchOr})
		}
	}

	// Build clean scalar projection excluding hidden fields & system audit columns
	var proj []string
	for _, col := range tbl.Columns {
		if isSelfExcludedProjectionColumn(&col) || graph.IsFieldHidden(tbl.TypeName, col.FieldName) {
			continue
		}
		proj = append(proj, col.FieldName)
	}
	if len(proj) == 0 {
		proj = []string{core.ID_ATTR_NAME}
	}

	targetMod, merr := modules.GetModule(modName)
	if merr != nil || targetMod == nil || targetMod.GetSchema() == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Module unavailable"))
		return
	}
	dbCtx, derr := persistence.GetDatabase(ctx)
	if derr != nil || dbCtx == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Database unavailable"))
		return
	}

	spec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       tbl.TypeName,
			shared.QueryKeyProjection: proj,
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: whereAnd},
		},
	}

	rows, cols, total, qerr := queryScopedProjectionRows(ctx, dbCtx, targetMod.GetSchema(), spec, sortExpr, page, pageSize)
	if qerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(fmt.Sprintf("Failed querying records: %v", qerr)))
		return
	}

	redacted := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		rm := graph.RedactMap(tbl.TypeName, r)
		rm["_displayLabel"] = formatEntityDisplayLabel(tbl, rm, core.Extract[uint64](rm[core.ID_ATTR_NAME]))
		redacted = append(redacted, rm)
	}

	tier := "tier1"
	if graph.IsTier2(tbl.TypeName) {
		tier = "tier2"
	} else if modName == "core" {
		tier = "tier3"
	}

	c.JSON(http.StatusOK, gin.H{
		"entity":        tbl.TypeName,
		"module":        modName,
		"tier":          tier,
		"i18nKey":       fmt.Sprintf("%s.%s._label", modName, tbl.TypeName),
		"records":       redacted,
		"columns":       cols,
		"total_records": total,
		"page":          page,
		"page_size":     pageSize,
	})
}

func handleSelfGetRecord(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	entParam := strings.TrimSpace(c.Param("entity"))
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, asErrorH("Invalid record ID"))
		return
	}

	modName, tbl, allowed := graph.ResolveAllowedTable("", entParam)
	if !allowed || tbl == nil {
		c.JSON(http.StatusNotFound, asErrorH("Record not found"))
		return
	}
	accessOK, aerr := graph.VerifyRecordAccess(ctx, modName, tbl.TypeName, id)
	if aerr != nil || !accessOK {
		c.JSON(http.StatusNotFound, asErrorH("Record not found"))
		return
	}

	mod, merr := modules.GetModule(modName)
	if merr != nil || mod == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Module unavailable"))
		return
	}
	depth := 1
	if graph.IsTier2(tbl.TypeName) {
		depth = 0
	}
	resp := mod.Execute(ctx, &modules.Request{
		Path:         fmt.Sprintf("/%s/%d", tbl.TypeName, id),
		Method:       http.MethodGet,
		Params:       map[string][]string{shared.ParamDepth: {strconv.Itoa(depth)}},
		HydrateDepth: depth,
	})
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		c.JSON(http.StatusNotFound, asErrorH("Record not found"))
		return
	}
	rawBytes, _ := json.Marshal(resp.Payload)
	var recMap map[string]any
	if json.Unmarshal(rawBytes, &recMap) != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Failed decoding record"))
		return
	}
	recMap = graph.RedactMap(tbl.TypeName, recMap)
	recMap["_displayLabel"] = formatEntityDisplayLabel(tbl, recMap, id)

	// Collect child collection descriptors (Tier 1) and linked SRs / Attachments (Tier 3)
	type childNav struct {
		Entity  string `json:"entity"`
		I18nKey string `json:"i18nKey"`
	}
	var children []childNav
	if graph.IsTier1(tbl.TypeName) {
		for _, childEnt := range graph.Topology.Tier1Order {
			for _, edge := range graph.Topology.Tier1Parents[childEnt] {
				if edge.ParentType == tbl.TypeName {
					children = append(children, childNav{
						Entity:  childEnt,
						I18nKey: fmt.Sprintf("%s.%s._label", modName, childEnt),
					})
					break
				}
			}
		}
	}

	var linkedSRs []map[string]any
	var linkedAtts []map[string]any
	if graph.IsTier1(tbl.TypeName) {
		if srs, sErr := fetchCustomerServiceRequests(ctx, graph); sErr == nil {
			for _, sr := range srs {
				if modules.NormalizeEntityKey(sr.EntityTypeName) == modules.NormalizeEntityKey(tbl.TypeName) ||
					modules.NormalizeEntityKey(sr.EntityTypeName) == modules.NormalizeEntityKey(modName+"model."+tbl.TypeName) {
					if sr.EntityId == id {
						linkedSRs = append(linkedSRs, modules.SanitizeServiceRequestForCustomer(sr))
					}
				}
			}
		}
		linkedAtts = fetchAttachmentsForTarget(ctx, tbl.TypeName, modName, id)
	}

	c.JSON(http.StatusOK, gin.H{
		"entity":           tbl.TypeName,
		"module":           modName,
		"i18nKey":          fmt.Sprintf("%s.%s._label", modName, tbl.TypeName),
		"isTier1":          graph.IsTier1(tbl.TypeName),
		"record":           recMap,
		"childCollections": children,
		"serviceRequests":  linkedSRs,
		"attachments":      linkedAtts,
	})
}

func queryScopedProjectionRows(
	ctx context.Context,
	dbCtx *persistence.DBContext,
	schema *dmodelcore.Schema,
	spec map[string]any,
	sortExpr string,
	page int,
	pageSize int,
) ([]map[string]any, []shared.GridColumn, int64, error) {
	countSQL, countArgs, cerr := dbCtx.Engine.BuildSearchCountQuery(schema, shared.QueryKeyRoot, spec)
	if cerr != nil {
		return nil, nil, 0, cerr
	}
	var totalRecords int64
	if err := dbCtx.DB.QueryRowContext(ctx, countSQL, countArgs...).Scan(&totalRecords); err != nil && err != sql.ErrNoRows {
		return nil, nil, 0, err
	}

	offset := (page - 1) * pageSize
	if offset < 0 {
		offset = 0
	}
	qSQL, qArgs, cols, berr := dbCtx.Engine.BuildSearchWindowQueryWithColumns(schema, shared.QueryKeyRoot, spec, sortExpr, pageSize, offset)
	if berr != nil {
		return nil, nil, 0, berr
	}

	rows, qerr := dbCtx.DB.QueryContext(ctx, qSQL, qArgs...)
	if qerr != nil {
		return nil, nil, 0, qerr
	}
	defer rows.Close()

	colNames, err := rows.Columns()
	if err != nil {
		return nil, nil, 0, err
	}

	out := make([]map[string]any, 0)
	for rows.Next() {
		vals := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if serr := rows.Scan(ptrs...); serr != nil {
			continue
		}
		rec := make(map[string]any, len(colNames))
		for i, name := range colNames {
			v := vals[i]
			if b, ok := v.([]byte); ok {
				rec[name] = string(b)
			} else {
				rec[name] = v
			}
		}
		out = append(out, rec)
	}
	return out, cols, totalRecords, rows.Err()
}
