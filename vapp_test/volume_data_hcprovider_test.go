package vapp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/dmodels/hcprovidermodel"
	"valluvapp/persistence"
	"valluvapp/runner"
	"valluvapp/thesvcs"

	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/batchmodel"
	_ "valluvapp/dmodels/finrbankmodel"
	_ "valluvapp/dmodels/hcpayermodel"
	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/batch"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"
)

// TestVolumeData_HCProvider_US populates 1,000 realistic US Healthcare Provider patients
// over a 15-year historical horizon (with currently active, completed/discharged/historical, and soft-deleted records),
// cascading 1-3 children down the line (EpisodesOfCare, Visits, Admissions, EncounterCoverages,
// CoursesOfTreatment, Orders, OrderItems, and EncounterCharges in USD, plus ServiceItems, TreatmentPackages,
// PackageComponents, CareRateSheets, Staff, Roles, ScopeGroups, Users, UserGroups, and ServiceRequests).
// Completely self-contained with zero dependencies on any other test file or helper.
func TestVolumeData_HCProvider_US(t *testing.T) {
	ctx := context.Background()
	dbCtx, err := persistence.GetDatabase(ctx)
	if err != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.DB.Ping() != nil {
		t.Skip("Skipping TestVolumeData_HCProvider_US: OLTP database connection not available")
		return
	}

	const (
		tenantMnemonic = "nalam"
		tenantName     = "Nalam - Wellbeing - Hospitals Ltd."
		tenantBrand    = "Nalam Hospitals"
		adminUserID    = "nalam"
		adminPassword  = "nalampwd"
		staffUserID    = "nalams"
		staffPassword  = "nalamspwd"
		totalPatients  = 1000
	)

	rng := rand.New(rand.NewSource(time.Now().UnixNano() + 303))
	runTag := fmt.Sprintf("V%06d", rng.Intn(1000000))
	nowUTC := time.Now().UTC().Truncate(24 * time.Hour)
	horizonStart := nowUTC.AddDate(-(5 + rng.Intn(10)), -rng.Intn(12), -rng.Intn(28)) // Random start 5-15 years prior

	sysContext := core.GetSysContext()
	sysConfig := sysContext.GetConfig()

	// ── Local Self-Contained Helpers ────────────────────────────────────────
	type volAPIResp struct {
		Status int
		Data   json.RawMessage
		Error  string
	}

	doAPI := func(client *http.Client, baseURL, method, path string, cookie *http.Cookie, payload any) volAPIResp {
		var bodyReader io.Reader
		if payload != nil {
			b, mErr := json.Marshal(payload)
			require.NoError(t, mErr)
			bodyReader = bytes.NewBuffer(b)
		}
		targetURL := fmt.Sprintf("%s/api/%s/%s", baseURL, tenantMnemonic, strings.TrimPrefix(path, "/"))
		req, rErr := http.NewRequest(method, targetURL, bodyReader)
		require.NoError(t, rErr)
		if method != http.MethodGet && bodyReader != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil && strings.TrimSpace(cookie.Value) != "" {
			req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
		}
		resp, dErr := client.Do(req)
		require.NoError(t, dErr)
		defer resp.Body.Close()

		if cookie != nil {
			for _, c := range resp.Cookies() {
				if c.Name == "auth_token" && strings.TrimSpace(c.Value) != "" && c.MaxAge >= 0 {
					cookie.Value = c.Value
					break
				}
			}
		}

		raw, rAllErr := io.ReadAll(resp.Body)
		require.NoError(t, rAllErr)
		var env struct {
			Status string          `json:"status"`
			Data   json.RawMessage `json:"data"`
			Error  string          `json:"error"`
		}
		if len(raw) > 0 && raw[0] == '{' {
			_ = json.Unmarshal(raw, &env)
		}
		data := env.Data
		if len(data) == 0 {
			data = raw
		}
		return volAPIResp{Status: resp.StatusCode, Data: data, Error: env.Error}
	}

	parseIDFromMap := func(m map[string]any) uint64 {
		for _, k := range []string{"Id", "id", "ID"} {
			if v, ok := m[k]; ok {
				switch val := v.(type) {
				case float64:
					return uint64(val)
				case string:
					if u, pErr := strconv.ParseUint(val, 10, 64); pErr == nil {
						return u
					}
				}
			}
		}
		return 0
	}

	parseIDs := func(raw json.RawMessage) []uint64 {
		var list []map[string]any
		if err := json.Unmarshal(raw, &list); err == nil {
			out := make([]uint64, 0, len(list))
			for _, m := range list {
				if id := parseIDFromMap(m); id > 0 {
					out = append(out, id)
				}
			}
			return out
		}
		var paged struct {
			Records []map[string]any `json:"records"`
		}
		if err := json.Unmarshal(raw, &paged); err == nil && paged.Records != nil {
			out := make([]uint64, 0, len(paged.Records))
			for _, m := range paged.Records {
				if id := parseIDFromMap(m); id > 0 {
					out = append(out, id)
				}
			}
			return out
		}
		var single map[string]any
		if err := json.Unmarshal(raw, &single); err == nil {
			if id := parseIDFromMap(single); id > 0 {
				return []uint64{id}
			}
		}
		return nil
	}

	parseID := func(raw json.RawMessage) uint64 {
		ids := parseIDs(raw)
		if len(ids) > 0 {
			return ids[0]
		}
		return 0
	}

	// ── 1. Ensure Tenant & Admin/Staff Users Exist (No DDL) ─────────────────
	var existingTenantID uint64
	var existingTenantSince time.Time
	qTenant := dbCtx.Dialect.BuildSelectByFields("core.tenant", []string{"mnemonic"}, []string{"id", "since"})
	if err := dbCtx.DB.QueryRow(qTenant, tenantMnemonic).Scan(&existingTenantID, &existingTenantSince); err == nil && existingTenantID > 0 {
		if !existingTenantSince.IsZero() && existingTenantSince.Before(nowUTC.AddDate(-3, 0, 0)) {
			horizonStart = existingTenantSince.UTC().Truncate(24 * time.Hour)
		}
	}
	tenantSince := horizonStart.Format(time.DateOnly)
	tenantTill := nowUTC.AddDate(5, 0, 0).Format(time.DateOnly)
	if existingTenantID == 0 {
		cfgPath := filepath.Join(t.TempDir(), "nalam.json")
		cfgJSON := fmt.Sprintf(`{"mnemonic":%q,"name":%q,"brand_name":%q,"modules":[{"name":"hcprovider"},{"name":"agent"}]}`,
			tenantMnemonic, tenantName, tenantBrand)
		require.NoError(t, os.WriteFile(cfgPath, []byte(cfgJSON), 0o644))

		cmd, cErr := runner.GetCommand("managetenant")
		require.NoError(t, cErr)
		cmd.InitFlags()
		args := []string{
			"--action=add-tenant",
			"--mnemonic=" + tenantMnemonic,
			"--name=" + tenantName,
			"--brandName=" + tenantBrand,
			"--config=" + cfgPath,
			`--meta={"Domicile":"US","VolumeTest":true}`,
			"--email=admin@nalamhealth.org",
			"--firstName=Nalam",
			"--lastName=Admin",
			"--primaryPhone=+12055550101",
			"--since=" + tenantSince,
			"--till=" + tenantTill,
			"-p=" + adminPassword,
		}
		require.NoError(t, cmd.VerifyArgs(sysContext, args))
		require.NoError(t, cmd.Run(sysContext, sysConfig, args))
	} else {
		cmd, cErr := runner.GetCommand("managetenant")
		require.NoError(t, cErr)
		cmd.InitFlags()
		updArgs := []string{
			"--action=update-tenant",
			"--mnemonic=" + tenantMnemonic,
			"--since=" + tenantSince,
			"--till=" + tenantTill,
		}
		require.NoError(t, cmd.VerifyArgs(sysContext, updArgs))
		require.NoError(t, cmd.Run(sysContext, sysConfig, updArgs))
	}

	var existingStaffID uint64
	qStaff := dbCtx.Dialect.BuildSelectByFields("core.user", []string{"user_id"}, []string{"id"})
	if err := dbCtx.DB.QueryRow(qStaff, staffUserID).Scan(&existingStaffID); err != nil || existingStaffID == 0 {
		cmd, cErr := runner.GetCommand("managetenant")
		require.NoError(t, cErr)
		cmd.InitFlags()
		args := []string{
			"--action=add-user",
			"--mnemonic=" + tenantMnemonic,
			"--username=" + staffUserID,
			"--firstName=leanor",
			"--lastName=Vance",
			"--email=staff@nalamhealth.org",
			"--primaryPhone=+12055550102",
			"--since=" + tenantSince,
			"--till=" + tenantTill,
			"-p=" + staffPassword,
		}
		require.NoError(t, cmd.VerifyArgs(sysContext, args))
		require.NoError(t, cmd.Run(sysContext, sysConfig, args))
	}
	if existingTenantID == 0 {
		_ = dbCtx.DB.QueryRow(qTenant, tenantMnemonic).Scan(&existingTenantID, &existingTenantSince)
	}
	if existingTenantID > 0 {
		p1, p2, p3 := dbCtx.Dialect.Placeholder(1), dbCtx.Dialect.Placeholder(2), dbCtx.Dialect.Placeholder(3)
		_, _ = dbCtx.DB.Exec(fmt.Sprintf("UPDATE core.user SET since = %s WHERE tenant_id = %s AND since > %s", p1, p2, p3), horizonStart, existingTenantID, horizonStart)
		_, _ = dbCtx.DB.Exec(fmt.Sprintf("UPDATE core.role SET since = %s WHERE tenant_id = %s AND since > %s", p1, p2, p3), horizonStart, existingTenantID, horizonStart)
		_, _ = dbCtx.DB.Exec(fmt.Sprintf("UPDATE core.user_password SET since = %s WHERE tenant_id = %s AND since > %s", p1, p2, p3), horizonStart, existingTenantID, horizonStart)
	}

	// ── 2. Start In-Process Test Server & Authenticate ──────────────────────
	gin.SetMode(gin.TestMode)
	_, engine, _ := thesvcs.CreateEngine(sysContext, common.GinConfig{
		Port:          "8393",
		Mode:          gin.TestMode,
		Recover:       true,
		DefaultLocale: "en-US",
	}, sysConfig)
	require.NotNil(t, engine)
	server := httptest.NewServer(engine)
	defer server.Close()
	client := server.Client()

	login := func(uid, pwd string) *http.Cookie {
		b, _ := json.Marshal(map[string]string{"mnemonic": tenantMnemonic, "userId": uid, "password": pwd})
		resp, lErr := client.Post(fmt.Sprintf("%s/api/%s/creds", server.URL, tenantMnemonic), "application/json", bytes.NewBuffer(b))
		require.NoError(t, lErr)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		for _, c := range resp.Cookies() {
			if c.Name == "auth_token" && strings.TrimSpace(c.Value) != "" {
				return c
			}
		}
		t.Fatalf("auth_token cookie not returned for %s", uid)
		return nil
	}
	adminCookie := login(adminUserID, adminPassword)
	staffCookie := login(staffUserID, staffPassword)

	// ── 2b. Start Background OLAP Loader Process (`loadolap`) ───────────────
	olapCancelCtx, cancelOLAPLoader := context.WithCancel(ctx)
	var olapLoaderDone = make(chan struct{})
	go func() {
		defer close(olapLoaderDone)
		olapCtx, oErr := persistence.GetOLAPDatabase(olapCancelCtx)
		if oErr != nil || olapCtx == nil || olapCtx.DB == nil {
			return
		}
		schema := dmodelcore.GetSchema(hcprovidermodel.MODULE_NAME)
		if schema == nil {
			return
		}
		repo := persistence.NewRepositoryEngine(dbCtx.Dialect)
		if repo == nil {
			return
		}
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-olapCancelCtx.Done():
				_, _ = repo.SyncOLAPSpool(context.Background(), dbCtx, olapCtx, schema, 1000)
				return
			case <-ticker.C:
				_, _ = repo.SyncOLAPSpool(olapCancelCtx, dbCtx, olapCtx, schema, 1000)
			}
		}
	}()
	defer func() {
		cancelOLAPLoader()
		<-olapLoaderDone
	}()

	// ── 3. US Geography, Hospital Facilities & Demographics ─────────────────
	type usFacilityLoc struct {
		FacilityCode string
		City         string
		County       string
		State        string
		ZipPrefix    string
		Payers       []string
	}
	usLocs := []usFacilityLoc{
		{"AL-BHM", "Birmingham", "Jefferson County", "AL", "352", []string{"Blue Cross Blue Shield of Alabama", "UnitedHealthcare Choice Plus", "Aetna Medicare Advantage"}},
		{"TN-NSH", "Nashville", "Davidson County", "TN", "372", []string{"BlueCross BlueShield of Tennessee", "Cigna Open Access Plus", "Humana Gold Plus"}},
		{"GA-ATL", "Atlanta", "Fulton County", "GA", "303", []string{"Anthem Blue Cross and Blue Shield GA", "UnitedHealthcare Options PPO", "Kaiser Permanente Georgia"}},
		{"FL-ORL", "Orlando", "Orange County", "FL", "328", []string{"Florida Blue (BCBSFL)", "Aetna Select HMO", "Humana ChoicePPO"}},
		{"NC-CLT", "Charlotte", "Mecklenburg County", "NC", "282", []string{"Blue Cross NC", "Cigna HealthCare of North Carolina", "UnitedHealthcare Navigate"}},
		{"VA-RIC", "Richmond", "Henrico County", "VA", "232", []string{"Anthem HealthKeepers Virginia", "Optima Health Plan", "Aetna Signature Administrators"}},
		{"TX-HOU", "Houston", "Harris County", "TX", "770", []string{"Blue Cross and Blue Shield of Texas", "UnitedHealthcare NexusACO", "Cigna LocalPlus"}},
		{"NY-NYC", "New York", "New York County", "NY", "100", []string{"Empire BlueCross BlueShield", "EmblemHealth GHI", "Oxford Health Plans (UHC)"}},
		{"CA-SDG", "San Diego", "San Diego County", "CA", "921", []string{"Blue Shield of California", "Kaiser Permanente Southern California", "Anthem Blue Cross CA"}},
		{"IL-CHI", "Chicago", "Cook County", "IL", "606", []string{"Blue Cross and Blue Shield of Illinois", "UnitedHealthcare Core", "Aetna Premier Care Network"}},
		{"MA-BOS", "Boston", "Suffolk County", "MA", "021", []string{"Blue Cross Blue Shield of Massachusetts", "Harvard Pilgrim Health Care", "Tufts Health Plan"}},
		{"WA-SEA", "Seattle", "King County", "WA", "981", []string{"Premera Blue Cross", "Regence BlueShield", "Kaiser Permanente Washington"}},
	}

	firstNamesM := []string{
		"James", "Michael", "Robert", "John", "David", "William", "Richard", "Joseph", "Thomas", "Christopher",
		"Charles", "Daniel", "Matthew", "Anthony", "Mark", "Donald", "Steven", "Andrew", "Paul", "Joshua",
		"Kenneth", "Kevin", "Brian", "George", "Timothy", "Ronald", "Jason", "Edward", "Jeffrey", "Ryan",
		"Jacob", "Gary", "Nicholas", "Eric", "Jonathan", "Stephen", "Larry", "Justin", "Scott", "Brandon",
		"Benjamin", "Samuel", "Gregory", "Alexander", "Frank", "Patrick", "Raymond", "Jack", "Dennis", "Jerry",
	}
	firstNamesF := []string{
		"Mary", "Patricia", "Jennifer", "Linda", "Elizabeth", "Barbara", "Susan", "Jessica", "Sarah", "Karen",
		"Lisa", "Nancy", "Betty", "Sandra", "Margaret", "Ashley", "Kimberly", "Emily", "Donna", "Michelle",
		"Carol", "Amanda", "Melissa", "Deborah", "Stephanie", "Rebecca", "Sharon", "Laura", "Cynthia", "Kathleen",
		"Amy", "Angela", "Shirley", "Anna", "Brenda", "Pamela", "Emma", "Nicole", "Helen", "Samantha",
		"Katherine", "Christine", "Debra", "Rachel", "Carolyn", "Janet", "Catherine", "Maria", "Heather", "Diane",
	}
	lastNames := []string{
		"Smith", "Johnson", "Williams", "Brown", "Jones", "Garcia", "Miller", "Davis", "Rodriguez", "Martinez",
		"Hernandez", "Lopez", "Gonzalez", "Wilson", "Anderson", "Thomas", "Taylor", "Moore", "Jackson", "Martin",
		"Lee", "Perez", "Thompson", "White", "Harris", "Sanchez", "Clark", "Ramirez", "Lewis", "Robinson",
		"Walker", "Young", "Allen", "King", "Wright", "Scott", "Torres", "Nguyen", "Hill", "Flores",
		"Green", "Adams", "Nelson", "Baker", "Hall", "Rivera", "Campbell", "Mitchell", "Carter", "Roberts",
	}
	streets := []string{"Peachtree St NE", "Broadway Ave", "Highland Ave S", "Magnolia Blvd", "oak Ridge Pkwy", "Beacon St", "Michigan Ave", "Lexington Ave", "Harbor Dr", "Westheimer Rd", "Tryon St", "Monument Ave"}

	mkUSAddr := func(loc usFacilityLoc, since time.Time, till *time.Time) *coremodel.Address {
		addr, aErr := dmodelcore.New(staffUserID, func(a *coremodel.Address) core.Err {
			a.AddressType = "PRIMARY"
			a.IsPrimary = true
			a.AddressLine1 = fmt.Sprintf("%d %s", 100+rng.Intn(8900), streets[rng.Intn(len(streets))])
			a.AddressLine2 = fmt.Sprintf("Suite %d", 100+rng.Intn(400))
			a.City = loc.City
			a.District = loc.County
			a.State = loc.State
			a.PostalCode = fmt.Sprintf("%s%02d", loc.ZipPrefix, 10+rng.Intn(89))
			a.Country = "US"
			a.Since = since
			a.Till = till
			return nil
		})
		require.NoError(t, aErr)
		return addr
	}

	// ── 4. Populate Governance: Roles, ScopeGroups, 60 Users, URAs & UserGroups ──
	t.Logf("--- Step 1: Populating US Healthcare Provider Governance (Roles, ScopeGroups, 60 Users, UserGroups) ---")
	roleSpecs := []struct{ Cat, Code, Name string }{
		{"MANAGEMENT", "CLINICAL_DIRECTOR", "Chief Medical Officer & Clinical Director"},
		{"OPERATIONS", "WARD_SUPERVISOR", "Inpatient Ward & ICU Nursing Supervisor"},
		{"CLINICAL", "CLINICIAN", "Attending Physician & Hospitalist"},
		{"FINANCE", "FINANCE_ANALYST", "Hospital Revenue Cycle & DRG Analyst"},
		{"CLINICAL", "SURGICAL_ATTENDING", "Cardiothoracic & Orthopedic Surgeon"},
		{"OPERATIONS", "CASE_MANAGER", "Utilization Review & Discharge Case Manager"},
		{"OPERATIONS", "REVENUE_CYCLE_MGR", "Patient Financial Services & CDI Manager"},
		{"CLINICAL", "PHARMACIST", "Clinical Inpatient Pharmacist"},
		{"COMPLIANCE", "HIPAA_PRIVACY_OFF", "HIPAA Privacy & Joint Commission Compliance Officer"},
		{"OPERATIONS", fmt.Sprintf("TELEHEALTH_COORD_%s", runTag), "Virtual Care & Telehealth Coordinator"},
		{"OPERATIONS", fmt.Sprintf("RETIRED_TRANSCR_%s", runTag), "Discontinued Dictation Transcriptionist"},
	}

	roleIDs := make(map[string]uint64)
	for idx, rs := range roleSpecs {
		getRes := doAPI(client, server.URL, http.MethodGet, "s/core/role/Code="+rs.Code+"?includeDeleted=true", adminCookie, nil)
		if getRes.Status == http.StatusOK {
			if id := parseID(getRes.Data); id > 0 {
				roleIDs[rs.Code] = id
				continue
			}
		}
		rSince := horizonStart.AddDate(idx%3, 0, 0)
		var rTill *time.Time
		if idx == len(roleSpecs)-2 {
			exp := nowUTC.AddDate(-2, 0, 0)
			rTill = &exp
		}
		roleObj, rErr := dmodelcore.New(adminUserID, func(r *coremodel.Role) core.Err {
			r.Category = rs.Cat
			r.Code = rs.Code
			r.Name = rs.Name
			r.Description = rs.Name + " - US Health System Operations"
			r.Since = rSince
			r.Till = rTill
			return nil
		})
		require.NoError(t, rErr)
		res := doAPI(client, server.URL, http.MethodPost, "s/core/role", adminCookie, roleObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, res.Status)
		rid := parseID(res.Data)
		require.NotZero(t, rid)
		roleIDs[rs.Code] = rid
		if idx == len(roleSpecs)-1 {
			_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/role/%d", rid), adminCookie, nil)
		}
	}

	mkScope := func(kind, code, name string, parentID uint64, states, facilities string) uint64 {
		getRes := doAPI(client, server.URL, http.MethodGet, "s/core/sg/Code="+code+"?includeDeleted=true", adminCookie, nil)
		if getRes.Status == http.StatusOK {
			if id := parseID(getRes.Data); id > 0 {
				return id
			}
		}
		payload := map[string]any{
			"Kind":       kind,
			"Code":       code,
			"Name":       name,
			"States":     states,
			"Facilities": facilities,
			"Since":      horizonStart,
		}
		if parentID > 0 {
			payload["Parent"] = map[string]any{"Id": parentID}
		}
		res := doAPI(client, server.URL, http.MethodPost, "s/core/sg", adminCookie, payload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, res.Status)
		return parseID(res.Data)
	}

	// Multi-Level Conceptual Geographic Hierarchy (`core.ScopeGroup`):
	// WORLD -> NORTH_AMERICA -> US_HEALTH_NET -> Conceptual Regional Divisions (NORTH_MIDATLANTIC, SOUTH_SE, EAST_METRO, WEST_PACIFIC)
	// -> State-Level Hospital Scopes -> Sub-Region / Campus Scopes across 12 US states and 12 facilities
	sgWorld := mkScope("GLOBAL", "WORLD_"+runTag, "Global Healthcare Provider Network", 0, "", "")
	sgNorthAmerica := mkScope("MACRO_REGION", "NORTH_AMERICA_"+runTag, "North America Hospital Group", sgWorld, "", "")
	_ = mkScope("MACRO_REGION", "EU_HEALTH_"+runTag, "European Partner Hospital Group", sgWorld, "LON,FRA", "")

	sgUSAll := mkScope("NETWORK", "US_HEALTH_NET_"+runTag, "All US Hospital Campuses", sgNorthAmerica, "", "")
	sgNorthDiv := mkScope("DIVISION", "US_NORTH_DIV_"+runTag, "Northern & Mid-West Hospital Division (N)", sgUSAll, "", "")
	sgMidAtlanticEast := mkScope("DIVISION", "US_MIDATLANTIC_EAST_"+runTag, "Mid-Atlantic & Eastern Seaboard Division (E)", sgUSAll, "", "")
	sgSouthDiv := mkScope("DIVISION", "US_SOUTH_DIV_"+runTag, "Southern & Gulf Hospital Division (S)", sgUSAll, "", "")
	sgWestDiv := mkScope("DIVISION", "US_WEST_DIV_"+runTag, "West Coast Pacific Hospital Division (W)", sgUSAll, "", "")

	// State-level & Sub-Region Hospital Scopes under each Division (supporting state-level drill-down for admissions, outstandings, complaints)
	sgStateNY := mkScope("STATE", "STATE_NY_"+runTag, "New York Hospital Operations", sgNorthDiv, "", "")
	_ = mkScope("SUB_REGION", "SUB_NY_MANHATTAN_"+runTag, "Manhattan Academic Medical Center", sgStateNY, "NY", "NY-NYC")
	sgStateMA := mkScope("STATE", "STATE_MA_"+runTag, "Massachusetts Hospital Operations", sgNorthDiv, "MA", "MA-BOS")
	sgStateIL := mkScope("STATE", "STATE_IL_"+runTag, "Illinois Hospital Operations", sgNorthDiv, "IL", "IL-CHI")

	// Mid-Atlantic 5-state conceptual hierarchy (VA, NC, GA + sub-regions)
	sgStateVA := mkScope("STATE", "STATE_VA_"+runTag, "Virginia Mid-Atlantic Operations", sgMidAtlanticEast, "", "")
	_ = mkScope("SUB_REGION", "SUB_VA_TIDEWATER_"+runTag, "Richmond & Tidewater Sub-Region", sgStateVA, "VA", "VA-RIC")
	sgStateNC := mkScope("STATE", "STATE_NC_"+runTag, "North Carolina Mid-Atlantic Operations", sgMidAtlanticEast, "", "")
	_ = mkScope("SUB_REGION", "SUB_NC_PIEDMONT_"+runTag, "Charlotte Piedmont Sub-Region", sgStateNC, "NC", "NC-CLT")
	sgStateGA := mkScope("STATE", "STATE_GA_"+runTag, "Georgia Atlantic Operations", sgMidAtlanticEast, "GA", "GA-ATL")

	sgStateAL := mkScope("STATE", "STATE_AL_"+runTag, "Alabama Hospital Operations", sgSouthDiv, "AL", "AL-BHM")
	sgStateTN := mkScope("STATE", "STATE_TN_"+runTag, "Tennessee Hospital Operations", sgSouthDiv, "TN", "TN-NSH")
	sgStateFL := mkScope("STATE", "STATE_FL_"+runTag, "Florida Hospital Operations", sgSouthDiv, "FL", "FL-ORL")
	sgStateTX := mkScope("STATE", "STATE_TX_"+runTag, "Texas Gulf Hospital Operations", sgSouthDiv, "TX", "TX-HOU")

	sgStateCA := mkScope("STATE", "STATE_CA_"+runTag, "California Hospital Operations", sgWestDiv, "CA", "CA-SDG")
	sgStateWA := mkScope("STATE", "STATE_WA_"+runTag, "Washington Pacific Operations", sgWestDiv, "WA", "WA-SEA")

	scopeIDs := []uint64{
		sgUSAll, sgNorthDiv, sgMidAtlanticEast, sgSouthDiv, sgWestDiv,
		sgStateNY, sgStateMA, sgStateIL, sgStateVA, sgStateNC, sgStateGA, sgStateAL, sgStateTN, sgStateFL, sgStateTX, sgStateCA, sgStateWA,
	}

	const totalUsers = 60
	var activeUserIDs []uint64
	var deletedUserIDs []uint64
	var userBatch []*coremodel.User
	userRoleCodes := []string{"CLINICAL_DIRECTOR", "WARD_SUPERVISOR", "CLINICIAN", "FINANCE_ANALYST", "SURGICAL_ATTENDING", "CASE_MANAGER", "REVENUE_CYCLE_MGR", "PHARMACIST"}
	const alphaChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	usedUIDs := make(map[string]bool, totalUsers)
	mkUserID := func(fn, ln string) string {
		fPart := strings.ToLower(fn)
		if len(fPart) > 3 {
			fPart = fPart[:3]
		}
		lPart := strings.ToLower(ln)
		if len(lPart) > 5 {
			lPart = lPart[:5]
		}
		for {
			suffix := string([]byte{alphaChars[rng.Intn(len(alphaChars))], alphaChars[rng.Intn(len(alphaChars))]})
			candidate := fPart + lPart + suffix
			if !usedUIDs[strings.ToLower(candidate)] {
				usedUIDs[strings.ToLower(candidate)] = true
				return candidate
			}
		}
	}

	for uIdx := 0; uIdx < totalUsers; uIdx++ {
		isFemale := uIdx%2 == 1
		sex := "M"
		fn := firstNamesM[rng.Intn(len(firstNamesM))]
		if isFemale {
			sex = "F"
			fn = firstNamesF[rng.Intn(len(firstNamesF))]
		}
		ln := lastNames[rng.Intn(len(lastNames))]
		uid := mkUserID(fn, ln)
		loc := usLocs[uIdx%len(usLocs)]

		maxUserYears := int(nowUTC.Sub(horizonStart).Hours() / (24 * 365))
		if maxUserYears < 2 {
			maxUserYears = 2
		}
		startYearsAgo := 1 + rng.Intn(maxUserYears)
		uSince := nowUTC.AddDate(-startYearsAgo, -rng.Intn(11), -rng.Intn(25))
		if uSince.Before(horizonStart) {
			uSince = horizonStart.AddDate(0, rng.Intn(6), rng.Intn(20))
		}
		var uTill *time.Time
		if uIdx >= 40 && uIdx < 50 {
			tPast := uSince.AddDate(1+rng.Intn(3), 0, 0)
			if !tPast.Before(nowUTC) {
				tPast = nowUTC.AddDate(0, -3, 0)
			}
			uTill = &tPast
		} else {
			tFuture := nowUTC.AddDate(3, 0, 0)
			uTill = &tFuture
		}

		up, pErr := dmodelcore.New(adminUserID, func(p *coremodel.UserPassword) core.Err {
			p.PasswordHash = common.HashWithSHA256(uid + "pwd")
			p.Since = uSince
			return nil
		})
		require.NoError(t, pErr)

		uObj, uErr := dmodelcore.New(adminUserID, func(u *coremodel.User) core.Err {
			u.UserId = uid
			u.FirstName = fn
			u.LastName = ln
			u.Sex = sex
			u.DateOfBirth = nowUTC.AddDate(-(26 + rng.Intn(34)), -rng.Intn(11), -rng.Intn(25))
			u.Email = fmt.Sprintf("%s.%s.%d@nalamhealth.org", strings.ToLower(fn), strings.ToLower(ln), uIdx+1)
			u.PrimaryPhone = fmt.Sprintf("+120555%05d", 10000+uIdx)
			u.Since = uSince
			u.Till = uTill
			u.Passwords = []*coremodel.UserPassword{up}
			u.Addresses = []*coremodel.Address{mkUSAddr(loc, uSince, nil)}
			return nil
		})
		require.NoError(t, uErr)
		userBatch = append(userBatch, uObj)
	}

	uRes := doAPI(client, server.URL, http.MethodPost, "s/core/user", adminCookie, userBatch)
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, uRes.Status, "batch create users failed: %s", uRes.Error)
	createdUIDs := parseIDs(uRes.Data)
	require.Len(t, createdUIDs, totalUsers)

	// Create UserRoleAssignments with past, rotated, and current spatio-temporal grants:
	// User 0 (`nlm_usr_<runTag>_001`) is configured as a rotated Inpatient Ward & Revenue Supervisor (`WARD_SUPERVISOR`):
	//   - H1 2023 (2023-01-01 .. 2023-06-30): US_NORTH_DIV (NY, MA, IL)
	//   - H2 2023 (2023-07-01 .. 2023-12-31): US_WEST_DIV  (CA, WA)
	//   - 2024+   (2024-01-01 .. +2 years):   US_SOUTH_DIV (AL, TN, FL, TX)
	var uraBatch []map[string]any
	h1Start2023 := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	h1End2023 := time.Date(2023, 6, 30, 0, 0, 0, 0, time.UTC)
	h2Start2023 := time.Date(2023, 7, 1, 0, 0, 0, 0, time.UTC)
	h2End2023 := time.Date(2023, 12, 31, 0, 0, 0, 0, time.UTC)
	currStart2024 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	currEndFuture := nowUTC.AddDate(2, 0, 0)

	for uIdx, uid := range createdUIDs {
		if uIdx == 0 {
			for _, grant := range []struct {
				ScopeID uint64
				Since   time.Time
				Till    time.Time
			}{
				{sgNorthDiv, h1Start2023, h1End2023},
				{sgWestDiv, h2Start2023, h2End2023},
				{sgSouthDiv, currStart2024, currEndFuture},
			} {
				uraBatch = append(uraBatch, map[string]any{
					"User":       map[string]any{"Id": uid},
					"Role":       map[string]any{"Id": roleIDs["WARD_SUPERVISOR"]},
					"ScopeGroup": map[string]any{"Id": grant.ScopeID},
					"ScopeMode":  coremodel.ScopeModeAny,
					"Since":      grant.Since,
					"Till":       grant.Till,
				})
			}
			continue
		}

		rc := userRoleCodes[uIdx%len(userRoleCodes)]
		rid := roleIDs[rc]
		if uIdx < 12 {
			pastScope := scopeIDs[(uIdx+1)%len(scopeIDs)]
			currScope := scopeIDs[(uIdx+2)%len(scopeIDs)]
			rotDate := nowUTC.AddDate(-2, 0, 0)
			pastSince := horizonStart.AddDate(uIdx%3, 0, 0)
			if !pastSince.Before(rotDate) {
				pastSince = horizonStart
			}
			uraBatch = append(uraBatch,
				map[string]any{
					"User":       map[string]any{"Id": uid},
					"Role":       map[string]any{"Id": rid},
					"ScopeGroup": map[string]any{"Id": pastScope},
					"ScopeMode":  coremodel.ScopeModeAny,
					"Since":      pastSince,
					"Till":       rotDate.AddDate(0, 0, -1),
				},
				map[string]any{
					"User":       map[string]any{"Id": uid},
					"Role":       map[string]any{"Id": rid},
					"ScopeGroup": map[string]any{"Id": currScope},
					"ScopeMode":  coremodel.ScopeModeAny,
					"Since":      rotDate,
					"Till":       currEndFuture,
				},
			)
			continue
		}

		sgID := scopeIDs[uIdx%len(scopeIDs)]
		uraBatch = append(uraBatch, map[string]any{
			"User":       map[string]any{"Id": uid},
			"Role":       map[string]any{"Id": rid},
			"ScopeGroup": map[string]any{"Id": sgID},
			"ScopeMode":  coremodel.ScopeModeAny,
			"Since":      userBatch[uIdx].Since,
			"Till":       userBatch[uIdx].Till,
		})
	}
	uraRes := doAPI(client, server.URL, http.MethodPost, "s/core/ura", adminCookie, uraBatch)
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, uraRes.Status)

	for uIdx, uid := range createdUIDs {
		if uIdx >= 50 {
			delU := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/user/%d", uid), adminCookie, nil)
			require.Equal(t, http.StatusOK, delU.Status)
			deletedUserIDs = append(deletedUserIDs, uid)
		} else {
			activeUserIDs = append(activeUserIDs, uid)
		}
	}

	groupSpecs := []struct{ Code, Name, Desc, Strategy string }{
		{"GRP_IPD_CASE_" + runTag, "Inpatient Utilization & DRG Case Management", "Inpatient pre-authorization, concurrent review, and discharge planning", coremodel.GroupStrategySelfAssign},
		{"GRP_REV_CYCLE_" + runTag, "Hospital Revenue Cycle & Payer Coding Desk", "CPT/ICD-10-CM coding validation and UB-04 institutional billing", coremodel.GroupStrategySelfAssign},
		{"GRP_ER_TRIAGE_" + runTag, "Emergency Department Rapid Triage Team", "Level-1 Trauma and acute chest pain rapid admission coordination", coremodel.GroupStrategyRandom},
		{"GRP_SURG_SCHED_" + runTag, "Perioperative & Cath Lab Scheduling Unit", "OR block scheduling, anesthesia clearance, and implant verification", coremodel.GroupStrategySelfAssign},
		{"GRP_PHARM_LAB_" + runTag, "Central Inpatient Pharmacy & Pathology Desk", "STAT lab turnaround and antimicrobial stewardship review", coremodel.GroupStrategyRandom},
		{"GRP_OLD_RECORDS_" + runTag, "Retired Microfilm Medical Records Unit", "Decommissioned paper chart archive unit", coremodel.GroupStrategySelfAssign},
	}
	var groupIDs []uint64
	for gIdx, gs := range groupSpecs {
		mgrID := activeUserIDs[gIdx%len(activeUserIDs)]
		var memRefs []map[string]any
		for m := 0; m < 6; m++ {
			memRefs = append(memRefs, map[string]any{"Id": activeUserIDs[(gIdx*5+m)%len(activeUserIDs)]})
		}
		gPayload := map[string]any{
			"Code":               gs.Code,
			"Name":               gs.Name,
			"Description":        gs.Desc,
			"AssignmentStrategy": gs.Strategy,
			"Manager":            map[string]any{"Id": mgrID},
			"Users":              memRefs,
			"Since":              horizonStart.AddDate(gIdx%4, 0, 0),
		}
		gRes := doAPI(client, server.URL, http.MethodPost, "s/core/ug", adminCookie, gPayload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, gRes.Status)
		gid := parseID(gRes.Data)
		if gIdx == len(groupSpecs)-1 {
			_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/ug/%d", gid), adminCookie, nil)
		} else {
			groupIDs = append(groupIDs, gid)
		}
	}

	// ── 5. Populate ServiceItems, TreatmentPackages, PackageComponents, CareRateSheets & 40 Staff ──
	t.Logf("--- Step 2: Populating Clinical ServiceItems, TreatmentPackages, CareRateSheets (USD) & 40 Hospital Staff ---")
	svcSpecs := []struct {
		Code       string
		Name       string
		Cat        string
		Dept       string
		CPT        string
		Surgical   bool
		UnitPrice  float64
		UOM        string
		SoftDelete bool
	}{
		{"SVC-US-OPD-01-" + runTag, "Comprehensive Internal Medicine / Cardiology OPD Evaluation", "OPD_CONSULT", "Cardiology", "99204", false, 275.0, "PER_VISIT", false},
		{"SVC-US-OPD-02-" + runTag, "Established Patient Follow-Up & Medication Management", "OPD_CONSULT", "Internal Medicine", "99214", false, 185.0, "PER_VISIT", false},
		{"SVC-US-BED-01-" + runTag, "Private Telemetry Inpatient Suite & 24h Nursing Care", "BED_DAY", "Inpatient Ward", "0120", false, 1450.0, "PER_DAY", false},
		{"SVC-US-BED-02-" + runTag, "Medical/Surgical Intensive Care Unit (ICU) Bed Day", "BED_DAY", "ICU", "0200", false, 2900.0, "PER_DAY", false},
		{"SVC-US-SRG-01-" + runTag, "Percutaneous Coronary Intervention (PCI) with Drug-Eluting Stent", "SURGERY", "Cardiac Surgery", "92928", true, 14500.0, "PER_PROCEDURE", false},
		{"SVC-US-SRG-02-" + runTag, "Laparoscopic Cholecystectomy & Minimally Invasive Surgery", "SURGERY", "General Surgery", "47562", true, 8900.0, "PER_PROCEDURE", false},
		{"SVC-US-OTC-01-" + runTag, "Operating Room & Cardiac Cath Lab Theatre Suite Charge", "OT_CHARGE", "Surgical Services", "0360", true, 4200.0, "PER_PROCEDURE", false},
		{"SVC-US-LAB-01-" + runTag, "Comprehensive Metabolic, Troponin-I & Lipid Diagnostic Panel", "DIAGNOSTIC", "Pathology", "80053", false, 340.0, "PER_TEST", false},
		{"SVC-US-RAD-01-" + runTag, "CT Angiography Chest / Coronary with Contrast", "DIAGNOSTIC", "Radiology", "71275", false, 1150.0, "PER_TEST", false},
		{"SVC-US-PHM-01-" + runTag, "Inpatient Parenteral Anticoagulant & Dual Antiplatelet Regimen", "PHARMACY", "Pharmacy", "J1644", false, 480.0, "PER_COURSE", false},
		{"SVC-US-DEL-01-" + runTag, "Discontinued Barium Swallow Fluoroscopy Screening", "DIAGNOSTIC", "Radiology", "74220", false, 390.0, "PER_TEST", true},
	}

	type svcInfo struct {
		ID          uint64
		Code        string
		Name        string
		Cat         string
		UnitPrice   float64
		RateSheetID uint64
	}
	var activeServices []svcInfo
	pTill := nowUTC.AddDate(3, 0, 0)

	for i, ss := range svcSpecs {
		cpt := ss.CPT
		prod, prErr := dmodelcore.New(staffUserID, func(p *coremodel.Product) core.Err {
			p.ProductCode = fmt.Sprintf("HCP-SVC-PRD-%s-%02d", runTag, i+1)
			p.ProductVersion = 1
			p.Name = ss.Name
			p.Description = ss.Name + " (US Chargemaster Service)"
			p.ProductCategory = "CLINICAL_SERVICE"
			p.LifecycleStatus = "ACTIVE"
			p.IsSellable = true
			p.Since = horizonStart
			p.Till = &pTill
			return nil
		})
		require.NoError(t, prErr)

		siObj, siErr := dmodelcore.New(staffUserID, func(s *hcprovidermodel.ServiceItem) core.Err {
			s.Product = prod
			s.ServiceCode = ss.Code
			s.ServiceName = ss.Name
			s.ServiceCategory = ss.Cat
			s.Department = ss.Dept
			s.StandardCode = &cpt
			s.IsSurgical = ss.Surgical
			s.Since = horizonStart
			s.Till = &pTill
			return nil
		})
		require.NoError(t, siErr)
		sRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/serviceitem", staffCookie, siObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, sRes.Status, "create ServiceItem %s: %s", ss.Code, sRes.Error)
		siID := parseID(sRes.Data)
		require.NotZero(t, siID)

		rtObj, rtErr := dmodelcore.New(staffUserID, func(r *coremodel.Rate) core.Err {
			r.RateCode = fmt.Sprintf("RT-HCP-SVC-%s-%02d", runTag, i+1)
			r.Description = "USD Chargemaster Tariff - " + ss.Name
			r.Currency = "USD"
			r.UnitAmount = ss.UnitPrice
			r.UnitOfMeasure = ss.UOM
			r.EffectivePriority = 10
			r.Since = horizonStart
			r.Till = &pTill
			return nil
		})
		require.NoError(t, rtErr)
		rtRes := doAPI(client, server.URL, http.MethodPost, "s/core/rate", staffCookie, rtObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, rtRes.Status)
		rtID := parseID(rtRes.Data)

		crsRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/careratesheet", staffCookie, map[string]any{
			"ServiceItem":    map[string]any{"Id": siID},
			"Rate":           map[string]any{"Id": rtID},
			"CustomerTier":   "STANDARD",
			"PayerCategory":  "INSURER",
			"WardClass":      "PRIVATE",
			"DiscountPct":    10.0,
			"DiscountAmount": 0.0,
			"RateScope":      "BASE",
			"Since":          horizonStart,
			"Till":           pTill,
		})
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, crsRes.Status)
		crsID := parseID(crsRes.Data)

		if ss.SoftDelete {
			_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/hcprovider/careratesheet/%d", crsID), staffCookie, nil)
			_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/hcprovider/serviceitem/%d", siID), staffCookie, nil)
		} else {
			activeServices = append(activeServices, svcInfo{
				ID:          siID,
				Code:        ss.Code,
				Name:        ss.Name,
				Cat:         ss.Cat,
				UnitPrice:   ss.UnitPrice,
				RateSheetID: crsID,
			})
		}
	}

	// Create 4 TreatmentPackages (1 soft-deleted) with PackageComponents & CareRateSheets
	pkgSpecs := []struct {
		Code       string
		Name       string
		Setting    string
		Surgical   bool
		Ward       string
		StayDays   uint16
		Price      float64
		SoftDelete bool
	}{
		{"PKG-US-CRD-" + runTag, "DRG 247 Cardiovascular Stent & Telemetry Bundle", "IPD", true, "PRIVATE", 4, 22500.0, false},
		{"PKG-US-GSG-" + runTag, "DRG 418 Laparoscopic Surgical Recovery Bundle", "IPD", true, "SEMI_PRIVATE", 3, 14800.0, false},
		{"PKG-US-MED-" + runTag, "Acute Cardiopulmonary Medical Stabilization Bundle", "IPD", false, "PRIVATE", 3, 7600.0, false},
		{"PKG-US-DEL-" + runTag, "Discontinued Outpatient Wellness Bundle", "OPD", false, "GENERAL", 1, 950.0, true},
	}

	type pkgInfo struct {
		ID   uint64
		Code string
		Name string
	}
	var activePackages []pkgInfo
	for i, ps := range pkgSpecs {
		prod, prErr := dmodelcore.New(staffUserID, func(p *coremodel.Product) core.Err {
			p.ProductCode = fmt.Sprintf("HCP-PKG-PRD-%s-%02d", runTag, i+1)
			p.ProductVersion = 1
			p.Name = ps.Name
			p.Description = ps.Name + " (Bundled Episode Care Package)"
			p.ProductCategory = "CARE_PACKAGE"
			p.LifecycleStatus = "ACTIVE"
			p.IsSellable = true
			p.Since = horizonStart
			p.Till = &pTill
			return nil
		})
		require.NoError(t, prErr)

		tpObj, tpErr := dmodelcore.New(staffUserID, func(tp *hcprovidermodel.TreatmentPackage) core.Err {
			tp.Product = prod
			tp.PackageCode = ps.Code
			tp.PackageName = ps.Name
			tp.CareSetting = ps.Setting
			tp.SupportsSurgery = ps.Surgical
			tp.DefaultWardClass = ps.Ward
			tp.IncludedStayDays = ps.StayDays
			tp.Since = horizonStart
			tp.Till = &pTill
			return nil
		})
		require.NoError(t, tpErr)
		tpRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/treatmentpackage", staffCookie, tpObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, tpRes.Status)
		tpID := parseID(tpRes.Data)

		// Add 3 PackageComponents per package
		for cIdx := 0; cIdx < 3; cIdx++ {
			svc := activeServices[(i*2+cIdx)%len(activeServices)]
			_ = doAPI(client, server.URL, http.MethodPost, "s/hcprovider/packagecomponent", staffCookie, map[string]any{
				"TreatmentPackage": map[string]any{"Id": tpID},
				"ServiceItem":      map[string]any{"Id": svc.ID},
				"InclusionMode":    "ALWAYS_INCLUDED",
				"ChargeRule":       "BUNDLED_INCLUDED",
				"IncludedQty":      float64(1 + cIdx),
				"SequenceNo":       cIdx + 1,
				"Since":            horizonStart,
				"Till":             pTill,
			})
		}

		if ps.SoftDelete {
			_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/hcprovider/treatmentpackage/%d", tpID), staffCookie, nil)
		} else {
			activePackages = append(activePackages, pkgInfo{ID: tpID, Code: ps.Code, Name: ps.Name})
		}
	}

	// Create 40 Clinical Staff (Doctors and Nurses across 15 years)
	specialties := []string{"Interventional Cardiology", "Internal Medicine", "Cardiothoracic Surgery", "General Surgery", "Emergency Medicine", "Pulmonology", "Critical Care ICU", "Hospitalist Medicine"}
	var staffBatch []*hcprovidermodel.Staff
	for sIdx := 0; sIdx < 40; sIdx++ {
		loc := usLocs[sIdx%len(usLocs)]
		isDoc := sIdx < 28
		role := "DOCTOR"
		if !isDoc {
			role = "NURSE"
		}
		spec := specialties[sIdx%len(specialties)]
		lic := fmt.Sprintf("US-NPI-%s-%04d", runTag, 1000+sIdx)
		fn := firstNamesM[rng.Intn(len(firstNamesM))]
		sex := "M"
		if sIdx%2 == 1 {
			fn = firstNamesF[rng.Intn(len(firstNamesF))]
			sex = "F"
		}
		ln := lastNames[rng.Intn(len(lastNames))]
		sSince := horizonStart.AddDate(sIdx%8, 0, 0)
		var sTill *time.Time
		if sIdx >= 36 {
			// Historical retired clinician
			exp := nowUTC.AddDate(-1, -3, 0)
			sTill = &exp
		} else {
			sTill = &pTill
		}

		stObj, stErr := dmodelcore.New(staffUserID, func(s *hcprovidermodel.Staff) core.Err {
			s.StaffNumber = fmt.Sprintf("STF-US-%s-%03d", runTag, sIdx+1)
			s.FirstName = fn
			s.LastName = ln
			s.Sex = sex
			s.DateOfBirth = nowUTC.AddDate(-(30 + rng.Intn(32)), -rng.Intn(11), -rng.Intn(25))
			s.Role = role
			s.Specialization = &spec
			s.LicenseNumber = &lic
			s.Since = sSince
			s.Till = sTill
			s.Addresses = []*coremodel.Address{mkUSAddr(loc, sSince, nil)}
			return nil
		})
		require.NoError(t, stErr)
		staffBatch = append(staffBatch, stObj)
	}
	stRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/staff", staffCookie, staffBatch)
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, stRes.Status, "batch create Staff failed: %s", stRes.Error)
	staffIDs := parseIDs(stRes.Data)
	require.Len(t, staffIDs, 40)
	doctorIDs := staffIDs[:28]

	// ── 6. Populate 1,000 Patients & Cascading Clinical Graph Across 15 Years ──
	t.Logf("--- Step 3: Populating %d US Patients with 1-3 Episodes, Visits, Admissions, Coverages, Courses, Orders/Items & Charges ---", totalPatients)

	const batchSize = 50
	idTypes := []string{"SSN", "DRIVERS_LICENSE", "PASSPORT", "STATE_ID"}
	complaints := []string{
		"Acute substernal chest pressure and exertional dyspnea",
		"Right upper quadrant biliary colic and acute cholecystitis",
		"Uncontrolled essential hypertension and Type 2 diabetes follow-up",
		"Community-acquired pneumonia with hypoxia requiring evaluation",
		"Atrial fibrillation with rapid ventricular response",
		"Syncope and presyncope cardiac telemetry workup",
	}
	settings := []string{"OPD", "ER", "DAYCARE", "TELEHEALTH"}
	visitTypes := []string{"Initial Specialist Consultation", "Follow-up Evaluation", "Emergency Triage", "Pre-Surgical Clearance"}

	var (
		totalEpisodesCreated   int
		totalVisitsCreated     int
		totalAdmissionsCreated int
		totalCoveragesCreated  int
		totalCoursesCreated    int
		totalOrdersCreated     int
		totalOrderItemsCreated int
		totalChargesCreated    int
		totalSoftDeletedAddrs  int
	)

	for batchStart := 0; batchStart < totalPatients; batchStart += batchSize {
		batchCount := batchSize
		if batchStart+batchCount > totalPatients {
			batchCount = totalPatients - batchStart
		}

		patBatch := make([]*hcprovidermodel.Patient, 0, batchCount)
		type patMeta struct {
			GlobalIdx  int
			Loc        usFacilityLoc
			Since      time.Time
			Till       time.Time
			IsCurrent  bool
			SoftDelSub bool
			NumEps     int // 1 to 3 episodes per patient
		}
		metas := make([]patMeta, 0, batchCount)

		for i := 0; i < batchCount; i++ {
			globalIdx := batchStart + i
			loc := usLocs[globalIdx%len(usLocs)]

			yearsAgo := 15 - (globalIdx % 15)
			patSince := nowUTC.AddDate(-yearsAgo, -(globalIdx % 11), -(1 + (globalIdx % 25)))
			if patSince.Before(horizonStart) {
				patSince = horizonStart.AddDate(0, globalIdx%6, globalIdx%20)
			}
			if !patSince.Before(nowUTC.AddDate(0, -1, 0)) {
				patSince = nowUTC.AddDate(0, -3, -(globalIdx % 20))
			}

			softDelSub := (globalIdx % 10) == 9
			isCurrent := (globalIdx%10) < 7 && !softDelSub

			var patTill time.Time
			if isCurrent {
				patTill = nowUTC.AddDate(3, 0, 0)
			} else {
				patTill = patSince.AddDate(1+(globalIdx%4), 0, 0)
				if !patTill.Before(nowUTC) {
					patTill = nowUTC.AddDate(0, -1, -(1 + (globalIdx % 15)))
				}
			}

			isFemale := (globalIdx % 2) == 0
			sex := "M"
			gender := "MALE"
			fn := firstNamesM[rng.Intn(len(firstNamesM))]
			if isFemale {
				sex = "F"
				gender = "FEMALE"
				fn = firstNamesF[rng.Intn(len(firstNamesF))]
			}
			ln := lastNames[rng.Intn(len(lastNames))]
			dob := patSince.AddDate(-(19 + (globalIdx % 55)), -(globalIdx % 11), -(globalIdx % 25))
			email := fmt.Sprintf("%s.%s.%04d@uspatient.org", strings.ToLower(fn), strings.ToLower(ln), globalIdx+1)
			phone := fmt.Sprintf("+1%03d555%04d", 205+(globalIdx%700), globalIdx%10000)

			numEps := 1 + (globalIdx % 3) // 1 to 3 episodes of care per patient

			patObj, pErr := dmodelcore.New(staffUserID, func(p *hcprovidermodel.Patient) core.Err {
				p.MRN = fmt.Sprintf("MRN-US-%s-%04d", runTag, globalIdx+1)
				p.FirstName = fn
				p.LastName = ln
				p.Sex = sex
				p.Gender = gender
				p.DateOfBirth = dob
				p.IdType = idTypes[globalIdx%len(idTypes)]
				p.IdValue = fmt.Sprintf("USID-%09d", 500000000+globalIdx+1)
				p.Phone = &phone
				p.Email = &email
				p.Since = patSince
				p.Till = &patTill
				// Keep primary address Till nil so OLAP address triggers resolve patient_state across all 15-year historical records
				p.Addresses = []*coremodel.Address{mkUSAddr(loc, patSince, nil)}
				return nil
			})
			require.NoError(t, pErr)

			patBatch = append(patBatch, patObj)
			metas = append(metas, patMeta{
				GlobalIdx:  globalIdx,
				Loc:        loc,
				Since:      patSince,
				Till:       patTill,
				IsCurrent:  isCurrent,
				SoftDelSub: softDelSub,
				NumEps:     numEps,
			})
		}

		// Persist batch of 50 Patients
		patRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/patient", staffCookie, patBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, patRes.Status, "batch create patients [%d..%d] failed: %s", batchStart, batchStart+batchCount, patRes.Error)
		patIDs := parseIDs(patRes.Data)
		require.Len(t, patIDs, batchCount)

		// Create 1-3 EpisodesOfCare per Patient
		var epBatch []map[string]any
		type epMeta struct {
			PatID     uint64
			PM        patMeta
			EpIdx     int
			EpStart   time.Time
			EpEnd     *time.Time
			EpStatus  string
			NumVisits int // 1 to 2 visits per episode
			HasIPD    bool
		}
		var epMetas []epMeta

		for i, patID := range patIDs {
			pm := metas[i]
			for eIdx := 0; eIdx < pm.NumEps; eIdx++ {
				epStart := pm.Since.AddDate(eIdx, (pm.GlobalIdx+eIdx)%6, 1)
				if !epStart.Before(nowUTC) {
					epStart = nowUTC.AddDate(0, -(3 - eIdx), -(1 + (pm.GlobalIdx % 15)))
				}
				epStatus := "COMPLETED"
				var epEnd *time.Time
				endVal := epStart.AddDate(0, 0, 14)
				if endVal.After(nowUTC) {
					endVal = nowUTC.AddDate(0, 0, -1)
				}
				epEnd = &endVal

				if eIdx == pm.NumEps-1 && pm.IsCurrent {
					epStatus = "ACTIVE"
					epEnd = nil
				}

				epMap := map[string]any{
					"Patient":        map[string]any{"Id": patID},
					"ChiefComplaint": complaints[(pm.GlobalIdx+eIdx)%len(complaints)],
					"Status":         epStatus,
					"Since":          epStart,
				}
				if epEnd != nil {
					epMap["Till"] = *epEnd
				}
				epBatch = append(epBatch, epMap)
				epMetas = append(epMetas, epMeta{
					PatID:     patID,
					PM:        pm,
					EpIdx:     eIdx,
					EpStart:   epStart,
					EpEnd:     epEnd,
					EpStatus:  epStatus,
					NumVisits: 1 + ((pm.GlobalIdx + eIdx) % 2), // 1 to 2 visits per episode
					HasIPD:    (pm.GlobalIdx+eIdx)%2 == 0,      // 50% of episodes include an Inpatient Admission
				})
				totalEpisodesCreated++
			}
		}

		epRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/episodeofcare", staffCookie, epBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, epRes.Status, "batch create episodes failed: %s", epRes.Error)
		epIDs := parseIDs(epRes.Data)
		require.Len(t, epIDs, len(epMetas))

		// Create Visits (with nested Orders -> OrderItems and OPD EncounterCharges) and Admissions (with nested Coverages, CoursesOfTreatment, and IPD EncounterCharges)
		var (
			visitBatch     []map[string]any
			admissionBatch []map[string]any
			courseBatch    []map[string]any
		)

		for idx, epID := range epIDs {
			em := epMetas[idx]
			docID := doctorIDs[(em.PM.GlobalIdx+em.EpIdx)%len(doctorIDs)]
			opdSvc := activeServices[(em.PM.GlobalIdx+em.EpIdx)%2]
			labSvc := activeServices[7] // Metabolic/Troponin panel
			phmSvc := activeServices[9] // Anticoagulant/antiplatelet pharmacy

			for vIdx := 0; vIdx < em.NumVisits; vIdx++ {
				vStart := em.EpStart.AddDate(0, 0, vIdx*3)
				if vStart.After(nowUTC) {
					vStart = nowUTC.AddDate(0, 0, -1)
				}
				vStatus := "COMPLETED"
				if em.EpStatus == "ACTIVE" && vIdx == em.NumVisits-1 && (em.PM.GlobalIdx%4 == 0) {
					vStatus = "IN_PROGRESS"
				}

				// 1-2 OrderItems inside the Visit's Order
				orderItems := []map[string]any{
					{
						"ItemName":     labSvc.Name,
						"Category":     "PATHOLOGY",
						"Instructions": "STAT venous draw in clinic phlebotomy",
						"Quantity":     1,
						"DeliveredQty": 1,
						"ServiceItem":  map[string]any{"Id": labSvc.ID},
						"Since":        vStart,
					},
					{
						"ItemName":     phmSvc.Name,
						"Category":     "PHARMACEUTICAL",
						"Dosage":       "75mg / 81mg",
						"Frequency":    "Once daily",
						"Duration":     "30 days",
						"Instructions": "Take orally with meals",
						"Quantity":     1,
						"DeliveredQty": 1,
						"ServiceItem":  map[string]any{"Id": phmSvc.ID},
						"Since":        vStart,
					},
				}
				totalOrderItemsCreated += len(orderItems)
				totalOrdersCreated++

				chgTime := vStart.Add(2 * time.Hour)
				gross := opdSvc.UnitPrice + labSvc.UnitPrice
				disc := gross * 0.10
				insPay := (gross - disc) * 0.80
				patPay := (gross - disc) * 0.20

				visitMap := map[string]any{
					"VisitNumber":   fmt.Sprintf("VST-US-%s-%04d-E%d-V%d", runTag, em.PM.GlobalIdx+1, em.EpIdx+1, vIdx+1),
					"FacilityCode":  em.PM.Loc.FacilityCode,
					"Setting":       settings[(em.PM.GlobalIdx+vIdx)%len(settings)],
					"Status":        vStatus,
					"VisitType":     visitTypes[(em.PM.GlobalIdx+vIdx)%len(visitTypes)],
					"Vitals":        fmt.Sprintf("BP: %d/%d mmHg, HR: %d bpm, Temp: 98.6F, SpO2: 98%%", 115+(em.PM.GlobalIdx%30), 72+(em.PM.GlobalIdx%18), 64+(em.PM.GlobalIdx%25)),
					"Notes":         "Patient evaluated; diagnostic panel and therapeutic regimen ordered.",
					"Patient":       map[string]any{"Id": em.PatID},
					"Episode":       map[string]any{"Id": epID},
					"PrimaryDoctor": map[string]any{"Id": docID},
					"ServiceItem":   map[string]any{"Id": opdSvc.ID},
					"Since":         vStart,
					"Orders": []map[string]any{
						{
							"OrderType": "LAB",
							"Status":    "COMPLETED",
							"Priority":  []string{"ROUTINE", "URGENT", "STAT"}[(em.PM.GlobalIdx+vIdx)%3],
							"Patient":   map[string]any{"Id": em.PatID},
							"Doctor":    map[string]any{"Id": docID},
							"Since":     vStart,
							"Items":     orderItems,
						},
					},
					"Charges": []map[string]any{
						{
							"Patient":              map[string]any{"Id": em.PatID},
							"ServiceItem":          map[string]any{"Id": opdSvc.ID},
							"CareRateSheet":        map[string]any{"Id": opdSvc.RateSheetID},
							"ChargeDate":           chgTime,
							"Quantity":             1,
							"UnitPrice":            gross,
							"GrossAmount":          gross,
							"DiscountAmount":       disc,
							"PackageCoveredAmount": 0,
							"InsurerPayableAmount": insPay,
							"PatientPayableAmount": patPay,
							"BillableStatus":       []string{"SETTLED", "SETTLED", "BILLED", "UNBILLED"}[(em.PM.GlobalIdx+vIdx)%4],
						},
					},
				}
				visitBatch = append(visitBatch, visitMap)
				totalVisitsCreated++
				totalChargesCreated++
			}

			// Inpatient Admission + Coverage + Charge + CourseOfTreatment on 50% of episodes
			if em.HasIPD {
				admittedAt := em.EpStart.AddDate(0, 0, 1).Add(8 * time.Hour)
				if admittedAt.After(nowUTC) {
					admittedAt = nowUTC.Add(-48 * time.Hour)
				}
				withSurg := (em.PM.GlobalIdx % 3) != 2
				pkg := activePackages[0]
				ipdSvc := activeServices[4] // PCI Stent Surgery
				if !withSurg {
					pkg = activePackages[2]
					ipdSvc = activeServices[2] // Private Telemetry Bed Day
				}

				admStatus := "DISCHARGED"
				var dischVal any
				dischTime := admittedAt.AddDate(0, 0, 3).Add(4 * time.Hour)
				if em.EpStatus == "ACTIVE" {
					admStatus = "ADMITTED"
				} else {
					if dischTime.After(nowUTC) {
						dischTime = nowUTC.Add(-4 * time.Hour)
					}
					dischVal = dischTime
				}

				payerName := em.PM.Loc.Payers[(em.PM.GlobalIdx+em.EpIdx)%len(em.PM.Loc.Payers)]
				grossIPD := ipdSvc.UnitPrice
				pkgCov := grossIPD * 0.85
				insIPD := grossIPD * 0.80
				patIPD := grossIPD * 0.05

				admMap := map[string]any{
					"AdmissionNumber":  fmt.Sprintf("ADM-US-%s-%04d-E%d", runTag, em.PM.GlobalIdx+1, em.EpIdx+1),
					"FacilityCode":     em.PM.Loc.FacilityCode,
					"AdmissionType":    []string{"ELECTIVE", "EMERGENCY", "DAYCARE"}[(em.PM.GlobalIdx+em.EpIdx)%3],
					"Status":           admStatus,
					"WithSurgery":      withSurg,
					"WardClass":        []string{"PRIVATE", "ICU", "SEMI_PRIVATE"}[(em.PM.GlobalIdx+em.EpIdx)%3],
					"BedNumber":        fmt.Sprintf("W%d-B%02d", 2+(em.PM.GlobalIdx%6), 1+(em.PM.GlobalIdx%30)),
					"AdmittedAt":       admittedAt,
					"Patient":          map[string]any{"Id": em.PatID},
					"Episode":          map[string]any{"Id": epID},
					"AttendingDoctor":  map[string]any{"Id": docID},
					"TreatmentPackage": map[string]any{"Id": pkg.ID},
					"Since":            em.EpStart.AddDate(0, 0, 1),
					"Coverages": []map[string]any{
						{
							"Patient":            map[string]any{"Id": em.PatID},
							"Episode":            map[string]any{"Id": epID},
							"PayerName":          payerName,
							"PolicyNumber":       fmt.Sprintf("US-POL-%05d", 10000+em.PM.GlobalIdx),
							"MemberNumber":       fmt.Sprintf("US-MBR-%06d", 100000+em.PM.GlobalIdx+1),
							"PreAuthNumber":      fmt.Sprintf("PA-US-%s-%04d-%d", runTag, em.PM.GlobalIdx+1, em.EpIdx+1),
							"ApprovedAmount":     grossIPD * 0.90,
							"VerificationStatus": "PREAUTH_APPROVED",
							"Since":              em.EpStart.AddDate(0, 0, 1),
						},
					},
					"Charges": []map[string]any{
						{
							"Patient":              map[string]any{"Id": em.PatID},
							"ServiceItem":          map[string]any{"Id": ipdSvc.ID},
							"CareRateSheet":        map[string]any{"Id": ipdSvc.RateSheetID},
							"ChargeDate":           admittedAt.Add(18 * time.Hour),
							"Quantity":             1,
							"UnitPrice":            grossIPD,
							"GrossAmount":          grossIPD,
							"DiscountAmount":       0,
							"PackageCoveredAmount": pkgCov,
							"InsurerPayableAmount": insIPD,
							"PatientPayableAmount": patIPD,
							"BillableStatus":       []string{"INCLUDED_IN_PACKAGE", "SETTLED", "BILLED", "UNBILLED"}[(em.PM.GlobalIdx+em.EpIdx)%4],
						},
					},
				}
				if dischVal != nil {
					admMap["DischargedAt"] = dischVal
				}
				admissionBatch = append(admissionBatch, admMap)
				totalAdmissionsCreated++
				totalCoveragesCreated++
				totalChargesCreated++

				cotStatus := "Completed"
				if em.EpStatus == "ACTIVE" {
					cotStatus = "Active"
				}
				courseBatch = append(courseBatch, map[string]any{
					"TreatmentName":    pkg.Name,
					"Description":      "Standardized inpatient clinical pathway and post-discharge rehabilitation plan",
					"Status":           cotStatus,
					"Patient":          map[string]any{"Id": em.PatID},
					"Episode":          map[string]any{"Id": epID},
					"TreatmentPackage": map[string]any{"Id": pkg.ID},
					"Since":            em.EpStart.AddDate(0, 0, 1),
				})
				totalCoursesCreated++
			}
		}

		vRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/visit", staffCookie, visitBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, vRes.Status, "batch create visits failed: %s", vRes.Error)

		if len(admissionBatch) > 0 {
			aRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/admission", staffCookie, admissionBatch)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, aRes.Status, "batch create admissions failed: %s", aRes.Error)
		}
		if len(courseBatch) > 0 {
			cRes := doAPI(client, server.URL, http.MethodPost, "s/hcprovider/courseoftreatment", staffCookie, courseBatch)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, cRes.Status, "batch create courses failed: %s", cRes.Error)
		}

		// Soft-delete ~10% of patient primary addresses (since Patient is UpdatableEntityWithEffective, its polymorphic Addresses are DeletableEntityWithEffective)
		for i, patID := range patIDs {
			if metas[i].SoftDelSub {
				addrRes := doAPI(client, server.URL, http.MethodGet, fmt.Sprintf("s/hcprovider/p/%d/addresses", patID), staffCookie, nil)
				if addrRes.Status == http.StatusOK {
					addrIDs := parseIDs(addrRes.Data)
					for _, aid := range addrIDs {
						delA := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/address/%d", aid), staffCookie, nil)
						require.Equal(t, http.StatusOK, delA.Status)
						totalSoftDeletedAddrs++
					}
				}
			}
		}

		done := batchStart + batchCount
		filled := (done * 20) / totalPatients
		bar := strings.Repeat("#", filled) + strings.Repeat(".", 20-filled)
		var trail strings.Builder
		for m := batchSize; m <= done; m += batchSize {
			fmt.Fprintf(&trail, "..%d", m)
		}
		fmt.Printf("\r  [HCProvider US] [%s] %3d%% %s", bar, (done*100)/totalPatients, trail.String())
		if done == totalPatients {
			fmt.Println()
		}
		t.Logf("  [HCProvider US] [%s] %s (%d/%d) | Eps=%d | Visits=%d | Adms=%d | Orders=%d | Items=%d | Charges=%d | SoftDelAddrs=%d",
			bar, trail.String(), done, totalPatients, totalEpisodesCreated, totalVisitsCreated, totalAdmissionsCreated, totalOrdersCreated, totalOrderItemsCreated, totalChargesCreated, totalSoftDeletedAddrs)
	}

	// ── 7. Populate ServiceRequests for Hospital Operations ─────────────────
	var srBatch []map[string]any
	for sIdx := 0; sIdx < 20; sIdx++ {
		gIdx := sIdx % len(groupIDs)
		grpID := groupIDs[gIdx]
		usrID := activeUserIDs[(gIdx*5+(sIdx%6))%len(activeUserIDs)]
		openDate := nowUTC.AddDate(0, -(sIdx % 12), -(1 + sIdx))
		srBatch = append(srBatch, map[string]any{
			"RequestNumber": fmt.Sprintf("SR-NLM-%s-%03d", runTag, sIdx+1),
			"Title":         fmt.Sprintf("Inpatient DRG Coding & Prior-Auth Utilization Review #%d", sIdx+1),
			"Description":   "Verify commercial payer pre-auth approval, DRG surgical grouping, and discharge summary sign-off.",
			"OpeningDate":   openDate,
			"Kind":          "REQUEST",
			"Status":        []string{"OPEN", "IN_PROGRESS", "RESOLVED"}[sIdx%3],
			"Severity":      "MEDIUM",
			"Priority":      "P2",
			"AssignedGroup": map[string]any{"Id": grpID},
			"AssignedUser":  map[string]any{"Id": usrID},
		})
	}
	srRes := doAPI(client, server.URL, http.MethodPost, "s/core/sr", staffCookie, srBatch)
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, srRes.Status, "batch create SRs failed: %s", srRes.Error)
	srIDs := parseIDs(srRes.Data)
	if len(srIDs) > 0 {
		_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/sr/%d", srIDs[len(srIDs)-1]), staffCookie, nil)
	}

	// ── 8. Final OLAP Spool Flush & Spatio-Temporal Dimensional Entitlement Verification ──
	// if olapCtx, oErr := persistence.GetOLAPDatabase(ctx); oErr == nil && olapCtx != nil && olapCtx.DB != nil {
	// 	if schema := dmodelcore.GetSchema(hcprovidermodel.MODULE_NAME); schema != nil {
	// 		repo := persistence.NewRepositoryEngine(dbCtx.Dialect)
	// 		if repo != nil {
	// 			applied, _ := repo.SyncOLAPSpool(ctx, dbCtx, olapCtx, schema, 1000)
	// 			t.Logf("✅ Background OLAP loader + final pass drained %d remaining HCProvider spool rows", applied)
	// 		}
	// 	}

	// 	// Authenticate as rotated Inpatient Ward & Revenue Supervisor `nlm_usr_<runTag>_001`:
	// 	// - Granted US_NORTH_DIV (NY, MA, IL)    in H1 2023 [2023-01-01..2023-06-30]
	// 	// - Granted US_WEST_DIV  (CA, WA)        in H2 2023 [2023-07-01..2023-12-31]
	// 	// - Granted US_SOUTH_DIV (AL, TN, FL, TX) from 2024-01-01 onward
	// 	supUID := userBatch[0].UserId
	// 	supCookie := login(supUID, supUID+"pwd")

	// 	// (a) North Q2 2023 (NY, MA in 2023-04-01..2023-06-30) -> MUST SUCCEED (200 OK)
	// 	resNorthQ2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "admissions_by_state_and_facility",
	// 		"args": map[string]any{
	// 			"start_date": "2023-04-01",
	// 			"end_date":   "2023-06-30",
	// 			"states":     []string{"NY", "MA"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusOK, resNorthQ2.Status, "North Q2 2023 must succeed for H1-2023 North Division supervisor: %s", resNorthQ2.Error)

	// 	// (b) North H2 2023 (NY in 2023-07-01..2023-12-31) -> MUST BE DENIED (403 Forbidden, rotated to West Division in H2 2023)
	// 	resNorthH2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "admissions_by_state_and_facility",
	// 		"args": map[string]any{
	// 			"start_date": "2023-07-01",
	// 			"end_date":   "2023-12-31",
	// 			"states":     []string{"NY"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resNorthH2.Status, "North H2 2023 must be denied because supervisor rotated to West Division in H2 2023")

	// 	// (c) South Q2 2023 (AL in 2023-04-01..2023-06-30) -> MUST BE DENIED (403 Forbidden, held North Division in Q2 2023)
	// 	resSouthQ2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "admissions_by_state_and_facility",
	// 		"args": map[string]any{
	// 			"start_date": "2023-04-01",
	// 			"end_date":   "2023-06-30",
	// 			"states":     []string{"AL"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resSouthQ2.Status, "South Q2 2023 must be denied while supervisor was assigned to North Division")

	// 	// (d) South Q3 2023 (AL in 2023-07-01..2023-09-30) -> MUST BE DENIED (403 Forbidden, held West Division in Q3 2023)
	// 	resSouthQ3 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "admissions_by_state_and_facility",
	// 		"args": map[string]any{
	// 			"start_date": "2023-07-01",
	// 			"end_date":   "2023-09-30",
	// 			"states":     []string{"AL"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resSouthQ3.Status, "South Q3 2023 must be denied while supervisor was assigned to West Division")

	// 	// (e) State-level & Temporal drill-downs for US hospitals: admissions, outstandings, and episodes/chief complaints
	// 	for _, toolName := range []string{
	// 		"admissions_by_state_and_facility",
	// 		"outstandings_and_collections_by_state",
	// 		"chief_complaints_by_state",
	// 	} {
	// 		resTool := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", adminCookie, map[string]any{
	// 			"tool_name": toolName,
	// 			"args": map[string]any{
	// 				"start_date": horizonStart.Format("2006-01-02"),
	// 				"end_date":   nowUTC.Format("2006-01-02"),
	// 			},
	// 		})
	// 		require.Equal(t, http.StatusOK, resTool.Status, "HCProvider state tool %s failed: %s", toolName, resTool.Error)
	// 	}
	// 	t.Logf("✅ Verified HCProvider US spatio-temporal role entitlements (North Q2 2023 OK; North H2 2023 & South Q2/Q3 2023 403 Forbidden) and state-level drill-downs (admissions, outstandings, complaints)")
	// }

	require.Equal(t, totalPatients, 1000)
	require.GreaterOrEqual(t, totalEpisodesCreated, 1500)
	require.GreaterOrEqual(t, totalVisitsCreated, 2000)
	require.GreaterOrEqual(t, totalAdmissionsCreated, 700)
	require.GreaterOrEqual(t, totalOrdersCreated, 2000)
	require.GreaterOrEqual(t, totalOrderItemsCreated, 4000)
	require.GreaterOrEqual(t, totalChargesCreated, 2700)
	require.GreaterOrEqual(t, totalSoftDeletedAddrs, 90)
	require.NotEmpty(t, deletedUserIDs)
	t.Logf("=== Completed TestVolumeData_HCProvider_US: %d Patients, %d Episodes, %d Visits, %d Admissions, %d Orders, %d Charges ===",
		totalPatients, totalEpisodesCreated, totalVisitsCreated, totalAdmissionsCreated, totalOrdersCreated, totalChargesCreated)
}
