package vapp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	_ "valluvapp/modules/core"
	"valluvapp/thesvcs"
)

func TestCoreRegistryAndConfigHelpers(t *testing.T) {
	key1 := "testprefix1:TenantAlpha"
	key2 := "testprefix2:UserBeta"
	_ = core.RegisterItem(key1, &coremodel.Tenant{})
	_ = core.RegisterItem(key2, &coremodel.User{})
	defer core.DeregisterItem(key1)
	defer core.DeregisterItem(key2)

	types := core.GetRegisteredTypes("testprefix1")
	if _, ok := types[key1]; !ok {
		t.Fatalf("expected %q in GetRegisteredTypes(\"testprefix1\"), got keys=%v", key1, types)
	}
	if _, ok := types[key2]; ok {
		t.Fatalf("did not expect %q in GetRegisteredTypes(\"testprefix1\")", key2)
	}

	names := core.GetRegisteredNames()
	if slices.Contains(names, "") {
		t.Fatalf("GetRegisteredNames() must not contain empty entries: %v", names)
	}
	if !slices.Contains(names, key1) || !slices.Contains(names, key2) {
		t.Fatalf("GetRegisteredNames() missing registered keys: %v", names)
	}

	defaultCfg := core.TenantConfig{Mnemonic: "demo"}
	if got := defaultCfg.GetLimitPerFetch(); got != core.DEFAULT_LIMIT_PER_FETCH {
		t.Fatalf("default GetLimitPerFetch() = %d, want %d", got, core.DEFAULT_LIMIT_PER_FETCH)
	}
	if got := defaultCfg.GetPageSize(); got != core.DEFAULT_PAGE_SIZE {
		t.Fatalf("default GetPageSize() = %d, want %d", got, core.DEFAULT_PAGE_SIZE)
	}
	if !defaultCfg.HasModule("core") || !defaultCfg.HasModule("batch") || !defaultCfg.HasModule("agent") {
		t.Fatal("expected default platform modules to be allowed")
	}
	if defaultCfg.HasModule("hcpayer") {
		t.Fatal("did not expect unlicensed module hcpayer to be allowed")
	}

	licensedCfg := core.TenantConfig{
		Mnemonic:      "demo",
		LimitPerFetch: 75,
		PageSize:      15,
		Modules:       []core.ModuleConfig{{Name: "hcpayer"}},
	}
	if !licensedCfg.HasModule("HCPAYER") {
		t.Fatal("expected case-insensitive HasModule match for licensed module")
	}
	ctx := core.WithTenantConfig(core.WithUserId(context.Background(), "  alice  "), licensedCfg)
	if got := core.ResolveLimitPerFetch(ctx); got != 75 {
		t.Fatalf("ResolveLimitPerFetch(ctx) = %d, want 75", got)
	}
	if got := core.ResolvePageSize(ctx); got != 15 {
		t.Fatalf("ResolvePageSize(ctx) = %d, want 15", got)
	}
	if got := core.ResolveActor(ctx); got != "alice" {
		t.Fatalf("ResolveActor(ctx) = %q, want %q", got, "alice")
	}
	if got := core.ResolveActor(context.Background()); got == "" {
		t.Fatal("expected non-empty fallback actor from ResolveActor(Background)")
	}
}

func TestPasswordPolicyAndAdminContract(t *testing.T) {
	if common.MinPasswordLength != 8 {
		t.Fatalf("MinPasswordLength = %d, want 8", common.MinPasswordLength)
	}

	// Verify salted bcrypt hashes differ for identical plaintext and validate via VerifyPassword
	h1, err := common.HashPassword("SecretPass123!")
	if err != nil {
		t.Fatalf("HashPassword h1 failed: %v", err)
	}
	h2, err := common.HashPassword("SecretPass123!")
	if err != nil {
		t.Fatalf("HashPassword h2 failed: %v", err)
	}
	if strings.EqualFold(h1, h2) {
		t.Fatalf("expected salted bcrypt hashes to differ, got identical %q", h1)
	}
	if ok, _ := common.VerifyPassword(h1, "SecretPass123!"); !ok {
		t.Fatal("expected VerifyPassword(h1, plaintext) = true")
	}
	if ok, _ := common.VerifyPassword(h2, "SecretPass123!"); !ok {
		t.Fatal("expected VerifyPassword(h2, plaintext) = true")
	}

	// Input validation without DB mutations
	if _, cerr := modules.AdminSetAccountPassword(context.Background(), "bogus", 1, "ValidPass123", "", ""); cerr == nil {
		t.Fatal("expected error for invalid AccountKind")
	}
	if _, cerr := modules.AdminSetAccountPassword(context.Background(), modules.AccountKindStaff, 0, "ValidPass123", "", ""); cerr == nil {
		t.Fatal("expected error for zero accountPK")
	}
	if _, cerr := modules.AdminSetAccountPassword(context.Background(), modules.AccountKindStaff, 1, "short", "", ""); cerr == nil {
		t.Fatal("expected error for short password")
	}
	if _, cerr := modules.AdminSetAccountPassword(context.Background(), modules.AccountKindSelfCare, 1, "ValidPass123", "", ""); cerr == nil || cerr.Code() != core.ErrAuthorization {
		t.Fatalf("expected ErrAuthorization when self-care disabled, got %v", cerr)
	}
	if _, cerr := modules.ChangePassword(context.Background(), "demo", "jdoe", "OldPass123", "short"); cerr == nil {
		t.Fatal("expected ChangePassword short-password error")
	}
	if _, cerr := modules.ChangePassword(context.Background(), "demo", "jdoe", "SamePass123", "SamePass123"); cerr == nil {
		t.Fatal("expected ChangePassword reuse error")
	}
	if _, cerr := modules.ChangeSelfCarePassword(context.Background(), "demo", "cust1", "SamePass123", "SamePass123"); cerr == nil {
		t.Fatal("expected ChangeSelfCarePassword reuse error")
	}

	// Verify CoreModule.ResolveEntityTable covers previous hardcoded aliases
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil || coreMod == nil {
		t.Fatalf("core module unavailable: %v", cerr)
	}
	expected := map[string]string{
		"sr":                 "ServiceRequest",
		"servicerequest":     "ServiceRequest",
		"service_request":    "ServiceRequest",
		"up":                 "UserPassword",
		"user_password":      "UserPassword",
		"userpassword":       "UserPassword",
		"scp":                "SelfCarePassword",
		"self_care_password": "SelfCarePassword",
		"selfcarepassword":   "SelfCarePassword",
	}
	for tok, want := range expected {
		tbl := coreMod.ResolveEntityTable(tok)
		if tbl == nil || tbl.TypeName != want {
			t.Fatalf("ResolveEntityTable(%q) = %v, want %s", tok, tbl, want)
		}
	}

	// Verify /api/:mnemonic/admin/set-password route registration and health endpoint without DB calls
	_, engine, _ := thesvcs.CreateAdminEngine(context.Background(), common.GinConfig{
		Port:          "0",
		Mode:          gin.TestMode,
		Recover:       false,
		DefaultLocale: "en-US",
	}, core.TenantConfig{Mnemonic: "demo"})

	var foundSetPwd bool
	for _, rt := range engine.Routes() {
		if rt.Method == http.MethodPost && rt.Path == "/api/:mnemonic/admin/set-password" {
			foundSetPwd = true
			break
		}
	}
	if !foundSetPwd {
		t.Fatal("expected POST /api/:mnemonic/admin/set-password route to be registered on admin engine")
	}

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health status = %d, want 200", rec.Code)
	}

	// Verify isolated self-care engine routes and /health without DB calls
	_, selfEngine, _ := thesvcs.CreateSelfEngine(context.Background(), common.GinConfig{
		Port:          "0",
		Mode:          gin.TestMode,
		Recover:       false,
		DefaultLocale: "en-US",
	}, core.TenantConfig{Mnemonic: "demo"})

	requiredSelfRoutes := map[string]string{
		http.MethodGet + " /api/:mnemonic/sc/info":             "GET /info",
		http.MethodPost + " /api/:mnemonic/sc/login":           "POST /login",
		http.MethodGet + " /api/:mnemonic/sc/me":               "GET /me",
		http.MethodGet + " /api/:mnemonic/sc/records/:entity":  "GET /records/:entity",
		http.MethodGet + " /api/:mnemonic/sc/sr":               "GET /sr",
	}
	seenSelf := make(map[string]bool)
	for _, rt := range selfEngine.Routes() {
		seenSelf[rt.Method+" "+rt.Path] = true
	}
	for k, desc := range requiredSelfRoutes {
		if !seenSelf[k] {
			t.Fatalf("expected %s route (%s) to be registered on self-care engine", desc, k)
		}
	}
	scHealthRec := httptest.NewRecorder()
	selfEngine.ServeHTTP(scHealthRec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if scHealthRec.Code != http.StatusOK {
		t.Fatalf("selfEngine GET /health status = %d, want 200", scHealthRec.Code)
	}
}
