package vapp_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/modules/agent"
	"valluvapp/persistence"
	"valluvapp/thesvcs"

	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/batchmodel"
	_ "valluvapp/dmodels/coremodel"
	_ "valluvapp/dmodels/finrbankmodel"
	_ "valluvapp/dmodels/hcpayermodel"
	_ "valluvapp/dmodels/hcprovidermodel"
	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/batch"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"
)

type selfRootMapping struct {
	Module      string
	Entity      string
	MatchFields []string
	Hidden      []string
}

var defaultSyntheticSelfCareMapping = selfRootMapping{
	Module:      "hcpayer",
	Entity:      "Subscriber",
	MatchFields: []string{"MemberNumber", "DateOfBirth", "Email"},
	Hidden:      []string{"BrokerAgent", "AgentCommission"},
}

func selfTestEnsureDBOrSkip(t *testing.T) (core.SystemContext, *persistence.DBContext) {
	t.Helper()
	sysCtx := core.GetSysContext()
	dbCtx, derr := persistence.GetDatabase(sysCtx)
	if derr != nil || dbCtx == nil || dbCtx.DB == nil {
		t.Skipf("skipping live-DB self-care test (database unavailable: %v)", derr)
	}
	if err := dbCtx.DB.PingContext(sysCtx); err != nil {
		t.Skipf("skipping live-DB self-care test (DB ping failed: %v)", err)
	}
	// Verify self_care_user table exists (translatetodb migrated)
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil || coreMod == nil {
		t.Skip("core module unavailable")
	}
	testSQL, testArgs, berr := dbCtx.Engine.BuildSearchCountQuery(coreMod.GetSchema(), "root", map[string]any{
		"root": map[string]any{"type": "SelfCareUser"},
	})
	if berr != nil {
		t.Skipf("SelfCareUser schema unavailable: %v", berr)
	}
	var cnt int64
	if qerr := dbCtx.DB.QueryRowContext(sysCtx, testSQL, testArgs...).Scan(&cnt); qerr != nil {
		t.Skipf("core.self_care_user table not migrated yet (%v); run translatetodb -delta -execute first", qerr)
	}
	return sysCtx, dbCtx
}

func selfTestFetchActiveTenants(t *testing.T, sysCtx core.SystemContext, dbCtx *persistence.DBContext) []*coremodel.Tenant {
	t.Helper()
	coreMod, cerr := modules.GetCoreModule()
	require.NoError(t, cerr)
	resp := coreMod.Execute(core.WithAuthChannel(sysCtx, core.ChannelInternal), &modules.Request{
		Path:   "/t",
		Method: http.MethodGet,
		Params: map[string][]string{"page_size": {"100"}, "depth": {"0"}},
	})
	require.NotNil(t, resp)
	require.NoError(t, resp.Error)
	tenants, _, err := modules.Extract[coremodel.Tenant](resp.Payload)
	require.NoError(t, err)
	return tenants
}

func selfTestResolveMappingForTenant(tenant *coremodel.Tenant) (selfRootMapping, bool) {
	if tenant == nil {
		return selfRootMapping{}, false
	}
	cfg, err := core.AsConfig(tenant.Config)
	if err != nil || cfg.SelfCare == nil || !cfg.SelfCare.IsEnabled() {
		return selfRootMapping{}, false
	}
	return selfRootMapping{
		Module:      strings.ToLower(strings.TrimSpace(cfg.SelfCare.RootModule)),
		Entity:      strings.TrimSpace(cfg.SelfCare.RootEntity),
		MatchFields: cfg.SelfCare.MatchFields,
		Hidden:      cfg.SelfCare.HiddenEntities,
	}, true
}

func selfTestContextForTenant(ctx context.Context, tenant *coremodel.Tenant) (context.Context, core.TenantConfig) {
	cfg, _ := core.AsConfig(tenant.Config)
	if cfg.Mnemonic == "" {
		cfg.Mnemonic = tenant.Mnemonic
	}
	ctx = core.WithValue(ctx, coremodel.TenantKey, *tenant)
	ctx = core.WithTenantConfig(ctx, cfg)
	ctx = core.WithTenantMnemonic(ctx, tenant.Mnemonic)
	return ctx, cfg
}

func selfTestSyntheticContextWithSelfCare(ctx context.Context, tenant *coremodel.Tenant, mapping selfRootMapping) (context.Context, core.TenantConfig) {
	cfg, _ := core.AsConfig(tenant.Config)
	if cfg.Mnemonic == "" {
		cfg.Mnemonic = tenant.Mnemonic
	}
	chatOn := true
	chatSR := true
	cfg.SelfCare = &core.SelfCareConfig{
		Enabled:             true,
		SelfRegisterEnabled: true,
		RootModule:          mapping.Module,
		RootEntity:          mapping.Entity,
		MatchFields:         mapping.MatchFields,
		HiddenEntities:      mapping.Hidden,
		ChatEnabled:         &chatOn,
		ChatAllowSRCreate:   &chatSR,
	}
	ctx = core.WithValue(ctx, coremodel.TenantKey, *tenant)
	ctx = core.WithTenantConfig(ctx, cfg)
	ctx = core.WithTenantMnemonic(ctx, tenant.Mnemonic)
	return ctx, cfg
}

func selfTestSanitizeAlphaNum(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte(c + ('a' - 'A'))
		} else if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func selfTestBuildLoginID(firstName, lastName, tenantMnemonic string, rootID uint64, used map[string]bool) string {
	fn := selfTestSanitizeAlphaNum(firstName)
	ln := selfTestSanitizeAlphaNum(lastName)
	var base string
	switch {
	case fn != "" && ln != "":
		base = fn + "_" + ln
	case fn != "":
		base = fn
	case ln != "":
		base = ln
	default:
		base = fmt.Sprintf("cust_%d", rootID)
	}
	if len(base) < 3 {
		base = fmt.Sprintf("%s_%d", base, rootID)
	}
	if strings.HasPrefix(base, "sys") {
		base = "u_" + base
	}
	if strings.EqualFold(base, strings.TrimSpace(tenantMnemonic)) {
		base = base + "_sc"
	}
	if len(base) > 56 {
		base = base[:56]
	}
	candidate := base
	for suffix := 2; used[strings.ToLower(candidate)] || strings.EqualFold(candidate, tenantMnemonic); suffix++ {
		candidate = fmt.Sprintf("%s_%d", base, suffix)
	}
	used[strings.ToLower(candidate)] = true
	return candidate
}

func selfTestCountTableRows(t *testing.T, ctx context.Context, dbCtx *persistence.DBContext, modName, entityType string, tenantID uint64) int64 {
	t.Helper()
	mod, cerr := modules.GetModule(modName)
	require.NoError(t, cerr)
	sqlStr, args, err := dbCtx.Engine.BuildSearchCountQuery(mod.GetSchema(), "root", map[string]any{
		"root": map[string]any{
			"type": entityType,
			"where": map[string]any{
				"and": []any{
					map[string]any{"op": "eq", "field": "TenantId", "value": tenantID},
				},
			},
		},
	})
	require.NoError(t, err)
	var cnt int64
	require.NoError(t, dbCtx.DB.QueryRowContext(ctx, sqlStr, args...).Scan(&cnt))
	return cnt
}

func selfTestRandomSuffix() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	v := int64(100000)
	if n != nil {
		v += n.Int64()
	}
	return fmt.Sprintf("%d", v)
}

func selfTestDoJSONReq(t *testing.T, handler http.Handler, ctx context.Context, method, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, path, &buf)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, ck := range cookies {
		if ck != nil {
			req.AddCookie(ck)
		}
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func TestSelf_ProvisionThirtyPercent(t *testing.T) {
	sysCtx, dbCtx := selfTestEnsureDBOrSkip(t)
	tenants := selfTestFetchActiveTenants(t, sysCtx, dbCtx)
	if len(tenants) == 0 {
		t.Skip("no active tenants found in DB to provision self-care users")
	}

	coreMod, cerr := modules.GetCoreModule()
	require.NoError(t, cerr)
	_, selfEngine, _ := thesvcs.CreateSelfEngine(sysCtx, common.GinConfig{Mode: "test"}, sysCtx.GetConfig())

	provisionedAny := false
	for _, tenant := range tenants {
		mapping, ok := selfTestResolveMappingForTenant(tenant)
		if !ok {
			// Verify non-self-care tenants have 0 SelfCareUser rows and block self-care provisioning/endpoints
			disabledCtx, _ := selfTestContextForTenant(sysCtx, tenant)
			require.Equal(t, int64(0), selfTestCountTableRows(t, disabledCtx, dbCtx, "core", "SelfCareUser", tenant.Id),
				"tenant %s does not have selfcare enabled and must have 0 SelfCareUser rows", tenant.Mnemonic)

			infoRR := selfTestDoJSONReq(t, selfEngine, disabledCtx, http.MethodGet,
				fmt.Sprintf("/api/%s/sc/info", tenant.Mnemonic), nil)
			require.Equal(t, http.StatusNotFound, infoRR.Code,
				"tenant %s must return 404 on /sc/info when selfcare is disabled", tenant.Mnemonic)

			badPayload, _ := json.Marshal(map[string]any{
				"LoginId":      "blocked_user",
				"FirstName":    "Blocked",
				"LastName":     "User",
				"Email":        "blocked@example.test",
				"RootModule":   "core",
				"RootEntity":   "Subscriber",
				"RootEntityId": 1,
				"VerifiedVia":  "ADMIN_PROVISIONED",
			})
			createResp := coreMod.Execute(core.WithAuthChannel(core.WithUserId(disabledCtx, tenant.Mnemonic), core.ChannelInternal), &modules.Request{
				Path:   "/scu",
				Method: http.MethodPost,
				Body:   badPayload,
			})
			require.NotNil(t, createResp)
			require.Error(t, createResp.Error, "tenant %s must reject /scu creation when selfcare is disabled", tenant.Mnemonic)
			continue
		}
		domMod, derr := modules.GetModule(mapping.Module)
		if derr != nil || domMod == nil || domMod.GetSchema() == nil {
			continue
		}

		tCtx, _ := selfTestContextForTenant(sysCtx, tenant)

		// Snapshot internal RBAC/User table counts BEFORE provisioning
		usersBefore := selfTestCountTableRows(t, tCtx, dbCtx, "core", "User", tenant.Id)
		rolesBefore := selfTestCountTableRows(t, tCtx, dbCtx, "core", "Role", tenant.Id)
		groupsBefore := selfTestCountTableRows(t, tCtx, dbCtx, "core", "UserGroup", tenant.Id)

		// Fetch all active root entity rows (including FirstName, LastName, optional Email/Phone) for this tenant
		rootTbl, _ := domMod.GetSchema().GetTableForName(mapping.Entity)
		hasEmailCol := rootTbl != nil && func() bool { _, ok := rootTbl.GetColumn("Email", "email"); return ok }()
		hasPhoneCol := rootTbl != nil && func() bool { _, ok := rootTbl.GetColumn("Phone", "phone"); return ok }()
		hasPrimaryPhoneCol := !hasPhoneCol && rootTbl != nil && func() bool { _, ok := rootTbl.GetColumn("PrimaryPhone", "primary_phone"); return ok }()

		proj := []string{"Id", "FirstName", "LastName"}
		if hasEmailCol {
			proj = append(proj, "Email")
		}
		if hasPhoneCol {
			proj = append(proj, "Phone")
		} else if hasPrimaryPhoneCol {
			proj = append(proj, "PrimaryPhone")
		}

		rootWhere := []any{
			map[string]any{"op": "eq", "field": "TenantId", "value": tenant.Id},
		}
		if modules.HasActiveColumn(rootTbl) {
			rootWhere = append(rootWhere, map[string]any{"op": "eq", "field": core.ACTIVE_ATTR_NAME, "value": true})
		}
		rootSQL, rootArgs, berr := dbCtx.Engine.BuildSearchWindowQuery(domMod.GetSchema(), "root", map[string]any{
			"root": map[string]any{
				"type":       mapping.Entity,
				"projection": proj,
				"where":      map[string]any{"and": rootWhere},
			},
		}, "Id", 5000, 0)
		require.NoError(t, berr)

		type rootSeedRec struct {
			id                         uint64
			firstName, lastName, email string
			phone                      string
		}
		rows, qerr := dbCtx.DB.QueryContext(tCtx, rootSQL, rootArgs...)
		require.NoError(t, qerr)
		var rootRecords []rootSeedRec
		for rows.Next() {
			var id uint64
			var fn, ln string
			var em, ph *string
			scanDest := []any{&id, &fn, &ln}
			if hasEmailCol {
				scanDest = append(scanDest, &em)
			}
			if hasPhoneCol || hasPrimaryPhoneCol {
				scanDest = append(scanDest, &ph)
			}
			if rows.Scan(scanDest...) == nil && id > 0 {
				rec := rootSeedRec{id: id, firstName: strings.TrimSpace(fn), lastName: strings.TrimSpace(ln)}
				if em != nil {
					rec.email = strings.TrimSpace(*em)
				}
				if ph != nil {
					rec.phone = strings.TrimSpace(*ph)
				}
				rootRecords = append(rootRecords, rec)
			}
		}
		rows.Close()

		if len(rootRecords) == 0 {
			t.Logf("tenant %q has 0 active %s rows; skipping", tenant.Mnemonic, mapping.Entity)
			continue
		}

		// Inspect existing SelfCareUser bindings for this tenant
		existingSQL, existingArgs, eberr := dbCtx.Engine.BuildSearchWindowQuery(coreMod.GetSchema(), "root", map[string]any{
			"root": map[string]any{
				"type":       "SelfCareUser",
				"projection": []string{"Id", "RootEntityId", "LoginId"},
				"where": map[string]any{
					"and": []any{
						map[string]any{"op": "eq", "field": "TenantId", "value": tenant.Id},
						map[string]any{"op": "eq", "field": core.ACTIVE_ATTR_NAME, "value": true},
						map[string]any{"op": "eq", "field": "RootModule", "value": mapping.Module},
						map[string]any{"op": "eq", "field": "RootEntity", "value": mapping.Entity},
					},
				},
			},
		}, "Id", 5000, 0)
		require.NoError(t, eberr)
		erows, eqerr := dbCtx.DB.QueryContext(tCtx, existingSQL, existingArgs...)
		require.NoError(t, eqerr)
		boundRoots := make(map[uint64]string)
		usedLogins := make(map[string]bool)
		for erows.Next() {
			var scID, rootID uint64
			var loginID string
			if erows.Scan(&scID, &rootID, &loginID) == nil && rootID > 0 {
				boundRoots[rootID] = loginID
				usedLogins[strings.ToLower(strings.TrimSpace(loginID))] = true
			}
		}
		erows.Close()

		targetCount := int(math.Round(float64(len(rootRecords)) * 0.30))
		if targetCount < 1 {
			targetCount = 1
		}

		todayStr := core.ToDate(time.Now().UTC()).Format(time.DateOnly)
		var sampleLogin, samplePass string
		var sampleRootID uint64

		// Deterministic stride selection across active root records until targetCount (~30%) are provisioned
		for idx, rec := range rootRecords {
			if len(boundRoots) >= targetCount {
				break
			}
			if _, exists := boundRoots[rec.id]; exists {
				continue
			}
			// Stride roughly every 3rd record first, then fill if needed
			if idx%3 != 0 && len(rootRecords)-idx > targetCount-len(boundRoots) {
				continue
			}

			loginID := selfTestBuildLoginID(rec.firstName, rec.lastName, tenant.Mnemonic, rec.id, usedLogins)
			pass := loginID + "#2026"
			pwdHash, herr := common.HashPassword(pass)
			require.NoError(t, herr)

			firstName := rec.firstName
			if firstName == "" {
				firstName = mapping.Entity
			}
			lastName := rec.lastName
			if lastName == "" {
				lastName = fmt.Sprintf("Member%d", rec.id)
			}
			email := rec.email
			if email == "" {
				email = fmt.Sprintf("%s@%s.selfcare.test", loginID, tenant.Mnemonic)
			}

			payloadMap := map[string]any{
				"LoginId":      loginID,
				"FirstName":    firstName,
				"LastName":     lastName,
				"Email":        email,
				"RootModule":   mapping.Module,
				"RootEntity":   mapping.Entity,
				"RootEntityId": rec.id,
				"VerifiedVia":  "ADMIN_PROVISIONED",
				"Since":        todayStr,
				"Passwords": []map[string]any{
					{"PasswordHash": pwdHash, "Since": todayStr},
				},
			}
			if rec.phone != "" {
				payloadMap["Phone"] = rec.phone
			}
			bodyBytes, merr := json.Marshal(payloadMap)
			require.NoError(t, merr)

			resp := coreMod.Execute(core.WithAuthChannel(core.WithUserId(tCtx, tenant.Mnemonic), core.ChannelInternal), &modules.Request{
				Path:   "/scu",
				Method: http.MethodPost,
				Body:   bodyBytes,
			})
			require.NotNil(t, resp)
			require.NoError(t, resp.Error, "failed provisioning SelfCareUser %s", loginID)
			boundRoots[rec.id] = loginID
			if sampleLogin == "" {
				sampleLogin = loginID
				samplePass = pass
				sampleRootID = rec.id
			}
			provisionedAny = true
		}

		// Assert ZERO side effects on internal staff User, Role, UserGroup tables
		require.Equal(t, usersBefore, selfTestCountTableRows(t, tCtx, dbCtx, "core", "User", tenant.Id), "core.user must remain untouched")
		require.Equal(t, rolesBefore, selfTestCountTableRows(t, tCtx, dbCtx, "core", "Role", tenant.Id), "core.role must remain untouched")
		require.Equal(t, groupsBefore, selfTestCountTableRows(t, tCtx, dbCtx, "core", "UserGroup", tenant.Id), "core.user_group must remain untouched")
		require.GreaterOrEqual(t, len(boundRoots), targetCount, "expected ~30%% provisioning coverage for %s", tenant.Mnemonic)

		t.Logf("Tenant %-10s (%s.%s): activeRoots=%d, provisioned=%d (~%.1f%%)",
			tenant.Mnemonic, mapping.Module, mapping.Entity, len(rootRecords), len(boundRoots),
			100.0*float64(len(boundRoots))/float64(len(rootRecords)))

		if sampleLogin != "" {
			t.Logf("Sample credential -> mnemonic=%s loginId=%s password=%s (bound %s #%d)",
				tenant.Mnemonic, sampleLogin, samplePass, mapping.Entity, sampleRootID)
			loginRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost,
				fmt.Sprintf("/api/%s/sc/login", tenant.Mnemonic),
				map[string]any{"mnemonic": tenant.Mnemonic, "loginId": sampleLogin, "password": samplePass})
			require.Equal(t, http.StatusOK, loginRR.Code, loginRR.Body.String())

			var scCookie *http.Cookie
			for _, ck := range loginRR.Result().Cookies() {
				if ck.Name == "sc_token" {
					scCookie = ck
				}
			}
			require.NotNil(t, scCookie)

			meRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/me", tenant.Mnemonic), nil, scCookie)
			require.Equal(t, http.StatusOK, meRR.Code, meRR.Body.String())
		}
	}

	if !provisionedAny {
		t.Log("All eligible domain tenants already satisfied >=30% self-care user coverage.")
	}
}

func TestSelf_RealmAndIdentityIsolation(t *testing.T) {
	sysCtx := core.GetSysContext()
	// 1. Validate static/in-memory engine + JWT realm minting and cross-plane rejections
	_, appEngine, _ := thesvcs.CreateEngine(sysCtx, common.GinConfig{Mode: "test"}, sysCtx.GetConfig())
	_, adminEngine, _ := thesvcs.CreateAdminEngine(sysCtx, common.GinConfig{Mode: "test"}, sysCtx.GetConfig())
	_, selfEngine, _ := thesvcs.CreateSelfEngine(sysCtx, common.GinConfig{Mode: "test"}, sysCtx.GetConfig())

	// Use an active DB tenant if present; else verify token + handler enforcement via synthetic tenant context
	dbCtx, derr := persistence.GetDatabase(sysCtx)
	var tenant *coremodel.Tenant
	mapping := defaultSyntheticSelfCareMapping
	if derr == nil && dbCtx != nil && dbCtx.DB != nil && dbCtx.DB.PingContext(sysCtx) == nil {
		for _, cand := range selfTestFetchActiveTenants(t, sysCtx, dbCtx) {
			if m, ok := selfTestResolveMappingForTenant(cand); ok {
				tenant = cand
				mapping = m
				break
			}
		}
	}
	var tCtx context.Context
	if tenant == nil {
		tenant = &coremodel.Tenant{
			Mnemonic: "ayush",
			Name:     "Ayush Test",
		}
		tenant.Id = 1
		tenant.Active = true
		tCtx, _ = selfTestSyntheticContextWithSelfCare(sysCtx, tenant, mapping)
	} else {
		tCtx, _ = selfTestContextForTenant(sysCtx, tenant)
	}

	scToken, scErr := common.GenerateSelfCareToken(tCtx, 777, "cust.isolated", "Isolated Customer", 15*time.Minute, "sess_sc", mapping.Module, mapping.Entity, 1)
	require.NoError(t, scErr)
	appToken, appErr := common.GenerateTokenWithRealm(tCtx, "staffuser", "Staff User", 15*time.Minute, "sess_app", core.AUTH_MODE_LOCAL, core.REALM_APP)
	require.NoError(t, appErr)
	adminToken, admErr := common.GenerateTokenWithRealm(tCtx, tenant.Mnemonic, "Admin", 15*time.Minute, "sess_adm", core.AUTH_MODE_LOCAL, core.REALM_ADMIN)
	require.NoError(t, admErr)

	// Self-care token MUST be rejected if presented as auth_token on business plane or admin_token on admin plane
	rrAppWithSelf := selfTestDoJSONReq(t, appEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/info", tenant.Mnemonic), nil,
		&http.Cookie{Name: "auth_token", Value: scToken})
	require.Equal(t, http.StatusForbidden, rrAppWithSelf.Code)

	rrAdminWithSelf := selfTestDoJSONReq(t, adminEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/admin/info", tenant.Mnemonic), nil,
		&http.Cookie{Name: "admin_token", Value: scToken})
	require.Equal(t, http.StatusForbidden, rrAdminWithSelf.Code)

	// Business & Admin tokens MUST be rejected on self-care /sc/*
	rrSelfWithApp := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/me", tenant.Mnemonic), nil,
		&http.Cookie{Name: "sc_token", Value: appToken})
	require.Equal(t, http.StatusForbidden, rrSelfWithApp.Code)

	rrSelfWithAdmin := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/me", tenant.Mnemonic), nil,
		&http.Cookie{Name: "sc_token", Value: adminToken})
	require.Equal(t, http.StatusForbidden, rrSelfWithAdmin.Code)

	// Business plane (/s/core/scu and /s/core/scp) MUST block direct access
	rrAppScu := selfTestDoJSONReq(t, appEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/s/core/scu", tenant.Mnemonic), nil,
		&http.Cookie{Name: "auth_token", Value: appToken})
	require.Equal(t, http.StatusForbidden, rrAppScu.Code)

	rrAppScp := selfTestDoJSONReq(t, appEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/s/core/scp", tenant.Mnemonic), nil,
		&http.Cookie{Name: "auth_token", Value: appToken})
	require.Equal(t, http.StatusForbidden, rrAppScp.Code)
}

func TestSelf_RegistrationAndPasswordLifecycle(t *testing.T) {
	sysCtx, dbCtx := selfTestEnsureDBOrSkip(t)
	tenants := selfTestFetchActiveTenants(t, sysCtx, dbCtx)

	var targetTenant *coremodel.Tenant
	var targetMod modules.DomainModule
	for _, tnt := range tenants {
		if m, ok := selfTestResolveMappingForTenant(tnt); ok && m.Module == "hcpayer" {
			mod, merr := modules.GetModule("hcpayer")
			if merr == nil && mod != nil {
				targetTenant = tnt
				targetMod = mod
				break
			}
		}
	}
	if targetTenant == nil {
		t.Skip("no active hcpayer selfcare-enabled tenant available for self-registration verification test")
	}

	tCtx, _ := selfTestContextForTenant(sysCtx, targetTenant)
	_, selfEngine, _ := thesvcs.CreateSelfEngine(sysCtx, common.GinConfig{Mode: "test"}, sysCtx.GetConfig())
	coreMod, cerr := modules.GetCoreModule()
	require.NoError(t, cerr)

	// Create an isolated synthetic Subscriber + clean up via soft-delete at end
	sfx := selfTestRandomSuffix()
	memNum := "MBR-SELFTEST-" + sfx
	email := "regtest+" + sfx + "@example.test"
	subPayload, _ := json.Marshal(map[string]any{
		"MemberNumber": memNum,
		"IdType":       "SSN",
		"IdValue":      "99-" + sfx,
		"FirstName":    "SelfReg",
		"LastName":     "Subscriber",
		"DateOfBirth":  "1990-05-15T00:00:00Z",
		"Email":        email,
		"Since":        core.ToDate(time.Now().UTC()).Format(time.DateOnly),
	})
	actorCtx := core.WithAuthChannel(core.WithUserId(tCtx, targetTenant.Mnemonic), core.ChannelInternal)
	subResp := targetMod.Execute(actorCtx, &modules.Request{
		Path: "/Subscriber", Method: http.MethodPost, Body: subPayload,
	})
	require.NotNil(t, subResp)
	if subResp.Error != nil {
		t.Skipf("unable to create temporary hcpayer.Subscriber fixture: %v", subResp.Error)
	}
	rawSub, _ := json.Marshal(subResp.Payload)
	var subMap map[string]any
	_ = json.Unmarshal(rawSub, &subMap)
	subID := core.Extract[uint64](subMap["Id"])
	if subID == 0 {
		t.Skip("created Subscriber missing Id")
	}
	defer func() {
		_, _ = coreMod, targetMod
		targetMod.Execute(actorCtx, &modules.Request{Path: fmt.Sprintf("/Subscriber/%d", subID), Method: http.MethodDelete})
	}()

	// 1. Public /sc/info
	infoRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/info", targetTenant.Mnemonic), nil)
	require.Equal(t, http.StatusOK, infoRR.Code)

	// 2. Invalid verification match rejected
	badRegRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/register", targetTenant.Mnemonic), map[string]any{
		"loginId":   "selfreg." + sfx,
		"firstName": "SelfReg",
		"lastName":  "Subscriber",
		"email":     email,
		"password":  "InitialPass!2026",
		"verification": map[string]any{
			"MemberNumber": "WRONG-NOPE",
			"DateOfBirth":  "1990-05-15",
			"Email":        email,
		},
	})
	require.Equal(t, http.StatusBadRequest, badRegRR.Code)

	// 3. Valid registration succeeds & mints sc_token
	loginID := "selfreg." + sfx
	okRegRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/register", targetTenant.Mnemonic), map[string]any{
		"loginId":   loginID,
		"firstName": "SelfReg",
		"lastName":  "Subscriber",
		"email":     email,
		"password":  "InitialPass!2026",
		"verification": map[string]any{
			"MemberNumber": memNum,
			"DateOfBirth":  "1990-05-15",
			"Email":        email,
		},
	})
	require.Equal(t, http.StatusCreated, okRegRR.Code, okRegRR.Body.String())
	var regResp map[string]any
	require.NoError(t, json.Unmarshal(okRegRR.Body.Bytes(), &regResp))
	if uObj, ok := regResp["user"].(map[string]any); ok {
		scID := core.Extract[uint64](uObj["id"])
		if scID > 0 {
			defer coreMod.Execute(actorCtx, &modules.Request{
				Path: fmt.Sprintf("/scu/%d", scID), Method: http.MethodDelete,
			})
		}
	}

	// 4. Voluntary change password, password reuse rejection, login with new password, logout
	chgRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/change-password", targetTenant.Mnemonic), map[string]any{
		"mnemonic":        targetTenant.Mnemonic,
		"loginId":         loginID,
		"currentPassword": "InitialPass!2026",
		"newPassword":     "RotatedPass!2026",
	})
	require.Equal(t, http.StatusOK, chgRR.Code, chgRR.Body.String())

	reuseRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/change-password", targetTenant.Mnemonic), map[string]any{
		"mnemonic":        targetTenant.Mnemonic,
		"loginId":         loginID,
		"currentPassword": "RotatedPass!2026",
		"newPassword":     "InitialPass!2026",
	})
	require.NotEqual(t, http.StatusOK, reuseRR.Code)

	loginRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/login", targetTenant.Mnemonic), map[string]any{
		"mnemonic": targetTenant.Mnemonic,
		"loginId":  loginID,
		"password": "RotatedPass!2026",
	})
	require.Equal(t, http.StatusOK, loginRR.Code)

	logoutRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/logout", targetTenant.Mnemonic), nil)
	require.Equal(t, http.StatusOK, logoutRR.Code)
}

func TestSelf_HierarchyLinkedEntitiesAndSRVisibility(t *testing.T) {
	// Verify internal routing-note redaction helper cleanly without DB
	require.True(t, modules.IsInternalRoutingNote("[AI Triage] Routed to CLAIMS"))
	require.True(t, modules.IsInternalRoutingNote("[ASSIGNMENT] Picked up by agent1"))
	require.False(t, modules.IsInternalRoutingNote("Customer provided bank statement PDF"))

	sysCtx, dbCtx := selfTestEnsureDBOrSkip(t)
	tenants := selfTestFetchActiveTenants(t, sysCtx, dbCtx)
	coreMod, cerr := modules.GetCoreModule()
	require.NoError(t, cerr)
	_, selfEngine, _ := thesvcs.CreateSelfEngine(sysCtx, common.GinConfig{Mode: "test"}, sysCtx.GetConfig())

	for _, tenant := range tenants {
		mapping, ok := selfTestResolveMappingForTenant(tenant)
		if !ok {
			continue
		}
		tCtx, scCfg := selfTestContextForTenant(sysCtx, tenant)

		// Find two distinct active SelfCareUsers bound to different RootEntityIds (from provisioning or existing rows)
		scSQL, scArgs, berr := dbCtx.Engine.BuildSearchWindowQuery(coreMod.GetSchema(), "root", map[string]any{
			"root": map[string]any{
				"type":       "SelfCareUser",
				"projection": []string{"Id", "LoginId", "FirstName", "LastName", "RootModule", "RootEntity", "RootEntityId"},
				"where": map[string]any{
					"and": []any{
						map[string]any{"op": "eq", "field": "TenantId", "value": tenant.Id},
						map[string]any{"op": "eq", "field": core.ACTIVE_ATTR_NAME, "value": true},
						map[string]any{"op": "eq", "field": "RootModule", "value": mapping.Module},
						map[string]any{"op": "eq", "field": "RootEntity", "value": mapping.Entity},
					},
				},
			},
		}, "Id", 10, 0)
		if berr != nil {
			continue
		}
		rows, qerr := dbCtx.DB.QueryContext(tCtx, scSQL, scArgs...)
		if qerr != nil {
			continue
		}
		type scRec struct {
			id, rootID uint64
			login, fn, ln, rmod, rent string
		}
		var list []scRec
		for rows.Next() {
			var r scRec
			if rows.Scan(&r.id, &r.login, &r.fn, &r.ln, &r.rmod, &r.rent, &r.rootID) == nil && r.rootID > 0 {
				list = append(list, r)
			}
		}
		rows.Close()
		if len(list) == 0 {
			continue
		}

		custA := list[0]
		tokA, terr := common.GenerateSelfCareToken(tCtx, custA.id, custA.login, custA.fn+" "+custA.ln, 15*time.Minute, "sess_sr_a", custA.rmod, custA.rent, custA.rootID)
		require.NoError(t, terr)
		ckA := &http.Cookie{Name: "sc_token", Value: tokA}

		// Create a call-center/staff SR linked to custA's root with a non-selfcare CreatedBy AND an internal note
		sfx := selfTestRandomSuffix()
		callCenterReqNum := "CC-SR-" + sfx
		srPayload, _ := json.Marshal(map[string]any{
			"RequestNumber":     callCenterReqNum,
			"OpeningDate":       time.Now().UTC().Format(time.RFC3339),
			"Kind":              "REQUEST",
			"Status":            "OPEN",
			"Severity":          "MEDIUM",
			"Priority":          "P3",
			"Title":             "Call center created benefit check",
			"Description":       "Opened over phone by callcenter agent",
			"EntityTypeName":    mapping.Entity,
			"EntityTypeVersion": 1,
			"EntityId":          custA.rootID,
		})
		staffCtx := core.WithAuthChannel(core.WithUserId(tCtx, "callcenter_agent"), core.ChannelInternal)
		srResp := coreMod.Execute(staffCtx, &modules.Request{Path: "/sr", Method: http.MethodPost, Body: srPayload})
		require.NotNil(t, srResp)
		require.NoError(t, srResp.Error)
		srs, _, _ := modules.Extract[coremodel.ServiceRequest](srResp.Payload)
		require.NotEmpty(t, srs)
		ccSRID := srs[0].Id
		defer coreMod.Execute(staffCtx, &modules.Request{
			Path: fmt.Sprintf("/sr/%d", ccSRID), Method: http.MethodDelete,
		})

		// Add both internal routing note and customer-facing note
		for _, txt := range []string{"[ASSIGNMENT] Assigned internally", "Agent note: investigating your inquiry."} {
			nb, _ := json.Marshal(map[string]any{"ServiceRequest": map[string]any{"Id": ccSRID}, "NoteText": txt})
			coreMod.Execute(staffCtx, &modules.Request{Path: fmt.Sprintf("/sr/%d/notes", ccSRID), Method: http.MethodPost, Body: nb})
		}

		// CustA MUST see call-center SR in GET /sc/sr and /sc/sr/:id with internal note stripped
		srDetailRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/sr/%d", tenant.Mnemonic, ccSRID), nil, ckA)
		require.Equal(t, http.StatusOK, srDetailRR.Code, srDetailRR.Body.String())
		require.Contains(t, srDetailRR.Body.String(), callCenterReqNum)
		require.NotContains(t, srDetailRR.Body.String(), "[ASSIGNMENT]")
		require.Contains(t, srDetailRR.Body.String(), "investigating your inquiry")

		// Customer raising a general SR omits link -> auto-anchored to (RootEntity, 1, RootID)
		createRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodPost, fmt.Sprintf("/api/%s/sc/sr", tenant.Mnemonic), map[string]any{
			"title":       "Customer self-service question " + sfx,
			"description": "General inquiry",
		}, ckA)
		require.Equal(t, http.StatusCreated, createRR.Code, createRR.Body.String())
		var createdSR map[string]any
		require.NoError(t, json.Unmarshal(createRR.Body.Bytes(), &createdSR))
		require.Equal(t, float64(custA.rootID), createdSR["EntityId"])
		if newID := core.Extract[uint64](createdSR["Id"]); newID > 0 {
			defer coreMod.Execute(staffCtx, &modules.Request{
				Path: fmt.Sprintf("/sr/%d", newID), Method: http.MethodDelete,
			})
		}

		// Discover a Tier 1 child entity/ID belonging to custA via ResolveSelfCareGraph (HasMany/M2M/ReverseBelongsTo)
		tCtxWithCfg := tCtx
		scopeA := core.SelfCareScope{
			SelfUserID: custA.id,
			LoginID:    custA.login,
			RootModule: custA.rmod,
			RootEntity: custA.rent,
			RootID:     custA.rootID,
			RootLabel:  custA.fn,
			Config:     *scCfg.SelfCare,
		}
		graphA, gErr := modules.ResolveSelfCareGraph(core.WithSelfCareScope(tCtxWithCfg, scopeA), scopeA)
		require.NoError(t, gErr)
		var childEntity string
		var childID uint64
		for _, ent := range graphA.Topology.Tier1Order {
			if ent == graphA.Topology.RootEntity {
				continue
			}
			if ids := graphA.Tier1List[ent]; len(ids) > 0 {
				childEntity = ent
				childID = ids[0]
				break
			}
		}
		if childEntity != "" && childID > 0 {
			childRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet,
				fmt.Sprintf("/api/%s/sc/records/%s/%d", tenant.Mnemonic, childEntity, childID), nil, ckA)
			require.Equal(t, http.StatusOK, childRR.Code, childRR.Body.String())

			// Call-center SR linked directly to Tier 1 child (created by non-selfcare agent)
			childSRNum := "CC-CH-" + sfx
			childSRBody, _ := json.Marshal(map[string]any{
				"RequestNumber":     childSRNum,
				"OpeningDate":       time.Now().UTC().Format(time.RFC3339),
				"Kind":              "INQUIRY",
				"Status":            "OPEN",
				"Severity":          "LOW",
				"Priority":          "P4",
				"Title":             "Child record inquiry",
				"EntityTypeName":    childEntity,
				"EntityTypeVersion": 1,
				"EntityId":          childID,
			})
			cSRResp := coreMod.Execute(staffCtx, &modules.Request{Path: "/sr", Method: http.MethodPost, Body: childSRBody})
			require.NotNil(t, cSRResp)
			require.NoError(t, cSRResp.Error)
			csrs, _, _ := modules.Extract[coremodel.ServiceRequest](cSRResp.Payload)
			require.NotEmpty(t, csrs)
			childSRID := csrs[0].Id
			defer coreMod.Execute(staffCtx, &modules.Request{
				Path: fmt.Sprintf("/sr/%d", childSRID), Method: http.MethodDelete,
			})

			getChildSR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet,
				fmt.Sprintf("/api/%s/sc/sr/%d", tenant.Mnemonic, childSRID), nil, ckA)
			require.Equal(t, http.StatusOK, getChildSR.Code, getChildSR.Body.String())
			require.Contains(t, getChildSR.Body.String(), childSRNum)
		}

		// Upload binary attachment on SR and verify CustA download succeeds
		upReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/%s/sc/sr/%d/attachments", tenant.Mnemonic, ccSRID), bytes.NewBufferString("hello-selfcare-attachment"))
		upReq = upReq.WithContext(tCtx)
		upReq.Header.Set("Content-Type", "text/plain")
		upReq.Header.Set("X-Filename", "receipt.txt")
		upReq.AddCookie(ckA)
		upRR := httptest.NewRecorder()
		selfEngine.ServeHTTP(upRR, upReq)
		require.Equal(t, http.StatusCreated, upRR.Code, upRR.Body.String())
		var upResp map[string]any
		require.NoError(t, json.Unmarshal(upRR.Body.Bytes(), &upResp))
		attID := core.Extract[uint64](upResp["Id"])
		require.Greater(t, attID, uint64(0))

		dlRR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet,
			fmt.Sprintf("/api/%s/sc/att/%d/content?download=true", tenant.Mnemonic, attID), nil, ckA)
		require.Equal(t, http.StatusOK, dlRR.Code)
		require.Equal(t, "hello-selfcare-attachment", dlRR.Body.String())

		// Cross-customer isolation if a second customer exists
		for _, candB := range list[1:] {
			if candB.rootID == custA.rootID {
				continue
			}
			tokB, berr := common.GenerateSelfCareToken(tCtx, candB.id, candB.login, candB.fn, 15*time.Minute, "sess_sr_b", candB.rmod, candB.rent, candB.rootID)
			require.NoError(t, berr)
			ckB := &http.Cookie{Name: "sc_token", Value: tokB}

			// CustB MUST NOT see CustA's root, child, SR, or attachment
			rrDenyRoot := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/records/%s/%d", tenant.Mnemonic, mapping.Entity, custA.rootID), nil, ckB)
			require.Equal(t, http.StatusNotFound, rrDenyRoot.Code)

			if childEntity != "" && childID > 0 {
				rrDenyChild := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/records/%s/%d", tenant.Mnemonic, childEntity, childID), nil, ckB)
				require.Equal(t, http.StatusNotFound, rrDenyChild.Code)
			}

			rrDenySR := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/sr/%d", tenant.Mnemonic, ccSRID), nil, ckB)
			require.Equal(t, http.StatusNotFound, rrDenySR.Code)

			rrDenyAtt := selfTestDoJSONReq(t, selfEngine, tCtx, http.MethodGet, fmt.Sprintf("/api/%s/sc/att/%d/content", tenant.Mnemonic, attID), nil, ckB)
			require.Equal(t, http.StatusNotFound, rrDenyAtt.Code)
			break
		}
		return
	}
	t.Skip("no tenant with provisioned SelfCareUsers found to verify SR/hierarchy isolation")
}

func TestSelf_ScopedDataAgentAndConversationUserType(t *testing.T) {
	// 1. Verify schema-driven 3-tier topology resolution without requiring DB
	hcTopo, hcErr := modules.BuildSelfCareTopology(core.SelfCareConfig{
		Enabled:        true,
		RootModule:     "hcpayer",
		RootEntity:     "Subscriber",
		HiddenEntities: []string{"BrokerAgent", "AgentCommission"},
	})
	require.NoError(t, hcErr)
	require.NotNil(t, hcTopo.Tier1Tables["Claim"])
	require.NotNil(t, hcTopo.Tier2Tables["Policy"])
	require.Nil(t, hcTopo.Tier1Tables["BrokerAgent"])
	require.Nil(t, hcTopo.Tier2Tables["BrokerAgent"])

	finTopo, finErr := modules.BuildSelfCareTopology(core.SelfCareConfig{
		Enabled:    true,
		RootModule: "finrbank",
		RootEntity: "Customer",
	})
	require.NoError(t, finErr)
	require.NotNil(t, finTopo.Tier1Tables["Account"])
	require.NotNil(t, finTopo.Tier1Tables["TransactionLedger"])

	// 2. Verify Conversation.UserType schema column & STAFF default / SELFCARE contract
	agentSchema := dmodelcore.GetSchema(agentmodel.MODULE_NAME)
	require.NotNil(t, agentSchema)
	convTbl, ok := agentSchema.GetTableForName("Conversation")
	require.True(t, ok)
	col, colOk := convTbl.GetColumn("UserType", "user_type")
	require.True(t, colOk)
	require.True(t, col.Nullable)

	// 3. When DB is available, validate scoped ListDataTools & Conversation.UserType persistence
	sysCtx, dbCtx := selfTestEnsureDBOrSkip(t)
	agentMod, aerr := modules.GetAgentModule()
	require.NoError(t, aerr)
	tenants := selfTestFetchActiveTenants(t, sysCtx, dbCtx)
	if len(tenants) == 0 {
		t.Skip("no tenant available for scoped DataAgent / UserType check")
	}

	var targetTenant *coremodel.Tenant
	var targetMapping selfRootMapping
	var rootID uint64
	for _, tnt := range tenants {
		m, mOk := selfTestResolveMappingForTenant(tnt)
		if !mOk {
			continue
		}
		domMod, derr := modules.GetModule(m.Module)
		if derr != nil || domMod == nil || domMod.GetSchema() == nil {
			continue
		}
		tmpCtx, _ := selfTestContextForTenant(sysCtx, tnt)
		rootTbl, _ := domMod.GetSchema().GetTableForName(m.Entity)
		rootWhere := []any{
			map[string]any{"op": "eq", "field": "TenantId", "value": tnt.Id},
		}
		if modules.HasActiveColumn(rootTbl) {
			rootWhere = append(rootWhere, map[string]any{"op": "eq", "field": core.ACTIVE_ATTR_NAME, "value": true})
		}
		qSQL, qArgs, berr := dbCtx.Engine.BuildSearchWindowQuery(domMod.GetSchema(), "root", map[string]any{
			"root": map[string]any{
				"type":       m.Entity,
				"projection": []string{"Id"},
				"where":      map[string]any{"and": rootWhere},
			},
		}, "Id", 1, 0)
		if berr == nil && dbCtx.DB.QueryRowContext(tmpCtx, qSQL, qArgs...).Scan(&rootID) == nil && rootID > 0 {
			targetTenant = tnt
			targetMapping = m
			break
		}
	}
	if targetTenant == nil {
		t.Skip("no tenant with active root entity found for scoped DataAgent check")
	}

	tCtx, cfg := selfTestContextForTenant(sysCtx, targetTenant)
	scope := core.SelfCareScope{
		SelfUserID: 99,
		LoginID:    "demo.customer",
		RootModule: targetMapping.Module,
		RootEntity: targetMapping.Entity,
		RootID:     rootID,
		RootLabel:  "Demo Customer",
		Config:     *cfg.SelfCare,
	}
	scCtx := core.WithSelfCareScope(core.WithIdentity(tCtx, targetTenant.Mnemonic, scope.LoginID, "en_US"), scope)
	services, err := (agent.AgentTool{}).ListDataTools(scCtx)
	require.NoError(t, err)
	require.NotEmpty(t, services)

	seenModules := make(map[string]bool)
	for _, svc := range services {
		svcLower := strings.ToLower(svc.Name)
		seenModules[svcLower] = true
		require.Contains(t, []string{targetMapping.Module, "core"}, svcLower)
		for _, tool := range svc.Tools {
			require.NotContains(t, tool.Name, "_update")
			require.NotContains(t, tool.Name, "_delete")
			if props, ok := tool.Parameters["properties"].(map[string]any); ok {
				if entProp, ok := props["entity"].(map[string]any); ok {
					if enumList, ok := entProp["enum"].([]string); ok {
						require.NotContains(t, enumList, "user")
						require.NotContains(t, enumList, "role")
						require.NotContains(t, enumList, "selfcareuser")
						if svcLower == "core" && strings.HasSuffix(tool.Name, "_create") {
							require.ElementsMatch(t, []string{"servicerequest", "servicerequestnote"}, enumList)
						}
					}
				}
			}
		}
	}
	require.True(t, seenModules[targetMapping.Module])
	require.True(t, seenModules["core"])

	sfx := selfTestRandomSuffix()

	// Check whether conversation.user_type column exists in DB (in case delta DDL not applied yet)
	chkSQL, chkArgs, cberr := dbCtx.Engine.BuildSearchWindowQuery(agentMod.GetSchema(), "root", map[string]any{
		"root": map[string]any{"type": "Conversation", "projection": []string{"Id", "UserType"}},
	}, "Id", 1, 0)
	if cberr == nil {
		if rows, qerr := dbCtx.DB.QueryContext(tCtx, chkSQL, chkArgs...); qerr != nil {
			t.Skipf("agent.conversation.user_type column not migrated yet (%v); run translatetodb -delta -execute first", qerr)
		} else {
			rows.Close()
		}
	}

	// Default STAFF when created without SelfCareScope (via POST /agent/c)
	staffConvID := "data_staff_test_" + sfx
	staffBody, _ := json.Marshal(map[string]any{
		"ConversationId": staffConvID,
		"AgentKind":      agentmodel.AgentKindOLTP,
		"Title":          "Staff test conv",
	})
	respStaff := agentMod.Execute(core.WithAuthChannel(core.WithUserId(tCtx, "shared_user"), core.ChannelInternal), &modules.Request{
		Path: "/c", Method: http.MethodPost, Body: staffBody,
	})
	require.NotNil(t, respStaff)
	require.NoError(t, respStaff.Error)
	staffConvs, _, _ := modules.Extract[agentmodel.Conversation](respStaff.Payload)
	require.NotEmpty(t, staffConvs)
	require.Equal(t, agentmodel.UserTypeStaff, staffConvs[0].UserType)
	defer agentMod.Execute(core.WithAuthChannel(core.WithUserId(tCtx, "shared_user"), core.ChannelInternal), &modules.Request{
		Path: "/conversations/" + staffConvID, Method: http.MethodDelete,
	})

	// Raw POST /agent/c directly under SelfCareScope must be denied (only /da and /conversations* allowed)
	scConvID := "sc_self_test_" + sfx
	scBody, _ := json.Marshal(map[string]any{
		"ConversationId": scConvID,
		"AgentKind":      agentmodel.AgentKindOLTP,
		"UserType":       agentmodel.UserTypeSelfCare,
		"Title":          "Self-care test conv",
	})
	deniedRawResp := agentMod.Execute(core.WithAuthChannel(core.WithSelfCareScope(core.WithUserId(tCtx, "shared_user"), scope), core.ChannelSelfCare), &modules.Request{
		Path: "/c", Method: http.MethodPost, Body: scBody,
	})
	require.NotNil(t, deniedRawResp)
	require.Equal(t, http.StatusForbidden, deniedRawResp.StatusCode)

	// Persist SELFCARE conversation via server path and verify strict list isolation between STAFF and SELFCARE
	respSC := agentMod.Execute(core.WithAuthChannel(core.WithUserId(tCtx, "shared_user"), core.ChannelInternal), &modules.Request{
		Path: "/c", Method: http.MethodPost, Body: scBody,
	})
	require.NotNil(t, respSC)
	require.NoError(t, respSC.Error)
	scConvs, _, _ := modules.Extract[agentmodel.Conversation](respSC.Payload)
	require.NotEmpty(t, scConvs)
	require.Equal(t, agentmodel.UserTypeSelfCare, scConvs[0].UserType)
	defer agentMod.Execute(core.WithAuthChannel(core.WithSelfCareScope(core.WithUserId(tCtx, "shared_user"), scope), core.ChannelInternal), &modules.Request{
		Path: "/conversations/" + scConvID, Method: http.MethodDelete,
	})

	extractListedConvIDs := func(payload any) (sawSelf, sawStaff bool) {
		m, ok := payload.(map[string]any)
		require.True(t, ok, "expected map payload from /conversations")
		convs, ok := m["records"].([]*agentmodel.Conversation)
		require.True(t, ok, "expected []*agentmodel.Conversation in records")
		for _, cv := range convs {
			if cv.ConversationId == scConvID {
				sawSelf = true
			}
			if cv.ConversationId == staffConvID {
				sawStaff = true
			}
		}
		return sawSelf, sawStaff
	}

	listSelfResp := agentMod.Execute(core.WithSelfCareScope(core.WithUserId(tCtx, "shared_user"), scope), &modules.Request{
		Path: "/conversations", Method: http.MethodGet,
	})
	require.NotNil(t, listSelfResp)
	require.NoError(t, listSelfResp.Error)
	sawSelf, sawStaff := extractListedConvIDs(listSelfResp.Payload)
	require.True(t, sawSelf, "self-care conversation listing should include SELFCARE row")
	require.False(t, sawStaff, "self-care conversation listing must exclude STAFF rows")

	listStaffResp := agentMod.Execute(core.WithAuthChannel(core.WithUserId(tCtx, "shared_user"), core.ChannelInternal), &modules.Request{
		Path: "/conversations", Method: http.MethodGet,
	})
	require.NotNil(t, listStaffResp)
	require.NoError(t, listStaffResp.Error)
	sawSelf, sawStaff = extractListedConvIDs(listStaffResp.Payload)
	require.True(t, sawStaff, "staff conversation listing should include STAFF row")
	require.False(t, sawSelf, "staff conversation listing must exclude SELFCARE rows")
}
