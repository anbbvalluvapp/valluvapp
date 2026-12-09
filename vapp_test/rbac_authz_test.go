package vapp_test

import (
	"context"
	"net/http"
	"testing"

	"valluvapp/core"
	"valluvapp/modules"
	"valluvapp/shared"
	"valluvapp/thesvcs"
)

func TestRBAC_MatchAndValidatePatterns(t *testing.T) {
	matchCases := []struct {
		pattern string
		value   string
		want    bool
	}{
		{"*", "Claim", true},
		{"*", "Subscriber", true},
		{"hc*", "hcpayer", true},
		{"hc*", "HCPROVIDER", true},
		{"hc*", "core", false},
		{"Claim*", "ClaimHeader", true},
		{"Claim*", "claim_line", true},
		{"Claim*", "Policy", false},
		{"*Bill*", "BillingAccount", true},
		{"*Bill*", "Waybill", true},
		{"Claim*,Policy,Subscriber", "policy", true},
		{"Claim*, Policy , Subscriber", "Subscriber", true},
		{"Claim*,Policy", "Enrollment", false},
		{"Claim?", "ClaimA", true},
		{"Claim?", "ClaimAB", false},
		{"", "Claim", false},
		{"Claim", "", false},
	}
	for _, tc := range matchCases {
		if got := modules.MatchPattern(tc.pattern, tc.value); got != tc.want {
			t.Errorf("MatchPattern(%q, %q) = %v, want %v", tc.pattern, tc.value, got, tc.want)
		}
	}

	validPatterns := []string{"*", "hc*", "Claim*,Policy", "*Bill*", "Claim?", "[a-z]*"}
	for _, p := range validPatterns {
		if err := modules.ValidatePattern(p); err != nil {
			t.Errorf("ValidatePattern(%q) unexpected error: %v", p, err)
		}
	}
	invalidPatterns := []string{"", "   ", ", ,", "["}
	for _, p := range invalidPatterns {
		if err := modules.ValidatePattern(p); err == nil {
			t.Errorf("ValidatePattern(%q) expected error, got nil", p)
		}
	}
}

func TestRBAC_EffectivePermissionsAndHash(t *testing.T) {
	r1 := modules.PermissionRule{Module: "hcpayer", Entity: "Claim*", CanRead: true, CanCreate: true}
	r2 := modules.PermissionRule{Module: "hc*", Entity: "ClaimHeader", CanUpdate: true}
	r3 := modules.PermissionRule{Module: "core", Entity: "*", CanRead: true}

	epA := &modules.EffectivePermissions{Rules: []modules.PermissionRule{r1, r2, r3}}
	epB := &modules.EffectivePermissions{Rules: []modules.PermissionRule{r3, r2, r1}}

	if !epA.Allows("hcpayer", "ClaimHeader", modules.ActionRead) {
		t.Fatal("expected Read allowed on hcpayer.ClaimHeader")
	}
	if !epA.Allows("hcpayer", "ClaimHeader", modules.ActionCreate) {
		t.Fatal("expected Create allowed on hcpayer.ClaimHeader via r1")
	}
	if !epA.Allows("hcpayer", "ClaimHeader", modules.ActionUpdate) {
		t.Fatal("expected Update allowed on hcpayer.ClaimHeader via r2 (OR merge across roles)")
	}
	if epA.Allows("hcpayer", "ClaimHeader", modules.ActionDelete) {
		t.Fatal("expected Delete denied on hcpayer.ClaimHeader")
	}
	if !epA.Allows("core", "ServiceRequest", modules.ActionRead) {
		t.Fatal("expected wildcard core.* Read allowed")
	}
	if epA.Allows("core", "ServiceRequest", modules.ActionCreate) {
		t.Fatal("expected wildcard core.* Create denied")
	}
	if epA.Allows("finrbank", "Account", modules.ActionRead) {
		t.Fatal("expected Read denied on finrbank.Account")
	}

	actions := epA.AllowedActions("hcpayer", "ClaimHeader")
	wantActions := []string{"READ", "CREATE", "UPDATE"}
	if len(actions) != len(wantActions) {
		t.Fatalf("AllowedActions = %v, want %v", actions, wantActions)
	}
	for i := range wantActions {
		if actions[i] != wantActions[i] {
			t.Fatalf("AllowedActions[%d] = %q, want %q", i, actions[i], wantActions[i])
		}
	}

	hA := modules.ComputePermHash(epA.Rules)
	hB := modules.ComputePermHash(epB.Rules)
	if hA == "" || hA != hB {
		t.Fatalf("expected deterministic order-independent PermHash, got %q vs %q", hA, hB)
	}
}

func TestRBAC_AuthorizeModesExemptionsAndCacheInvalidation(t *testing.T) {
	mnemonic := "__rbac_unit_test_no_db__"
	userID := "jdoe"
	modules.InvalidateAuthzCache(mnemonic)
	defer modules.InvalidateAuthzCache(mnemonic)

	// Empty or legacy "off" RBACMode always falls back to RBAC_MODE_ENFORCE (RBAC can never be turned off)
	for _, rawMode := range []string{"", "off"} {
		cfg := core.TenantConfig{Mnemonic: mnemonic, RBACMode: rawMode}
		if got := cfg.GetRBACMode(); got != core.RBAC_MODE_ENFORCE {
			t.Fatalf("GetRBACMode(%q) = %q, want %q", rawMode, got, core.RBAC_MODE_ENFORCE)
		}
		modules.SetCachedPermissionsForTest(mnemonic, userID, nil)
		ctx := core.WithTenantConfig(core.WithUserId(context.Background(), userID), cfg)
		if err := modules.Authorize(ctx, "hcpayer", "Claim", modules.ActionDelete); err == nil || err.Code() != core.ErrAuthorization {
			t.Fatalf("RBACMode %q should enforce and deny without grants, got err=%v", rawMode, err)
		}
	}

	// RBAC_MODE_AUDIT permits even without grants
	auditCfg := core.TenantConfig{Mnemonic: mnemonic, RBACMode: core.RBAC_MODE_AUDIT}
	modules.SetCachedPermissionsForTest(mnemonic, userID, nil)
	ctxAudit := core.WithTenantConfig(core.WithUserId(context.Background(), userID), auditCfg)
	if err := modules.Authorize(ctxAudit, "hcpayer", "Claim", modules.ActionDelete); err != nil {
		t.Fatalf("RBAC_MODE_AUDIT should allow even without grants, got err=%v", err)
	}

	// RBAC_MODE_ENFORCE with pattern rule
	enfCfg := core.TenantConfig{Mnemonic: mnemonic, RBACMode: core.RBAC_MODE_ENFORCE}
	modules.SetCachedPermissionsForTest(mnemonic, userID, []modules.PermissionRule{
		{Module: "hcpayer", Entity: "Claim*,Policy", CanRead: true, CanCreate: true},
	})
	ctxEnf := core.WithTenantConfig(core.WithUserId(context.Background(), userID), enfCfg)

	if err := modules.Authorize(ctxEnf, "hcpayer", "ClaimLine", modules.ActionRead); err != nil {
		t.Fatalf("expected ClaimLine Read allowed, got %v", err)
	}
	if err := modules.Authorize(ctxEnf, "hcpayer", "Policy", modules.ActionCreate); err != nil {
		t.Fatalf("expected Policy Create allowed, got %v", err)
	}
	if err := modules.Authorize(ctxEnf, "hcpayer", "ClaimLine", modules.ActionDelete); err == nil || err.Code() != core.ErrAuthorization {
		t.Fatalf("expected ErrAuthorization on ClaimLine Delete, got %v", err)
	}

	// Channel & user-type exemption policy checks (IsAuthzExempted)
	if !modules.IsAuthzExempted(ctxEnf, core.ChannelInternal, modules.UserTypeStaff, modules.AuthzObject{Module: "hcpayer", Entity: "ClaimLine", Action: modules.ActionDelete}) {
		t.Fatal("expected ChannelInternal to be exempted")
	}
	if !modules.IsAuthzExempted(ctxEnf, core.ChannelAdmin, modules.UserTypeTenantAdmin, modules.AuthzObject{Module: "hcpayer", Entity: "ClaimLine", Action: modules.ActionDelete}) {
		t.Fatal("expected ChannelAdmin + UserTypeTenantAdmin to be exempted")
	}
	if modules.IsAuthzExempted(ctxEnf, core.ChannelSelfCare, modules.UserTypeSelfCare, modules.AuthzObject{Module: "hcpayer", Entity: "ClaimLine", Action: modules.ActionRead}) {
		t.Fatal("expected ChannelSelfCare WITHOUT verified SelfCareScope to NOT be exempted")
	}
	scScopedCtx := core.WithSelfCareScope(ctxEnf, core.SelfCareScope{SelfUserID: 1, RootModule: "hcpayer", RootEntity: "Subscriber", RootID: 1})
	if !modules.IsAuthzExempted(scScopedCtx, core.ChannelSelfCare, modules.UserTypeSelfCare, modules.AuthzObject{Module: "hcpayer", Entity: "ClaimLine", Action: modules.ActionRead}) {
		t.Fatal("expected ChannelSelfCare WITH verified SelfCareScope to be exempted from staff RBAC")
	}
	if err := modules.Authorize(core.WithAuthChannel(ctxEnf, core.ChannelInternal), "hcpayer", "ClaimLine", modules.ActionDelete); err != nil {
		t.Fatalf("expected ChannelInternal to allow, got %v", err)
	}

	// Implicit core read gating under enforce mode:
	// - Zero-role user (no active permission rules) is denied User, UserGroup, and Tenant reads.
	modules.SetCachedPermissionsForTest(mnemonic, "zero_role", nil)
	ctxZeroRole := core.WithTenantConfig(core.WithUserId(context.Background(), "zero_role"), enfCfg)
	for _, coreEnt := range []string{"User", "UserGroup", "Tenant"} {
		if err := modules.Authorize(ctxZeroRole, "core", coreEnt, modules.ActionRead); err == nil || err.Code() != core.ErrAuthorization {
			t.Fatalf("expected zero-role read on core.%s to be denied, got %v", coreEnt, err)
		}
	}

	// - Non-SR role user can read core.User and core.Tenant, but is denied core.UserGroup.
	for _, coreEnt := range []string{"User", "Tenant"} {
		if err := modules.Authorize(ctxEnf, "core", coreEnt, modules.ActionRead); err != nil {
			t.Fatalf("expected implicit core read on %s for active role holder, got %v", coreEnt, err)
		}
		if err := modules.Authorize(ctxEnf, "core", coreEnt, modules.ActionUpdate); err == nil {
			t.Fatalf("expected ActionUpdate on core.%s to be denied", coreEnt)
		}
	}
	if err := modules.Authorize(ctxEnf, "core", "UserGroup", modules.ActionRead); err == nil || err.Code() != core.ErrAuthorization {
		t.Fatalf("expected non-SR role holder read on core.UserGroup to be denied, got %v", err)
	}

	// - ServiceRequest reader is granted read-only access to core.UserGroup.
	modules.SetCachedPermissionsForTest(mnemonic, "sr_reader", []modules.PermissionRule{
		{Module: "core", Entity: "ServiceRequest", CanRead: true},
	})
	ctxSR := core.WithTenantConfig(core.WithUserId(context.Background(), "sr_reader"), enfCfg)
	if err := modules.Authorize(ctxSR, "core", "UserGroup", modules.ActionRead); err != nil {
		t.Fatalf("expected SR reader read on core.UserGroup to succeed, got %v", err)
	}
	if err := modules.Authorize(ctxSR, "core", "UserGroup", modules.ActionUpdate); err == nil {
		t.Fatal("expected SR reader ActionUpdate on core.UserGroup to be denied")
	}

	// Tenant admin exemption (userId == mnemonic)
	ctxAdmin := core.WithTenantConfig(core.WithUserId(context.Background(), mnemonic), enfCfg)
	if err := modules.Authorize(ctxAdmin, "hcpayer", "ClaimLine", modules.ActionDelete); err != nil {
		t.Fatalf("expected tenant admin exemption, got %v", err)
	}

	// EffectivePermissionsForSchema returns (perms, true) only in enforce mode for business user
	if ep, active := modules.EffectivePermissionsForSchema(ctxEnf); !active || ep == nil || ep.PermHash == "" {
		t.Fatalf("expected active EffectivePermissionsForSchema in enforce mode, got active=%v ep=%v", active, ep)
	}
	if _, active := modules.EffectivePermissionsForSchema(ctxAudit); active {
		t.Fatal("expected EffectivePermissionsForSchema inactive in audit mode")
	}
	if _, active := modules.EffectivePermissionsForSchema(ctxAdmin); active {
		t.Fatal("expected EffectivePermissionsForSchema inactive for tenant admin")
	}

	// Cache invalidation check: evicting cache entry forces fallthrough to non-existent tenant lookup
	modules.InvalidateUserAuthzCache(mnemonic, userID)
	if err := modules.Authorize(ctxEnf, "hcpayer", "ClaimLine", modules.ActionRead); err == nil {
		t.Fatal("expected cache eviction via InvalidateUserAuthzCache to fall through cache")
	}

	// Re-seed and verify tenant-wide invalidation
	modules.SetCachedPermissionsForTest(mnemonic, userID, []modules.PermissionRule{
		{Module: "*", Entity: "*", CanRead: true},
	})
	if err := modules.Authorize(ctxEnf, "hcpayer", "ClaimLine", modules.ActionRead); err != nil {
		t.Fatalf("expected re-seeded cache entry to allow Read, got %v", err)
	}
	modules.InvalidateAuthzCache(mnemonic)
	if err := modules.Authorize(ctxEnf, "hcpayer", "ClaimLine", modules.ActionRead); err == nil {
		t.Fatal("expected cache eviction via InvalidateAuthzCache to fall through cache")
	}
}

func TestRBAC_BusinessPlaneBlocksRolePermission(t *testing.T) {
	paths := []string{"rp", "rp/1", "rolepermission", "role_permission", "rolepermissions", "library/rp"}
	methods := []string{"GET", "POST", "DELETE"}
	for _, p := range paths {
		for _, m := range methods {
			if m == "GET" || p != "library/rp" {
				allowed, _ := thesvcs.CheckBusinessCorePath(m, p)
				if allowed {
					t.Errorf("CheckBusinessCorePath(%q, %q) = true, want false on business plane", m, p)
				}
			}
		}
	}

	librarySpecs := []string{
		`{"root":{"type":"RolePermission","projection":["Id"]}}`,
		`{"root":{"type":"rp"}}`,
	}
	for _, body := range librarySpecs {
		allowed, msg := thesvcs.ValidateBusinessCoreLibrarySpec([]byte(body))
		if allowed {
			t.Errorf("ValidateBusinessCoreLibrarySpec(%s) = true (msg=%q), want false", body, msg)
		}
	}
}

func TestRBAC_ExecuteStepOneAuthz(t *testing.T) {
	mnemonic := "__rbac_exec_step1_no_db__"
	userID := "jdoe"
	modules.InvalidateAuthzCache(mnemonic)
	defer modules.InvalidateAuthzCache(mnemonic)

	cfg := *core.VerifyConfig(&core.TenantConfig{
		Mnemonic: mnemonic,
		RBACMode: core.RBAC_MODE_ENFORCE,
		Modules: []core.ModuleConfig{
			{Name: "core"},
			{Name: "hcpayer"},
		},
	})
	modules.SetCachedPermissionsForTest(mnemonic, userID, []modules.PermissionRule{
		{Module: "hcpayer", Entity: "Claim", CanRead: true, CanCreate: true},
	})
	ctxApp := core.WithAuthChannel(core.WithTenantConfig(core.WithUserId(context.Background(), userID), cfg), core.ChannelApp)

	hcMod, cerr := modules.GetModule("hcpayer")
	if cerr != nil || hcMod == nil {
		t.Fatalf("hcpayer module unavailable: %v", cerr)
	}
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil || coreMod == nil {
		t.Fatalf("core module unavailable: %v", cerr)
	}

	assertForbidden := func(name string, resp *modules.Response) {
		t.Helper()
		if resp == nil || resp.Error == nil {
			t.Fatalf("%s: expected ErrAuthorization failure, got resp=%v", name, resp)
		}
		ce, ok := resp.Error.(core.Err)
		if !ok || ce.Code() != core.ErrAuthorization {
			t.Fatalf("%s: expected ErrAuthorization, got %v (status=%d)", name, resp.Error, resp.StatusCode)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: expected 403 Forbidden, got %d", name, resp.StatusCode)
		}
	}

	// 1. POST /library joining an unauthorized entity is rejected upfront at Step 1
	assertForbidden("library_join_denied", hcMod.Execute(ctxApp, &modules.Request{
		Path:   "/library",
		Method: http.MethodPost,
		Body:   []byte(`{"root":{"type":"Claim","joins":{"Subscriber":{"type":"Subscriber"}}}}`),
	}))

	// 2. GET /library/<entity>/... is rejected upfront at Step 1
	assertForbidden("library_get_denied", hcMod.Execute(ctxApp, &modules.Request{
		Path:   "/library/Policy/Id=1",
		Method: http.MethodGet,
	}))

	// 3. POST /Claim/999 with Id>0 requires Update, rejected upfront at Step 1 (Claim only grants Read+Create)
	assertForbidden("post_update_denied", hcMod.Execute(ctxApp, &modules.Request{
		Path:   "/Claim/999",
		Method: http.MethodPost,
		Body:   []byte(`{"Id":999,"ClaimNumber":"CLM-X"}`),
	}))

	// 4. DELETE /Claim/999 rejected upfront at Step 1
	assertForbidden("delete_denied", hcMod.Execute(ctxApp, &modules.Request{
		Path:   "/Claim/999",
		Method: http.MethodDelete,
	}))

	// 5. CoreModule custom route POST /sr/transfer rejected upfront in CoreModule.Execute Step 1
	assertForbidden("sr_transfer_denied", coreMod.Execute(ctxApp, &modules.Request{
		Path:   "/sr/transfer",
		Method: http.MethodPost,
		Body:   []byte(`{"from_user_id":"a","to_user_id":"b"}`),
	}))
}

func TestRBAC_ValidateBusinessCoreLibrarySpecUserRestrictions(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		allowed bool
	}{
		{
			name:    "safe User lookup with safe where and sort allowed",
			body:    `{"root":{"type":"User","projection":["Id","UserId","FirstName","Active"],"where":{"and":[{"field":"Active","op":"eq","value":true},{"field":"UserId","op":"ilike","value":"%dr%"}]}},"sort":"FirstName ASC"}`,
			allowed: true,
		},
		{
			name:    "unsafe User where field rejected",
			body:    `{"root":{"type":"User","projection":["Id","UserId"],"where":{"field":"Preferences","op":"ilike","value":"%secret%"}}}`,
			allowed: false,
		},
		{
			name:    "unsafe User sort field rejected",
			body:    `{"root":{"type":"User","projection":["Id","UserId"]},"sort":"-Phone"}`,
			allowed: false,
		},
		{
			name:    "implied AssignedUser join without explicit safe projection rejected",
			body:    `{"root":{"type":"ServiceRequest","joins":{"AssignedUser":{}}}}`,
			allowed: false,
		},
		{
			name:    "parent where probing non-safe field on joined AssignedUser rejected",
			body:    `{"root":{"type":"ServiceRequest","joins":{"AssignedUser":{"type":"User","projection":["Id","UserId"]}},"where":{"field":"AssignedUser.Phone","op":"ilike","value":"%9%"}}}`,
			allowed: false,
		},
		{
			name:    "subquery User where validated without breaking outer ServiceRequest sort",
			body:    `{"root":{"type":"ServiceRequest","where":{"field":"AssignedUserId","op":"in_subquery","subquery":{"root":{"type":"User","projection":["Id"],"where":{"field":"Active","op":"eq","value":true}}}}},"sort":"OpeningDate DESC"}`,
			allowed: true,
		},
		{
			name:    "subquery User unsafe where rejected",
			body:    `{"root":{"type":"ServiceRequest","where":{"field":"AssignedUserId","op":"in_subquery","subquery":{"root":{"type":"User","projection":["Id"],"where":{"field":"Preferences","op":"ilike","value":"%x%"}}}}}}`,
			allowed: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, msg := thesvcs.ValidateBusinessCoreLibrarySpec([]byte(tc.body))
			if got != tc.allowed {
				t.Fatalf("got allowed=%v (msg=%q), want %v", got, msg, tc.allowed)
			}
		})
	}
}

func TestAccessControlMetadataAndResolveEntityTable(t *testing.T) {
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil || coreMod == nil {
		t.Fatalf("core module unavailable: %v", cerr)
	}

	userTbl := coreMod.ResolveEntityTable("User")
	if userTbl == nil {
		t.Fatal("expected User table")
	}
	if userTbl.GetAppAccess() != shared.AccessNone || userTbl.GetLibraryAccess() != shared.AccessSafeFields || userTbl.IsGrantable() {
		t.Fatalf("unexpected User AccessControl: app=%q library=%q grantable=%v",
			userTbl.GetAppAccess(), userTbl.GetLibraryAccess(), userTbl.IsGrantable())
	}
	for _, safe := range []string{"UserId", "user_id", "firstname", "Email", "Active"} {
		if !userTbl.IsSafeLibraryField(safe) {
			t.Errorf("expected User.IsSafeLibraryField(%q) = true", safe)
		}
	}
	for _, unsafe := range []string{"Preferences", "Phone", "PrimaryPhone", "PasswordHash"} {
		if userTbl.IsSafeLibraryField(unsafe) {
			t.Errorf("expected User.IsSafeLibraryField(%q) = false", unsafe)
		}
	}

	ugTbl := coreMod.ResolveEntityTable("ug")
	if ugTbl == nil || ugTbl.GetAppAccess() != shared.AccessRead || ugTbl.GetMaxAppDepth() != 1 || !ugTbl.IsGrantable() {
		t.Fatalf("unexpected UserGroup AccessControl: tbl=%v", ugTbl)
	}

	rpTbl := coreMod.ResolveEntityTable("rp")
	if rpTbl == nil || rpTbl.GetAppAccess() != shared.AccessNone || rpTbl.IsGrantable() {
		t.Fatalf("unexpected RolePermission AccessControl: tbl=%v", rpTbl)
	}

	tTbl := coreMod.ResolveEntityTable("Tenant")
	if tTbl == nil || tTbl.GetAppAccess() != shared.AccessRead || tTbl.GetLibraryAccess() != shared.AccessNone || tTbl.IsGrantable() {
		t.Fatalf("unexpected Tenant AccessControl: tbl=%v", tTbl)
	}

	srTbl := coreMod.ResolveEntityTable("ServiceRequest")
	if srTbl == nil || srTbl.AccessControl != nil || srTbl.GetAppAccess() != shared.AccessAll || srTbl.GetLibraryAccess() != shared.AccessAll || !srTbl.IsGrantable() {
		t.Fatalf("unexpected ServiceRequest default AccessControl: tbl=%v", srTbl)
	}

	aliasCases := map[string]string{
		"u":               "User",
		"users":           "User",
		"AssignedUser":    "User",
		"rp":              "RolePermission",
		"rolepermissions": "RolePermission",
		"ug":              "UserGroup",
		"passwords":       "UserPassword",
		"scu":             "SelfCareUser",
		"scp":             "SelfCarePassword",
	}
	for token, want := range aliasCases {
		gotTbl := coreMod.ResolveEntityTable(token)
		if gotTbl == nil || gotTbl.TypeName != want {
			gotName := "<nil>"
			if gotTbl != nil {
				gotName = gotTbl.TypeName
			}
			t.Errorf("ResolveEntityTable(%q) = %s, want %s", token, gotName, want)
		}
	}
}
