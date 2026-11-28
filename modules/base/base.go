// File: modules/base/base.go
package modbase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/logging"
	"valluvapp/modules"
	"valluvapp/shared"
)

// Segment represents a parsed path node with its entity mapping and selector (ID).
type Segment = shared.Segment

type Pipeline struct {
	Module       modules.DomainModule
	Interceptors []Interceptor
}

// Interceptor provides hooks to customize or inspect pipeline milestones.
type Interceptor = shared.Interceptor

// BaseInterceptor provides empty default implementations for Interceptor.
type BaseInterceptor = shared.BaseInterceptor

func Process(ctx context.Context, m modules.DomainModule, req *modules.Request) *modules.Response {
	var mnemonic string
	if cfg, ok := core.GetTenantConfig(ctx); ok {
		mnemonic = cfg.Mnemonic
	} else if t, ok := core.GetValue(ctx, coremodel.TenantKey); ok {
		mnemonic = t.Mnemonic
	}
	p := Pipeline{
		Module:       m,
		Interceptors: BuildInterceptorChain(ctx, mnemonic, m.GetSchema()),
	}
	ctx, resp := p.verifyContext(ctx, req)
	if resp != nil {
		return resp
	}
	resp = p.Execute(ctx, req)
	if logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
		logger.Debug(common.MODULE_NAME, "message.2", ctx, "result =>", resp)
	}
	return resp
}

// Execute processes the request through parsing, payload binding, and CRUD dispatch.
func (p *Pipeline) Execute(ctx context.Context, req *modules.Request) (resp *modules.Response) {
	start := time.Now().UTC()
	var bytesIn int64
	operation := ""
	cleanPath := ""
	if req != nil {
		bytesIn = int64(len(req.Body))
		operation = strings.ToUpper(strings.TrimSpace(req.Method))
		cleanPath = strings.Trim(req.Path, "/")
	}
	targetName := ""
	if strings.HasPrefix(cleanPath, "library") {
		operation = "LIBRARY"
		targetName = "library"
	}
	defer func() {
		if resp == nil || req == nil {
			return
		}
		lowerPath := strings.ToLower(cleanPath)
		if strings.EqualFold(targetName, "UsageLedger") ||
			lowerPath == "ul" || strings.HasPrefix(lowerPath, "ul/") ||
			lowerPath == "usageledger" || strings.HasPrefix(lowerPath, "usageledger/") {
			return
		}
		modName := ""
		if p.Module != nil {
			modName = p.Module.GetModuleInfo().Name
		}
		var targetPtr *string
		if targetName != "" {
			tCopy := targetName
			targetPtr = &tCopy
		}
		bytesOut := measureResponseBytes(resp)
		occurredTill := time.Now().UTC()
		elapsedUs := occurredTill.Sub(start).Microseconds()
		statusCode := http.StatusOK
		if resp.Error != nil {
			if ce, ok := resp.Error.(core.Err); ok {
				statusCode = core.ResolveHttpStatus(ce.Code())
			} else {
				statusCode = http.StatusInternalServerError
			}
		}
		RecordUsage(ctx, &coremodel.UsageLedger{
			OccurredAt:   start,
			OccurredTill: occurredTill,
			Category:     UsageCategoryAPI,
			ModuleName:   modName,
			Operation:    operation,
			TargetName:   targetPtr,
			StatusCode:   statusCode,
			Success:      resp.Error == nil,
			DurationUs:   elapsedUs,
			BytesIn:      &bytesIn,
			BytesOut:     &bytesOut,
		})
	}()

	cfg, hasCfg := core.GetTenantConfig(ctx)
	if !hasCfg {
		cerr := core.AsErr(core.ErrSystem, "tenant configuration missing from context")
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	for _, ic := range p.Interceptors {
		if cerr := ic.BeforeParse(ctx, req); cerr != nil {
			return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
		}
	}
	ctx = core.WithIncludeDeleted(ctx, req.IncludeDeleted)
	if strings.HasPrefix(cleanPath, "library") {
		// Route directly to the search handler, bypassing parsePath and traverseParents
		resp := p.doSearch(ctx, req)
		var execErr core.Err
		if resp.Error != nil {
			if ce, ok := resp.Error.(core.Err); ok {
				execErr = ce
			} else {
				execErr = core.AsErr(core.ErrSystem, resp.Error)
			}
		}
		for _, ic := range p.Interceptors {
			ic.AfterExecute(ctx, req, nil, resp.Payload, execErr)
		}
		return resp
	}
	segments, cerr := p.parsePath(req.Path, int(cfg.PathTraversalMaxDepth))
	if cerr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	for _, ic := range p.Interceptors {
		if cerr = ic.AfterParse(ctx, req, segments); cerr != nil {
			return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
		}
	}
	// The depth guard runs BEFORE traversal, not inside executeCRUDChain as it used to. Every
	// parent segment costs its own round trip, so an over-deep path has to be refused before
	// any of them are spent. The reported depth is len(segments)*2 - the same value the guard
	// compares - rather than the segment count, which made the message contradict the limit.
	if len(segments)*2 > int(cfg.PathTraversalMaxDepth) {
		cerr = core.AsErr(ErrPathTooDeep, fmt.Sprintf("MaxDepth: %d, CurrentDepth: %d",
			cfg.PathTraversalMaxDepth, len(segments)*2))
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	leaf := segments[len(segments)-1]
	if leaf.Table != nil {
		targetName = leaf.Table.TypeName
	}
	var payloadInstance any
	var rawJSON any
	switch req.Method {
	case http.MethodPost:
		trimmed := bytes.TrimSpace(req.Body)
		if len(trimmed) > 0 && leaf.Table != nil {
			if err := json.Unmarshal(trimmed, &rawJSON); err != nil {
				cerr := core.AsErr(ErrPayloadDecodeFail, err)
				return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
			}

			normalizeDateFields(p.Module.GetSchema(), leaf.Table, rawJSON)
			marshaledPayload, _ := json.Marshal(rawJSON)

			if trimmed[0] == '[' {
				sliceType := reflect.SliceOf(reflect.PointerTo(leaf.Table.Type))
				slicePtr := reflect.New(sliceType)
				if unmarshalErr := json.Unmarshal(marshaledPayload, slicePtr.Interface()); unmarshalErr == nil {
					payloadInstance = slicePtr.Elem().Interface()
				} else {
					cerr = core.AsErr(ErrPayloadDecodeFail, unmarshalErr)
					return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
				}
			} else {
				ptr := reflect.New(leaf.Table.Type)
				if unmarshalErr := json.Unmarshal(marshaledPayload, ptr.Interface()); unmarshalErr == nil {
					payloadInstance = ptr.Interface()
				} else {
					cerr = core.AsErr(ErrPayloadDecodeFail, unmarshalErr)
					return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
				}
			}

			if rawJSON != nil && payloadInstance != nil {
				presenceStore := make(map[uintptr]*entityPresence)
				p.buildPresenceRegistry(p.Module.GetSchema(), leaf.Table, payloadInstance, rawJSON, presenceStore)
				ctx = core.WithValue(ctx, presenceRegistryKey, presenceStore)
			}
		}
		// If URI leaf selector specifies an ID, bind it to single payload entity
		if strings.TrimSpace(leaf.Selector) != "" && payloadInstance != nil {
			if selID, parseErr := strconv.ParseUint(leaf.Selector, 10, 64); parseErr == nil && selID > 0 {
				if ent, ok := payloadInstance.(core.EntityType); ok {
					if ent.GetId() == 0 {
						if pkCol, hasPK := p.getPKColumn(leaf.Table); hasPK {
							v := reflect.ValueOf(payloadInstance).Elem()
							pkField := v.FieldByIndex(pkCol.FieldIndex)
							if pkField.IsValid() && pkField.CanSet() {
								pkField.SetUint(selID)
							}
						}
					} else if ent.GetId() != selID {
						cerr = core.AsErr(ErrInvalidPath, fmt.Sprintf("payload ID (%d) does not match path selector (%d)", ent.GetId(), selID))
						return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
					}
					if ep := p.getPresence(ctx, payloadInstance); ep != nil {
						ep.fields["id"] = selID
					}
				}
			}
		}
		if payloadInstance != nil {
			if cerr := p.initializeNewEntities(ctx, payloadInstance, nil); cerr != nil {
				return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
			}
		}
	case http.MethodGet, http.MethodDelete:
		// do nothing. control will pass through
	default:
		cerr = core.AsErr(ErrMethodNotSupported, fmt.Sprintf("Method %s not allowed", req.Method))
		return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
	}
	// Parents are resolved ONCE, here, for every method, and handed to executeCRUDChain. This
	// call and the identical one executeCRUDChain used to make meant every parent segment of a
	// mutating request was queried twice per call.
	entities, parentTable, tcerr := p.traverseParents(ctx, segments, req.IncludeDeleted)
	if tcerr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(tcerr.Code()), tcerr)
	}
	if payloadInstance != nil && req.Method == http.MethodPost {
		// ctxMap keys use exactly one convention, "TypeName_TypeName" for ancestors
		// registered here (matching how injectContextMap self-registers descendants under
		// their own type), consistent with the single "FieldName_TypeName" format
		// injectContextMap uses throughout. This is what lets a field like
		// WithTenant.Tenant (*Tenant, named "Tenant") or Dependent.Subscriber
		// (*Subscriber, named "Subscriber") find the right ancestor, while never matching
		// a same-typed but differently-named field it wasn't meant for.
		ctxMap := make(map[any]any)
		if tenant, ok := core.GetValue(ctx, coremodel.TenantKey); ok {
			ctxMap[fmt.Sprintf("%s_%s", coremodel.TENANT_TYPE.Name(), coremodel.TENANT_TYPE.Name())] = tenant
		} else if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic != "" {
			if t, found, _ := core.GetItemForName[coremodel.Tenant](core.PrefixString("vatenant", cfg.Mnemonic)); found && t != nil {
				ctxMap[fmt.Sprintf("%s_%s", coremodel.TENANT_TYPE.Name(), coremodel.TENANT_TYPE.Name())] = *t
			}
		}
		for _, ent := range entities {
			if ent == nil {
				continue
			}
			if typ := core.GetUnderlyingType(ent); typ != nil {
				ctxMap[fmt.Sprintf("%s_%s", typ.Name(), typ.Name())] = ent
			}
		}
		p.injectContextMap(payloadInstance, ctxMap, nil)

		if len(entities) > 0 && parentTable != nil {
			leaf := segments[len(segments)-1]
			if leaf.Table != nil {
				targetName = leaf.Table.TypeName
			}
			if leaf.Relation != nil && leaf.Relation.RelType == dmodelcore.LinkedTo {
				parentEntity := entities[len(entities)-1]
				val := reflect.ValueOf(payloadInstance)
				if val.Kind() == reflect.Slice {
					for i := 0; i < val.Len(); i++ {
						item := val.Index(i)
						if item.Kind() == reflect.Pointer && !item.IsNil() {
							p.setPolymorphicLink(item.Interface(), parentTable, parentEntity)
						} else if item.CanAddr() {
							p.setPolymorphicLink(item.Addr().Interface(), parentTable, parentEntity)
						}
					}
				} else {
					p.setPolymorphicLink(payloadInstance, parentTable, parentEntity)
				}
			}
		}
	}
	var preHookBytes []byte
	if payloadInstance != nil && req.Method == http.MethodPost {
		preHookBytes, _ = json.Marshal(payloadInstance)
	}
	for _, ic := range p.Interceptors {
		if cerr = ic.BeforeExecute(ctx, req, segments, payloadInstance); cerr != nil {
			return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
		}
	}
	if payloadInstance != nil && req.Method == http.MethodPost {
		if postHookBytes, err := json.Marshal(payloadInstance); err == nil && !bytes.Equal(preHookBytes, postHookBytes) {
			ctx = p.syncHookMutationsToPresence(ctx, leaf.Table, payloadInstance, rawJSON, preHookBytes, postHookBytes)
			if cerr := p.initializeNewEntities(ctx, payloadInstance, nil); cerr != nil {
				return modules.CreateResponse(core.ResolveHttpStatus(cerr.Code()), cerr)
			}
		}
	}
	result, status, execErr := p.executeCRUDChain(ctx, req, segments, entities, parentTable, payloadInstance)
	for _, ic := range p.Interceptors {
		ic.AfterExecute(ctx, req, segments, result, execErr)
	}
	if execErr != nil {
		return modules.CreateResponse(core.ResolveHttpStatus(execErr.Code()), execErr)
	}
	return modules.CreateResponse(status, result)
}

// PresentableModel defines a model that can provide its own UI metadata.
type PresentableModel interface {
	GetUIMetadata() interface{}
}

func GetModule(entityName string) modules.DomainModule {
	for _, m := range core.GetRegisteredObjects(modules.NAMESPACE) {
		module, ok := m.(modules.DomainModule)
		if ok {
			for _, v := range module.GetEntitiesMap() {
				if strings.EqualFold(v, entityName) {
					return module
				}
			}
		}
	}
	return nil
}

// normalizeDateFields uses the already-discovered schema table metadata to identify
// temporal columns (Date/DateTime/Timestamp) and appends "T00:00:00Z" only when incoming
// values for those fields are DateOnly strings ("YYYY-MM-DD").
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
