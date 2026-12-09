package modules

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/persistence"
	"valluvapp/shared"
)

type EdgeKind string

const (
	EdgeHasMany          EdgeKind = "has_many"
	EdgeReverseBelongsTo EdgeKind = "reverse_belongs_to"
	EdgeOwnershipM2M     EdgeKind = "ownership_m2m"
)

// ParentEdge describes how a Tier 1 child entity links up to an owned Tier 1 parent entity.
type ParentEdge struct {
	ParentType    string
	ParentTable   *dmodelcore.Table
	ChildType     string
	ChildTable    *dmodelcore.Table
	Kind          EdgeKind
	ParentRelName string // Rel field on Parent (for HasMany / OwnershipM2M)
	ChildRelName  string // Rel field on Child (for ReverseBelongsTo)
	ChildFKCol    string // DB FK column on Child (for ReverseBelongsTo / HasMany)
}

// Tier2SourceEdge describes how a Tier 2 read-only reference entity is reached from Tier 1 (or a Tier 2 catalog parent).
type Tier2SourceEdge struct {
	SourceType  string
	SourceIsT2  bool
	RelName     string // BelongsTo field on Tier 1 source, or HasMany field on Tier 2 catalog parent
	TargetType  string
	TargetTable *dmodelcore.Table
	FKCol       string
}

// SelfCareTopology holds the static schema-derived 3-tier access topology for a tenant's SelfCareConfig.
type SelfCareTopology struct {
	RootModule     string
	RootEntity     string
	RootTable      *dmodelcore.Table
	Schema         *dmodelcore.Schema
	Tier1Order     []string
	Tier1Tables    map[string]*dmodelcore.Table
	Tier1Parents   map[string][]ParentEdge
	Tier2Order     []string
	Tier2Tables    map[string]*dmodelcore.Table
	Tier2Sources   map[string][]Tier2SourceEdge
	HiddenEntities map[string]bool
	HiddenFields   map[string]map[string]bool
}

// SelfCareGraph holds the runtime-resolved ID sets and predicates for one authenticated self-care customer.
type SelfCareGraph struct {
	TenantID        uint64
	Scope           core.SelfCareScope
	Topology        *SelfCareTopology
	Tier1IDs        map[string]map[uint64]bool
	Tier1List       map[string][]uint64
	Tier1Truncated  map[string]bool
	Tier2IDs        map[string]map[uint64]bool
	Tier2List       map[string][]uint64
	PolymorphicKeys map[string]map[uint64]bool
	FetchedAt       time.Time
}

// InvalidateSelfCareGraphCache clears cached graph state for a customer (or whole tenant when selfUserID == 0).
func InvalidateSelfCareGraphCache(mnemonic string, selfUserID uint64) {
	m := strings.ToLower(strings.TrimSpace(mnemonic))
	if m == "" {
		return
	}
	selfGraphMu.Lock()
	defer selfGraphMu.Unlock()
	if selfUserID > 0 {
		delete(selfGraphCache, selfGraphCacheKey(m, selfUserID))
		return
	}
	prefix := m + "|"
	for k := range selfGraphCache {
		if strings.HasPrefix(k, prefix) {
			delete(selfGraphCache, k)
		}
	}
}

// NormalizeEntityKey normalizes an entity or table name for case-insensitive matching.
func NormalizeEntityKey(raw string) string {
	return normalizeEntityKey(raw)
}

// HasActiveColumn reports whether tbl defines a soft-delete Active attribute.
func HasActiveColumn(tbl *dmodelcore.Table) bool {
	if tbl == nil {
		return false
	}
	if _, ok := tbl.GetColumn(core.ACTIVE_ATTR_NAME, ""); ok {
		return true
	}
	_, ok := tbl.GetColumn("", "active")
	return ok
}

// BuildSelfCareTopology inspects the domain module schema and constructs the 3-tier access graph.
func BuildSelfCareTopology(cfg core.SelfCareConfig) (*SelfCareTopology, core.Err) {
	rootModName := strings.ToLower(strings.TrimSpace(cfg.RootModule))
	rootEntName := strings.TrimSpace(cfg.RootEntity)
	if rootModName == "" || rootEntName == "" {
		return nil, core.AsErr(core.ErrInvalidValue, "selfcare root_module and root_entity are required")
	}
	mod, cerr := GetModule(rootModName)
	if cerr != nil || mod == nil || mod.GetSchema() == nil {
		return nil, core.AsErr(core.ErrNotFound, fmt.Sprintf("selfcare root module %q unavailable", rootModName))
	}
	schema := mod.GetSchema()
	rootTbl, found := schema.GetTableForName(rootEntName)
	if !found || rootTbl == nil {
		return nil, core.AsErr(core.ErrNotFound, fmt.Sprintf("selfcare root entity %q not found in %q", rootEntName, rootModName))
	}

	hiddenEnts := make(map[string]bool)
	for _, he := range cfg.HiddenEntities {
		if k := normalizeEntityKey(he); k != "" {
			hiddenEnts[k] = true
		}
	}

	allowedChildren := make(map[string]bool)
	for _, ac := range cfg.AllowedChildTypes {
		if k := normalizeEntityKey(ac); k != "" {
			allowedChildren[k] = true
		}
	}

	ownershipM2M := make(map[string]bool)
	for _, m2m := range cfg.OwnershipM2M {
		parts := strings.SplitN(strings.TrimSpace(m2m), ".", 2)
		if len(parts) == 2 {
			ownershipM2M[normalizeEntityKey(parts[0])+"."+normalizeEntityKey(parts[1])] = true
		}
	}

	hiddenFields := make(map[string]map[string]bool)
	for ent, fields := range cfg.HiddenFields {
		ek := normalizeEntityKey(ent)
		if hiddenFields[ek] == nil {
			hiddenFields[ek] = make(map[string]bool)
		}
		for _, f := range fields {
			hiddenFields[ek][normalizeEntityKey(f)] = true
		}
	}

	topo := &SelfCareTopology{
		RootModule:     rootModName,
		RootEntity:     rootTbl.TypeName,
		RootTable:      rootTbl,
		Schema:         schema,
		Tier1Tables:    map[string]*dmodelcore.Table{rootTbl.TypeName: rootTbl},
		Tier1Parents:   make(map[string][]ParentEdge),
		Tier1Order:     []string{rootTbl.TypeName},
		Tier2Tables:    make(map[string]*dmodelcore.Table),
		Tier2Sources:   make(map[string][]Tier2SourceEdge),
		HiddenEntities: hiddenEnts,
		HiddenFields:   hiddenFields,
	}

	// Helper to collect local tables in RootModule only (never core/other schemas).
	var modTables []*dmodelcore.Table
	seenTbl := make(map[string]bool)
	for _, tbl := range schema.GetTables() {
		if tbl == nil || tbl.TypeName == "" || !strings.EqualFold(tbl.SchemaName, schema.Name) {
			continue
		}
		if seenTbl[tbl.TypeName] {
			continue
		}
		seenTbl[tbl.TypeName] = true
		modTables = append(modTables, tbl)
	}
	sort.Slice(modTables, func(i, j int) bool { return modTables[i].TypeName < modTables[j].TypeName })

	isChildAllowed := func(tbl *dmodelcore.Table) bool {
		if tbl == nil || tbl.GetSelfCareAccess() == shared.AccessNone {
			return false
		}
		nk := normalizeEntityKey(tbl.TypeName)
		if hiddenEnts[nk] || nk == normalizeEntityKey(rootTbl.TypeName) {
			return false
		}
		if len(allowedChildren) > 0 && !allowedChildren[nk] {
			return false
		}
		return true
	}

	resolveLocalTarget := func(targetTypeName string) *dmodelcore.Table {
		t, ok := schema.GetTableForName(targetTypeName)
		if !ok || t == nil || !strings.EqualFold(t.SchemaName, schema.Name) {
			return nil
		}
		return t
	}

	// Tier 1 BFS from RootEntity up to maxScopeBFSDepth.
	type queueItem struct {
		typeName string
		depth    int
	}
	queue := []queueItem{{typeName: rootTbl.TypeName, depth: 0}}
	edgeSeen := make(map[string]bool)

	addTier1Edge := func(edge ParentEdge, nextDepth int) {
		ek := fmt.Sprintf("%s->%s:%s:%s", edge.ParentType, edge.ChildType, edge.Kind, edge.ParentRelName+edge.ChildRelName)
		if edgeSeen[ek] {
			return
		}
		edgeSeen[ek] = true
		topo.Tier1Parents[edge.ChildType] = append(topo.Tier1Parents[edge.ChildType], edge)
		if _, exists := topo.Tier1Tables[edge.ChildType]; !exists {
			topo.Tier1Tables[edge.ChildType] = edge.ChildTable
			topo.Tier1Order = append(topo.Tier1Order, edge.ChildType)
			queue = append(queue, queueItem{typeName: edge.ChildType, depth: nextDepth})
		}
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxScopeBFSDepth {
			continue
		}
		parentTbl := topo.Tier1Tables[cur.typeName]
		if parentTbl == nil {
			continue
		}

		// 1a. Downward HasMany & Ownership ManyToMany declared on parentTbl
		for _, rel := range parentTbl.Relations {
			childTbl := resolveLocalTarget(rel.TargetTypeName)
			if childTbl == nil || !isChildAllowed(childTbl) {
				continue
			}
			switch rel.RelType {
			case dmodelcore.HasMany:
				fkCol := ""
				for _, cr := range childTbl.Relations {
					if cr.RelType == dmodelcore.BelongsTo {
						if ct := resolveLocalTarget(cr.TargetTypeName); ct != nil && ct.TypeName == parentTbl.TypeName {
							fkCol = cr.ForeignKey
							break
						}
					}
				}
				addTier1Edge(ParentEdge{
					ParentType:    parentTbl.TypeName,
					ParentTable:   parentTbl,
					ChildType:     childTbl.TypeName,
					ChildTable:    childTbl,
					Kind:          EdgeHasMany,
					ParentRelName: rel.FieldName,
					ChildFKCol:    fkCol,
				}, cur.depth+1)
			case dmodelcore.ManyToMany:
				// Auto-include M2M declared on root (e.g., Customer.Accounts) or explicit OwnershipM2M config
				key := normalizeEntityKey(parentTbl.TypeName) + "." + normalizeEntityKey(rel.FieldName)
				if cur.depth == 0 || ownershipM2M[key] {
					addTier1Edge(ParentEdge{
						ParentType:    parentTbl.TypeName,
						ParentTable:   parentTbl,
						ChildType:     childTbl.TypeName,
						ChildTable:    childTbl,
						Kind:          EdgeOwnershipM2M,
						ParentRelName: rel.FieldName,
					}, cur.depth+1)
				}
			}
		}

		// 1b. Reverse BelongsTo: any local table pointing to parentTbl (e.g., TransactionLedger.Account -> Account)
		for _, candTbl := range modTables {
			if !isChildAllowed(candTbl) {
				continue
			}
			// Never treat an edge from an already-discovered ancestor back down to itself as a child loop
			if candTbl.TypeName == parentTbl.TypeName {
				continue
			}
			for _, rel := range candTbl.Relations {
				if rel.RelType != dmodelcore.BelongsTo {
					continue
				}
				targetTbl := resolveLocalTarget(rel.TargetTypeName)
				if targetTbl != nil && targetTbl.TypeName == parentTbl.TypeName {
					// Avoid registering a reverse edge if parentTbl already has HasMany for candTbl on same path
					addTier1Edge(ParentEdge{
						ParentType:   parentTbl.TypeName,
						ParentTable:  parentTbl,
						ChildType:    candTbl.TypeName,
						ChildTable:   candTbl,
						Kind:         EdgeReverseBelongsTo,
						ChildRelName: rel.FieldName,
						ChildFKCol:   rel.ForeignKey,
					}, cur.depth+1)
				}
			}
		}
	}

	// Tier 2: Terminal read-only BelongsTo targets referenced by Tier 1 tables (e.g., Policy, AccountPlan, Staff)
	t2EdgeSeen := make(map[string]bool)
	for _, t1Name := range topo.Tier1Order {
		t1Tbl := topo.Tier1Tables[t1Name]
		if t1Tbl == nil {
			continue
		}
		for _, rel := range t1Tbl.Relations {
			if rel.RelType != dmodelcore.BelongsTo {
				continue
			}
			targetTbl := resolveLocalTarget(rel.TargetTypeName)
			if targetTbl == nil || targetTbl.GetSelfCareAccess() == shared.AccessNone {
				continue
			}
			if _, isT1 := topo.Tier1Tables[targetTbl.TypeName]; isT1 {
				continue
			}
			if hiddenEnts[normalizeEntityKey(targetTbl.TypeName)] {
				continue
			}
			ek := t1Name + "." + rel.FieldName + "->" + targetTbl.TypeName
			if t2EdgeSeen[ek] {
				continue
			}
			t2EdgeSeen[ek] = true
			topo.Tier2Sources[targetTbl.TypeName] = append(topo.Tier2Sources[targetTbl.TypeName], Tier2SourceEdge{
				SourceType:  t1Name,
				RelName:     rel.FieldName,
				TargetType:  targetTbl.TypeName,
				TargetTable: targetTbl,
				FKCol:       rel.ForeignKey,
			})
			if _, exists := topo.Tier2Tables[targetTbl.TypeName]; !exists {
				topo.Tier2Tables[targetTbl.TypeName] = targetTbl
				topo.Tier2Order = append(topo.Tier2Order, targetTbl.TypeName)
			}
		}
	}

	// Optional read-only catalog children of Tier 2 entities (e.g., Policy -> PolicyBenefit, TreatmentPackage -> PackageComponent)
	catalogMap := make(map[string][]string)
	for k, v := range defaultCatalogChildren {
		catalogMap[k] = append([]string(nil), v...)
	}
	for k, v := range cfg.CatalogChildren {
		catalogMap[k] = append([]string(nil), v...)
	}
	for parentName, childNames := range catalogMap {
		pTbl, hasP := topo.Tier2Tables[parentName]
		if !hasP || pTbl == nil {
			continue
		}
		for _, childName := range childNames {
			if hiddenEnts[normalizeEntityKey(childName)] {
				continue
			}
			for _, rel := range pTbl.Relations {
				if rel.RelType == dmodelcore.HasMany {
					cTbl := resolveLocalTarget(rel.TargetTypeName)
					if cTbl != nil && cTbl.GetSelfCareAccess() != shared.AccessNone && strings.EqualFold(cTbl.TypeName, childName) {
						if _, isT1 := topo.Tier1Tables[cTbl.TypeName]; isT1 {
							continue
						}
						topo.Tier2Sources[cTbl.TypeName] = append(topo.Tier2Sources[cTbl.TypeName], Tier2SourceEdge{
							SourceType:  pTbl.TypeName,
							SourceIsT2:  true,
							RelName:     rel.FieldName,
							TargetType:  cTbl.TypeName,
							TargetTable: cTbl,
						})
						if _, exists := topo.Tier2Tables[cTbl.TypeName]; !exists {
							topo.Tier2Tables[cTbl.TypeName] = cTbl
							topo.Tier2Order = append(topo.Tier2Order, cTbl.TypeName)
						}
					}
				}
			}
		}
	}

	return topo, nil
}

// ResolveSelfCareGraph resolves and caches the customer's Tier 1 owned IDs, Tier 2 reference IDs, and polymorphic keys.
func ResolveSelfCareGraph(ctx context.Context, scope core.SelfCareScope) (*SelfCareGraph, core.Err) {
	tenant, hasTenant := resolveTenant(ctx)
	if !hasTenant || tenant.GetId() == 0 {
		return nil, core.AsErr(core.ErrSystem, "tenant context missing")
	}

	cacheKey := selfGraphCacheKey(tenant.Mnemonic, scope.SelfUserID)
	selfGraphMu.RLock()
	cached := selfGraphCache[cacheKey]
	selfGraphMu.RUnlock()
	if cached != nil && time.Since(cached.FetchedAt) < selfScopeCacheTTL &&
		cached.Scope.RootID == scope.RootID && cached.Scope.RootEntity == scope.RootEntity {
		return cached, nil
	}

	topo, cerr := BuildSelfCareTopology(scope.Config)
	if cerr != nil {
		return nil, cerr
	}
	mod, merr := GetModule(topo.RootModule)
	if merr != nil || mod == nil {
		return nil, core.AsErr(core.ErrSystem, "root module unavailable")
	}
	dbCtx, derr := persistence.GetDatabase(ctx)
	if derr != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.Engine == nil {
		return nil, core.AsErr(core.ErrSystem, "database unavailable for self-care graph")
	}

	g := &SelfCareGraph{
		TenantID:        tenant.GetId(),
		Scope:           scope,
		Topology:        topo,
		Tier1IDs:        make(map[string]map[uint64]bool),
		Tier1List:       make(map[string][]uint64),
		Tier1Truncated:  make(map[string]bool),
		Tier2IDs:        make(map[string]map[uint64]bool),
		Tier2List:       make(map[string][]uint64),
		PolymorphicKeys: make(map[string]map[uint64]bool),
		FetchedAt:       time.Now(),
	}

	addTier1ID := func(ent string, id uint64) {
		if id == 0 {
			return
		}
		if g.Tier1IDs[ent] == nil {
			g.Tier1IDs[ent] = make(map[uint64]bool)
		}
		if !g.Tier1IDs[ent][id] {
			if len(g.Tier1List[ent]) >= maxCachedEntityID {
				g.Tier1Truncated[ent] = true
				return
			}
			g.Tier1IDs[ent][id] = true
			g.Tier1List[ent] = append(g.Tier1List[ent], id)
		}
	}
	addTier2ID := func(ent string, id uint64) {
		if id == 0 {
			return
		}
		if g.Tier2IDs[ent] == nil {
			g.Tier2IDs[ent] = make(map[uint64]bool)
		}
		if !g.Tier2IDs[ent][id] {
			if len(g.Tier2List[ent]) >= maxCachedEntityID {
				return
			}
			g.Tier2IDs[ent][id] = true
			g.Tier2List[ent] = append(g.Tier2List[ent], id)
		}
	}

	// Verify root record exists and is active (if deletable) in tenant
	rootWhere := []any{
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenant.GetId()},
		map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: scope.RootID},
	}
	rootWhere = appendActiveWhere(rootWhere, topo.RootTable)
	rootSpec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       topo.RootEntity,
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
			shared.QueryKeyWhere:      map[string]any{shared.QueryKeyAnd: rootWhere},
		},
	}
	rootSQL, rootArgs, berr := dbCtx.Engine.BuildSearchWindowQuery(topo.Schema, shared.QueryKeyRoot, rootSpec, core.ID_ATTR_NAME, 1, 0)
	if berr != nil {
		return nil, core.AsErr(core.ErrSystem, berr)
	}
	var verifiedRootID uint64
	if err := dbCtx.DB.QueryRowContext(ctx, rootSQL, rootArgs...).Scan(&verifiedRootID); err != nil || verifiedRootID == 0 {
		return nil, core.AsErr(core.ErrNotFound, "bound customer root record not found or inactive")
	}
	addTier1ID(topo.RootEntity, verifiedRootID)

	// Populate Tier 1 in BFS order
	for _, ent := range topo.Tier1Order {
		if ent == topo.RootEntity {
			continue
		}
		for _, edge := range topo.Tier1Parents[ent] {
			parentIDs := g.Tier1List[edge.ParentType]
			if len(parentIDs) == 0 {
				continue
			}
			ids, truncated := queryChildIDsByEdge(ctx, dbCtx, topo.Schema, tenant.GetId(), edge, parentIDs)
			if truncated {
				g.Tier1Truncated[ent] = true
			}
			for _, id := range ids {
				addTier1ID(ent, id)
			}
		}
	}

	// Populate Tier 2 read-only references
	for _, ent := range topo.Tier2Order {
		for _, src := range topo.Tier2Sources[ent] {
			var srcIDs []uint64
			if src.SourceIsT2 {
				srcIDs = g.Tier2List[src.SourceType]
			} else {
				srcIDs = g.Tier1List[src.SourceType]
			}
			if len(srcIDs) == 0 {
				continue
			}
			ids := queryTier2IDs(ctx, dbCtx, topo.Schema, tenant.GetId(), src, srcIDs)
			for _, id := range ids {
				addTier2ID(ent, id)
			}
		}
	}

	// Index polymorphic keys for all Tier 1 entities (normalized + qualified)
	for _, ent := range topo.Tier1Order {
		tbl := topo.Tier1Tables[ent]
		if tbl == nil {
			continue
		}
		keys := polymorphicAliasesForTable(topo.RootModule, tbl)
		for _, id := range g.Tier1List[ent] {
			for _, k := range keys {
				if g.PolymorphicKeys[k] == nil {
					g.PolymorphicKeys[k] = make(map[uint64]bool)
				}
				g.PolymorphicKeys[k][id] = true
			}
		}
	}

	selfGraphMu.Lock()
	selfGraphCache[cacheKey] = g
	selfGraphMu.Unlock()
	return g, nil
}

// ResolveTable resolves a domain or core entity token to its canonical *dmodelcore.Table within the customer's allowed scope.
func (g *SelfCareGraph) ResolveAllowedTable(moduleName, entityName string) (string, *dmodelcore.Table, bool) {
	if g == nil || g.Topology == nil {
		return "", nil, false
	}
	nk := normalizeEntityKey(entityName)
	if nk == "" {
		return "", nil, false
	}
	modLower := strings.ToLower(strings.TrimSpace(moduleName))
	if modLower == "" || modLower == g.Topology.RootModule {
		for _, ent := range g.Topology.Tier1Order {
			if tbl := g.Topology.Tier1Tables[ent]; tbl != nil {
				if normalizeEntityKey(tbl.TypeName) == nk || normalizeEntityKey(tbl.TableName) == nk {
					return g.Topology.RootModule, tbl, true
				}
			}
		}
		for _, ent := range g.Topology.Tier2Order {
			if tbl := g.Topology.Tier2Tables[ent]; tbl != nil {
				if normalizeEntityKey(tbl.TypeName) == nk || normalizeEntityKey(tbl.TableName) == nk {
					return g.Topology.RootModule, tbl, true
				}
			}
		}
	}
	if modLower == "" || modLower == "core" {
		if coreMod, cerr := GetCoreModule(); cerr == nil && coreMod != nil && coreMod.GetSchema() != nil {
			realName := entityName
			if mapped, ok := coreMod.GetEntitiesMap()[strings.ToLower(strings.TrimSpace(entityName))]; ok {
				realName = mapped
			}
			if tbl, ok := coreMod.GetSchema().GetTableForName(realName); ok && tbl != nil {
				switch tbl.TypeName {
				case "ServiceRequest", "ServiceRequestNote", "Address", "Attachment", "Category", "SubCategory", "ReferenceData":
					return "core", tbl, true
				}
			}
		}
	}
	return "", nil, false
}

func (g *SelfCareGraph) IsTier1(typeName string) bool {
	if g == nil || g.Topology == nil {
		return false
	}
	_, ok := g.Topology.Tier1Tables[typeName]
	return ok
}

func (g *SelfCareGraph) IsTier2(typeName string) bool {
	if g == nil || g.Topology == nil {
		return false
	}
	_, ok := g.Topology.Tier2Tables[typeName]
	return ok
}

// ContainsOwnedPolymorphicTarget verifies whether (entityTypeName, entityId) points to the customer's root or an owned Tier 1 child.
func (g *SelfCareGraph) ContainsOwnedPolymorphicTarget(ctx context.Context, entityTypeName string, entityId uint64) bool {
	if g == nil || g.Topology == nil || entityId == 0 {
		return false
	}
	nk := normalizeEntityKey(entityTypeName)
	if nk == "" {
		return false
	}
	if ids, ok := g.PolymorphicKeys[nk]; ok && ids[entityId] {
		return true
	}
	// If any Tier 1 table was truncated at maxCachedEntityID, verify directly against DB
	for _, ent := range g.Topology.Tier1Order {
		if !g.Tier1Truncated[ent] {
			continue
		}
		tbl := g.Topology.Tier1Tables[ent]
		if slices.Contains(polymorphicAliasesForTable(g.Topology.RootModule, tbl), nk) {
			ok, _ := g.VerifyRecordAccess(ctx, g.Topology.RootModule, tbl.TypeName, entityId)
			return ok
		}
	}
	return false
}

// CanAccessServiceRequest returns true iff sr is active in the tenant and linked to the customer's root or any Tier 1 child.
// Intentionally does NOT filter by CreatedBy so SRs raised by call-center staff or automated workflows are visible.
func (g *SelfCareGraph) CanAccessServiceRequest(ctx context.Context, sr *coremodel.ServiceRequest) bool {
	if g == nil || sr == nil || !sr.Active {
		return false
	}
	if sr.Tenant != nil && sr.Tenant.Id > 0 && sr.Tenant.Id != g.TenantID {
		return false
	}
	if sr.EntityId == 0 || strings.TrimSpace(sr.EntityTypeName) == "" {
		return false
	}
	return g.ContainsOwnedPolymorphicTarget(ctx, sr.EntityTypeName, sr.EntityId)
}

// CanAccessAttachment returns true iff att is active and linked to an owned Tier 1 record or an accessible ServiceRequest/Note.
func (g *SelfCareGraph) CanAccessAttachment(ctx context.Context, att *coremodel.Attachment) bool {
	if g == nil || att == nil || !att.Active || att.EntityId == 0 {
		return false
	}
	if g.ContainsOwnedPolymorphicTarget(ctx, att.EntityTypeName, att.EntityId) {
		return true
	}
	nk := normalizeEntityKey(att.EntityTypeName)
	coreMod, cerr := GetCoreModule()
	if cerr != nil || coreMod == nil {
		return false
	}
	if nk == "servicerequest" {
		resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
			Path:   fmt.Sprintf("sr/%d", att.EntityId),
			Method: http.MethodGet,
		})
		if resp != nil && resp.StatusCode == http.StatusOK && resp.Payload != nil {
			srs, _, _ := Extract[coremodel.ServiceRequest](resp.Payload)
			if len(srs) > 0 && g.CanAccessServiceRequest(ctx, srs[0]) {
				return true
			}
		}
	} else if nk == "servicerequestnote" {
		resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
			Path:         fmt.Sprintf("srn/%d", att.EntityId),
			Method:       http.MethodGet,
			Params:       map[string][]string{"depth": {"1"}},
			HydrateDepth: 1,
		})
		if resp != nil && resp.StatusCode == http.StatusOK && resp.Payload != nil {
			notes, _, _ := Extract[coremodel.ServiceRequestNote](resp.Payload)
			if len(notes) > 0 && notes[0] != nil && notes[0].ServiceRequest != nil && notes[0].ServiceRequest.Id > 0 {
				srResp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
					Path:   fmt.Sprintf("sr/%d", notes[0].ServiceRequest.Id),
					Method: http.MethodGet,
				})
				if srResp != nil && srResp.StatusCode == http.StatusOK && srResp.Payload != nil {
					srs, _, _ := Extract[coremodel.ServiceRequest](srResp.Payload)
					if len(srs) > 0 && g.CanAccessServiceRequest(ctx, srs[0]) {
						return true
					}
				}
			}
		}
	}
	return false
}

// VerifyRecordAccess checks whether a specific record (module, entity, id) is accessible to the customer.
func (g *SelfCareGraph) VerifyRecordAccess(ctx context.Context, moduleName, entityName string, id uint64) (bool, error) {
	if g == nil || id == 0 {
		return false, nil
	}
	mod, tbl, ok := g.ResolveAllowedTable(moduleName, entityName)
	if !ok || tbl == nil {
		return false, nil
	}
	if mod == "core" {
		switch tbl.TypeName {
		case "Category", "SubCategory", "ReferenceData":
			return true, nil
		case "ServiceRequest":
			coreMod, cerr := GetCoreModule()
			if cerr != nil {
				return false, cerr
			}
			resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{Path: fmt.Sprintf("sr/%d", id), Method: http.MethodGet})
			if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
				return false, nil
			}
			srs, _, _ := Extract[coremodel.ServiceRequest](resp.Payload)
			return len(srs) > 0 && g.CanAccessServiceRequest(ctx, srs[0]), nil
		case "ServiceRequestNote":
			coreMod, cerr := GetCoreModule()
			if cerr != nil {
				return false, cerr
			}
			resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
				Path: fmt.Sprintf("srn/%d", id), Method: http.MethodGet, Params: map[string][]string{"depth": {"1"}}, HydrateDepth: 1,
			})
			if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
				return false, nil
			}
			notes, _, _ := Extract[coremodel.ServiceRequestNote](resp.Payload)
			if len(notes) == 0 || notes[0] == nil || notes[0].ServiceRequest == nil {
				return false, nil
			}
			return g.VerifyRecordAccess(ctx, "core", "ServiceRequest", notes[0].ServiceRequest.Id)
		case "Attachment":
			coreMod, cerr := GetCoreModule()
			if cerr != nil {
				return false, cerr
			}
			resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{Path: fmt.Sprintf("att/%d", id), Method: http.MethodGet})
			if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
				return false, nil
			}
			atts, _, _ := Extract[coremodel.Attachment](resp.Payload)
			return len(atts) > 0 && g.CanAccessAttachment(ctx, atts[0]), nil
		case "Address":
			coreMod, cerr := GetCoreModule()
			if cerr != nil {
				return false, cerr
			}
			resp := coreMod.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{Path: fmt.Sprintf("addr/%d", id), Method: http.MethodGet})
			if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
				return false, nil
			}
			addrs, _, _ := Extract[coremodel.Address](resp.Payload)
			return len(addrs) > 0 && addrs[0] != nil && g.ContainsOwnedPolymorphicTarget(ctx, addrs[0].EntityTypeName, addrs[0].EntityId), nil
		}
		return false, nil
	}

	if g.IsTier1(tbl.TypeName) {
		if set := g.Tier1IDs[tbl.TypeName]; set != nil && set[id] {
			return true, nil
		}
		if !g.Tier1Truncated[tbl.TypeName] {
			return false, nil
		}
		// High-cardinality truncated leaf check via direct parent edge query
		dbCtx, cerr := persistence.GetDatabase(ctx)
		if cerr != nil || dbCtx == nil {
			return false, cerr
		}
		for _, edge := range g.Topology.Tier1Parents[tbl.TypeName] {
			parentIDs := g.Tier1List[edge.ParentType]
			if len(parentIDs) == 0 {
				continue
			}
			if matchSingleChildByParent(ctx, dbCtx, g.Topology.Schema, g.TenantID, edge, id, parentIDs) {
				return true, nil
			}
		}
		return false, nil
	}

	if g.IsTier2(tbl.TypeName) {
		return g.Tier2IDs[tbl.TypeName] != nil && g.Tier2IDs[tbl.TypeName][id], nil
	}
	return false, nil
}

// BuildScopeWherePredicate returns a persistence where-clause AST node restricting entityName
// strictly to records accessible by this customer. Returns (nil, false) when the entity is empty/unowned.
func (g *SelfCareGraph) BuildScopeWherePredicate(moduleName, entityName string) (map[string]any, bool) {
	mod, tbl, ok := g.ResolveAllowedTable(moduleName, entityName)
	if !ok || tbl == nil {
		return nil, false
	}
	if mod == "core" {
		switch tbl.TypeName {
		case "Category", "SubCategory", "ReferenceData":
			return map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true}, true
		case "ServiceRequest", "Address", "Attachment":
			// Polymorphic OR across owned Tier 1 types and IDs
			var orClauses []any
			for _, ent := range g.Topology.Tier1Order {
				ids := g.Tier1List[ent]
				if len(ids) == 0 {
					continue
				}
				t1Tbl := g.Topology.Tier1Tables[ent]
				var typeNames []any
				if t1Tbl != nil && t1Tbl.Type != nil {
					_, _, qn := core.GetQualifiedName(t1Tbl.Type)
					if qn != "" {
						typeNames = append(typeNames, qn)
					}
				}
				typeNames = append(typeNames, ent, g.Topology.RootModule+"model."+ent)
				orClauses = append(orClauses, map[string]any{
					shared.QueryKeyAnd: []any{
						map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: "EntityTypeName", shared.QueryKeyValue: typeNames},
						map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: "EntityId", shared.QueryKeyValue: ids},
					},
				})
			}
			if len(orClauses) == 0 {
				return map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: uint64(0)}, true
			}
			return map[string]any{shared.QueryKeyOr: orClauses}, true
		case "ServiceRequestNote":
			// Notes are always fetched through an already-authorized SR ID
			return map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true}, true
		}
		return nil, false
	}

	if g.IsTier1(tbl.TypeName) {
		if !g.Tier1Truncated[tbl.TypeName] {
			ids := g.Tier1List[tbl.TypeName]
			if len(ids) == 0 {
				return map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: uint64(0)}, true
			}
			return map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: ids}, true
		}
		// High-cardinality leaf: filter directly via parent FK IN (...)
		var orParts []any
		for _, edge := range g.Topology.Tier1Parents[tbl.TypeName] {
			parentIDs := g.Tier1List[edge.ParentType]
			if len(parentIDs) == 0 || edge.ChildFKCol == "" {
				continue
			}
			orParts = append(orParts, map[string]any{
				shared.QueryKeyOp:    string(shared.OpIn),
				shared.QueryKeyField: edge.ChildFKCol,
				shared.QueryKeyValue: parentIDs,
			})
		}
		if len(orParts) > 0 {
			if len(orParts) == 1 {
				return orParts[0].(map[string]any), true
			}
			return map[string]any{shared.QueryKeyOr: orParts}, true
		}
		ids := g.Tier1List[tbl.TypeName]
		if len(ids) == 0 {
			return map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: uint64(0)}, true
		}
		return map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: ids}, true
	}

	if g.IsTier2(tbl.TypeName) {
		ids := g.Tier2List[tbl.TypeName]
		if len(ids) == 0 {
			return map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: uint64(0)}, true
		}
		return map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: core.ID_ATTR_NAME, shared.QueryKeyValue: ids}, true
	}

	return nil, false
}

// IsFieldHidden reports whether a field should be stripped from customer-facing responses.
func (g *SelfCareGraph) IsFieldHidden(entityName, fieldName string) bool {
	fk := normalizeEntityKey(fieldName)
	if fk == "" {
		return false
	}
	if defaultHiddenFields[fk] {
		return true
	}
	if g == nil || g.Topology == nil {
		return false
	}
	ek := normalizeEntityKey(entityName)
	if g.Topology.HiddenEntities[fk] {
		return true
	}
	if fields := g.Topology.HiddenFields[ek]; fields != nil && fields[fk] {
		return true
	}
	return false
}

// RedactMap removes hidden fields and hidden relation sub-objects from a serialized record map.
func (g *SelfCareGraph) RedactMap(entityName string, rec map[string]any) map[string]any {
	if rec == nil {
		return nil
	}
	out := make(map[string]any, len(rec))
	for k, v := range rec {
		if k == "Tenant" || k == "TenantId" {
			continue
		}
		if g.IsFieldHidden(entityName, k) {
			continue
		}
		// Strip underscore-joined hidden columns (e.g., Broker_AgentCode)
		if idx := strings.Index(k, "_"); idx > 0 {
			prefix := k[:idx]
			if g != nil && g.Topology != nil && g.Topology.HiddenEntities[normalizeEntityKey(prefix)] {
				continue
			}
			if g.IsFieldHidden(entityName, prefix) {
				continue
			}
		}
		out[k] = v
	}
	return out
}

// IsInternalRoutingNote reports whether a ServiceRequestNote is an internal staff/AI routing audit entry.
func IsInternalRoutingNote(noteText string) bool {
	t := strings.ToLower(strings.TrimSpace(noteText))
	for _, p := range internalNotePrefixes {
		if strings.HasPrefix(t, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// SanitizeServiceRequestForCustomer converts a ServiceRequest to a customer-safe map without internal staff routing fields/notes.
func SanitizeServiceRequestForCustomer(sr *coremodel.ServiceRequest) map[string]any {
	if sr == nil {
		return nil
	}
	var notes []map[string]any
	for _, n := range sr.Notes {
		if n == nil || IsInternalRoutingNote(n.NoteText) {
			continue
		}
		notes = append(notes, map[string]any{
			"Id":        n.Id,
			"CreatedAt": n.CreatedAt,
			"CreatedBy": n.CreatedBy,
			"NoteText":  n.NoteText,
		})
	}
	var catMap, subCatMap map[string]any
	if sr.Category != nil && sr.Category.Id > 0 {
		catMap = map[string]any{"Id": sr.Category.Id, "Code": sr.Category.Code, "Name": sr.Category.Name}
	}
	if sr.SubCategory != nil && sr.SubCategory.Id > 0 {
		subCatMap = map[string]any{"Id": sr.SubCategory.Id, "Code": sr.SubCategory.Code, "Name": sr.SubCategory.Name}
	}
	return map[string]any{
		"Id":             sr.Id,
		"RequestNumber":  sr.RequestNumber,
		"Title":          sr.Title,
		"Description":    sr.Description,
		"Kind":           sr.Kind,
		"Status":         sr.Status,
		"Severity":       sr.Severity,
		"Priority":       sr.Priority,
		"OpeningDate":    sr.OpeningDate,
		"ClosingDate":    sr.ClosingDate,
		"EntityTypeName": sr.EntityTypeName,
		"EntityId":       sr.EntityId,
		"Category":       catMap,
		"SubCategory":    subCatMap,
		"CreatedAt":      sr.CreatedAt,
		"CreatedBy":      sr.CreatedBy,
		"Notes":          notes,
	}
}
