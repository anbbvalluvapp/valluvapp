package modules

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/shared"
)

const (
	MODULE_NAME = "modules"
	NAMESPACE   = "atmodule"
)

type Header = shared.Header

var AsHeader = shared.AsHeader

type Request = shared.Request
type Response = shared.Response
type PagedResult = shared.PagedResult

var NewPagedResult = shared.NewPagedResult
var CreateResponse = shared.CreateResponse

// PathConfig declaratively defines an endpoint action exposed by a domain module,
// specifying whether it requires an extended execution timeout SLA (LongRunning).
type PathConfig struct {
	Path        string `json:"path"`
	LongRunning bool   `json:"long_running"`
	Description string `json:"description,omitempty"`
}

type ModuleInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

type DomainModule interface {
	GetModuleInfo() ModuleInfo
	GetDescription() string
	GetEntitiesMap() map[string]string
	GetSchema() *dmodelcore.Schema
	GetEntityDefinition(entityName string) *dmodelcore.Table
	ResolveEntityTable(token string) *dmodelcore.Table
	GetPathConfigs() []PathConfig
	GetLongRunningPaths() []string

	Execute(ctx context.Context, req *Request) *Response
	GetEntity(ctx context.Context, path string) *Response

	//IsThe path pertaining to deal with tenant itself?
	// impl note: only coremodule should return true for some path
	// all other modules should default to false which is the default
	// return in BaseModule.IsTenant
	IsTenant(path string) bool
}

// --- Domain Module Contracts ---

type BaseModule struct {
	Description string
	EntitiesMap map[string]string
	Schema      *dmodelcore.Schema
	ModuleInfo  ModuleInfo
	PathConfigs []PathConfig
}

func (b *BaseModule) IsTenant(path string) bool {
	return false
}

func (b *BaseModule) GetPathConfigs() []PathConfig {
	return b.PathConfigs
}

func (b *BaseModule) GetLongRunningPaths() []string {
	var lr []string
	for _, pc := range b.PathConfigs {
		if pc.LongRunning && pc.Path != "" {
			lr = append(lr, pc.Path)
		}
	}
	return lr
}

func (b *BaseModule) GetModuleInfo() ModuleInfo {
	return b.ModuleInfo
}

func (b *BaseModule) GetDescription() string {
	return b.Description
}

func (b *BaseModule) GetSchema() *dmodelcore.Schema {
	return b.Schema
}

func (b *BaseModule) GetEntitiesMap() map[string]string {
	return b.EntitiesMap
}

func (b *BaseModule) GetEntityDefinition(entityName string) *dmodelcore.Table {
	// Guard against modules with nil schemas during ResolveForName scans.
	s := b.GetSchema()
	if s == nil {
		return nil
	}
	t, _ := s.GetTableForName(entityName)
	return t
}

// ResolveEntityTable resolves a path segment, shorthand alias, plural form, or qualified entity name
// against EntitiesMap and Schema, returning the matching Table metadata or nil.
func (b *BaseModule) ResolveEntityTable(token string) *dmodelcore.Table {
	norm := strings.ToLower(strings.TrimSpace(token))
	if idx := strings.LastIndex(norm, "."); idx >= 0 {
		norm = norm[idx+1:]
	}
	if norm == "" {
		return nil
	}
	compact := strings.ReplaceAll(norm, "_", "")

	lookupAlias := func(key string) string {
		if len(b.EntitiesMap) == 0 || key == "" {
			return ""
		}
		if mapped, ok := b.EntitiesMap[key]; ok && mapped != "" {
			return mapped
		}
		for k, mapped := range b.EntitiesMap {
			if strings.ReplaceAll(strings.ToLower(k), "_", "") == key {
				return mapped
			}
		}
		return ""
	}

	if mapped := lookupAlias(norm); mapped != "" {
		if t := b.GetEntityDefinition(mapped); t != nil {
			return t
		}
	}
	if compact != norm {
		if mapped := lookupAlias(compact); mapped != "" {
			if t := b.GetEntityDefinition(mapped); t != nil {
				return t
			}
		}
	}
	if strings.HasSuffix(compact, "s") && len(compact) > 1 {
		singular := strings.TrimSuffix(compact, "s")
		if mapped := lookupAlias(singular); mapped != "" {
			if t := b.GetEntityDefinition(mapped); t != nil {
				return t
			}
		}
	}

	if t := b.GetEntityDefinition(norm); t != nil {
		return t
	}
	if compact != norm {
		if t := b.GetEntityDefinition(compact); t != nil {
			return t
		}
	}
	if strings.HasSuffix(compact, "s") && len(compact) > 1 {
		if t := b.GetEntityDefinition(strings.TrimSuffix(compact, "s")); t != nil {
			return t
		}
	}
	return nil
}

func (b *BaseModule) GetEntity(ctx context.Context, path string) *Response {
	return CreateResponse(http.StatusInternalServerError,
		core.AsErr(common.ErrMethodNotSupported, fmt.Sprintf("%s.GetEntity not implemented", b.GetModuleInfo().Name)))
}

func (b *BaseModule) Execute(ctx context.Context, req Request) *Response {
	return CreateResponse(http.StatusInternalServerError,
		core.AsErr(common.ErrMethodNotSupported, fmt.Sprintf("%s.Execute not implemented", b.GetModuleInfo().Name)))
}

func RegisterModule(module DomainModule) {
	core.RegisterItem(asModuleName(module.GetModuleInfo().Name), module)
	if module.GetModuleInfo().Name == "core" {
		coreModule = module
	}
}

func GetModule(name string) (module DomainModule, cerr core.Err) {
	val, found, cerr := core.GetItemForName[DomainModule](asModuleName(name))
	if !found {
		return nil, core.AsErr(core.ErrNotFound, name)
	}
	if cerr != nil {
		return nil, cerr
	}
	return *val, nil
}

func DeregisterModule(name string) {
	core.DeregisterItem(asModuleName(name))
}

// Extract processes data (a single instance, pointer, slice, or array) and returns
// a slice of pointers []*T, the record count, and a core.Err.
func Extract[T any](data any) ([]*T, int, core.Err) {
	if data == nil {
		return nil, 0, nil
	}

	// Unwrap PagedResult containers
	if pr, ok := data.(*PagedResult); ok {
		data = pr.Records
		if data == nil {
			return nil, 0, nil
		}
	} else if pr, ok := data.(PagedResult); ok {
		data = pr.Records
		if data == nil {
			return nil, 0, nil
		}
	} else {
		val := reflect.ValueOf(data)
		for val.Kind() == reflect.Pointer || val.Kind() == reflect.Interface {
			if val.IsNil() {
				return nil, 0, nil
			}
			val = val.Elem()
		}
		if val.Kind() == reflect.Struct {
			if rf := val.FieldByName("Records"); rf.IsValid() && rf.CanInterface() {
				data = rf.Interface()
				if data == nil {
					return nil, 0, nil
				}
			}
		}
	}
	if data == nil {
		return nil, 0, nil
	}

	// 1. Direct type assertion for single instance (*T or T)
	if v, ok := data.(*T); ok {
		return []*T{v}, 1, nil
	}
	if v, ok := data.(T); ok {
		return []*T{&v}, 1, nil
	}

	// 2. Unwrap pointers/interfaces to inspect underlying slices or arrays
	val := reflect.ValueOf(data)
	for val.Kind() == reflect.Pointer || val.Kind() == reflect.Interface {
		if val.IsNil() {
			return nil, 0, nil
		}
		val = val.Elem()
	}

	// 3. Process slices or arrays (e.g., []*T, []T, []any)
	if val.Kind() == reflect.Slice || val.Kind() == reflect.Array {
		var results []*T
		for i := 0; i < val.Len(); i++ {
			item := val.Index(i)
			if !item.IsValid() {
				continue
			}

			// Unbox interface/pointer slice elements if needed
			if item.Kind() == reflect.Interface || item.Kind() == reflect.Pointer {
				if item.IsNil() {
					continue
				}
				// Check interface contents before resolving Elem
				if v, ok := item.Interface().(*T); ok {
					results = append(results, v)
					continue
				}
				if v, ok := item.Interface().(T); ok {
					results = append(results, &v)
					continue
				}
				item = item.Elem()
			}

			if item.CanInterface() {
				if v, ok := item.Interface().(*T); ok {
					results = append(results, v)
				} else if v, ok := item.Interface().(T); ok {
					results = append(results, &v)
				}
			}
		}
		return results, len(results), nil
	}

	return nil, 0, nil
}

func InitializeContextForTenant(ctx context.Context, mnemonic string, asOf time.Time) (context.Context, core.Err) {
	mnemonic = strings.ToLower(strings.TrimSpace(mnemonic))
	if mnemonic == "" || strings.HasPrefix(mnemonic, "sys") {
		return ctx, core.AsErr(common.ErrInvalidTenant, mnemonic)
	}
	if cfg, ok := core.GetTenantConfig(ctx); ok && cfg.Mnemonic == mnemonic {
		return ctx, nil
	} else {
		var tenant *coremodel.Tenant
		if entry, found, _ := core.GetItemForName[cachedTenantEntry](asTenantCacheKey(mnemonic)); found && entry != nil && time.Since(entry.fetchedAt) < tenantCacheTTL {
			tCopy := entry.tenant
			tenant = &tCopy
		}
		if tenant == nil {
			t, cerr := loadTenant(ctx, mnemonic, asOf)
			if cerr != nil {
				return ctx, cerr
			}
			tenant = &t
			core.RegisterItem(asTenantCacheKey(mnemonic), &cachedTenantEntry{
				tenant:    t,
				fetchedAt: time.Now(),
			})
		}
		if !tenant.IsBetween(asOf) {
			return ctx, core.AsErr(common.ErrInvalidTenant, mnemonic)
		}
		cfg, cerr := core.AsConfig(tenant.Config)
		if cerr != nil {
			return ctx, cerr
		}
		core.RegisterItem(asTenantName(mnemonic), tenant)
		ctx = core.WithValue(ctx, coremodel.TenantKey, *tenant)
		return core.WithTenantConfig(ctx, cfg), nil
	}
}

func ValidateCredentials(ctx context.Context, mnemonic, userId, password string) (*common.User, core.Err) {
	return validateCredentials(ctx, mnemonic, userId, password)
}

func ResolveSSOUser(ctx context.Context, mnemonic, candidateUserID, email string) (*common.User, core.Err) {
	return resolveSSOUser(ctx, mnemonic, candidateUserID, email)
}

func ChangePassword(ctx context.Context, mnemonic, userId, currentPassword, newPassword string) (time.Time, core.Err) {
	return changeAccountPassword(ctx, staffPasswordSpec, mnemonic, userId, currentPassword, newPassword)
}

func ChangePasswordWithHash(ctx context.Context, mnemonic, userId, currentPassword, newPasswordHash string) (time.Time, core.Err) {
	return changeAccountPasswordWithHash(ctx, staffPasswordSpec, mnemonic, userId, currentPassword, newPasswordHash)
}

func FetchLatestPasswordHashByUserPK(ctx context.Context, userPK uint64) (string, core.Err) {
	return fetchLatestAccountPasswordHashByPK(ctx, staffPasswordSpec, userPK)
}

// ResolveTenant returns the active tenant entity from ctx or the in-memory tenant cache.
func ResolveTenant(ctx context.Context) (coremodel.Tenant, bool) {
	return resolveTenant(ctx)
}

func GetAgentModule() (DomainModule, core.Err) {
	return GetModule("agent")
}

func GetCoreModule() (DomainModule, core.Err) {
	return GetModule("core")
}

func ResolveForName(name string) (DomainModule, *dmodelcore.Schema, *dmodelcore.Table, core.Err) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil, nil, core.AsErr(common.ErrInvalidData, "entity name is empty")
	}
	for _, obj := range core.GetRegisteredObjects(NAMESPACE) {
		module, ok := obj.(DomainModule)
		if !ok {
			continue
		}
		if t := module.GetEntityDefinition(name); t != nil {
			return module, module.GetSchema(), t, nil
		}
	}
	return nil, nil, nil, core.AsErr(common.ErrInvalidModule, fmt.Sprintf("no module found for entity %q", name))
}

func ResolveForType[T any]() (DomainModule, *dmodelcore.Schema, *dmodelcore.Table, core.Err) {
	t := core.UnwrapType(reflect.TypeFor[T]())
	if t == nil {
		return nil, nil, nil, core.AsErr(common.ErrInvalidType, "cannot resolve type parameter")
	}
	_, _, qualifiedName := core.GetQualifiedName(t)
	return ResolveForName(qualifiedName)
}

// --- ServiceRequest LLM Triage Registry Contract ---

type GroupCandidate struct {
	Id          uint64 `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type SRTriageInput struct {
	Kind           string           `json:"kind"`
	Priority       string           `json:"priority"`
	Severity       string           `json:"severity"`
	Category       string           `json:"category,omitempty"`
	SubCategory    string           `json:"sub_category,omitempty"`
	EntityTypeName string           `json:"entity_type_name,omitempty"`
	Title          string           `json:"title"`
	Description    string           `json:"description"`
	Candidates     []GroupCandidate `json:"candidates"`
}

type SRTriageResult struct {
	GroupCode string `json:"group_code"`
	Reason    string `json:"reason"`
	Provider  string `json:"provider,omitempty"`
}

type SRTriageFunc func(ctx context.Context, input SRTriageInput) (*SRTriageResult, error)

func RegisterSRTriageFunc(fn SRTriageFunc) {
	srTriageFunc = fn
}

func TriageServiceRequest(ctx context.Context, input SRTriageInput) (*SRTriageResult, error) {
	if srTriageFunc == nil {
		return nil, fmt.Errorf("SR triage handler is not registered")
	}
	return srTriageFunc(ctx, input)
}

type StreamFunc func(event map[string]any)

func WithStreamFunc(ctx context.Context, fn StreamFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return core.WithValue(ctx, streamFuncKey, fn)
}

func EmitStreamEvent(ctx context.Context, event map[string]any) {
	if ctx == nil || len(event) == 0 {
		return
	}
	if fn, ok := core.GetValue(ctx, streamFuncKey); ok && fn != nil {
		fn(event)
	}
}
