// File: modules/base/basep.go
package modbase

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/persistence"
	"valluvapp/shared"
)

func normalizeDateFields(schema *dmodelcore.Schema, table *dmodelcore.Table, raw any) {
	if table == nil || raw == nil {
		return
	}
	if rawSlice, ok := raw.([]any); ok {
		for _, item := range rawSlice {
			normalizeDateFields(schema, table, item)
		}
		return
	}
	rawMap, ok := raw.(map[string]any)
	if !ok {
		return
	}

	// 1. Normalize temporal columns on current table
	for _, col := range table.Columns {
		if col.Temporality != dmodelcore.Date && col.Temporality != dmodelcore.DateTime && col.Temporality != dmodelcore.Timestamp {
			continue
		}
		for k, v := range rawMap {
			if strings.EqualFold(k, col.FieldName) {
				if s, isStr := v.(string); isStr && len(s) == 10 && s[4] == '-' && s[7] == '-' {
					rawMap[k] = s + "T00:00:00Z"
				}
				break
			}
		}
	}

	// 2. Recurse into relations
	if schema == nil {
		return
	}
	for _, rel := range table.Relations {
		for k, childRaw := range rawMap {
			if strings.EqualFold(k, rel.FieldName) {
				targetTable := schema.GetTableForType(context.Background(), rel.RelatedToType)
				if targetTable != nil {
					normalizeDateFields(schema, targetTable, childRaw)
				}
				break
			}
		}
	}
}

func (p *Pipeline) verifyContext(ctx context.Context, req *modules.Request) (context.Context, *modules.Response) {
	if p == nil || p.Module == nil || req == nil {
		return ctx, modules.CreateResponse(http.StatusInternalServerError,
			core.AsErr(core.ErrSystem, "invalid pipeline context or request"))
	}
	path := strings.Trim(strings.ToLower(req.Path), "/")
	if p.Module.IsTenant(path) {
		// Reading, creating, updating or deactivating the Tenant record itself
		// is a system-level operation and must never be gated by that same
		// tenant's own active/window state - otherwise an expired or
		// deactivated tenant could never be loaded in order to fix it.
		// Preserve any non-system caller mnemonic before swapping TenantConfig so
		// direct in-process callers cannot accidentally elevate to isSystem = true.
		if _, hasMnemonic := core.GetTenantMnemonic(ctx); !hasMnemonic {
			if origCfg, ok := core.GetTenantConfig(ctx); ok && strings.TrimSpace(origCfg.Mnemonic) != "" &&
				!strings.HasPrefix(strings.ToLower(strings.TrimSpace(origCfg.Mnemonic)), "sys") {
				ctx = core.WithTenantMnemonic(ctx, origCfg.Mnemonic)
			}
		}
		return core.WithTenantConfig(ctx, core.GetSysContext().GetConfig()), nil
	}
	if _, ok := core.GetTenantConfig(ctx); !ok {
		return ctx, modules.CreateResponse(http.StatusInternalServerError,
			core.AsErr(core.ErrInvalidMnemonic, path))
	}
	return ctx, nil
}

func (p *Pipeline) authorizeLibraryRequest(ctx context.Context, req *modules.Request) core.Err {
	if req == nil {
		return nil
	}
	cleanPath := strings.Trim(req.Path, "/")
	switch req.Method {
	case http.MethodGet:
		rest := strings.TrimSpace(strings.TrimPrefix(cleanPath, shared.PathLibrary))
		rest = strings.TrimPrefix(rest, "/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
			return nil
		}
		expanded := p.resolveShorthand(parts[0])
		var targetTable *dmodelcore.Table
		if schema := p.Module.GetSchema(); schema != nil {
			if t, ok := schema.GetTableForName(expanded); ok {
				targetTable = t
			}
		}
		if targetTable == nil {
			if _, _, t, cerr := modules.ResolveForName(expanded); cerr == nil {
				targetTable = t
			}
		}
		if targetTable != nil {
			mod, ent := modules.ResolveTableAuthzTarget(targetTable, "")
			return modules.Authorize(ctx, mod, ent, modules.ActionRead)
		}
	case http.MethodPost:
		if len(bytes.TrimSpace(req.Body)) == 0 {
			return nil
		}
		var spec map[string]any
		if err := json.Unmarshal(req.Body, &spec); err != nil {
			return nil
		}
		for alias, nodeVal := range spec {
			switch alias {
			case shared.ParamPage, shared.ParamPageSize, shared.ParamPageSizeCamel, shared.ParamLimit, shared.ParamStartingRow, shared.ParamStartingRowCamel, shared.ParamOffset, shared.ParamSort, shared.ParamIncludeDeletedSnake, shared.ParamIncludeDeleted:
				continue
			}
			if cerr := p.authorizeSpecNode(ctx, nodeVal); cerr != nil {
				return cerr
			}
		}
	}
	return nil
}

func (p *Pipeline) authorizeSpecNode(ctx context.Context, nodeVal any) core.Err {
	node, ok := nodeVal.(map[string]any)
	if !ok {
		return nil
	}
	if typeName, ok := node[shared.QueryKeyType].(string); ok && strings.TrimSpace(typeName) != "" {
		if _, _, table, cerr := modules.ResolveForName(typeName); cerr == nil && table != nil {
			modName, entName := modules.ResolveTableAuthzTarget(table, "")
			if aerr := modules.Authorize(ctx, modName, entName, modules.ActionRead); aerr != nil {
				return aerr
			}
		}
	}
	if joins, ok := node[shared.QueryKeyJoins].(map[string]any); ok {
		for _, joinVal := range joins {
			if cerr := p.authorizeSpecNode(ctx, joinVal); cerr != nil {
				return cerr
			}
		}
	}
	if whereMap, ok := node[shared.QueryKeyWhere].(map[string]any); ok {
		if cerr := p.authorizeWhereSubqueries(ctx, whereMap); cerr != nil {
			return cerr
		}
	}
	return nil
}

func (p *Pipeline) authorizeWhereSubqueries(ctx context.Context, whereMap map[string]any) core.Err {
	for _, listKey := range []string{shared.QueryKeyAnd, shared.QueryKeyOr} {
		if list, ok := whereMap[listKey].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					if cerr := p.authorizeWhereSubqueries(ctx, m); cerr != nil {
						return cerr
					}
				}
			}
		}
	}
	if subqMap, ok := whereMap[shared.QueryKeySubquery].(map[string]any); ok {
		for sqAlias, sqVal := range subqMap {
			if sqAlias == shared.QueryKeyRoot {
				if _, isStr := sqVal.(string); isStr {
					continue
				}
			}
			if cerr := p.authorizeSpecNode(ctx, sqVal); cerr != nil {
				return cerr
			}
		}
	}
	return nil
}

func (p *Pipeline) authorizeSegments(ctx context.Context, req *modules.Request, segments []Segment, payload any) core.Err {
	if req == nil || len(segments) == 0 {
		return nil
	}
	leafIdx := len(segments) - 1
	switch req.Method {
	case http.MethodGet:
		for _, seg := range segments {
			if seg.Table == nil {
				continue
			}
			mod, ent := modules.ResolveTableAuthzTarget(seg.Table, "")
			if cerr := modules.Authorize(ctx, mod, ent, modules.ActionRead); cerr != nil {
				return cerr
			}
		}
	case http.MethodDelete:
		for i := 0; i < leafIdx; i++ {
			if segments[i].Table == nil {
				continue
			}
			mod, ent := modules.ResolveTableAuthzTarget(segments[i].Table, "")
			if cerr := modules.Authorize(ctx, mod, ent, modules.ActionRead); cerr != nil {
				return cerr
			}
		}
		leaf := segments[leafIdx]
		if leaf.Table != nil {
			if leaf.Relation != nil && leaf.Relation.RelType == dmodelcore.ManyToMany && leafIdx >= 1 && segments[leafIdx-1].Table != nil {
				pMod, pEnt := modules.ResolveTableAuthzTarget(segments[leafIdx-1].Table, "")
				if cerr := modules.Authorize(ctx, pMod, pEnt, modules.ActionUpdate); cerr != nil {
					return cerr
				}
				lMod, lEnt := modules.ResolveTableAuthzTarget(leaf.Table, "")
				return modules.Authorize(ctx, lMod, lEnt, modules.ActionRead)
			}
			mod, ent := modules.ResolveTableAuthzTarget(leaf.Table, "")
			return modules.Authorize(ctx, mod, ent, modules.ActionDelete)
		}
	case http.MethodPost:
		for i := 0; i < leafIdx; i++ {
			if segments[i].Table == nil {
				continue
			}
			mod, ent := modules.ResolveTableAuthzTarget(segments[i].Table, "")
			if cerr := modules.Authorize(ctx, mod, ent, modules.ActionRead); cerr != nil {
				return cerr
			}
		}
		leaf := segments[leafIdx]
		if leaf.Table == nil || payload == nil {
			return nil
		}
		needCreate, needUpdate := false, false
		inspectItem := func(item any) {
			if ent, ok := item.(core.EntityType); ok {
				if ent.GetId() == 0 {
					needCreate = true
				} else {
					needUpdate = true
				}
			}
		}
		val := reflect.ValueOf(payload)
		if val.Kind() == reflect.Pointer {
			if val.Elem().Kind() == reflect.Slice {
				val = val.Elem()
			}
		}
		if val.Kind() == reflect.Slice {
			for i := 0; i < val.Len(); i++ {
				elem := val.Index(i)
				if elem.Kind() == reflect.Pointer && !elem.IsNil() {
					inspectItem(elem.Interface())
				} else if elem.CanAddr() {
					inspectItem(elem.Addr().Interface())
				}
			}
		} else {
			inspectItem(payload)
		}
		mod, ent := modules.ResolveTableAuthzTarget(leaf.Table, "")
		if needCreate {
			if cerr := modules.Authorize(ctx, mod, ent, modules.ActionCreate); cerr != nil {
				return cerr
			}
		}
		if needUpdate {
			if cerr := modules.Authorize(ctx, mod, ent, modules.ActionUpdate); cerr != nil {
				return cerr
			}
		}
	}
	return nil
}

func (p *Pipeline) buildFinalResponse(data any) *modules.Response {
	return modules.CreateResponse(http.StatusOK, modules.AsHeader("X-VA-Generated", time.Now()), data)
}

func (p *Pipeline) getMnemonic(ctx context.Context) string {
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
		return cfg.Mnemonic
	}
	if m, ok := core.GetTenantMnemonic(ctx); ok && m != "" {
		return m
	}
	if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok && t.Mnemonic != "" {
		return t.Mnemonic
	}
	return ""
}

var afterHooksKey = core.TypedContextKey[*[]pendingAfterHook]{Name: "afterHooks"}

type pendingAfterHook struct {
	milestone shared.HookMilestone
	table     *dmodelcore.Table
	current   any
	before    any
}

func enqueueAfterHook(ctx context.Context, h pendingAfterHook) {
	if q, ok := core.GetValue(ctx, afterHooksKey); ok && q != nil {
		*q = append(*q, h)
	}
}

func entityHookKey(table *dmodelcore.Table) string {
	if table.SchemaName != "" {
		return table.SchemaName + "." + table.TypeName
	}
	return table.TypeName
}

func (p *Pipeline) runEntityHook(ctx context.Context, milestone shared.HookMilestone, table *dmodelcore.Table, current any, before any) core.Err {
	if table == nil || current == nil {
		return nil
	}
	mnemonic := p.getMnemonic(ctx)
	serr := shared.RunEntityHook(ctx, mnemonic, milestone, entityHookKey(table), before, current)
	if serr != nil {
		return core.AsErr(serr.Code(), serr.Error())
	}
	return nil
}

func (p *Pipeline) runAfterEntityHook(ctx context.Context, milestone shared.HookMilestone, table *dmodelcore.Table, current any, before any, execErr core.Err) {
	if table == nil || current == nil {
		return
	}
	var sErr shared.Err
	if execErr != nil {
		sErr = shared.AsErr(execErr.Code(), execErr.Error())
	}
	shared.RunAfterEntityHook(ctx, p.getMnemonic(ctx), milestone, entityHookKey(table), before, current, sErr)
}

// Get the Column object matching the fieldName or columnName
func (p *Pipeline) getPKColumn(table *dmodelcore.Table) (dmodelcore.Column, bool) {
	for _, col := range table.Columns {
		if col.IsPK {
			return col, true
		}
	}
	return dmodelcore.Column{}, false
}

func (p *Pipeline) doSearch(ctx context.Context, req *modules.Request) *modules.Response {
	switch req.Method {
	case http.MethodGet:
		return p.searchGet(ctx, req)
	case http.MethodPost:
		return p.searchPost(ctx, req)
	}
	return modules.CreateResponse(http.StatusMethodNotAllowed, core.AsErr(ErrMethodNotSupported, req.Method))
}

// parsePath processes a request path into path Segments using this pipeline's module schema
// and entity-name aliases.
func (p *Pipeline) parsePath(path string, maxPathSegments int) ([]Segment, core.Err) {
	schema := p.Module.GetSchema()
	entitiesMap := p.Module.GetEntitiesMap()
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return nil, core.AsErr(ErrPathEmpty)
	}
	if len(parts) > maxPathSegments {
		return nil, core.AsErr(ErrPathTooDeep, fmt.Sprintf("path exceeds maximum depth of %d segments",
			maxPathSegments))
	}
	var segments []Segment
	for i := range parts {
		// for i := 0; i < len(parts); i++ {
		token := parts[i]
		if i%2 == 0 {
			entityName := token
			if name, ok := entitiesMap[token]; ok {
				entityName = name
			} else {
				for k, v := range entitiesMap {
					if strings.EqualFold(k, token) || strings.EqualFold(v, token) {
						entityName = v
						break
					}
				}
			}
			table, exists := schema.GetTableForName(entityName)
			if !exists {
				shorthand := p.resolveShorthand(token)
				if shorthand != "" && shorthand != token {
					entityName = shorthand
					table, exists = schema.GetTableForName(entityName)
				}
			}
			if !exists && len(segments) > 0 {
				prevTable := segments[len(segments)-1].Table
				matchedRel, foundRel := prevTable.FindRelation(token)
				if !foundRel {
					matchedRel, foundRel = prevTable.FindRelation(entityName)
				}
				if foundRel {
					for _, otherSchema := range dmodelcore.GetSchemas() {
						if t, found := otherSchema.GetTableForName(matchedRel.TargetTypeName); found {
							table = t
							exists = true
							entityName = t.TypeName
							break
						}
					}
				}
			}
			if !exists {
				for _, otherSchema := range dmodelcore.GetSchemas() {
					if t, found := otherSchema.GetTableForName(entityName); found {
						table = t
						exists = true
						break
					}
				}
			}
			if !exists {
				return nil, core.AsErr(ErrUnknownEntity, entityName)
			}
			entityName = table.TypeName
			var rel *dmodelcore.Relation
			if len(segments) > 0 {
				prevTable := segments[len(segments)-1].Table
				found := false
				if r, ok := prevTable.FindRelation(token); ok && strings.EqualFold(r.TargetTypeName, table.Type.Name()) {
					rel, found = r, true
				} else if r, ok := prevTable.FindRelation(entityName); ok {
					rel, found = r, true
				}
				if !found {
					prevEntity := segments[len(segments)-1].EntityName
					if r, ok := table.FindRelation(prevEntity); ok {
						rel, found = r, true
					}
					if !found && (table.IsPolymorphic() || dmodelcore.IsPolymorphic(table.Type)) {
						rel = &dmodelcore.Relation{
							FieldName:      table.TypeName,
							RelType:        dmodelcore.LinkedTo,
							RelatedToType:  table.Type,
							TargetSchema:   table.SchemaName,
							TargetTypeName: table.TypeName,
							ForeignKey:     "entity_id",
						}
						found = true
					}
					if !found {
						return nil, core.AsErr(ErrRelationNotFound, fmt.Sprintf("entity %s is not related to %s",
							entityName, prevTable.TableName), nil)
					}
				}
			}
			segments = append(segments, Segment{
				EntityName: entityName,
				Table:      table,
				Relation:   rel,
			})
		} else {
			if len(segments) == 0 {
				return nil, core.AsErr(ErrInvalidPath, path)
			}
			segments[len(segments)-1].Selector = token
		}
	}
	return segments, nil
}

// injectContextMap wires ancestor entities into the BelongsTo relation fields of payload,
// and recurses through its relations so the whole payload graph is wired in one pass.
//
// ctxMap holds ONLY entity structs (as pointers), keyed "FieldName_TypeName", where
// TypeName is the relation's related type. No scalar, time, embedded or slice values are
// ever registered. The key includes the field name so a field like Account.Plan is never
// wired from context meant for a same-typed but differently-named field such as
// DepositDetail.ClosurePlan.
//
// Whether a field is T or *T affects nothing here: both are reached through
// singleRelationValue / sliceRelationValues, which return pointers.
//
// visited (pointer identity) stops the walk from re-entering an object. Recursion only
// follows payload-supplied relations, never parents wired in by this call.
func (p *Pipeline) injectContextMap(payload any, ctxMap map[any]any, visited map[any]bool) {
	schema := p.Module.GetSchema()
	if payload == nil || schema == nil {
		return
	}
	rv := reflect.ValueOf(payload)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		for i := 0; i < rv.Len(); i++ {
			elem := rv.Index(i)
			if elem.Kind() == reflect.Pointer && !elem.IsNil() {
				p.injectContextMap(elem.Interface(), ctxMap, visited)
			} else if elem.CanAddr() {
				p.injectContextMap(elem.Addr().Interface(), ctxMap, visited)
			}
		}
		return
	}
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return
	}
	if visited == nil {
		visited = make(map[any]bool)
	}
	if visited[payload] {
		return
	}
	visited[payload] = true
	table := schema.GetTableForType(context.Background(), core.GetUnderlyingType(payload))
	if table == nil {
		for _, s := range dmodelcore.GetSchemas() {
			if t := s.GetTableForType(context.Background(), core.GetUnderlyingType(payload)); t != nil {
				table = t
				schema = s
				break
			}
		}
	}
	if table == nil {
		return
	}
	relationKey := func(rel dmodelcore.Relation) string {
		return fmt.Sprintf("%s_%s", rel.FieldName, rel.RelatedToType.Name())
	}

	// Context for descendants: every ancestor, this entity itself, and the parents the
	// payload supplied explicitly (an ancestor already registered under a key wins).
	childCtxMap := make(map[any]any, len(ctxMap)+len(table.Relations)+1)
	for k, v := range ctxMap {
		childCtxMap[k] = v
	}
	childCtxMap[fmt.Sprintf("%s_%s", table.TypeName, table.TypeName)] = payload

	var children []any
	for _, rel := range table.Relations {
		if rel.RelType != dmodelcore.BelongsTo {
			children = append(children, p.sliceRelationValues(payload, rel.FieldName)...)
			continue
		}
		if parent := p.singleRelationValue(payload, rel.FieldName); parent != nil {
			children = append(children, parent)
			if _, taken := childCtxMap[relationKey(rel)]; !taken {
				childCtxMap[relationKey(rel)] = parent
			}
		}
	}
	for _, child := range children {
		p.injectContextMap(child, childCtxMap, visited)
	}

	// Wire the BelongsTo parents the payload left unset, from ancestors only.
	val := rv.Elem()
	for _, rel := range table.Relations {
		if rel.RelType != dmodelcore.BelongsTo {
			continue
		}
		field := val.FieldByName(rel.FieldName)
		if !field.IsValid() || !field.CanSet() || !isZeroValueReflect(field) {
			continue
		}
		parent, found := ctxMap[relationKey(rel)]
		if !found || parent == nil {
			// Fallback: match by related type name alone if semantic field name differs (e.g. Author -> User_User)
			parent, found = ctxMap[fmt.Sprintf("%s_%s", rel.RelatedToType.Name(), rel.RelatedToType.Name())]
		}
		if !found || parent == nil {
			continue
		}
		parentVal := reflect.ValueOf(parent)
		if parentVal.Kind() != reflect.Pointer { // e.g. the Tenant, held by value
			ptr := reflect.New(parentVal.Type())
			ptr.Elem().Set(parentVal)
			parentVal = ptr
		}
		if field.Kind() != reflect.Pointer {
			parentVal = parentVal.Elem()
		}
		if parentVal.Type().AssignableTo(field.Type()) {
			field.Set(parentVal)
		}
	}
}

var presenceRegistryKey = core.TypedContextKey[map[uintptr]*entityPresence]{Name: "presenceRegistry"}

type entityPresence struct {
	fields map[string]any
}

func (ep *entityPresence) hasField(name string) bool {
	if ep == nil || ep.fields == nil {
		return true
	}
	_, ok1 := ep.fields[strings.ToLower(name)]
	_, ok2 := ep.fields[dmodelcore.ToSnakeCase(name)]
	return ok1 || ok2
}

func (ep *entityPresence) isIDOnly(idColName string) bool {
	if ep == nil || ep.fields == nil {
		return false
	}
	for k := range ep.fields {
		lower := strings.ToLower(k)
		if lower == "id" || lower == strings.ToLower(idColName) || lower == dmodelcore.ToSnakeCase(idColName) {
			continue
		}
		return false
	}
	return true
}

func (ep *entityPresence) hasExplicitSoftDelete() bool {
	if ep == nil || ep.fields == nil {
		return false
	}
	v, ok := ep.fields[strings.ToLower(core.ACTIVE_ATTR_NAME)]
	if !ok {
		v, ok = ep.fields[dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME)]
	}
	if !ok {
		return false
	}
	if b, isBool := v.(bool); isBool && !b {
		return true
	}
	return false
}

func (p *Pipeline) getPresence(ctx context.Context, entity any) *entityPresence {
	if entity == nil {
		return nil
	}
	rv := reflect.ValueOf(entity)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return nil
	}
	reg, ok := core.GetValue(ctx, presenceRegistryKey)
	if !ok || reg == nil {
		return nil
	}
	return reg[rv.Pointer()]
}

func (p *Pipeline) buildPresenceRegistry(
	schema *dmodelcore.Schema,
	table *dmodelcore.Table,
	entity any,
	raw any,
	store map[uintptr]*entityPresence,
) {
	if entity == nil || raw == nil {
		return
	}
	rv := reflect.ValueOf(entity)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		if rawSlice, ok := raw.([]any); ok {
			for i := 0; i < rv.Len() && i < len(rawSlice); i++ {
				elem := rv.Index(i)
				if elem.Kind() == reflect.Pointer {
					p.buildPresenceRegistry(schema, table, elem.Interface(), rawSlice[i], store)
				} else if elem.CanAddr() {
					p.buildPresenceRegistry(schema, table, elem.Addr().Interface(), rawSlice[i], store)
				}
			}
		}
		return
	}
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return
	}
	ptr := rv.Pointer()
	rawMap, ok := raw.(map[string]any)
	if !ok {
		return
	}

	ep := &entityPresence{fields: make(map[string]any, len(rawMap))}
	for k, v := range rawMap {
		ep.fields[strings.ToLower(k)] = v
		ep.fields[dmodelcore.ToSnakeCase(k)] = v
	}
	store[ptr] = ep

	if table == nil {
		return
	}

	for _, rel := range table.Relations {
		var rawChildVal any
		var rawChildKey string
		for k, v := range rawMap {
			if strings.EqualFold(k, rel.FieldName) || strings.EqualFold(dmodelcore.ToSnakeCase(k), dmodelcore.ToSnakeCase(rel.FieldName)) {
				rawChildKey = k
				rawChildVal = v
				if rel.RelType == dmodelcore.BelongsTo && rel.ForeignKey != "" {
					ep.fields[strings.ToLower(rel.ForeignKey)] = v
					ep.fields[dmodelcore.ToSnakeCase(rel.ForeignKey)] = v
				}
				break
			}
		}
		if rawChildVal == nil {
			continue
		}

		childField := rv.Elem().FieldByName(rel.FieldName)
		if !childField.IsValid() {
			continue
		}

		targetTable := schema.GetTableForType(context.Background(), rel.RelatedToType)
		if targetTable == nil && rel.TargetSchema != "" {
			modelName, _ := dmodelcore.GetModelAndSchemaNames(rel.TargetSchema)
			if targetSchema, found, _ := dmodelcore.GetDataModel(modelName); found && targetSchema != nil {
				targetTable = targetSchema.GetTableForType(context.Background(), rel.RelatedToType)
			}
		}

		switch rel.RelType {
		case dmodelcore.HasMany, dmodelcore.ManyToMany, dmodelcore.LinkedTo:
			if childSliceRaw, isSlice := rawChildVal.([]any); isSlice && (childField.Kind() == reflect.Slice || childField.Kind() == reflect.Array) {
				for i := 0; i < childField.Len() && i < len(childSliceRaw); i++ {
					elem := childField.Index(i)
					if elem.Kind() == reflect.Pointer {
						p.buildPresenceRegistry(schema, targetTable, elem.Interface(), childSliceRaw[i], store)
					} else if elem.CanAddr() {
						p.buildPresenceRegistry(schema, targetTable, elem.Addr().Interface(), childSliceRaw[i], store)
					}
				}
			}
		case dmodelcore.BelongsTo:
			if childMapRaw, isMap := rawChildVal.(map[string]any); isMap {
				if childField.Kind() == reflect.Pointer && !childField.IsNil() {
					p.buildPresenceRegistry(schema, targetTable, childField.Interface(), childMapRaw, store)
				} else if childField.Kind() == reflect.Struct && childField.CanAddr() {
					if childField.IsZero() {
						delete(rawMap, rawChildKey)
					} else {
						p.buildPresenceRegistry(schema, targetTable, childField.Addr().Interface(), childMapRaw, store)
					}
				}
			}
		}
	}
}

func (p *Pipeline) syncHookMutationsToPresence(
	ctx context.Context,
	table *dmodelcore.Table,
	payloadInstance any,
	rawJSON any,
	preHookBytes []byte,
	postHookBytes []byte,
) context.Context {
	var preRaw, postRaw any
	if err := json.Unmarshal(preHookBytes, &preRaw); err != nil {
		return ctx
	}
	if err := json.Unmarshal(postHookBytes, &postRaw); err != nil {
		return ctx
	}
	mergedRaw := mergeHookDiffIntoRawJSON(rawJSON, preRaw, postRaw)
	presenceStore := make(map[uintptr]*entityPresence)
	p.buildPresenceRegistry(p.Module.GetSchema(), table, payloadInstance, mergedRaw, presenceStore)
	return core.WithValue(ctx, presenceRegistryKey, presenceStore)
}

func mergeHookDiffIntoRawJSON(origRaw, preRaw, postRaw any) any {
	switch postMap := postRaw.(type) {
	case map[string]any:
		origMap, _ := origRaw.(map[string]any)
		if origMap == nil {
			origMap = make(map[string]any)
		}
		preMap, _ := preRaw.(map[string]any)
		for k, postVal := range postMap {
			var preVal any
			if preMap != nil {
				preVal = preMap[k]
			}
			switch postVal.(type) {
			case map[string]any, []any:
				if !reflect.DeepEqual(preVal, postVal) {
					origMap[k] = mergeHookDiffIntoRawJSON(origMap[k], preVal, postVal)
				}
			default:
				if !reflect.DeepEqual(preVal, postVal) {
					origMap[k] = postVal
				}
			}
		}
		return origMap
	case []any:
		origSlice, _ := origRaw.([]any)
		preSlice, _ := preRaw.([]any)
		outSlice := make([]any, len(postMap))
		for i := range postMap {
			var oElem, pElem any
			if i < len(origSlice) {
				oElem = origSlice[i]
			}
			if i < len(preSlice) {
				pElem = preSlice[i]
			}
			outSlice[i] = mergeHookDiffIntoRawJSON(oElem, pElem, postMap[i])
		}
		return outSlice
	default:
		return origRaw
	}
}

func (p *Pipeline) getPKColName(table *dmodelcore.Table, targetTypeName string) string {
	schema := p.Module.GetSchema()
	if targetTable, found := schema.GetTableForName(targetTypeName); found && targetTable != nil {
		if pkCol, ok := p.getPKColumn(targetTable); ok {
			return pkCol.ColumnName
		}
	}
	return "id"
}

// persistOperation is the outcome of sussing out what a given entity's current
// (possibly zero) primary key and Active state actually require.
type persistOperation int

const (
	persistInsert persistOperation = iota
	persistUpdate
	persistSoftDelete
)

var lineageKey = core.TypedContextKey[[]core.EntityType]{Name: "persistLineage"}

// resolvePersistOperation classifies an existing (PK already set) entity as a plain field
// merge or a soft-delete-as-update, by comparing its incoming Active state against the
// state actually stored in the database (before). Insert is not decided here - PK-zero is
// checked by the caller before before is even fetched, since there is nothing in the
// database yet to compare against.
//
// Note: persistSingleEntity performs sparse presence merging against `before` (for fields
// omitted from the JSON payload) and blocks explicit Active=false soft-deletes via POST
// before reaching this function, so omitted `Active` retains `before`'s active state.
func (p *Pipeline) resolvePersistOperation(entity any, before any) persistOperation {
	deletable, isDeletable := entity.(dmodelcore.IsDeletable)
	if !isDeletable {
		return persistUpdate
	}
	beforeDeletable, beforeIsDeletable := before.(dmodelcore.IsDeletable)
	if !beforeIsDeletable {
		return persistUpdate
	}
	if beforeDeletable.IsActive() && !deletable.IsActive() {
		return persistSoftDelete
	}
	return persistUpdate
}

// setDeactivatedOnIfZero stamps DeactivatedOn with now, but only if the incoming entity
// didn't already supply one - so a client that explicitly backdates a deactivation is
// respected, while one that just flips Active to false gets a correct timestamp instead of
// a NULL DeactivatedOn on an inactive record.
//
// The field name is hardcoded to "DeactivatedOn" rather than resolved from
// dmodelcore.Table.Columns because it is fixed by the single concrete implementation,
// dmodelcore.Deletable, exactly the same way GetActiveAttrName() always returns "Active" -
// there is no per-model variation to look up.
func (p *Pipeline) setDeactivatedOnIfZero(entity any, now time.Time) {
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	f := v.FieldByName(core.DEACTIVATED_ON_ATTR_NAME)
	if !f.IsValid() || !f.CanSet() {
		return
	}
	nowUTC := now.UTC()
	if f.Type() == dmodelcore.POINTER_TIME_TYPE {
		if f.IsNil() {
			f.Set(reflect.ValueOf(&nowUTC))
		}
		return
	}
	if f.Type() == dmodelcore.TIME_TYPE && f.IsZero() {
		f.Set(reflect.ValueOf(nowUTC))
	}
}

// touchUpdateAudit stamps LastUpdatedAt/LastUpdatedBy on any entity implementing Updatable,
// unconditionally, for every update (plain or soft-delete).
//
// This is not cosmetic: LastUpdatedAt/LastUpdatedBy are declared `nullable` (see
// dmodelcore.go:Updatable), and Schema.captureState converts a nullable, Go-zero-valued
// field into an explicit SQL NULL. Since the incoming entity is freshly unmarshaled from
// client JSON and therefore always has these fields at their zero value, skipping this call
// would make every single update through this pipeline silently NULL out whatever real
// last-updated timestamp/actor the row already had - not a missing nicety, but active data
// loss on the audit trail.
//
// Deliberately does NOT call the generic dmodelcore.Initializer.Init(...) used for inserts:
// that also re-runs Creatable.Init, which would stomp CreatedAt/CreatedBy/Version on an
// existing row. Only the Updatable half is touched, via reflection, by field name.
func (p *Pipeline) touchUpdateAudit(ctx context.Context, entity any) {
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	if f := v.FieldByName(core.LAST_UPDATED_AT_ATTR_NAME); f.IsValid() && f.CanSet() && (f.Type() == dmodelcore.TIME_TYPE || f.Type() == dmodelcore.POINTER_TIME_TYPE) {
		v := dmodelcore.ConvertIfTemporal(time.Now(), dmodelcore.Timestamp)
		f.Set(reflect.ValueOf(v))
	}
	if f := v.FieldByName(core.LAST_UPDATED_BY_ATTR_NAME); f.IsValid() && f.CanSet() && f.Kind() == reflect.String {
		actor, ok := core.GetUserId(ctx)
		if !ok || strings.TrimSpace(actor) == "" {
			actor = "system"
		}
		f.SetString(actor)
	}
}

// getPKValue returns entity's primary key via the EntityType interface every model
// implements (Creatable.GetId()). By the time this is called, entity has already been
// persisted (insert assigned it, or update already had it) — a zero id here means that
// assignment silently failed upstream, so it's treated as an error rather than passed
// through as a bad FK value.
func (p *Pipeline) getPKValue(entity any) (uint64, core.Err) {
	e, ok := entity.(core.EntityType)
	if !ok {
		return 0, core.AsErr(ErrUnknownEntity, fmt.Sprintf("%T does not implement core.EntityType", entity))
	}
	if id := e.GetId(); id != 0 {
		return id, nil
	}
	return 0, core.AsErr(ErrPKNotDefined, fmt.Sprintf("%T has no assigned primary key", entity))
}

// persistEntityGraph recursively persists a single entity together with its related
// entities, all against tx - a transaction opened once, by the caller, for the entire
// request (see executeCRUDChain). BelongsTo relations are persisted before the current
// entity so that any parent object referenced by a pointer field already has a real primary
// key by the time the current entity's own insert/update statement is built. HasMany and
// ManyToMany relations are persisted after the current entity, since those children need
// the current entity's own (possibly freshly-assigned) primary key first.
//
// This function decides traversal ORDER only. What operation each node performs - insert,
// plain update, or soft-delete-as-update - is decided per node inside persistSingleEntity /
// resolvePersistOperation.
func (p *Pipeline) resolveEntitySchemaAndTable(ctx context.Context, schema *dmodelcore.Schema, entity any) (*dmodelcore.Schema, *dmodelcore.Table) {
	if schema == nil && p.Module != nil {
		schema = p.Module.GetSchema()
	}
	if entity == nil {
		return schema, nil
	}
	etype := core.GetUnderlyingType(entity)
	if schema != nil {
		if t := schema.GetTableForType(ctx, etype); t != nil {
			return schema, t
		}
	}
	for _, s := range dmodelcore.GetSchemas() {
		if t := s.GetTableForType(ctx, etype); t != nil {
			return s, t
		}
	}
	return schema, nil
}

func isOneToOneRelation(table *dmodelcore.Table, rel dmodelcore.Relation) bool {
	if table == nil || rel.RelType != dmodelcore.BelongsTo || rel.ForeignKey == "" {
		return false
	}
	for _, u := range table.Uniques {
		if len(u.FieldNames) == 1 &&
			(strings.EqualFold(u.FieldNames[0], rel.ForeignKey) ||
				strings.EqualFold(dmodelcore.ToSnakeCase(u.FieldNames[0]), rel.ForeignKey)) {
			return true
		}
	}
	return false
}

func (p *Pipeline) persistEntityGraph(
	ctx context.Context,
	dbctx *persistence.DBContext,
	tx *sql.Tx,
	entity any,
	visited map[any]bool,
	includeDeleted bool,
) core.Err {
	if entity == nil {
		return nil
	}
	rv := reflect.ValueOf(entity)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return nil
	}
	if visited[entity] {
		return nil
	}
	visited[entity] = true
	targetSchema, table := p.resolveEntitySchemaAndTable(ctx, nil, entity)
	if table == nil {
		return nil
	}
	// 1. Persist BelongsTo parents first so their primary key is resolvable.
	polyParents, cerr := p.processBelongsTo(ctx, table, entity, dbctx, tx, visited, includeDeleted)
	if cerr != nil {
		return cerr
	}
	// 2. Persist this entity itself.
	if err := p.persistSingleEntity(ctx, dbctx, tx, table, targetSchema, entity, visited, includeDeleted); err != nil {
		return err
	}
	if thisEnt, ok := entity.(core.EntityType); ok && thisEnt.GetId() > 0 {
		for _, polyParent := range polyParents {
			if serr := p.syncPolymorphicParentLink(ctx, dbctx, tx, polyParent, table, thisEnt); serr != nil {
				return serr
			}
		}
	}

	// 3. Persist HasMany / ManyToMany children now that our own primary key is known.
	// From here down this entity is an ancestor: any BelongsTo copy of it is a back-reference.
	if self, ok := entity.(core.EntityType); ok {
		lineage, _ := core.GetValue(ctx, lineageKey)
		ctx = core.WithValue(ctx, lineageKey, append(slices.Clone(lineage), self))
	}
	if cerr := p.processOtherRelations(ctx, table, entity, dbctx, tx, visited, includeDeleted); cerr != nil {
		return cerr
	}

	return nil
}

// findAncestor returns the nearest entity on the current persist path that candidate refers
// to: same type, and candidate's Id is unset (a payload copy) or equal. Identity is
// (type, id), never memory address, so a copy and its original are the same entity.
func (p *Pipeline) findAncestor(ctx context.Context, relatedType reflect.Type, candidate any) core.EntityType {
	var candidateId uint64
	if e, ok := candidate.(core.EntityType); ok {
		candidateId = e.GetId()
	}
	lineage, _ := core.GetValue(ctx, lineageKey)
	for _, ancestor := range slices.Backward(lineage) {
		if core.GetUnderlyingType(ancestor) == relatedType &&
			(candidateId == 0 || candidateId == ancestor.GetId()) {
			return ancestor
		}
	}
	return nil
}

// replaceWithReference swaps a BelongsTo field for an id-only reference, so the persisted
// graph has no parent <-> child cycles. Works the same for T and *T.
func (p *Pipeline) replaceWithReference(entity any, rel dmodelcore.Relation, id uint64) {
	field := reflect.ValueOf(entity).Elem().FieldByName(rel.FieldName)
	ref := reflect.New(rel.RelatedToType)
	ref.Elem().FieldByName(core.ID_ATTR_NAME).SetUint(id)
	if field.Kind() != reflect.Pointer {
		ref = ref.Elem()
	}
	field.Set(ref)
}

func (p *Pipeline) hasUnpersistedBelongsTo(table *dmodelcore.Table, entity any) bool {
	if table == nil || entity == nil {
		return false
	}
	for _, rel := range table.Relations {
		if rel.RelType != dmodelcore.BelongsTo || rel.RelatedToType == coremodel.TENANT_TYPE {
			continue
		}
		parent := p.singleRelationValue(entity, rel.FieldName)
		if parent == nil {
			continue
		}
		if ent, ok := parent.(core.EntityType); ok && ent.GetId() == 0 {
			return true
		}
	}
	return false
}

func (p *Pipeline) processBelongsTo(ctx context.Context, table *dmodelcore.Table, entity any, dbctx *persistence.DBContext, tx *sql.Tx, visited map[any]bool, includeDeleted bool) ([]any, core.Err) {
	var polyParents []any
	for _, rel := range table.Relations {
		if rel.RelType != dmodelcore.BelongsTo {
			continue
		}
		if rel.RelatedToType == coremodel.TENANT_TYPE {
			//Tenant shall not be saved/changed from children
			continue
		}
		parent := p.singleRelationValue(entity, rel.FieldName)
		if parent == nil {
			if ancestor := p.findAncestor(ctx, rel.RelatedToType, nil); ancestor != nil {
				if id, cerr := p.getPKValue(ancestor); cerr == nil && id > 0 {
					p.replaceWithReference(entity, rel, id)
				}
			}
			continue // unset: NULL if nullable, rejected by the database otherwise
		}
		referenced, ok := parent.(core.EntityType)
		if !ok {
			return nil, core.AsErr(ErrUnknownEntity, fmt.Sprintf("%T does not implement core.EntityType", parent))
		}
		if _, isDeletable := parent.(dmodelcore.IsDeletable); isDeletable {
			if parentPresence := p.getPresence(ctx, parent); parentPresence != nil && parentPresence.hasExplicitSoftDelete() {
				return nil, core.AsErr(ErrMethodNotSupported, "soft-delete via POST with Active=false is not allowed; use HTTP DELETE")
			}
		}
		isOneToOnePoly := isOneToOneRelation(table, rel) && dmodelcore.IsPolymorphic(rel.RelatedToType)
		if ancestor := p.findAncestor(ctx, rel.RelatedToType, parent); ancestor != nil {
			referenced = ancestor // back-reference to an entity already on this persist path
		} else if referenced.GetId() == 0 {
			if existingID := p.resolveExistingEntityIDByUniqueKey(ctx, dbctx, tx, parent); existingID > 0 {
				p.replaceWithReference(entity, rel, existingID)
				continue
			}
			if isOneToOnePoly {
				if thisEnt, ok := entity.(core.EntityType); ok && thisEnt.GetId() > 0 {
					p.setPolymorphicLink(parent, table, thisEnt)
				} else {
					polyParents = append(polyParents, parent)
				}
			}
			// Only a new parent is persisted from a child; an existing one is referenced by id.
			if cerr := p.persistEntityGraph(ctx, dbctx, tx, parent, visited, includeDeleted); cerr != nil {
				return nil, cerr
			}
		} else {
			if isOneToOnePoly {
				polyParents = append(polyParents, parent)
			}
			relTable := p.Module.GetSchema().GetTableForType(ctx, rel.RelatedToType)
			if relTable == nil && rel.TargetSchema != "" {
				modelName, _ := dmodelcore.GetModelAndSchemaNames(rel.TargetSchema)
				if ts, found, _ := dmodelcore.GetDataModel(modelName); found && ts != nil {
					relTable = ts.GetTableForType(ctx, rel.RelatedToType)
				}
			}
			if relTable != nil && relTable.IsTenanted() {
				verifyKey := fmt.Sprintf("fk_ok:%s:%d", relTable.FullTableName(), referenced.GetId())
				if !visited[verifyKey] {
					tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
					if !tok || tenant.GetId() == 0 {
						return nil, core.AsErr(core.ErrSystem, "tenant context required for foreign key verification")
					}
					if pkCol, hasPK := p.getPKColumn(relTable); hasPK {
						chkSQL := dbctx.Dialect.BuildSelectByFields(
							relTable.FullTableName(),
							[]string{pkCol.ColumnName, dmodelcore.GetTenantColName()},
							[]string{pkCol.ColumnName},
						)
						var foundID uint64
						if err := tx.QueryRowContext(ctx, chkSQL, referenced.GetId(), tenant.GetId()).Scan(&foundID); err != nil {
							return nil, core.AsErr(ErrEntityNotFound, fmt.Sprintf("referenced %s #%d not found for tenant", relTable.TypeName, referenced.GetId()), err)
						}
						visited[verifyKey] = true
					}
				}
			}
		}
		id, cerr := p.getPKValue(referenced)
		if cerr != nil {
			return nil, cerr
		}
		p.replaceWithReference(entity, rel, id)
	}
	return polyParents, nil
}

// resolveExistingEntityIDByUniqueKey resolves an existing active entity ID within the current tenant
// when a BelongsTo or ManyToMany reference arrives with Id == 0 but carries a unique/natural business key.
func (p *Pipeline) resolveExistingEntityIDByUniqueKey(ctx context.Context, dbctx *persistence.DBContext, tx *sql.Tx, candidate any) uint64 {
	return p.resolveExistingEntityIDByUniqueKeyDepth(ctx, dbctx, tx, candidate, 0)
}

func (p *Pipeline) resolveExistingEntityIDByUniqueKeyDepth(ctx context.Context, dbctx *persistence.DBContext, tx *sql.Tx, candidate any, depth int) uint64 {
	if candidate == nil || dbctx == nil || tx == nil || depth > 3 {
		return 0
	}
	_, relTable := p.resolveEntitySchemaAndTable(ctx, nil, candidate)
	if relTable == nil {
		return 0
	}
	pkCol, hasPK := p.getPKColumn(relTable)
	if !hasPK {
		return 0
	}
	rv := reflect.ValueOf(candidate)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return 0
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return 0
	}

	var tenantID uint64
	if relTable.IsTenanted() {
		tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
		if !tok || tenant.GetId() == 0 {
			return 0
		}
		tenantID = tenant.GetId()
	}

	colByName := make(map[string]dmodelcore.Column, len(relTable.Columns)*2)
	for _, c := range relTable.Columns {
		colByName[strings.ToLower(c.ColumnName)] = c
		colByName[strings.ToLower(c.FieldName)] = c
	}
	belRelByKey := make(map[string]dmodelcore.Relation)
	for _, r := range relTable.Relations {
		if r.RelType != dmodelcore.BelongsTo {
			continue
		}
		if r.ForeignKey != "" {
			belRelByKey[strings.ToLower(r.ForeignKey)] = r
		}
		belRelByKey[strings.ToLower(r.FieldName)] = r
	}

	var keySets [][]string
	for _, u := range relTable.Uniques {
		if len(u.FieldNames) > 0 {
			keySets = append(keySets, u.FieldNames)
		}
	}
	for _, fallback := range []string{"rate_code", "product_code"} {
		if _, ok := colByName[fallback]; ok {
			keySets = append(keySets, []string{fallback})
		}
	}

	_, isDeletable := candidate.(dmodelcore.IsDeletable)
	activeCol := dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME)
	tenantCol := dmodelcore.GetTenantColName()

	for _, fields := range keySets {
		var whereCols []string
		var args []any
		usable := true
		hasNonTenantField := false

		for _, fn := range fields {
			norm := strings.ToLower(strings.TrimSpace(fn))
			if norm == "" || norm == tenantCol || norm == "tenantid" || norm == "tenant" {
				continue
			}
			col, ok := colByName[norm]
			if !ok {
				col, ok = colByName[strings.ToLower(dmodelcore.ToSnakeCase(fn))]
			}
			if !ok {
				usable = false
				break
			}
			if belRel, isFK := belRelByKey[strings.ToLower(col.ColumnName)]; isFK {
				var fkID uint64
				if parentVal := p.singleRelationValue(candidate, belRel.FieldName); parentVal != nil {
					if ent, ok := parentVal.(core.EntityType); ok {
						fkID = ent.GetId()
					}
					if fkID == 0 {
						if anc := p.findAncestor(ctx, belRel.RelatedToType, parentVal); anc != nil {
							fkID = anc.GetId()
						} else {
							fkID = p.resolveExistingEntityIDByUniqueKeyDepth(ctx, dbctx, tx, parentVal, depth+1)
						}
					}
				} else if anc := p.findAncestor(ctx, belRel.RelatedToType, nil); anc != nil {
					fkID = anc.GetId()
				}
				if fkID == 0 {
					usable = false
					break
				}
				whereCols = append(whereCols, col.ColumnName)
				args = append(args, fkID)
				hasNonTenantField = true
				continue
			}
			if len(col.FieldIndex) == 0 {
				usable = false
				break
			}
			fv := rv.FieldByIndex(col.FieldIndex)
			if !fv.IsValid() || fv.IsZero() {
				usable = false
				break
			}
			val := fv.Interface()
			if fv.Kind() == reflect.Pointer {
				val = fv.Elem().Interface()
			}
			whereCols = append(whereCols, col.ColumnName)
			args = append(args, val)
			hasNonTenantField = true
		}

		if !usable || !hasNonTenantField {
			continue
		}
		if relTable.IsTenanted() {
			whereCols = append(whereCols, tenantCol)
			args = append(args, tenantID)
		}
		if isDeletable {
			whereCols = append(whereCols, activeCol)
			args = append(args, true)
		}
		chkSQL := dbctx.Dialect.BuildSelectByFields(relTable.FullTableName(), whereCols, []string{pkCol.ColumnName})
		var foundID uint64
		if err := tx.QueryRowContext(ctx, chkSQL, args...).Scan(&foundID); err == nil && foundID > 0 {
			return foundID
		}
	}
	return 0
}

func (p *Pipeline) processOtherRelations(ctx context.Context, table *dmodelcore.Table, entity any, dbctx *persistence.DBContext, tx *sql.Tx, visited map[any]bool, includeDeleted bool) core.Err {
	parentPresence := p.getPresence(ctx, entity)
	for _, rel := range table.Relations {
		if rel.RelType != dmodelcore.HasMany && rel.RelType != dmodelcore.ManyToMany && rel.RelType != dmodelcore.LinkedTo {
			continue
		}

		relateds := p.sliceRelationValues(entity, rel.FieldName)
		if rel.RelType == dmodelcore.ManyToMany {
			m2mPresent := parentPresence != nil && parentPresence.fields != nil && parentPresence.hasField(rel.FieldName)
			if !m2mPresent && len(relateds) == 0 {
				continue
			}
			modName, entName := modules.ResolveTableAuthzTarget(table, "")
			if aerr := modules.Authorize(ctx, modName, entName, modules.ActionUpdate); aerr != nil {
				return aerr
			}
			var targetTable *dmodelcore.Table
			if rel.RelatedToType != nil {
				_, targetTable, _ = dmodelcore.ResolveForName(dmodelcore.FullTableName(rel.TargetSchema, rel.RelatedToType.Name()))
			}
			tMod, tEnt := rel.TargetSchema, rel.TargetTypeName
			if targetTable != nil {
				tMod, tEnt = modules.ResolveTableAuthzTarget(targetTable, rel.TargetSchema)
			}
			if aerr := modules.Authorize(ctx, tMod, tEnt, modules.ActionRead); aerr != nil {
				return aerr
			}
		}
		activeLinkedIds := make(map[uint64]bool)

		for _, child := range relateds {
			if childPresence := p.getPresence(ctx, child); childPresence != nil && childPresence.hasExplicitSoftDelete() {
				return core.AsErr(ErrMethodNotSupported, "soft-delete via POST with Active=false is not allowed; use HTTP DELETE")
			}
			if rel.RelType == dmodelcore.LinkedTo {
				if thisEnt, ok := entity.(core.EntityType); ok {
					p.setPolymorphicLink(child, table, thisEnt)
				}
			}
			if rel.RelType == dmodelcore.ManyToMany {
				if related, ok := child.(core.EntityType); ok {
					if relatedId := related.GetId(); relatedId > 0 {
						childPresence := p.getPresence(ctx, child)
						activeLinkedIds[relatedId] = true
						if childPresence != nil && childPresence.isIDOnly(p.getPKColName(table, rel.TargetTypeName)) {
							continue // ID-only reference: do not update target entity in its own table
						}
					} else if existingID := p.resolveExistingEntityIDByUniqueKey(ctx, dbctx, tx, child); existingID > 0 {
						activeLinkedIds[existingID] = true
						continue // Natural-key reference to existing record: link in bridge without re-inserting
					}
				}
			}

			if err := p.persistEntityGraph(ctx, dbctx, tx, child, visited, includeDeleted); err != nil {
				return err
			}

			if rel.RelType == dmodelcore.ManyToMany {
				if related, ok := child.(core.EntityType); ok {
					if relatedId := related.GetId(); relatedId > 0 {
						activeLinkedIds[relatedId] = true
					}
				}
			}
		}

		if rel.RelType != dmodelcore.ManyToMany {
			continue
		}

		thisEntity, ok := entity.(core.EntityType)
		if !ok {
			continue
		}
		thisEntityId := thisEntity.GetId()
		if thisEntityId == 0 {
			continue
		}

		fks := strings.Split(rel.ForeignKey, ",")
		var thisEntityFK, linkedFK string
		if len(fks) == 2 {
			thisEntityFK, linkedFK = fks[0], fks[1]
		} else {
			thisEntityFK = dmodelcore.ToSnakeCase(core.GetUnderlyingType(entity).Name() + core.ID_ATTR_NAME)
			linkedFK = dmodelcore.ToSnakeCase(rel.TargetTypeName + core.ID_ATTR_NAME)
		}

		bridgeTable := dmodelcore.FullTableName(table.SchemaName, dmodelcore.ToSnakeCase(rel.JoinTable))
		tenant, tok := core.GetValue(ctx, coremodel.TenantKey)

		// 1. Query currently active links in bridge table
		selectCols := []string{linkedFK}
		whereCols := []string{thisEntityFK, dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME)}
		selectArgs := []any{thisEntityId, true}
		if tok && tenant.GetId() > 0 {
			whereCols = append(whereCols, dmodelcore.GetTenantColName())
			selectArgs = append(selectArgs, tenant.GetId())
		}
		selectQuery := dbctx.Dialect.BuildSelectByFields(bridgeTable, whereCols, selectCols)

		currentLinkedIds := make(map[uint64]bool)
		rows, err := tx.QueryContext(ctx, selectQuery, selectArgs...)
		if err != nil {
			return core.AsErr(ErrExecutionFail, err)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return core.AsErr(ErrExecutionFail, rerr)
		}
		for rows.Next() {
			var currentLinkedId uint64
			if err := rows.Scan(&currentLinkedId); err == nil {
				currentLinkedIds[currentLinkedId] = true
			}
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return core.AsErr(ErrExecutionFail, rerr)
		}
		rows.Close()

		// 2. Link any activeLinkedIds that are not yet active in the bridge table
		for linkedId := range activeLinkedIds {
			keys := []uint64{thisEntityId, linkedId}
			if keys[0] > 0 || keys[1] > 0 {
				m2mLinkKey := fmt.Sprintf("m2m_link:%s:%d:%d", rel.JoinTable, slices.Max(keys), slices.Min(keys))
				if visited[m2mLinkKey] {
					continue
				}
				visited[m2mLinkKey] = true
			}

			if currentLinkedIds[linkedId] {
				continue
			}

			if e := p.persistManyToManyLink(ctx, table, rel, thisEntity.GetTypeVersion(), keys[0], keys[1], dbctx, tx); e != nil {
				return e
			}
		}
	}

	return nil
}

func (p *Pipeline) persistManyToManyLink(ctx context.Context, table *dmodelcore.Table, rel dmodelcore.Relation, entityTypeVersion uint16, entityId uint64, childId uint64, dbctx *persistence.DBContext, tx *sql.Tx) core.Err {
	fks := strings.Split(rel.ForeignKey, ",")
	if len(fks) != 2 {
		return core.AsErr(ErrQueryBuildFail, fmt.Sprintf("ManyToMany bridge %s.%s requires exact 2 foreign keys %q", table.SchemaName, rel.JoinTable, rel.ForeignKey))
	}
	cols := append(slices.Clone(core.M2M_COL_NAMES), fks...)
	tableName := dmodelcore.FullTableName(table.SchemaName, dmodelcore.ToSnakeCase(rel.JoinTable))
	conflictCols := append([]string{dmodelcore.GetTenantColName()}, fks...)
	query, ok := dbctx.Dialect.BuildUpsert(tableName, cols, conflictCols)
	if !ok {
		return core.AsErr(ErrQueryBuildFail, fmt.Sprintf("%s: %s.%s", dbctx.DriverName, table.SchemaName, rel.JoinTable))
	}
	actor, aok := core.GetUserId(ctx)
	if !aok || strings.TrimSpace(actor) == "" {
		actor = "system"
	}

	//Match this to the order of fields in core.M2M_COL_NAMES, which is the order BuildUpsert expects.
	mnemonic, _ := core.GetTenantMnemonic(ctx)
	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	if !tok {
		return core.AsErr(persistence.ErrTenantNotFound, mnemonic)
	}
	now := time.Now()
	values := []any{
		fmt.Sprintf("%s.%s", table.SchemaName, rel.JoinTable),
		entityTypeVersion, //synthenic column to store the version of the parent entity type
		now,
		actor,
		uint64(1), //Version 1 to insert with, updates will update this
		tenant.Id,
		nil, // DeactivatedOn is a nullable timestamp - NULL when active.
		true,
		now,
		actor,
		entityId,
		childId,
	}
	if _, err := tx.ExecContext(ctx, query, values...); err != nil {
		return core.AsErr(ErrExecutionFail, err)
	}
	return nil
}

// auditAndVersionColumns returns the column names the persistence layer stamps
// procedurally on every genuine update - LastUpdatedAt/LastUpdatedBy always, plus the
// optimistic-lock version column if entity implements IsVersioned - rather than columns
// driven by actual client payload content. These are excluded when deciding whether an
// update is worth issuing at all.
func (p *Pipeline) auditAndVersionColumns(entity any) map[string]bool {
	cols := map[string]bool{
		dmodelcore.ToSnakeCase(core.LAST_UPDATED_AT_ATTR_NAME): true,
		dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME): true,
	}
	if versioned, ok := entity.(dmodelcore.IsVersioned); ok {
		cols[dmodelcore.ToSnakeCase(versioned.GetVersionAttrName())] = true
	}
	return cols
}

// hasGenuineChanges reports whether diff contains any column change beyond the columns the
// persistence layer stamps procedurally on every update (LastUpdatedAt/LastUpdatedBy/
// Version - see auditAndVersionColumns). Those three must never, by themselves, justify
// issuing an UPDATE:
//
// - A freshly JSON-hydrated payload always has zero-valued LastUpdatedAt/LastUpdatedBy/
// Version, which - per Schema.captureState's "nullable && zero -> SQL NULL" rule -
// will differ from an already-persisted row's real values purely as a hydration
// artifact, not because the caller edited anything.
// - Even once genuinely stamped (by touchUpdateAudit, called only AFTER this check
// passes), those three columns alone describe bookkeeping, not a caller-intended
// change - e.g. an existing Tenant reached only as a BelongsTo parent supplying an FK
// for a new User must not itself receive an UPDATE.
func (p *Pipeline) hasGenuineChanges(diff map[string]any, entity any) bool {
	exclude := p.auditAndVersionColumns(entity)
	for col := range diff {
		if !exclude[col] {
			return true
		}
	}
	return false
}

// persistSingleEntity susses out, and then executes, exactly one of three operations for a
// single node in the payload graph:
//
// - PK zero/unset -> INSERT
// - PK set, genuine non-audit/version change,
// Active true->false -> soft-delete, expressed as an UPDATE
// (Active + DeactivatedOn changed), via
// the ordinary Tracker/BuildUpdateQuery
// path
// - PK set, genuine non-audit/version change,
// anything else -> ordinary field-merge UPDATE
// - PK set, NO genuine change -> no-op: no audit stamp, no query built,
// nothing executed
//
// The genuine-change check (hasGenuineChanges) runs BEFORE touchUpdateAudit/
// setDeactivatedOnIfZero are ever called, specifically so that an entity reached only for
// its identity (e.g. an existing parent supplying an FK to a new child) is never made to
// look "dirty" by the act of stamping it. touchUpdateAudit is what previously ran
// unconditionally and made every existing entity's diff non-empty regardless of whether
// anything meaningful had changed.
func (p *Pipeline) persistSingleEntity(
	ctx context.Context,
	dbctx *persistence.DBContext,
	tx *sql.Tx,
	table *dmodelcore.Table,
	schema *dmodelcore.Schema,
	entity any,
	visited map[any]bool,
	includeDeleted bool,
) core.Err {
	schema, _ = p.resolveEntitySchemaAndTable(ctx, schema, entity)
	pkCol, ok := p.getPKColumn(table)
	if !ok {
		return core.AsErr(ErrPKNotDefined, fmt.Sprintf("primary key column not defined for table %s",
			table.TableName), nil)
	}
	v := reflect.ValueOf(entity).Elem()
	pkField := v.FieldByIndex(pkCol.FieldIndex)
	presence := p.getPresence(ctx, entity)
	if presence != nil && presence.hasExplicitSoftDelete() {
		return core.AsErr(ErrMethodNotSupported, "soft-delete via POST with Active=false is not allowed; use HTTP DELETE")
	}
	if table.IsPolymorphic() || dmodelcore.IsPolymorphic(table.Type) {
		if err := p.verifyPolymorphicTarget(ctx, tx, entity, includeDeleted); err != nil {
			return err
		}
	}
	// PK zero/unset -> this entity has never been persisted.
	if !pkField.IsValid() || pkField.IsZero() {
		modName, entName := modules.ResolveTableAuthzTarget(table, "")
		if aerr := modules.Authorize(ctx, modName, entName, modules.ActionCreate); aerr != nil {
			return aerr
		}
		p.initializeNewEntity(ctx, entity)
		if cerr := p.runEntityHook(ctx, shared.MilestoneBeforeCreate, table, entity, nil); cerr != nil {
			return cerr
		}
		enqueueAfterHook(ctx, pendingAfterHook{
			milestone: shared.MilestoneAfterCreate,
			table:     table,
			current:   entity,
		})
		var hookPolyParents []any
		if p.hasUnpersistedBelongsTo(table, entity) {
			var berr core.Err
			hookPolyParents, berr = p.processBelongsTo(ctx, table, entity, dbctx, tx, visited, includeDeleted)
			if berr != nil {
				return berr
			}
		}
		if cerr := validateStruct(v, table, nil); cerr != nil {
			return cerr
		}
		query, args, err := dbctx.Engine.BuildInsertQuery(ctx, schema, entity)
		if err != nil {
			return core.AsErr(ErrQueryBuildFail, err)
		}
		if oerr := p.executeSingleOperation(ctx, dbctx, tx, table, schema, entity, query, args); oerr != nil {
			return oerr
		}
		if len(hookPolyParents) > 0 {
			if thisEnt, ok := entity.(core.EntityType); ok && thisEnt.GetId() > 0 {
				for _, polyParent := range hookPolyParents {
					if serr := p.syncPolymorphicParentLink(ctx, dbctx, tx, polyParent, table, thisEnt); serr != nil {
						return serr
					}
				}
			}
		}
		if table.IsPolymorphic() || dmodelcore.IsPolymorphic(table.Type) {
			if serr := p.syncOneToOnePolymorphicTarget(ctx, dbctx, tx, table, entity); serr != nil {
				return serr
			}
		}
		return nil
	}

	// CASE (a): ID-only reference -> NO-OP! (Zero reads, zero writes)
	if presence != nil && presence.isIDOnly(pkCol.ColumnName) {
		return nil
	}

	// PK set -> this entity already exists. Anything without Updatable is a create-only
	// (immutable) entity referenced purely by id to supply a relation's FK; there is nothing
	// on it to write.
	if _, updatable := entity.(dmodelcore.IsUpdatable); !updatable {
		return nil
	}
	id := pkField.Uint()
	before, ferr := p.fetchByIDWithQuerier(ctx, tx, nil, nil, nil, table, strconv.FormatUint(id, 10), includeDeleted)
	if ferr != nil || before == nil {
		return core.AsErr(ErrEntityNotFound, fmt.Sprintf("cannot load current state of %s #%d for update",
			table.TableName, id), ferr)
	}

	// CASE (c): Sparse / Delta Update:
	// For any column NOT present in the input, copy the value from `before` onto `entity`
	if presence != nil {
		beforeVal := reflect.ValueOf(before).Elem()
		currVal := reflect.ValueOf(entity).Elem()
		for _, col := range table.Columns {
			if col.IsPK || dmodelcore.IsInsertableOnlyColumn(col.ColumnName) {
				continue
			}
			if !presence.hasField(col.ColumnName) && !presence.hasField(col.FieldName) {
				if len(col.FieldIndex) > 0 {
					bField := beforeVal.FieldByIndex(col.FieldIndex)
					cField := currVal.FieldByIndex(col.FieldIndex)
					if bField.IsValid() && cField.IsValid() && cField.CanSet() && bField.Type().AssignableTo(cField.Type()) {
						cField.Set(bField)
					}
				}
			}
		}
	}

	if table.IsPolymorphic() || dmodelcore.IsPolymorphic(table.Type) {
		if err := p.verifyPolymorphicTarget(ctx, tx, entity, includeDeleted); err != nil {
			return err
		}
	}

	modName, entName := modules.ResolveTableAuthzTarget(table, "")
	preDiff := schema.NewTracker(ctx, before).Diff(ctx, schema, entity)
	updateAuthorized := false
	if p.hasGenuineChanges(preDiff, entity) {
		if aerr := modules.Authorize(ctx, modName, entName, modules.ActionUpdate); aerr != nil {
			return aerr
		}
		updateAuthorized = true
	}

	if cerr := p.runEntityHook(ctx, shared.MilestoneBeforeUpdate, table, entity, before); cerr != nil {
		return cerr
	}

	tracker := schema.NewTracker(ctx, before)
	// Preview the diff BEFORE any stamping, so the "is this worth an UPDATE at all"
	// decision reflects only what the caller actually changed.
	previewDiff := tracker.Diff(ctx, schema, entity)
	if !p.hasGenuineChanges(previewDiff, entity) {
		return nil
	}
	if !updateAuthorized {
		if aerr := modules.Authorize(ctx, modName, entName, modules.ActionUpdate); aerr != nil {
			return aerr
		}
	}
	if p.resolvePersistOperation(entity, before) == persistSoftDelete {
		return core.AsErr(ErrMethodNotSupported, "soft-delete via POST with Active=false is not allowed; use HTTP DELETE")
	}
	enqueueAfterHook(ctx, pendingAfterHook{
		milestone: shared.MilestoneAfterUpdate,
		table:     table,
		current:   entity,
		before:    before,
	})
	if cerr := validateStruct(v, table, previewDiff); cerr != nil {
		return cerr
	}
	p.touchUpdateAudit(ctx, entity)
	query, args, err := dbctx.Engine.BuildUpdateQuery(ctx, schema, entity, tracker)
	if err != nil {
		return core.AsErr(ErrQueryBuildFail, err)
	}
	if query == "" {
		// Diff produced no column changes after the final (post-stamp) recompute -
		// nothing to execute.
		return nil
	}
	if oerr := p.executeSingleOperation(ctx, dbctx, tx, table, schema, entity, query, args); oerr != nil {
		return oerr
	}
	if table.IsPolymorphic() || dmodelcore.IsPolymorphic(table.Type) {
		if serr := p.syncOneToOnePolymorphicTarget(ctx, dbctx, tx, table, entity); serr != nil {
			return serr
		}
	}
	return nil
}

// executeSingleOperation builds a single SQLOperation and executes it via
// Dialect.ExecuteOperation against tx - the transaction opened once, by the caller, for the
// whole request - rather than Dialect.ExecutePlan, which opens and commits/rolls back its
// own transaction per call and would make each node in the graph independently and
// prematurely durable. For INSERT operations, ExecuteOperation also performs the
// dialect-specific auto-increment primary key writeback onto entity before returning, so it
// is available in memory in time for any not-yet-built child operation that needs entity's
// primary key as its own FK value.
func (p *Pipeline) executeSingleOperation(
	ctx context.Context,
	dbCtx *persistence.DBContext,
	tx *sql.Tx,
	table *dmodelcore.Table,
	schema *dmodelcore.Schema,
	entity any,
	query string,
	args []any,
) core.Err {
	schema, _ = p.resolveEntitySchemaAndTable(ctx, schema, entity)
	op := persistence.SQLOperation{
		TableName: table.FullTableName(),
		Query:     query,
		Args:      args,
		Model:     entity,
	}
	if err := dbCtx.Dialect.ExecuteOperation(ctx, tx, op, schema); err != nil {
		return core.AsErr(ErrExecutionFail, err)
	}
	if entity != nil && strings.HasPrefix(strings.TrimSpace(query), "UPDATE") {
		if versioned, isVer := entity.(dmodelcore.IsVersioned); isVer {
			v := reflect.ValueOf(entity)
			if v.Kind() == reflect.Pointer && !v.IsNil() {
				v = v.Elem()
			}
			if v.Kind() == reflect.Struct {
				if f := v.FieldByName(versioned.GetVersionAttrName()); f.IsValid() && f.CanSet() && f.Kind() == reflect.Uint64 {
					f.SetUint(f.Uint() + 1)
				}
			}
		}
	}
	return nil
}

// initializeNewEntity mirrors dmodelcore.New's "virgin instantiation" bootstrap for entities
// hydrated straight from an incoming JSON payload (via json.Unmarshal) rather than through
// dmodelcore.New. Without this, audit columns such as CreatedAt/CreatedBy/Version and the
// soft-delete Active flag would silently be persisted as their Go zero values.
func (p *Pipeline) initializeNewEntity(ctx context.Context, entity any) core.Err {
	actor, ok := core.GetUserId(ctx)
	if !ok || strings.TrimSpace(actor) == "" {
		return core.AsErr(core.ErrInvalidValue, "actor")
	}
	if initializer, ok := entity.(dmodelcore.Initializer); ok {
		initializer.Init(actor, time.Now())
	}
	if vt, ok := entity.(dmodelcore.VersionedTypeInitializer); ok {
		t := reflect.TypeOf(entity)
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		_, _, qualifiedName := core.GetQualifiedName(t)
		vt.InitTypeDetails(qualifiedName, 1)
	}
	return nil
}

func (p *Pipeline) initializeNewEntities(ctx context.Context, payload any, visited map[any]bool) core.Err {
	if payload == nil {
		return nil
	}
	rv := reflect.ValueOf(payload)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		for i := 0; i < rv.Len(); i++ {
			elem := rv.Index(i)
			if elem.Kind() == reflect.Pointer && !elem.IsNil() {
				if cerr := p.initializeNewEntities(ctx, elem.Interface(), visited); cerr != nil {
					return cerr
				}
			} else if elem.CanAddr() {
				if cerr := p.initializeNewEntities(ctx, elem.Addr().Interface(), visited); cerr != nil {
					return cerr
				}
			}
		}
		return nil
	}
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return nil
	}
	if visited == nil {
		visited = make(map[any]bool)
	}
	if visited[payload] {
		return nil
	}
	visited[payload] = true

	if ent, ok := payload.(core.EntityType); ok {
		if ent.GetId() == 0 {
			if cerr := p.initializeNewEntity(ctx, payload); cerr != nil {
				return cerr
			}
		}
	}

	if _, table := p.resolveEntitySchemaAndTable(ctx, nil, payload); table != nil {
		for _, rel := range table.Relations {
			if rel.RelType == dmodelcore.HasMany || rel.RelType == dmodelcore.ManyToMany || rel.RelType == dmodelcore.LinkedTo {
				for _, child := range p.sliceRelationValues(payload, rel.FieldName) {
					if cerr := p.initializeNewEntities(ctx, child, visited); cerr != nil {
						return cerr
					}
				}
			} else {
				if child := p.singleRelationValue(payload, rel.FieldName); child != nil {
					if cerr := p.initializeNewEntities(ctx, child, visited); cerr != nil {
						return cerr
					}
				}
			}
		}
	}
	return nil
}

// singleRelationValue returns the *Child value of a BelongsTo-style relation field, or nil.
func (p *Pipeline) singleRelationValue(entity any, fieldName string) any {
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	field := v.FieldByName(fieldName)
	if !field.IsValid() {
		return nil
	}
	switch field.Kind() {
	case reflect.Pointer:
		if field.IsNil() {
			return nil
		}
		return field.Interface()
	case reflect.Struct:
		if field.CanAddr() && !field.IsZero() {
			return field.Addr().Interface()
		}
	}
	return nil
}

// sliceRelationValues returns each element of a HasMany/ManyToMany slice relation field as an
// individually addressable *Child, regardless of whether the slice holds pointers or plain
// struct values.
func (p *Pipeline) sliceRelationValues(entity any, fieldName string) []any {
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	field := v.FieldByName(fieldName)
	if !field.IsValid() || (field.Kind() != reflect.Slice && field.Kind() != reflect.Array) {
		return nil
	}
	items := make([]any, 0, field.Len())
	for i := 0; i < field.Len(); i++ {
		elem := field.Index(i)
		switch elem.Kind() {
		case reflect.Pointer:
			if !elem.IsNil() {
				items = append(items, elem.Interface())
			}
		case reflect.Struct:
			if elem.CanAddr() {
				items = append(items, elem.Addr().Interface())
			}
		}
	}
	return items
}

// resolveSingleParentEntity normalizes executeSelectorProbe's return value into exactly one
// core.EntityType for use as a PARENT in the path (i.e. any segment before the leaf).
// fetchByID already returns a single struct pointer (or an ErrEntityNotFound error).
// fetchByCriteria returns a []any of every matching row via dmodelcore.WithRows - a parent
// segment's criteria selector (e.g. the "active=true" in "/t/active=true/u") MUST resolve to
// exactly one row before the path below it can be resolved unambiguously: zero rows means
// "nothing found here, stop" (soft stop, same as an id lookup finding nothing), and more
// than one row means the rest of the path can't be resolved against a single parent, so it
// is reported as an error rather than silently picking (or using) an arbitrary one.
func (p *Pipeline) resolveSingleParentEntity(v any) (core.EntityType, bool, core.Err) {
	if v == nil {
		return nil, false, nil
	}
	if pr, ok := v.(*modules.PagedResult); ok {
		v = pr.Records
	}
	if v == nil {
		return nil, false, nil
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice {
		switch rv.Len() {
		case 0:
			return nil, false, nil
		case 1:
			ent, ok := rv.Index(0).Interface().(core.EntityType)
			if !ok {
				return nil, false, core.AsErr(ErrEntityNotFound, "resolved parent row does not implement EntityType", nil)
			}
			return ent, true, nil
		default:
			return nil, false, core.AsErr(ErrTooManyMatches, fmt.Sprintf("parent selector matched %d rows, expected exactly 1", rv.Len()), nil)
		}
	}
	ent, ok := v.(core.EntityType)
	if !ok {
		return nil, false, core.AsErr(ErrEntityNotFound, "resolved parent value does not implement EntityType", nil)
	}
	return ent, true, nil
}

// traverseParents resolves path hierarchy segments leading to the target entity.
// Fixes: Prevents make() capacity slice panics on short paths and preserves specific error codes.
func (p *Pipeline) traverseParents(ctx context.Context, segments []Segment, includeDeleted bool) ([]core.EntityType, *dmodelcore.Table, core.Err) {
	if len(segments) <= 1 {
		return nil, nil, nil
	}

	parentDepth := len(segments) - 1
	entities := make([]core.EntityType, 0, parentDepth)

	var currentEntity core.EntityType
	var parentTable *dmodelcore.Table

	for i := 0; i < parentDepth; i++ {
		seg := segments[i]

		v, err := p.executeSelectorProbe(ctx, currentEntity, parentTable, seg.Relation, seg.Table, seg.Selector, includeDeleted)
		if err != nil {
			if cerr, ok := err.(core.Err); ok {
				return nil, nil, cerr
			}
			return nil, nil, core.AsErr(ErrExecutionFail, err)
		}

		entity, found, cerr := p.resolveSingleParentEntity(v)
		if cerr != nil {
			return nil, nil, cerr
		}
		if !found {
			return nil, nil, core.AsErr(ErrEntityNotFound,
				fmt.Sprintf("no %s matches %q", seg.Table.FullTableName(), seg.Selector), nil)
		}

		currentEntity = entity
		entities = append(entities, currentEntity)
		parentTable = seg.Table
	}
	return entities, parentTable, nil
}

func (p *Pipeline) resolveLeaf(
	ctx context.Context,
	leaf Segment,
	parentEntity core.EntityType,
	parentTable *dmodelcore.Table,
	includeDeleted bool,
	params ...map[string][]string,
) (any, bool, core.Err) {
	results, err := p.executeSelectorProbe(ctx, parentEntity, parentTable, leaf.Relation, leaf.Table, leaf.Selector, includeDeleted, params...)
	if err != nil {
		return nil, false, core.AsErr(ErrEntityNotFound, err)
	}

	if results == nil {
		return nil, false, nil // Safely handle nil results to prevent panics
	}

	if _, ok := results.(*modules.PagedResult); ok {
		return results, true, nil
	}

	// Determine if it's a slice or array using a type switch or reflection safely
	switch reflect.TypeOf(results).Kind() {
	case reflect.Slice, reflect.Array:
		return results, true, nil
	default:
		return results, false, nil
	}
}

func (p *Pipeline) executeSelectorProbe(
	ctx context.Context,
	parentEntity core.EntityType,
	parentTable *dmodelcore.Table,
	relation *dmodelcore.Relation,
	table *dmodelcore.Table,
	selector string,
	includeDeleted bool,
	params ...map[string][]string,
) (any, error) {
	if selector == "" || strings.ContainsAny(selector, "=<>!") {
		var pMap map[string][]string
		if len(params) > 0 {
			pMap = params[0]
		}
		return p.fetchByCriteria(ctx, parentEntity, parentTable, relation, table, selector, includeDeleted, pMap)
	}
	return p.fetchByID(ctx, parentEntity, parentTable, relation, table, selector, includeDeleted)
}

// executeCRUDChain dispatches the already-parsed path. Parent resolution and the path-depth
// guard both happen in Pipeline.Execute; entities and parentTable arrive already resolved, so
// nothing here re-queries them.
func (p *Pipeline) executeCRUDChain(
	ctx context.Context,
	req *modules.Request,
	segments []Segment,
	entities []core.EntityType,
	parentTable *dmodelcore.Table,
	payload any,
) (any, int, core.Err) {
	dbctx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return nil, core.ResolveHttpStatus(cerr.Code()), cerr
	}
	switch req.Method {
	case http.MethodGet:
		leaf := segments[len(segments)-1]
		var parentEntity core.EntityType
		if len(entities) > 0 {
			parentEntity = entities[len(entities)-1]
		}

		result, isList, lerr := p.resolveLeaf(ctx, leaf, parentEntity, parentTable, req.IncludeDeleted, req.Params)
		if lerr != nil {
			return nil, core.ResolveHttpStatus(lerr.Code()), lerr
		}
		//start hydrate_depth_crud_fixes
		if req.HydrateDepth == 0 && req.Params != nil {
			if v, ok := req.Params["depth"]; ok && len(v) > 0 {
				if d, err := strconv.Atoi(v[0]); err == nil && d >= 0 {
					req.HydrateDepth = d
				}
			}
		}
		if req.HydrateDepth > persistence.HYDRATION_GRAPH_DEPTH {
			req.HydrateDepth = persistence.HYDRATION_GRAPH_DEPTH
		}
		// If HydrateDepth == 0, skip hydration and return flat entity
		if req.HydrateDepth > 0 && result != nil {
			//end hydrate_depth_crud_fixes
			var rows []any
			if pr, ok := result.(*modules.PagedResult); ok {
				if pr.Records != nil {
					v := reflect.ValueOf(pr.Records)
					if v.Kind() == reflect.Slice {
						rows = make([]any, v.Len())
						for i := range rows {
							rows[i] = v.Index(i).Interface()
						}
					}
				}
			} else if isList {
				v := reflect.ValueOf(result)
				rows = make([]any, v.Len())
				for i := range rows {
					rows[i] = v.Index(i).Interface()
				}
			} else {
				rows = []any{result}
			}
			if len(rows) > 0 {
				allowRead := func(target *dmodelcore.Table) bool {
					if target == nil {
						return false
					}
					mod, ent := modules.ResolveTableAuthzTarget(target, "")
					return modules.Authorize(ctx, mod, ent, modules.ActionRead) == nil
				}
				if herr := dbctx.Engine.HydrateEntitiesWithGuard(ctx, dbctx.DB, p.Module.GetSchema(), leaf.Table, rows, req.HydrateDepth, allowRead); herr != nil {
					return nil, http.StatusInternalServerError, core.AsErr(ErrExecutionFail, herr)
				}
			}
		}
		return result, http.StatusOK, nil
	case http.MethodPost:
		var models []any
		isInsert := false
		if payload != nil {
			val := reflect.ValueOf(payload)
			if val.Kind() == reflect.Pointer {
				val = val.Elem()
			}
			if val.Kind() == reflect.Slice {
				for i := 0; i < val.Len(); i++ {
					item := val.Index(i)
					switch item.Kind() {
					case reflect.Pointer:
						if !item.IsNil() {
							models = append(models, item.Interface())
						}
					case reflect.Struct:
						if item.CanAddr() {
							models = append(models, item.Addr().Interface())
						}
					}
				}
			} else {
				models = append(models, payload)
			}
			for _, m := range models {
				if ent, ok := m.(core.EntityType); ok && ent.GetId() == 0 {
					isInsert = true
					break
				}
			}
		}
		if len(entities) > 0 && parentTable != nil {
			parentEntity := entities[len(entities)-1]
			leaf := segments[len(segments)-1]
			if leaf.Relation != nil && leaf.Relation.RelType == dmodelcore.LinkedTo {
				for _, m := range models {
					p.setPolymorphicLink(m, parentTable, parentEntity)
				}
			}
		}

		// One transaction for the whole request graph. persistEntityGraph and
		// Dialect.ExecuteOperation both take this tx rather than opening their own, so a
		// partially-persisted graph never becomes durable.
		tx, txErr := dbctx.DB.BeginTx(ctx, nil)
		if txErr != nil {
			return nil, http.StatusInternalServerError, core.AsErr(ErrExecutionFail, txErr)
		}
		for _, stmt := range dbctx.Dialect.GetInitCommands(ctx) {
			tx.ExecContext(ctx, stmt)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
		var afterHooks []pendingAfterHook
		postCtx := core.WithValue(ctx, afterHooksKey, &afterHooks)
		visited := make(map[any]bool)
		var postErr core.Err
		for _, m := range models {
			if perr := p.persistEntityGraph(postCtx, dbctx, tx, m, visited, req.IncludeDeleted); perr != nil {
				postErr = perr
				break
			}
		}
		if postErr == nil {
			if err := tx.Commit(); err != nil {
				postErr = core.AsErr(ErrExecutionFail, err)
			} else {
				committed = true
			}
		}
		if !committed {
			_ = tx.Rollback()
			committed = true
		}
		for _, h := range afterHooks {
			p.runAfterEntityHook(ctx, h.milestone, h.table, h.current, h.before, postErr)
		}
		if postErr != nil {
			return nil, core.ResolveHttpStatus(postErr.Code()), postErr
		}
		statusCode := http.StatusOK
		if isInsert {
			statusCode = http.StatusCreated
		}
		return payload, statusCode, nil
	case http.MethodDelete:
		leaf := segments[len(segments)-1]
		if strings.TrimSpace(leaf.Selector) == "" {
			return nil, http.StatusBadRequest, core.AsErr(ErrInvalidPath, "DELETE requires an entity selector (ID)")
		}
		var parentEntity core.EntityType
		if len(entities) > 0 {
			parentEntity = entities[len(entities)-1]
		}
		target, err := p.fetchByID(ctx, parentEntity, parentTable, leaf.Relation, leaf.Table, leaf.Selector, req.IncludeDeleted)
		if err != nil {
			return nil, http.StatusNotFound, core.AsErr(ErrEntityNotFound, err)
		}

		// ManyToMany DELETE (e.g., DELETE /order/1/product/2 or /cust/1/acct/2) only soft-deletes the bridge record,
		// severing the association without deleting either independent endpoint entity.
		if leaf.Relation != nil && leaf.Relation.RelType == dmodelcore.ManyToMany && parentEntity != nil && parentTable != nil {
			targetEnt, ok := target.(core.EntityType)
			if !ok || targetEnt.GetId() == 0 {
				return nil, http.StatusNotFound, core.AsErr(ErrEntityNotFound, "target entity not found")
			}
			tx, txErr := dbctx.DB.BeginTx(ctx, nil)
			if txErr != nil {
				return nil, http.StatusInternalServerError, core.AsErr(ErrExecutionFail, txErr)
			}
			for _, stmt := range dbctx.Dialect.GetInitCommands(ctx) {
				tx.ExecContext(ctx, stmt)
			}
			committed := false
			defer func() {
				if !committed {
					_ = tx.Rollback()
				}
			}()
			if berr := p.softDeleteManyToManyBridge(ctx, dbctx, tx, parentTable, parentEntity, *leaf.Relation, targetEnt.GetId()); berr != nil {
				return nil, core.ResolveHttpStatus(berr.Code()), berr
			}
			if err := tx.Commit(); err != nil {
				return nil, http.StatusInternalServerError, core.AsErr(ErrExecutionFail, err)
			}
			committed = true
			return nil, http.StatusOK, nil
		}

		deletable, isDeletable := target.(dmodelcore.IsDeletable)
		if !isDeletable {
			return nil, http.StatusMethodNotAllowed, core.AsErr(ErrMethodNotSupported, fmt.Sprintf("%s does not support soft-delete", leaf.Table.TableName))
		}
		if !deletable.IsActive() {
			// Already soft-deleted; idempotent success
			return nil, http.StatusOK, nil
		}

		schema, _ := p.resolveEntitySchemaAndTable(ctx, p.Module.GetSchema(), target)
		tracker := schema.NewTracker(ctx, target)

		if cerr := p.runEntityHook(ctx, shared.MilestoneBeforeDelete, leaf.Table, target, nil); cerr != nil {
			return nil, core.ResolveHttpStatus(cerr.Code()), cerr
		}

		var delErr core.Err
		tx, txErr := dbctx.DB.BeginTx(ctx, nil)
		if txErr != nil {
			delErr = core.AsErr(ErrExecutionFail, txErr)
			p.runAfterEntityHook(ctx, shared.MilestoneAfterDelete, leaf.Table, target, nil, delErr)
			return nil, http.StatusInternalServerError, delErr
		}
		for _, stmt := range dbctx.Dialect.GetInitCommands(ctx) {
			tx.ExecContext(ctx, stmt)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()

		// Set inactive, stamp deactivation and touch audit
		tv := reflect.ValueOf(target)
		if tv.Kind() == reflect.Pointer {
			tv = tv.Elem()
		}
		if f := tv.FieldByName(core.ACTIVE_ATTR_NAME); f.IsValid() && f.CanSet() && f.Kind() == reflect.Bool {
			f.SetBool(false)
		}
		p.setDeactivatedOnIfZero(target, time.Now().UTC())
		p.touchUpdateAudit(ctx, target)

		query, args, qerr := dbctx.Engine.BuildUpdateQuery(ctx, schema, target, tracker)
		if qerr != nil {
			delErr = core.AsErr(ErrQueryBuildFail, qerr)
		} else if query != "" {
			if err := p.executeSingleOperation(ctx, dbctx, tx, leaf.Table, schema, target, query, args); err != nil {
				delErr = err
			}
		}
		if delErr == nil && leaf.Table != nil {
			if cerr := p.cascadeSoftDeleteChildren(ctx, dbctx, tx, leaf.Table, target, make(map[string]bool)); cerr != nil {
				delErr = cerr
			}
		}
		if delErr == nil {
			if err := tx.Commit(); err != nil {
				delErr = core.AsErr(ErrExecutionFail, err)
			} else {
				committed = true
			}
		}
		if !committed {
			_ = tx.Rollback()
			committed = true
		}
		p.runAfterEntityHook(ctx, shared.MilestoneAfterDelete, leaf.Table, target, nil, delErr)
		if delErr != nil {
			return nil, core.ResolveHttpStatus(delErr.Code()), delErr
		}
		return nil, http.StatusOK, nil
	}
	return nil, http.StatusMethodNotAllowed, core.AsErr(ErrMethodNotSupported, "Method not allowed")
}

// enforceNodeBoundaries applies tenant isolation and soft-delete constraints to one entity
// node's own WHERE clause, then recurses into every entity joined onto it, at any depth, so
// a query that reaches another tenant's rows - or soft-deleted rows - only through a join is
// scoped exactly as strictly as one that reaches them as the root. A JOIN's ON condition
// links two columns, not two tenants, so nothing about the join itself confines a joined
// table; each node must be scoped independently on its own resolved table.
//
// A node whose type cannot be resolved is a hard failure, not a skip: resolveEntityTable
// uses the same qualified-then-global resolution compileSearchSQL uses to build the actual
// join, so anything the compiler can join, this can resolve and scope. Silently continuing
// past an unresolved node would mean the one case most likely to slip through - an entity
// reached only via a join, in a schema this module doesn't own - is also the one case that
// goes unscoped.
func (p *Pipeline) enforceNodeBoundaries(
	ctx context.Context,
	alias string,
	nodeVal any,
	tenantEntity core.EntityType,
	hasTenant bool,
	includeDeleted bool,
) core.Err {
	node, ok := nodeVal.(map[string]any)
	if !ok {
		return nil
	}
	if typeName, ok := node[shared.QueryKeyType].(string); ok && typeName != "" {
		_, _, table, cerr := modules.ResolveForName(typeName)
		if cerr != nil || table == nil {
			return core.AsErr(persistence.ErrPredicateCompileFail,
				fmt.Sprintf("alias %q: could not resolve entity type %q", alias, typeName))
		}
		modName, entName := modules.ResolveTableAuthzTarget(table, "")
		if aerr := modules.Authorize(ctx, modName, entName, modules.ActionRead); aerr != nil {
			return aerr
		}
		if strings.EqualFold(table.FullTableName(), "core.tenant") {
			callerMnemonic, hasCallerMnemonic := core.GetTenantMnemonic(ctx)
			if !hasCallerMnemonic || callerMnemonic == "" {
				if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
					callerMnemonic = cfg.Mnemonic
					hasCallerMnemonic = true
				}
			}
			callerMnemonic = strings.ToLower(strings.TrimSpace(callerMnemonic))
			callerUserId, _ := core.GetUserId(ctx)
			callerUserId = strings.ToLower(strings.TrimSpace(callerUserId))
			_, hasSysConfig := core.GetSystemConfig(ctx)

			isSystem := hasSysConfig ||
				!hasCallerMnemonic ||
				callerMnemonic == "" ||
				strings.HasPrefix(callerMnemonic, "sys") ||
				strings.HasPrefix(callerUserId, "sys")

			if !isSystem {
				if tenantEntity == nil && callerMnemonic != "" {
					if t, found, _ := core.GetItemForName[coremodel.Tenant](core.PrefixString("vatenant", callerMnemonic)); found && t != nil {
						tenantEntity = *t
					}
				}
				if err := p.gateTenantNodeAccess(node, callerMnemonic, tenantEntity); err != nil {
					return err
				}
			}
		}
		var andClauses []any
		// 1. Preserve existing predicates
		if existingWhere, ok := node[shared.QueryKeyWhere].(map[string]any); ok && len(existingWhere) > 0 {
			if existingAnd, isAnd := existingWhere[shared.QueryKeyAnd].([]any); isAnd {
				andClauses = append(andClauses, existingAnd...)
			} else {
				andClauses = append(andClauses, existingWhere)
			}
		}
		// 2. Tenant isolation boundary: Enforce on all entities except the core Tenant root
		if table.IsTenanted() {
			if !hasTenant || tenantEntity == nil {
				return core.AsErr(core.ErrSystem, "Tenant context required for tenanted entity operations")
			}
			if col, tenantColFound := table.GetTenantCol(); tenantColFound {
				andClauses = append(andClauses, map[string]any{
					shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: col.FieldName, shared.QueryKeyValue: tenantEntity.GetId(),
				})
			} else {
				return core.AsErr(persistence.ErrPredicateCompileFail,
					fmt.Sprintf("entity %q (alias %q) missing mandatory tenant_id mapping", typeName, alias))
			}
		}
		// 3. Lifecycle soft-delete boundary
		// Go 1.26 reflection to instantiate a zero-value entity for interface compliance testing
		if !includeDeleted {
			entityPtr := reflect.New(table.Type).Interface()
			if deletable, isDeletable := entityPtr.(dmodelcore.IsDeletable); isDeletable {
				activeAttr := deletable.GetActiveAttrName()
				if !hasExplicitActiveFilter(andClauses, alias, activeAttr) {
					andClauses = append(andClauses, map[string]any{
						shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: activeAttr, shared.QueryKeyValue: true,
					})
				}
			}
		}
		if len(andClauses) > 0 {
			node[shared.QueryKeyWhere] = map[string]any{shared.QueryKeyAnd: andClauses}
		}
	}
	// 4. Recurse into every joined entity, however deep, so boundaries reach the whole
	// query graph rather than only the alias the caller named at the top level.
	if joins, ok := node[shared.QueryKeyJoins].(map[string]any); ok {
		for joinAlias, joinVal := range joins {
			if err := p.enforceNodeBoundaries(ctx, joinAlias, joinVal, tenantEntity, hasTenant, includeDeleted); err != nil {
				return err
			}
		}
	}
	if whereMap, ok := node[shared.QueryKeyWhere].(map[string]any); ok {
		if err := p.enforceWhereSubqueryBoundaries(ctx, whereMap, tenantEntity, hasTenant, includeDeleted); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pipeline) enforceWhereSubqueryBoundaries(
	ctx context.Context,
	whereMap map[string]any,
	tenantEntity core.EntityType,
	hasTenant bool,
	includeDeleted bool,
) core.Err {
	if andList, ok := whereMap[shared.QueryKeyAnd].([]any); ok {
		for _, item := range andList {
			if childMap, ok := item.(map[string]any); ok {
				if err := p.enforceWhereSubqueryBoundaries(ctx, childMap, tenantEntity, hasTenant, includeDeleted); err != nil {
					return err
				}
			}
		}
	}
	if orList, ok := whereMap[shared.QueryKeyOr].([]any); ok {
		for _, item := range orList {
			if childMap, ok := item.(map[string]any); ok {
				if err := p.enforceWhereSubqueryBoundaries(ctx, childMap, tenantEntity, hasTenant, includeDeleted); err != nil {
					return err
				}
			}
		}
	}
	if subqMap, ok := whereMap[shared.QueryKeySubquery].(map[string]any); ok {
		for sqAlias, sqVal := range subqMap {
			if sqAlias == shared.QueryKeyRoot {
				if _, isStr := sqVal.(string); isStr {
					continue
				}
			}
			if err := p.enforceNodeBoundaries(ctx, sqAlias, sqVal, tenantEntity, hasTenant, includeDeleted); err != nil {
				return err
			}
		}
	}
	return nil
}

// enforceSpecBoundaries acts as the universal defense-in-depth interceptor.
// It traverses every entity alias in the complex search spec, resolving its metadata
// to inject Tenant isolation and Lifecycle (soft-delete) constraints directly into the WHERE nodes.
func (p *Pipeline) enforceSpecBoundaries(ctx context.Context, includeDeleted bool, spec map[string]any) core.Err {
	tenantEntity, hasTenant := core.GetValue(ctx, coremodel.TenantKey)
	for alias, nodeVal := range spec {
		if err := p.enforceNodeBoundaries(ctx, alias, nodeVal, tenantEntity, hasTenant, includeDeleted); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pipeline) gateTenantNodeAccess(node map[string]any, callerMnemonic string, tenantEntity core.EntityType) core.Err {
	if node == nil {
		return nil
	}
	where, _ := node[shared.QueryKeyWhere].(map[string]any)
	hasExplicitMnemonic := false
	if where != nil {
		if err := checkCrossTenantPredicates(where, callerMnemonic, tenantEntity, &hasExplicitMnemonic); err != nil {
			return err
		}
	}
	var andClauses []any
	if where != nil {
		if existingAnd, ok := where[shared.QueryKeyAnd].([]any); ok {
			andClauses = append(andClauses, existingAnd...)
		} else if len(where) > 0 {
			andClauses = append(andClauses, where)
		}
	}
	if !hasExplicitMnemonic {
		andClauses = append(andClauses, map[string]any{
			shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.MNEMONIC_ATTR_NAME, shared.QueryKeyValue: callerMnemonic,
		})
	}
	now := time.Now().UTC()
	andClauses = append(andClauses,
		map[string]any{
			shared.QueryKeyOr: []any{
				map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.SINCE_ATTR_NAME},
				map[string]any{shared.QueryKeyOp: string(shared.OpLte), shared.QueryKeyField: core.SINCE_ATTR_NAME, shared.QueryKeyValue: now},
			},
		},
		map[string]any{
			shared.QueryKeyOr: []any{
				map[string]any{shared.QueryKeyOp: string(shared.OpIsNull), shared.QueryKeyField: core.TILL_ATTR_NAME},
				map[string]any{shared.QueryKeyOp: string(shared.OpGte), shared.QueryKeyField: core.TILL_ATTR_NAME, shared.QueryKeyValue: now},
			},
		},
	)
	node[shared.QueryKeyWhere] = map[string]any{shared.QueryKeyAnd: andClauses}
	return nil
}

func checkCrossTenantPredicates(m map[string]any, callerMnemonic string, tenantEntity core.EntityType, hasExplicitMnemonic *bool) core.Err {
	if m == nil {
		return nil
	}
	if andList, ok := m[shared.QueryKeyAnd].([]any); ok {
		for _, item := range andList {
			if childMap, ok := item.(map[string]any); ok {
				if err := checkCrossTenantPredicates(childMap, callerMnemonic, tenantEntity, hasExplicitMnemonic); err != nil {
					return err
				}
			}
		}
	}
	if orList, ok := m[shared.QueryKeyOr].([]any); ok {
		for _, item := range orList {
			if childMap, ok := item.(map[string]any); ok {
				if err := checkCrossTenantPredicates(childMap, callerMnemonic, tenantEntity, hasExplicitMnemonic); err != nil {
					return err
				}
			}
		}
	}
	field, _ := m[shared.QueryKeyField].(string)
	field = strings.TrimSpace(field)
	if strings.Contains(field, ".") {
		parts := strings.SplitN(field, ".", 2)
		field = parts[1]
	}
	if strings.EqualFold(field, "mnemonic") {
		*hasExplicitMnemonic = true
		val := strings.ToLower(strings.TrimSpace(fmt.Sprint(m[shared.QueryKeyValue])))
		if val != callerMnemonic {
			return core.AsErr(common.ErrAuthentication, fmt.Sprintf("access denied: tenant %q cannot read tenant %q", callerMnemonic, val))
		}
	}
	if strings.EqualFold(field, "id") && tenantEntity != nil && tenantEntity.GetId() > 0 {
		*hasExplicitMnemonic = true
		valStr := fmt.Sprint(m[shared.QueryKeyValue])
		if valStr != strconv.FormatUint(tenantEntity.GetId(), 10) {
			return core.AsErr(common.ErrAuthentication, fmt.Sprintf("access denied: tenant %q cannot read tenant id %s", callerMnemonic, valStr))
		}
	}
	return nil
}

type sqlQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (p *Pipeline) fetchByID(
	ctx context.Context,
	parentEntity core.EntityType,
	parentTable *dmodelcore.Table,
	relation *dmodelcore.Relation,
	table *dmodelcore.Table,
	id string,
	includeDeleted bool,
) (any, error) {
	return p.fetchByIDWithQuerier(ctx, nil, parentEntity, parentTable, relation, table, id, includeDeleted)
}

func (p *Pipeline) fetchByIDWithQuerier(
	ctx context.Context,
	q sqlQuerier,
	parentEntity core.EntityType,
	parentTable *dmodelcore.Table,
	relation *dmodelcore.Relation,
	table *dmodelcore.Table,
	id string,
	includeDeleted bool,
) (any, error) {
	var pkField string
	for _, col := range table.Columns {
		if col.IsPK {
			pkField = col.FieldName
			break
		}
	}

	var andNodes []any
	andNodes = append(andNodes, map[string]any{
		shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: pkField, shared.QueryKeyValue: id,
	})

	parentPred, err := p.buildParentPredicate(parentEntity, parentTable, relation, table)
	if err != nil {
		return nil, err
	}
	if parentPred != nil {
		andNodes = append(andNodes, parentPred)
	}

	spec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType: table.Type.Name(),
			shared.QueryKeyWhere: map[string]any{
				shared.QueryKeyAnd: andNodes,
			},
		},
	}

	if err := p.enforceSpecBoundaries(ctx, includeDeleted, spec); err != nil {
		return nil, err
	}

	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return nil, cerr
	}

	querySQL, args, err := dbCtx.Engine.BuildSearchQuery(dbCtx.Schema, shared.QueryKeyRoot, spec)
	if err != nil {
		return nil, err
	}
	if q == nil {
		q = dbCtx.DB
	}
	rows, err := q.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return dmodelcore.WithRow(rows, table)
}

// resolveRelationForPrefix inspects table relations to match a dot prefix or shorthand alias
// against FieldName, TargetTypeName, JoinTable, or Module EntitiesMap shorthand aliases.
func (p *Pipeline) resolveRelationForPrefix(table *dmodelcore.Table, prefix string) (*dmodelcore.Relation, string) {
	if table == nil || strings.TrimSpace(prefix) == "" {
		return nil, ""
	}

	cleanPrefix := strings.TrimSpace(prefix)
	expanded := p.resolveShorthand(cleanPrefix)

	// 1. Match against Table Relations (FieldName first, then TargetTypeName or JoinTable for M2M)
	if rel, ok := table.FindRelation(cleanPrefix); ok {
		return rel, rel.TargetTypeName
	}
	if rel, ok := table.FindRelation(expanded); ok {
		return rel, rel.TargetTypeName
	}
	for i := range table.Relations {
		rel := &table.Relations[i]
		if rel.RelType == dmodelcore.ManyToMany && (strings.EqualFold(rel.JoinTable, expanded) || strings.EqualFold(rel.JoinTable, cleanPrefix)) {
			return rel, rel.TargetTypeName
		}
	}

	// 2. Fallback: single-character prefix match if not found in EntitiesMap
	if len(cleanPrefix) == 1 {
		for _, rel := range table.Relations {
			if len(rel.TargetTypeName) > 0 && strings.EqualFold(cleanPrefix, string(rel.TargetTypeName[0])) {
				return &rel, rel.TargetTypeName
			}
			if len(rel.FieldName) > 0 && strings.EqualFold(cleanPrefix, string(rel.FieldName[0])) {
				return &rel, rel.TargetTypeName
			}
		}
	}

	// 3. Polymorphic LinkedTo fallback (e.g. Attachment, ServiceRequest)
	if _, _, polyTable, cerr := modules.ResolveForName(expanded); cerr == nil && polyTable != nil && (polyTable.IsPolymorphic() || dmodelcore.IsPolymorphic(polyTable.Type)) {
		rel := &dmodelcore.Relation{
			FieldName:      polyTable.TypeName,
			RelType:        dmodelcore.LinkedTo,
			RelatedToType:  polyTable.Type,
			TargetSchema:   polyTable.SchemaName,
			TargetTypeName: polyTable.TypeName,
			ForeignKey:     "entity_id",
		}
		return rel, polyTable.TypeName
	}

	return nil, ""
}

// processCriteriaAndJoins parses dot-notation path criteria, maps target relations,
// and constructs join AST specifications without projecting joined filter fields.
func (p *Pipeline) processCriteriaAndJoins(
	schema *dmodelcore.Schema,
	rootTable *dmodelcore.Table,
	userPredicates []any,
) ([]any, map[string]any) {
	processedPredicates := make([]any, 0, len(userPredicates))
	rootJoins := make(map[string]any)

	for _, rawPred := range userPredicates {
		pred, ok := rawPred.(map[string]any)
		if !ok {
			processedPredicates = append(processedPredicates, rawPred)
			continue
		}

		field, _ := pred[shared.QueryKeyField].(string)
		if !strings.Contains(field, ".") {
			processedPredicates = append(processedPredicates, pred)
			continue
		}

		parts := strings.Split(field, ".")
		currTable := rootTable
		currJoins := rootJoins
		var lastJoinAlias string
		valid := true

		for i := 0; i < len(parts)-1; i++ {
			prefix := parts[i]
			rel, targetTypeName := p.resolveRelationForPrefix(currTable, prefix)
			if rel == nil {
				valid = false
				break
			}

			lastJoinAlias = rel.FieldName
			if lastJoinAlias == "" {
				lastJoinAlias = targetTypeName
			}
			var joinMap map[string]any

			if existing, exists := currJoins[lastJoinAlias]; exists {
				if jm, ok := existing.(map[string]any); ok {
					joinMap = jm
				}
			}

			if joinMap == nil {
				joinMap = map[string]any{
					shared.QueryKeyType: targetTypeName,
				}
				currJoins[lastJoinAlias] = joinMap
			}

			var nestedJoins map[string]any
			if nj, ok := joinMap[shared.QueryKeyJoins].(map[string]any); ok {
				nestedJoins = nj
			} else {
				nestedJoins = make(map[string]any)
				joinMap[shared.QueryKeyJoins] = nestedJoins
			}
			currJoins = nestedJoins

			var resolvedTable *dmodelcore.Table
			if schema != nil {
				if t, ok := schema.GetTableForName(rel.TargetSchema + "." + targetTypeName); ok {
					resolvedTable = t
				} else if t, ok := schema.GetTableForName(targetTypeName); ok {
					resolvedTable = t
				}
			}
			if resolvedTable == nil {
				if _, _, t, cerr := modules.ResolveForName(rel.TargetSchema + "." + targetTypeName); cerr == nil && t != nil {
					resolvedTable = t
				} else if _, _, t, cerr := modules.ResolveForName(targetTypeName); cerr == nil && t != nil {
					resolvedTable = t
				}
			}
			if resolvedTable != nil {
				currTable = resolvedTable
			}
		}

		if valid && lastJoinAlias != "" {
			targetField := parts[len(parts)-1]
			newPred := make(map[string]any)
			for k, v := range pred {
				newPred[k] = v
			}
			newPred[shared.QueryKeyField] = lastJoinAlias + "." + targetField
			processedPredicates = append(processedPredicates, newPred)
		} else {
			processedPredicates = append(processedPredicates, pred)
		}
	}

	return processedPredicates, rootJoins
}

// fetchByCriteria parses criteria strings, resolves dot-based joins, appends parent boundaries,
// and executes count and windowed search queries, returning a *modules.PagedResult.
func (p *Pipeline) fetchByCriteria(
	ctx context.Context,
	parentEntity core.EntityType,
	parentTable *dmodelcore.Table,
	relation *dmodelcore.Relation,
	table *dmodelcore.Table,
	criteriaStr string,
	includeDeleted bool,
	params ...map[string][]string,
) (any, error) {
	userPredicates, err := parseCriteriaToNodes(criteriaStr)
	if err != nil {
		return nil, err
	}

	var schema *dmodelcore.Schema
	if p.Module != nil {
		schema = p.Module.GetSchema()
	}

	processedPredicates, rootJoins := p.processCriteriaAndJoins(schema, table, userPredicates)

	parentPred, err := p.buildParentPredicate(parentEntity, parentTable, relation, table)
	if err != nil {
		return nil, err
	}
	if parentPred != nil {
		processedPredicates = append(processedPredicates, parentPred)
	}

	whereNode := make(map[string]any)
	if len(processedPredicates) > 0 {
		whereNode[shared.QueryKeyAnd] = processedPredicates
	}

	rootNode := map[string]any{
		shared.QueryKeyType:  table.Type.Name(),
		shared.QueryKeyWhere: whereNode,
	}
	if len(rootJoins) > 0 {
		rootNode[shared.QueryKeyJoins] = rootJoins
	}

	spec := map[string]any{
		shared.QueryKeyRoot: rootNode,
	}

	limitPerFetch := core.ResolveLimitPerFetch(ctx)

	page := 1
	pageSize := limitPerFetch
	sort := ""

	var pMap map[string][]string
	if len(params) > 0 && params[0] != nil {
		pMap = params[0]
	}

	if pMap != nil {
		if pVals, ok := pMap[shared.ParamPage]; ok && len(pVals) > 0 {
			if pNum, err := strconv.Atoi(pVals[0]); err == nil && pNum > 0 {
				page = pNum
			}
		}
		if psVals, ok := pMap[shared.ParamPageSize]; ok && len(psVals) > 0 {
			if psNum, err := strconv.Atoi(psVals[0]); err == nil && psNum > 0 {
				pageSize = psNum
			}
		} else if psVals, ok := pMap[shared.ParamPageSizeCamel]; ok && len(psVals) > 0 {
			if psNum, err := strconv.Atoi(psVals[0]); err == nil && psNum > 0 {
				pageSize = psNum
			}
		} else if psVals, ok := pMap[shared.ParamLimit]; ok && len(psVals) > 0 {
			if psNum, err := strconv.Atoi(psVals[0]); err == nil && psNum > 0 {
				pageSize = psNum
			}
		}
		if sVals, ok := pMap[shared.ParamSort]; ok && len(sVals) > 0 {
			sort = strings.TrimSpace(sVals[0])
		}
	}

	return p.executePagedSpecQuery(ctx, table, spec, includeDeleted, page, pageSize, sort)
}

// executePagedSpecQuery builds and executes count and AST search queries against the database,
// returning a standardized sliding-window *modules.PagedResult.
func (p *Pipeline) executePagedSpecQuery(
	ctx context.Context,
	table *dmodelcore.Table,
	spec map[string]any,
	includeDeleted bool,
	page int,
	pageSize int,
	sort string,
) (*modules.PagedResult, error) {
	if err := p.enforceSpecBoundaries(ctx, includeDeleted, spec); err != nil {
		return nil, err
	}

	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return nil, cerr
	}

	// 1. Count Query
	countSQL, countArgs, err := dbCtx.Engine.BuildSearchCountQuery(dbCtx.Schema, shared.QueryKeyRoot, spec)
	if err != nil {
		return nil, core.AsErr(persistence.ErrPredicateCompileFail, "failed building search count query", err)
	}

	var totalRecords int64
	if err := dbCtx.DB.QueryRowContext(ctx, countSQL, countArgs...).Scan(&totalRecords); err != nil {
		return nil, core.AsErr(ErrExecutionFail, "failed executing count query SQL", err)
	}

	// 2. Window Query
	offset := (page - 1) * pageSize
	querySQL, args, err := dbCtx.Engine.BuildSearchWindowQuery(dbCtx.Schema, shared.QueryKeyRoot, spec, sort, pageSize, offset)
	if err != nil {
		return nil, core.AsErr(persistence.ErrPredicateCompileFail, "failed building search window query", err)
	}

	rows, err := dbCtx.DB.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, core.AsErr(ErrExecutionFail, "failed executing search query SQL", err)
	}
	defer rows.Close()

	rawEntities, err := dmodelcore.WithRows(rows, table)
	if err != nil {
		return nil, err
	}

	recordCount := 0
	if rawEntities != nil {
		v := reflect.ValueOf(rawEntities)
		if v.Kind() == reflect.Slice {
			recordCount = v.Len()
		}
	}

	return modules.NewPagedResult(rawEntities, recordCount, page, pageSize, totalRecords, sort), nil
}

// searchGet parses query criteria from HTTP GET path strings and dispatches the execution.
// Uses resolveShorthand to resolve root entity shorthand aliases (e.g. 's' -> 'Subscriber').
func (p *Pipeline) searchGet(ctx context.Context, req *modules.Request) *modules.Response {
	path := strings.TrimPrefix(req.Path, "/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 || parts[1] == "" {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPayloadDecodeFail, "search criteria missing for GET request", nil))
	}

	targetEntityName := parts[0]
	criteriaStr := parts[1]

	// Expand shorthand root entity alias upfront (e.g. 's' -> 'Subscriber')
	expandedEntityName := p.resolveShorthand(targetEntityName)

	moduleInfo := p.Module.GetModuleInfo()
	baseModelName, _ := dmodelcore.GetModelAndSchemaNames(moduleInfo.Name)
	schema, _, _ := dmodelcore.GetDataModel(baseModelName)
	if schema == nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrUnknownEntity, "failed to load schema", nil))
	}

	var rootTable *dmodelcore.Table
	for _, t := range schema.GetTables() {
		if strings.EqualFold(t.TypeName, expandedEntityName) || strings.EqualFold(t.TableName, expandedEntityName) {
			rootTable = t
			break
		}
	}

	if rootTable == nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrUnknownEntity, fmt.Sprintf("unknown target entity: %s", targetEntityName), nil))
	}

	results, err := p.fetchByCriteria(ctx, nil, nil, nil, rootTable, criteriaStr, req.IncludeDeleted, req.Params)
	if err != nil {
		return modules.CreateResponse(http.StatusBadRequest, err)
	}
	return p.buildFinalResponse(results)
}

// searchPost processes complex, multi-entity search payloads natively with pagination and sorting.
func (p *Pipeline) searchPost(ctx context.Context, req *modules.Request) *modules.Response {
	var rawSpec map[string]any
	if err := json.Unmarshal(req.Body, &rawSpec); err != nil {
		return modules.CreateResponse(http.StatusBadRequest, core.AsErr(ErrPayloadDecodeFail, "invalid JSON payload"))
	}

	limitPerFetch := core.ResolveLimitPerFetch(ctx)

	page := 1
	pageSize := limitPerFetch
	startingRow := -1
	sort := ""
	isPaged := true
	includeDeleted := req.IncludeDeleted

	if req.Params != nil {
		if pVals, ok := req.Params[shared.ParamPage]; ok && len(pVals) > 0 {
			if pNum, err := strconv.Atoi(pVals[0]); err == nil && pNum > 0 {
				page = pNum
				isPaged = true
			}
		}
		if psVals, ok := req.Params[shared.ParamPageSize]; ok && len(psVals) > 0 {
			if psNum, err := strconv.Atoi(psVals[0]); err == nil && psNum > 0 {
				pageSize = psNum
				isPaged = true
			}
		} else if psVals, ok := req.Params[shared.ParamPageSizeCamel]; ok && len(psVals) > 0 {
			if psNum, err := strconv.Atoi(psVals[0]); err == nil && psNum > 0 {
				pageSize = psNum
				isPaged = true
			}
		} else if psVals, ok := req.Params[shared.ParamLimit]; ok && len(psVals) > 0 {
			if psNum, err := strconv.Atoi(psVals[0]); err == nil && psNum > 0 {
				pageSize = psNum
				isPaged = true
			}
		}
		if srVals, ok := req.Params[shared.ParamStartingRow]; ok && len(srVals) > 0 {
			if srNum, err := strconv.Atoi(srVals[0]); err == nil && srNum >= 0 {
				startingRow = srNum
				isPaged = true
			}
		} else if srVals, ok := req.Params[shared.ParamStartingRowCamel]; ok && len(srVals) > 0 {
			if srNum, err := strconv.Atoi(srVals[0]); err == nil && srNum >= 0 {
				startingRow = srNum
				isPaged = true
			}
		} else if srVals, ok := req.Params[shared.ParamOffset]; ok && len(srVals) > 0 {
			if srNum, err := strconv.Atoi(srVals[0]); err == nil && srNum >= 0 {
				startingRow = srNum
				isPaged = true
			}
		}
		if sVals, ok := req.Params[shared.ParamSort]; ok && len(sVals) > 0 {
			sort = strings.TrimSpace(sVals[0])
		}
	}

	spec := make(map[string]any)
	for k, v := range rawSpec {
		switch k {
		case shared.ParamPage:
			isPaged = true
			if pf, ok := v.(float64); ok && pf > 0 {
				page = int(pf)
			} else if pi, ok := v.(int); ok && pi > 0 {
				page = pi
			}
		case shared.ParamPageSize, shared.ParamPageSizeCamel, shared.ParamLimit:
			isPaged = true
			if psf, ok := v.(float64); ok && psf > 0 {
				pageSize = int(psf)
			} else if psi, ok := v.(int); ok && psi > 0 {
				pageSize = psi
			}
		case shared.ParamStartingRow, shared.ParamStartingRowCamel, shared.ParamOffset:
			isPaged = true
			if srf, ok := v.(float64); ok && srf >= 0 {
				startingRow = int(srf)
			} else if sri, ok := v.(int); ok && sri >= 0 {
				startingRow = sri
			}
		case shared.ParamSort:
			if s, ok := v.(string); ok {
				sort = strings.TrimSpace(s)
			}
		case shared.ParamIncludeDeletedSnake, shared.ParamIncludeDeleted:
			if b, ok := v.(bool); ok {
				includeDeleted = b
			} else if s, ok := v.(string); ok {
				includeDeleted = strings.EqualFold(s, "true") || s == "1"
			}
		default:
			spec[k] = v
		}
	}

	ctx = core.WithIncludeDeleted(ctx, includeDeleted)

	// Forcefully inject context boundaries across ALL joined entities in the POST payload
	if err := p.enforceSpecBoundaries(ctx, includeDeleted, spec); err != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(err.Code()), err)
	}

	dbCtx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrDbContextMissing,
			"persistence DBContext not available", nil))
	}

	var sql string
	var args []any
	var compiledCols []shared.GridColumn
	var err error
	var totalRecords int64

	if isPaged {
		// 1. Count query
		countSQL, countArgs, cerr := dbCtx.Engine.BuildSearchCountQuery(dbCtx.Schema, shared.QueryKeyRoot, spec)
		if cerr != nil {
			return modules.CreateResponse(http.StatusBadRequest, cerr)
		}
		if err := dbCtx.DB.QueryRowContext(ctx, countSQL, countArgs...).Scan(&totalRecords); err != nil {
			return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrExecutionFail,
				"database count query failed", err))
		}

		// 2. Window query
		offset := (page - 1) * pageSize
		if startingRow >= 0 {
			offset = startingRow
			page = (offset / pageSize) + 1
		}
		sql, args, compiledCols, err = dbCtx.Engine.BuildSearchWindowQueryWithColumns(dbCtx.Schema, shared.QueryKeyRoot, spec, sort, pageSize, offset)
	} else {
		// Unpaged query (internal callers such as validateCredentials)
		sql, args, compiledCols, err = dbCtx.Engine.BuildSearchQueryWithColumns(dbCtx.Schema, shared.QueryKeyRoot, spec)
	}

	if err != nil {
		return modules.CreateResponse(http.StatusBadRequest, err)
	}
	rows, err := dbCtx.DB.QueryContext(ctx, sql, args...)
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, core.AsErr(ErrExecutionFail,
			"database execution failed", err))
	}
	if rows.Err() != nil {
		return modules.CreateResponse(http.StatusInternalServerError, rows.Err())
	}
	defer rows.Close()

	colNames, err := rows.Columns()
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}

	colTypes, err := rows.ColumnTypes()
	if err != nil {
		return modules.CreateResponse(http.StatusInternalServerError, err)
	}

	var results []map[string]any
	values := make([]any, len(colNames))
	valuePtrs := make([]any, len(colNames))
	for i := range values {
		valuePtrs[i] = &values[i]
	}
	for rows.Next() {
		if row, cerr := p.asMap(colNames, colTypes, rows, values, valuePtrs); cerr == nil {
			results = append(results, row)
		} else {
			return modules.CreateResponse(http.StatusInternalServerError, cerr)
		}
	}

	if isPaged {
		paged := modules.NewPagedResult(results, len(results), page, pageSize, totalRecords, sort)
		paged.Columns = alignGridColumns(compiledCols, colNames)
		return p.buildFinalResponse(paged)
	}
	return p.buildFinalResponse(results)
}

func alignGridColumns(compiled []shared.GridColumn, actualCols []string) []shared.GridColumn {
	if len(compiled) == 0 || len(actualCols) == 0 {
		return nil
	}
	out := make([]shared.GridColumn, 0, len(actualCols))
	if len(compiled) == len(actualCols) {
		for i, colName := range actualCols {
			gc := compiled[i]
			gc.Field = colName
			out = append(out, gc)
		}
		return out
	}
	byLower := make(map[string][]shared.GridColumn, len(compiled))
	for _, gc := range compiled {
		key := strings.ToLower(strings.TrimSpace(gc.Field))
		byLower[key] = append(byLower[key], gc)
	}
	for _, colName := range actualCols {
		key := strings.ToLower(strings.TrimSpace(colName))
		if q := byLower[key]; len(q) > 0 {
			gc := q[0]
			byLower[key] = q[1:]
			gc.Field = colName
			out = append(out, gc)
		}
	}
	return out
}

func (*Pipeline) asMap(colNames []string, colTypes []*sql.ColumnType, rows *sql.Rows, values []any, valuePtrs []any) (map[string]any, core.Err) {
	row := make(map[string]any, len(colNames))

	if err := rows.Scan(valuePtrs...); err != nil {
		return nil, core.AsErr(ErrExecutionFail, err)
	}

	for i, colName := range colNames {
		val := values[i]

		// 3. Safely handle SQL NULL
		if val == nil {
			row[colName] = nil
			continue
		}

		// 4. Type check what the driver gave us
		switch v := val.(type) {
		case []byte:
			// Drivers fall back to []byte for strings, decimals, dates, AND actual blobs.
			// We consult the ColumnType to figure out if it's meant to be binary data.
			dbType := colTypes[i].DatabaseTypeName()

			// Standard binary types across MySQL/Postgres/SQLite
			switch dbType {
			case "BLOB", "BYTEA", "BINARY", "VARBINARY", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB":
				// Leave true binary data as []byte
				row[colName] = v
			default:
				// Everything else (VARCHAR, TEXT, JSON, DECIMAL, unparsed DATETIME)
				// is safe to cast to a standard Go string for JSON serialization.
				row[colName] = string(v)
			}
		default:
			// Native driver mappings (int64, float64, bool, time.Time) pass through perfectly
			row[colName] = v
		}
	}
	return row, nil
}

// parseCriteriaToNodes translates raw path criteria into AST query predicate nodes.
// Fixes: Maps operators correctly ("ne" for !=/<>), unescapes URL encoded values, and handles syntax safely.
func parseCriteriaToNodes(criteriaStr string) ([]any, error) {
	var userPredicates []any
	if criteriaStr == "" {
		return userPredicates, nil
	}
	for _, pair := range strings.Split(criteriaStr, "&") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}

		var op, key, rawVal string
		switch {
		case strings.Contains(pair, ">="):
			parts := strings.SplitN(pair, ">=", 2)
			op, key, rawVal = "gte", parts[0], parts[1]
		case strings.Contains(pair, "<="):
			parts := strings.SplitN(pair, "<=", 2)
			op, key, rawVal = "lte", parts[0], parts[1]
		case strings.Contains(pair, "!="):
			parts := strings.SplitN(pair, "!=", 2)
			op, key, rawVal = "ne", parts[0], parts[1]
		case strings.Contains(pair, "<>"):
			parts := strings.SplitN(pair, "<>", 2)
			op, key, rawVal = "ne", parts[0], parts[1]
		case strings.Contains(pair, "="):
			parts := strings.SplitN(pair, "=", 2)
			op, key, rawVal = "eq", parts[0], parts[1]
		case strings.Contains(pair, ">"):
			parts := strings.SplitN(pair, ">", 2)
			op, key, rawVal = "gt", parts[0], parts[1]
		case strings.Contains(pair, "<"):
			parts := strings.SplitN(pair, "<", 2)
			op, key, rawVal = "lt", parts[0], parts[1]
		default:
			return nil, core.AsErr(dmodelcore.ErrInvalidInput, fmt.Sprintf("%q is not a valid criterion; operator required", pair), nil)
		}

		cleanKey, errKey := url.QueryUnescape(strings.TrimSpace(key))
		if errKey != nil {
			cleanKey = strings.TrimSpace(key)
		}
		cleanVal, errVal := url.QueryUnescape(strings.TrimSpace(rawVal))
		if errVal != nil {
			cleanVal = strings.TrimSpace(rawVal)
		}

		userPredicates = append(userPredicates, map[string]any{
			shared.QueryKeyOp:    op,
			shared.QueryKeyField: cleanKey,
			shared.QueryKeyValue: cleanVal,
		})
	}
	return userPredicates, nil
}

// buildParentPredicate generates dynamic foreign key constraints to link a child table query to its parent entity.
// Fixes: Prevents typed-nil reflection panics, normalizes column/field matching, and adds ManyToMany subquery support.
func (p *Pipeline) buildParentPredicate(parentEntity core.EntityType, parentTable *dmodelcore.Table, relation *dmodelcore.Relation, targetTable *dmodelcore.Table) (map[string]any, error) {
	if parentEntity == nil || relation == nil {
		return nil, nil
	}

	val := reflect.ValueOf(parentEntity)
	if !val.IsValid() || (val.Kind() == reflect.Pointer && val.IsNil()) {
		return nil, nil
	}
	if val.Kind() == reflect.Pointer {
		val = val.Elem()
	}

	switch relation.RelType {
	case dmodelcore.LinkedTo:
		var parentTypeName string
		if parentEntity.GetTypeName() != "" && strings.Contains(parentEntity.GetTypeName(), ".") {
			parentTypeName = parentEntity.GetTypeName()
		}
		if parentTypeName == "" && parentTable != nil {
			_, _, parentTypeName = core.GetQualifiedName(parentTable.Type)
		}
		parentVersion := parentEntity.GetTypeVersion()
		if parentVersion == 0 {
			parentVersion = 1
		}
		return map[string]any{
			shared.QueryKeyAnd: []any{
				map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "EntityTypeName", shared.QueryKeyValue: parentTypeName},
				map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "EntityTypeVersion", shared.QueryKeyValue: parentVersion},
				map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "EntityId", shared.QueryKeyValue: parentEntity.GetId()},
			},
		}, nil

	case dmodelcore.HasMany:
		//start hydrate_depth_crud_fixes
		fkField := relation.ForeignKey
		if fkField == "" && targetTable != nil && parentTable != nil {
			// 1. Inspect targetTable's BelongsTo relations back to parentTable
			for _, childRel := range targetTable.Relations {
				if childRel.RelType == dmodelcore.BelongsTo &&
					(childRel.TargetTypeName == parentTable.TypeName || childRel.RelatedToType == parentTable.Type) {
					for _, col := range targetTable.Columns {
						if col.IsFK && (strings.EqualFold(col.ColumnName, childRel.ForeignKey) || strings.EqualFold(col.FieldName, childRel.ForeignKey)) {
							fkField = col.FieldName
							break
						}
					}
					if fkField == "" && childRel.ForeignKey != "" {
						fkField = dmodelcore.ToPascalCase(childRel.ForeignKey)
					}
					break
				}
			}
			// 2. Metadata convention fallback: search targetTable columns by parent ID convention
			if fkField == "" {
				expectedCol := dmodelcore.ToSnakeCase(parentTable.TypeName + core.ID_ATTR_NAME)
				for _, col := range targetTable.Columns {
					if col.IsFK && (strings.EqualFold(col.ColumnName, expectedCol) || strings.EqualFold(col.FieldName, expectedCol)) {
						fkField = col.FieldName
						break
					}
				}
			}
		}
		if fkField == "" {
			return nil, core.AsErr(core.ErrSystem, fmt.Sprintf("could not resolve foreign key from %s to %s", targetTable.TableName, parentTable.TableName), nil)
		}
		return map[string]any{
			shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: fkField, shared.QueryKeyValue: parentEntity.GetId(),
		}, nil
		//end hydrate_depth_crud_fixes

	case dmodelcore.BelongsTo:
		var fkValue any
		if parentTable != nil {
			for _, col := range parentTable.Columns {
				if strings.EqualFold(col.ColumnName, relation.ForeignKey) || strings.EqualFold(col.FieldName, relation.ForeignKey) {
					if len(col.FieldIndex) > 0 {
						fkValue = val.FieldByIndex(col.FieldIndex).Interface()
					} else {
						fkField := val.FieldByName(col.FieldName)
						if fkField.IsValid() {
							fkValue = fkField.Interface()
						}
					}
					break
				}
			}
		}
		if fkValue == nil {
			return nil, core.AsErr(core.ErrSystem, fmt.Sprintf("could not resolve foreign key value for relation %s", relation.ForeignKey), nil)
		}

		var pkField string
		for _, col := range targetTable.Columns {
			if col.IsPK {
				pkField = col.FieldName
				break
			}
		}
		return map[string]any{
			shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: pkField, shared.QueryKeyValue: fkValue,
		}, nil

	case dmodelcore.ManyToMany:
		fks := strings.Split(relation.ForeignKey, ",")
		if len(fks) != 2 {
			return nil, core.AsErr(core.ErrSystem, fmt.Sprintf("invalid ManyToMany bridge key %q", relation.ForeignKey), nil)
		}
		var pkField string
		for _, col := range targetTable.Columns {
			if col.IsPK {
				pkField = col.FieldName
				break
			}
		}
		bridgeType := relation.JoinTable
		if parentTable != nil && parentTable.SchemaName != "" && !strings.Contains(bridgeType, ".") {
			bridgeType = parentTable.SchemaName + "." + bridgeType
		}
		return map[string]any{
			shared.QueryKeyOp:    string(shared.OpInSubquery),
			shared.QueryKeyField: pkField,
			shared.QueryKeySubquery: map[string]any{
				shared.QueryKeyRoot: "sq",
				"sq": map[string]any{
					shared.QueryKeyType:       bridgeType,
					shared.QueryKeyProjection: []string{strings.TrimSpace(fks[1])},
					shared.QueryKeyWhere: map[string]any{
						shared.QueryKeyOp:    string(shared.OpEq),
						shared.QueryKeyField: strings.TrimSpace(fks[0]),
						shared.QueryKeyValue: parentEntity.GetId(),
					},
				},
			},
		}, nil
	}

	return nil, nil
}

// resolveShorthand resolves a shorthand entity alias (e.g., 's', 'p', 'c', 'up')
// to its full entity type name using the module's EntitiesMap.
func (p *Pipeline) resolveShorthand(prefix string) string {
	clean := strings.TrimSpace(prefix)
	if clean == "" {
		return ""
	}

	// 1. Check active pipeline module's EntitiesMap
	if p != nil && p.Module != nil {
		if em := p.Module.GetEntitiesMap(); em != nil {
			for k, v := range em {
				if strings.EqualFold(k, clean) {
					return v
				}
			}
		}
	}

	// 2. Fallback: Check across all registered modules
	for _, obj := range core.GetRegisteredObjects(modules.NAMESPACE) {
		if mod, ok := obj.(modules.DomainModule); ok {
			if em := mod.GetEntitiesMap(); em != nil {
				for k, v := range em {
					if strings.EqualFold(k, clean) {
						return v
					}
				}
			}
		}
	}

	return clean
}

func (p *Pipeline) setPolymorphicLink(child any, parentTable *dmodelcore.Table, parentEntity core.EntityType) {
	if child == nil || parentEntity == nil {
		return
	}
	cv := reflect.ValueOf(child)
	if cv.Kind() == reflect.Pointer {
		cv = cv.Elem()
	}
	if !cv.IsValid() || cv.Kind() != reflect.Struct {
		return
	}
	var parentTypeName string
	if parentEntity.GetTypeName() != "" && strings.Contains(parentEntity.GetTypeName(), ".") {
		parentTypeName = parentEntity.GetTypeName()
	}
	if parentTypeName == "" && parentTable != nil {
		_, _, parentTypeName = core.GetQualifiedName(parentTable.Type)
	}
	parentVersion := parentEntity.GetTypeVersion()
	if parentVersion == 0 {
		parentVersion = 1
	}

	if setter, ok := child.(dmodelcore.PolymorphicSetter); ok {
		setter.SetPolymorphicLink(parentTypeName, parentVersion, parentEntity.GetId())
	} else {
		if f := cv.FieldByName("EntityTypeName"); f.IsValid() && f.CanSet() && f.Kind() == reflect.String {
			f.SetString(parentTypeName)
		}
		if f := cv.FieldByName("EntityTypeVersion"); f.IsValid() && f.CanSet() {
			f.SetUint(uint64(parentVersion))
		}
		if f := cv.FieldByName("EntityId"); f.IsValid() && f.CanSet() {
			f.SetUint(parentEntity.GetId())
		}
	}
	if f := cv.FieldByName("Tenant"); f.IsValid() && f.CanSet() && f.IsNil() {
		pv := reflect.ValueOf(parentEntity)
		if pv.Kind() == reflect.Pointer {
			pv = pv.Elem()
		}
		if pv.IsValid() && pv.Kind() == reflect.Struct {
			if pf := pv.FieldByName("Tenant"); pf.IsValid() && !pf.IsNil() {
				f.Set(pf)
			}
		}
	}
}

func hasExplicitActiveFilter(clauses []any, alias string, activeAttr string) bool {
	activeCol := dmodelcore.ToSnakeCase(activeAttr)
	for _, raw := range clauses {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if andList, isAnd := m[shared.QueryKeyAnd].([]any); isAnd {
			if hasExplicitActiveFilter(andList, alias, activeAttr) {
				return true
			}
		}
		if orList, isOr := m[shared.QueryKeyOr].([]any); isOr {
			if hasExplicitActiveFilter(orList, alias, activeAttr) {
				return true
			}
		}
		field, _ := m[shared.QueryKeyField].(string)
		cleanField := strings.TrimSpace(field)
		if strings.Contains(cleanField, ".") {
			parts := strings.SplitN(cleanField, ".", 2)
			if !strings.EqualFold(parts[0], alias) {
				continue
			}
			cleanField = parts[1]
		}
		if strings.EqualFold(cleanField, activeAttr) || strings.EqualFold(cleanField, activeCol) {
			return true
		}
	}
	return false
}

func (p *Pipeline) verifyPolymorphicTarget(ctx context.Context, q sqlQuerier, entity any, includeDeleted bool) core.Err {
	if entity == nil {
		return nil
	}
	v := reflect.ValueOf(entity)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return nil
	}
	var targetTypeName string
	var targetId uint64
	if f := v.FieldByName("EntityTypeName"); f.IsValid() && f.Kind() == reflect.String {
		targetTypeName = strings.TrimSpace(f.String())
	}
	if f := v.FieldByName("EntityId"); f.IsValid() && f.CanUint() {
		targetId = f.Uint()
	}
	if targetId == 0 && targetTypeName == "" {
		return nil
	}
	if targetId == 0 || targetTypeName == "" {
		return core.AsErr(dmodelcore.ErrInvalidInput, "polymorphic link requires both EntityTypeName and EntityId")
	}
	_, _, targetTable, cerr := modules.ResolveForName(targetTypeName)
	if cerr != nil || targetTable == nil {
		return core.AsErr(ErrUnknownEntity, fmt.Sprintf("invalid polymorphic target entity type %q", targetTypeName))
	}
	if found, err := p.fetchByIDWithQuerier(ctx, q, nil, nil, nil, targetTable, strconv.FormatUint(targetId, 10), includeDeleted); err != nil || found == nil {
		return core.AsErr(ErrEntityNotFound, fmt.Sprintf("polymorphic parent %s #%d not found in tenant", targetTypeName, targetId), err)
	}
	return nil
}

func (p *Pipeline) syncPolymorphicParentLink(ctx context.Context, dbctx *persistence.DBContext, tx *sql.Tx, polyParent any, childTable *dmodelcore.Table, childEntity core.EntityType) core.Err {
	if polyParent == nil || childTable == nil || childEntity == nil || childEntity.GetId() == 0 {
		return nil
	}
	p.setPolymorphicLink(polyParent, childTable, childEntity)
	poly, ok1 := polyParent.(dmodelcore.Polymorphic)
	polyEnt, ok2 := polyParent.(core.EntityType)
	if !ok1 || !ok2 || polyEnt.GetId() == 0 {
		return nil
	}
	_, polyTable := p.resolveEntitySchemaAndTable(ctx, nil, polyParent)
	if polyTable == nil {
		return nil
	}
	pkCol, hasPK := p.getPKColumn(polyTable)
	if !hasPK {
		return nil
	}
	d := dbctx.Dialect
	typeCol := d.QuoteIdentifier("entity_type_name")
	verCol := d.QuoteIdentifier("entity_type_version")
	idCol := d.QuoteIdentifier("entity_id")
	sets := []string{
		fmt.Sprintf("%s = %s", typeCol, d.Placeholder(1)),
		fmt.Sprintf("%s = %s", verCol, d.Placeholder(2)),
		fmt.Sprintf("%s = %s", idCol, d.Placeholder(3)),
	}
	args := []any{poly.GetEntityTypeName(), poly.GetEntityTypeVersion(), poly.GetEntityId(), polyEnt.GetId(), poly.GetEntityId()}
	where := fmt.Sprintf("%s = %s AND (%s IS NULL OR %s <> %s)",
		d.QuoteIdentifier(pkCol.ColumnName), d.Placeholder(4),
		idCol, idCol, d.Placeholder(5),
	)
	if polyTable.IsTenanted() {
		if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
			where += fmt.Sprintf(" AND %s = %s", d.QuoteIdentifier(dmodelcore.GetTenantColName()), d.Placeholder(len(args)+1))
			args = append(args, tenant.GetId())
		}
	}
	if _, err := tx.ExecContext(ctx, d.BuildUpdate(polyTable.FullTableName(), sets, where), args...); err != nil {
		return core.AsErr(ErrExecutionFail, err)
	}
	return nil
}

func (p *Pipeline) syncOneToOnePolymorphicTarget(ctx context.Context, dbctx *persistence.DBContext, tx *sql.Tx, polyTable *dmodelcore.Table, polyEntity any) core.Err {
	poly, ok1 := polyEntity.(dmodelcore.Polymorphic)
	thisEnt, ok2 := polyEntity.(core.EntityType)
	if !ok1 || !ok2 || polyTable == nil || thisEnt.GetId() == 0 || poly.GetEntityId() == 0 || strings.TrimSpace(poly.GetEntityTypeName()) == "" {
		return nil
	}
	_, _, targetTable, cerr := modules.ResolveForName(poly.GetEntityTypeName())
	if cerr != nil || targetTable == nil {
		return nil
	}
	pkCol, hasPK := p.getPKColumn(targetTable)
	if !hasPK {
		return nil
	}
	d := dbctx.Dialect
	for _, rel := range targetTable.Relations {
		if !isOneToOneRelation(targetTable, rel) || rel.RelatedToType != polyTable.Type {
			continue
		}
		fkCol := d.QuoteIdentifier(rel.ForeignKey)
		sets := []string{fmt.Sprintf("%s = %s", fkCol, d.Placeholder(1))}
		args := []any{thisEnt.GetId(), poly.GetEntityId(), thisEnt.GetId()}
		where := fmt.Sprintf("%s = %s AND (%s IS NULL OR %s <> %s)",
			d.QuoteIdentifier(pkCol.ColumnName), d.Placeholder(2),
			fkCol, fkCol, d.Placeholder(3),
		)
		if targetTable.IsTenanted() {
			if tenant, tok := core.GetValue(ctx, coremodel.TenantKey); tok && tenant.GetId() > 0 {
				where += fmt.Sprintf(" AND %s = %s", d.QuoteIdentifier(dmodelcore.GetTenantColName()), d.Placeholder(len(args)+1))
				args = append(args, tenant.GetId())
			}
		}
		if _, err := tx.ExecContext(ctx, d.BuildUpdate(targetTable.FullTableName(), sets, where), args...); err != nil {
			return core.AsErr(ErrExecutionFail, err)
		}
	}
	return nil
}

func (p *Pipeline) softDeleteManyToManyBridge(
	ctx context.Context,
	dbctx *persistence.DBContext,
	tx *sql.Tx,
	parentTable *dmodelcore.Table,
	parentEntity core.EntityType,
	rel dmodelcore.Relation,
	targetId uint64,
) core.Err {
	fks := strings.Split(rel.ForeignKey, ",")
	var parentFK, targetFK string
	if len(fks) == 2 {
		parentFK, targetFK = strings.TrimSpace(fks[0]), strings.TrimSpace(fks[1])
	} else {
		parentFK = dmodelcore.ToSnakeCase(parentTable.TypeName + core.ID_ATTR_NAME)
		targetFK = dmodelcore.ToSnakeCase(rel.TargetTypeName + core.ID_ATTR_NAME)
	}
	bridgeTable := dmodelcore.FullTableName(parentTable.SchemaName, dmodelcore.ToSnakeCase(rel.JoinTable))
	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	actor, aok := core.GetUserId(ctx)
	if !aok || strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	now := time.Now().UTC()

	activeCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME))
	deactCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.DEACTIVATED_ON_ATTR_NAME))
	updAtCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_AT_ATTR_NAME))
	updByCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME))
	verCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.VERSION_ATTR_NAME))

	sets := []string{
		fmt.Sprintf("%s = %s", activeCol, dbctx.Dialect.Placeholder(1)),
		fmt.Sprintf("%s = %s", deactCol, dbctx.Dialect.Placeholder(2)),
		fmt.Sprintf("%s = %s", updAtCol, dbctx.Dialect.Placeholder(3)),
		fmt.Sprintf("%s = %s", updByCol, dbctx.Dialect.Placeholder(4)),
		fmt.Sprintf("%s = %s + 1", verCol, verCol),
	}
	args := []any{false, now, now, actor, parentEntity.GetId(), targetId}
	whereClause := fmt.Sprintf("%s = %s AND %s = %s AND %s = true",
		dbctx.Dialect.QuoteIdentifier(parentFK), dbctx.Dialect.Placeholder(5),
		dbctx.Dialect.QuoteIdentifier(targetFK), dbctx.Dialect.Placeholder(6),
		activeCol,
	)
	if tok && tenant.GetId() > 0 {
		whereClause += fmt.Sprintf(" AND %s = %s",
			dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName()),
			dbctx.Dialect.Placeholder(7),
		)
		args = append(args, tenant.GetId())
	}
	query := dbctx.Dialect.BuildUpdate(bridgeTable, sets, whereClause)
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return core.AsErr(ErrExecutionFail, err)
	}
	return nil
}

// cascadeSoftDeleteChildren recursively cascades soft-deletes from parentEntity to:
//  1. All HasMany child tables that implement IsDeletable (no bridge table exists for HasMany).
//  2. All Polymorphic (LinkedTo) child tables across all registered schemas (e.g. Attachment, ServiceRequest).
//
// Historical records and ManyToMany bridge associations are preserved without alteration.
func (p *Pipeline) cascadeSoftDeleteChildren(
	ctx context.Context,
	dbctx *persistence.DBContext,
	tx *sql.Tx,
	parentTable *dmodelcore.Table,
	parentEntity any,
	visited map[string]bool,
) core.Err {
	ent, ok := parentEntity.(core.EntityType)
	if !ok || ent.GetId() == 0 || parentTable == nil {
		return nil
	}
	visitKey := fmt.Sprintf("%s:%d", parentTable.FullTableName(), ent.GetId())
	if visited[visitKey] {
		return nil
	}
	visited[visitKey] = true

	// 1. Cascade to HasMany children (direct foreign key on child table)
	for _, rel := range parentTable.Relations {
		if rel.RelType != dmodelcore.HasMany {
			continue
		}
		var childTable *dmodelcore.Table
		var childSchema *dmodelcore.Schema
		for _, s := range dmodelcore.GetSchemas() {
			if t := s.GetTableForType(ctx, rel.RelatedToType); t != nil {
				childTable = t
				childSchema = s
				break
			}
		}
		if childTable == nil {
			if _, s, t, cerr := modules.ResolveForName(rel.TargetSchema + "." + rel.TargetTypeName); cerr == nil && t != nil {
				childTable = t
				childSchema = s
			}
		}
		if childTable == nil || !isTableDeletable(childTable) {
			continue
		}
		fkCol := dmodelcore.ToSnakeCase(rel.ForeignKey)
		if fkCol == "" {
			for _, childRel := range childTable.Relations {
				if childRel.RelType == dmodelcore.BelongsTo &&
					(childRel.TargetTypeName == parentTable.TypeName || childRel.RelatedToType == parentTable.Type) &&
					childRel.ForeignKey != "" {
					fkCol = dmodelcore.ToSnakeCase(childRel.ForeignKey)
					break
				}
			}
		}
		if fkCol == "" {
			fkCol = dmodelcore.ToSnakeCase(parentTable.TypeName + core.ID_ATTR_NAME)
		}
		if err := p.softDeleteChildRows(ctx, dbctx, tx, childTable, childSchema, []string{fkCol}, []any{ent.GetId()}, visited); err != nil {
			return err
		}
	}

	// 2. Cascade to all Polymorphic (LinkedTo) tables across all registered schemas (Attachment, ServiceRequest, etc.)
	var parentTypeName string
	if ent.GetTypeName() != "" && strings.Contains(ent.GetTypeName(), ".") {
		parentTypeName = ent.GetTypeName()
	}
	if parentTypeName == "" {
		_, _, parentTypeName = core.GetQualifiedName(parentTable.Type)
	}
	parentVersion := ent.GetTypeVersion()
	if parentVersion == 0 {
		parentVersion = 1
	}
	polyWhereCols := []string{
		dmodelcore.ToSnakeCase("EntityTypeName"),
		dmodelcore.ToSnakeCase("EntityTypeVersion"),
		dmodelcore.ToSnakeCase("EntityId"),
	}
	polyWhereArgs := []any{parentTypeName, parentVersion, ent.GetId()}

	seenPolyTables := make(map[string]bool)
	for _, s := range dmodelcore.GetSchemas() {
		for _, tbl := range s.GetTables() {
			if tbl == nil || (!tbl.IsPolymorphic() && !dmodelcore.IsPolymorphic(tbl.Type)) {
				continue
			}
			if !isTableDeletable(tbl) || seenPolyTables[tbl.FullTableName()] {
				continue
			}
			seenPolyTables[tbl.FullTableName()] = true
			if err := p.softDeleteChildRows(ctx, dbctx, tx, tbl, s, polyWhereCols, polyWhereArgs, visited); err != nil {
				return err
			}
		}
	}
	return nil
}

func isTableDeletable(tbl *dmodelcore.Table) bool {
	if tbl == nil || tbl.Type == nil {
		return false
	}
	_, ok := reflect.New(tbl.Type).Interface().(dmodelcore.IsDeletable)
	return ok
}

func (p *Pipeline) softDeleteChildRows(
	ctx context.Context,
	dbctx *persistence.DBContext,
	tx *sql.Tx,
	childTable *dmodelcore.Table,
	childSchema *dmodelcore.Schema,
	whereCols []string,
	whereArgs []any,
	visited map[string]bool,
) core.Err {
	pkCol, ok := p.getPKColumn(childTable)
	if !ok {
		return nil
	}
	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	activeColName := dmodelcore.ToSnakeCase(core.ACTIVE_ATTR_NAME)

	selectWhereCols := append([]string{}, whereCols...)
	selectWhereCols = append(selectWhereCols, activeColName)
	selectArgs := append([]any{}, whereArgs...)
	selectArgs = append(selectArgs, true)
	if childTable.IsTenanted() && tok && tenant.GetId() > 0 {
		selectWhereCols = append(selectWhereCols, dmodelcore.GetTenantColName())
		selectArgs = append(selectArgs, tenant.GetId())
	}

	selectQuery := dbctx.Dialect.BuildSelectByFields(childTable.FullTableName(), selectWhereCols, []string{pkCol.ColumnName})
	rows, qerr := tx.QueryContext(ctx, selectQuery, selectArgs...)
	if qerr != nil {
		return core.AsErr(ErrExecutionFail, qerr)
	}
	var childIDs []uint64
	for rows.Next() {
		var cid uint64
		if err := rows.Scan(&cid); err == nil && cid > 0 {
			childIDs = append(childIDs, cid)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return core.AsErr(ErrExecutionFail, err)
	}
	rows.Close()

	if len(childIDs) == 0 {
		return nil
	}

	actor, aok := core.GetUserId(ctx)
	if !aok || strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	now := time.Now().UTC()

	activeCol := dbctx.Dialect.QuoteIdentifier(activeColName)
	deactCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.DEACTIVATED_ON_ATTR_NAME))
	updAtCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_AT_ATTR_NAME))
	updByCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.LAST_UPDATED_BY_ATTR_NAME))
	verCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase(core.VERSION_ATTR_NAME))

	sets := []string{
		fmt.Sprintf("%s = %s", activeCol, dbctx.Dialect.Placeholder(1)),
		fmt.Sprintf("%s = %s", deactCol, dbctx.Dialect.Placeholder(2)),
		fmt.Sprintf("%s = %s", updAtCol, dbctx.Dialect.Placeholder(3)),
		fmt.Sprintf("%s = %s", updByCol, dbctx.Dialect.Placeholder(4)),
		fmt.Sprintf("%s = %s + 1", verCol, verCol),
	}
	updateArgs := []any{false, now, now, actor}
	var whereParts []string
	argIdx := 5
	for i, col := range selectWhereCols {
		if col == activeColName {
			whereParts = append(whereParts, fmt.Sprintf("%s = true", activeCol))
			continue
		}
		whereParts = append(whereParts, fmt.Sprintf("%s = %s", dbctx.Dialect.QuoteIdentifier(col), dbctx.Dialect.Placeholder(argIdx)))
		updateArgs = append(updateArgs, selectArgs[i])
		argIdx++
	}
	whereClause := strings.Join(whereParts, " AND ")
	updateQuery := dbctx.Dialect.BuildUpdate(childTable.FullTableName(), sets, whereClause)
	op := persistence.SQLOperation{
		TableName: childTable.FullTableName(),
		Query:     updateQuery,
		Args:      updateArgs,
	}
	if err := dbctx.Dialect.ExecuteOperation(ctx, tx, op, childSchema); err != nil {
		return core.AsErr(ErrExecutionFail, err)
	}

	for _, cid := range childIDs {
		childInstance := reflect.New(childTable.Type).Interface()
		if setter, ok := childInstance.(interface{ SetId(uint64) }); ok {
			setter.SetId(cid)
		} else {
			cv := reflect.ValueOf(childInstance).Elem()
			if pkf := cv.FieldByIndex(pkCol.FieldIndex); pkf.IsValid() && pkf.CanSet() {
				pkf.SetUint(cid)
			}
		}
		if err := p.cascadeSoftDeleteChildren(ctx, dbctx, tx, childTable, childInstance, visited); err != nil {
			return err
		}
	}
	return nil
}
