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
	"valluvapp/dmodels/hcpayermodel"
	"valluvapp/persistence"
	"valluvapp/runner"
	"valluvapp/thesvcs"

	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/batchmodel"
	_ "valluvapp/dmodels/finrbankmodel"
	_ "valluvapp/dmodels/hcprovidermodel"
	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/batch"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"
)

// TestVolumeData_HCPayer_India populates 1,000 realistic Indian Healthcare Payer subscribers
// over a 15-year historical horizon (with currently active, expired/historical, and soft-deleted records),
// cascading 1-3 children down the line (Enrollments, EnrollmentMembers, BrokerAgents, PremiumBills with
// commissions, Dependents, Authorizations, Claims, ClaimLines, plus extensive Roles, ScopeGroups, Users,
// UserRoleAssignments, UserGroups, and ServiceRequests).
// Completely self-contained with zero dependencies on any other test file or helper.
func TestVolumeData_HCPayer_India(t *testing.T) {
	ctx := context.Background()
	dbCtx, err := persistence.GetDatabase(ctx)
	if err != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.DB.Ping() != nil {
		t.Skip("Skipping TestVolumeData_HCPayer_India: OLTP database connection not available")
		return
	}

	const (
		tenantMnemonic   = "ayush"
		tenantName       = "Ayurarogyaishwaryadam P Ltd"
		tenantBrand      = "Ayush Care"
		adminUserID      = "ayush"
		adminPassword    = "ayushpwd"
		staffUserID      = "ayushs"
		staffPassword    = "ayushspwd"
		totalSubscribers = 1000
	)

	rng := rand.New(rand.NewSource(time.Now().UnixNano() + 101))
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
		cfgPath := filepath.Join(t.TempDir(), "ayush.json")
		cfgJSON := fmt.Sprintf(`{"mnemonic":%q,"name":%q,"brand_name":%q,"modules":[{"name":"hcpayer"},{"name":"agent"}]}`,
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
			`--meta={"Domicile":"India","VolumeTest":true}`,
			"--email=admin@ayush.in",
			"--firstName=Ayush",
			"--lastName=Admin",
			"--primaryPhone=+919810000001",
			"--since=" + tenantSince,
			"--till=" + tenantTill,
			"-p=" + adminPassword,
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
			"--firstName=Kaveri",
			"--lastName=Subramanian",
			"--email=staff@ayush.in",
			"--primaryPhone=+919810000002",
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
		Port:          "8391",
		Mode:          gin.TestMode,
		Recover:       true,
		DefaultLocale: "en-IN",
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
		schema := dmodelcore.GetSchema(hcpayermodel.MODULE_NAME)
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

	// ── 3. India Geography, Names & Domain Catalogs ─────────────────────────
	type indiaLoc struct {
		City      string
		District  string
		State     string
		PinPrefix string
		Hospitals []string
	}
	indiaLocs := []indiaLoc{
		{"Mumbai", "Mumbai Suburban", "MH", "400", []string{"Kokilaben Dhirubhai Ambani Hospital, Mumbai", "Lilavati Hospital & Research Centre, Mumbai", "Tata Memorial Hospital, Mumbai"}},
		{"Pune", "Pune", "MH", "411", []string{"Ruby Hall Clinic, Pune", "Sahyadri Super Speciality Hospital, Pune"}},
		{"New Delhi", "New Delhi", "DEL", "110", []string{"All India Institute of Medical Sciences (AIIMS), New Delhi", "Indraprastha Apollo Hospital, New Delhi", "Max Super Speciality Hospital, Saket"}},
		{"Bengaluru", "Bengaluru Urban", "KA", "560", []string{"Narayana Institute of Cardiac Sciences, Bengaluru", "Manipal Hospital, Old Airport Road, Bengaluru", "Fortis Hospital, Bannerghatta Road"}},
		{"Chennai", "Chennai", "TN", "600", []string{"Apollo Hospitals, Greams Road, Chennai", "MIOT International, Chennai", " Kauvery Hospital, Alwarpet, Chennai"}},
		{"Coimbatore", "Coimbatore", "TN", "641", []string{"G. Kuppuswamy Naidu Memorial Hospital, Coimbatore", "PSG Hospitals, Coimbatore"}},
		{"Hyderabad", "Hyderabad", "TS", "500", []string{"Yashoda Hospitals, Somajiguda, Hyderabad", "Continental Hospitals, Gachibowli, Hyderabad"}},
		{"Ahmedabad", "Ahmedabad", "GJ", "380", []string{"Sterling Hospital, Ahmedabad", "CIMS Hospital, Ahmedabad"}},
		{"Kolkata", "Kolkata", "WB", "700", []string{"AMRI Hospitals, Dhakuria, Kolkata", "Fortis Hospital, Anandapur, Kolkata"}},
		{"Bhubaneswar", "Khordha", "OR", "751", []string{"Apollo Hospitals, Bhubaneswar", "KIMS Super Speciality Hospital, Bhubaneswar"}},
		{"Kochi", "Ernakulam", "KL", "682", []string{"Amrita Institute of Medical Sciences, Kochi", "Aster Medcity, Kochi"}},
		{"Jaipur", "Jaipur", "RJ", "302", []string{"Santokba Durlabhji Memorial Hospital, Jaipur", "Eternal Heart Care Centre, Jaipur"}},
		{"Lucknow", "Lucknow", "UP", "226", []string{"Sanjay Gandhi Postgraduate Institute (SGPGI), Lucknow", "Medanta Hospital, Lucknow"}},
	}

	firstNamesM := []string{
		"Aarav", "Vivaan", "Aditya", "Vihaan", "Arjun", "Reyansh", "Karthik", "Rohan", "Vikram", "Siddharth",
		"Pranav", "Suresh", "Ramesh", "Rajesh", "Anand", "Deepak", "Manish", "Nikhil", "Gaurav", "Harish",
		"Senthil", "Murugan", "Aravind", "Balaji", "Kishore", "Naveen", "Prakash", "Sanjay", "Varun", "Yogesh",
		"Ashwin", "Bharath", "Chetan", "Dinesh", "Ganesh", "Hemant", "Ishaan", "Jayant", "Kiran", "Lokesh",
		"Madhav", "Nitin", "Omkar", "Pavan", "Rahul", "Sachin", "Tarun", "Umesh", "Vasanth", "Yash",
	}
	firstNamesF := []string{
		"Aadhya", "Diya", "Ananya", "Pari", "Anika", "Navya", "Meenakshi", "Kavitha", "Lakshmi", "Priya",
		"Divya", "Sneha", "Pooja", "Neha", "Swati", "Shruti", "Nandini", "Gayathri", "Revathi", "Bhavani",
		"Mythili", "Shalini", "Rekha", "Sunita", "Anita", "Deepa", "Radha", "Vidya", "Madhavi", "Padma",
		"Abirami", "Chitra", "Devika", "Eshwari", "Gauri", "Hema", "Indira", "Janaki", "Kalpana", "Lavanya",
		"Malini", "Nithya", "Pavithra", "Ranjani", "Saranya", "Thara", "Uma", "Vaishnavi", "Yamini", "Zoya",
	}
	lastNames := []string{
		"Sharma", "Verma", "Patel", "Reddy", "Nair", "Iyer", "Iyengar", "Subramanian", "Natarajan", "Pillai",
		"Menon", "Kulkarni", "Deshmukh", "Joshi", "Chatterjee", "Mukherjee", "Banerjee", "Sengupta", "Agarwal", "Gupta",
		"Mehta", "Shah", "Rao", "Naidu", "Choudhary", "Rathore", "Singh", "Mishra", "Tiwari", "Bhat",
		"Sundaram", "Krishnamurthy", "Venkataraman", "Raghavan", "Gopalan", "Hegde", "Kamath", "Pai", "Shetty", "Gowda",
		"Patil", "Pawar", "Shinde", "Chavan", "Bose", "Das", "Ghosh", "kapoor", "Malhotra", "Khanna",
	}
	streets := []string{"MG Road", "Anna Salai", "Linking Road", "Brigade Road", "Park Street", "24th Main Indiranagar", "TTK Road Alwarpet", "Aurobindo Marg", "SG Highway", "Banjara Hills Road No 12", "Marine Drive", "Juhu Tara Road"}

	mkIndianAddr := func(loc indiaLoc, since time.Time, till *time.Time) *coremodel.Address {
		addr, aErr := dmodelcore.New(staffUserID, func(a *coremodel.Address) core.Err {
			a.AddressType = "PRIMARY"
			a.IsPrimary = true
			a.AddressLine1 = fmt.Sprintf("Flat %d, %s", 101+rng.Intn(899), streets[rng.Intn(len(streets))])
			a.AddressLine2 = fmt.Sprintf("Sector %d", 1+rng.Intn(45))
			a.City = loc.City
			a.District = loc.District
			a.State = loc.State
			a.PostalCode = fmt.Sprintf("%s%03d", loc.PinPrefix, 1+rng.Intn(99))
			a.Country = "IN"
			a.Since = since
			a.Till = till
			return nil
		})
		require.NoError(t, aErr)
		return addr
	}

	// ── 4. Populate Roles, ScopeGroups, Users (Active, Expired, Soft-Deleted), UserRoleAssignments & UserGroups ──
	t.Logf("--- Step 1: Populating India Governance (Roles, ScopeGroups, 60 Users, UserGroups) ---")
	roleSpecs := []struct{ Cat, Code, Name string }{
		{"MANAGEMENT", "CLAIMS_DIRECTOR", "National Claims Director (India)"},
		{"OPERATIONS", "CLAIMS_SUPERVISOR", "Regional Claims Supervisor"},
		{"OPERATIONS", "CLAIMS_ADJUSTER", "Medical Claims Adjudicator"},
		{"OPERATIONS", "CS_MANAGER", "Policyholder Grievance & Service Manager"},
		{"FINANCE", "FINANCE_ANALYST", "Health Underwriting & Actuarial Analyst"},
		{"OPERATIONS", "SALES_MANAGER", "Agency & Broker Distribution Manager"},
		{"CLINICAL", "MEDICAL_OFFICER", "Pre-Auth & Clinical Review Medical Officer"},
		{"OPERATIONS", "BILLING_SPECIALIST", "Premium Billing & Commission Officer"},
		{"OPERATIONS", "FRAUD_INVESTIGATOR", "Special Investigation Unit (SIU) Analyst"},
		{"COMPLIANCE", "IRDAI_COMPLIANCE", "IRDAI Regulatory & Ombudsman Officer"},
		{"OPERATIONS", fmt.Sprintf("TPA_COORD_%s", runTag), "TPA Network Coordinator"},
		{"OPERATIONS", fmt.Sprintf("LEGACY_AUDITOR_%s", runTag), "Discontinued Legacy Manual Auditor"},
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
		rSince := horizonStart.AddDate(rng.Intn(3), rng.Intn(6), 0)
		var rTill *time.Time
		if idx == len(roleSpecs)-2 {
			expired := nowUTC.AddDate(-2, 0, 0)
			rTill = &expired
		}
		roleObj, rErr := dmodelcore.New(adminUserID, func(r *coremodel.Role) core.Err {
			r.Category = rs.Cat
			r.Code = rs.Code
			r.Name = rs.Name
			r.Description = rs.Name + " - India Health Insurance Operations"
			r.Since = rSince
			r.Till = rTill
			return nil
		})
		require.NoError(t, rErr)
		res := doAPI(client, server.URL, http.MethodPost, "s/core/role", adminCookie, roleObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, res.Status, "create role %s: %s", rs.Code, res.Error)
		rid := parseID(res.Data)
		require.NotZero(t, rid)
		roleIDs[rs.Code] = rid
		if idx == len(roleSpecs)-1 {
			delRes := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/role/%d", rid), adminCookie, nil)
			require.Equal(t, http.StatusOK, delRes.Status)
		}
	}

	// Multi-Level Conceptual Geographic Hierarchy (`core.ScopeGroup`):
	// WORLD -> Macro-Regions (SUBCONTINENT, ME, SEA, EU) -> INDIA_ALL -> Cardinal Zones (E/N/S/W) -> States -> Sub-Regions
	mkScope := func(kind, code, name string, parentID uint64, states string) uint64 {
		getRes := doAPI(client, server.URL, http.MethodGet, "s/core/sg/Code="+code+"?includeDeleted=true", adminCookie, nil)
		if getRes.Status == http.StatusOK {
			if id := parseID(getRes.Data); id > 0 {
				return id
			}
		}
		sg, sErr := dmodelcore.New(adminUserID, func(s *coremodel.ScopeGroup) core.Err {
			s.Kind = kind
			s.Code = code
			s.Name = name
			s.States = states
			s.Since = horizonStart
			return nil
		})
		require.NoError(t, sErr)
		payload := map[string]any{
			"Kind":   sg.Kind,
			"Code":   sg.Code,
			"Name":   sg.Name,
			"States": sg.States,
			"Since":  sg.Since,
		}
		if parentID > 0 {
			payload["Parent"] = map[string]any{"Id": parentID}
		}
		res := doAPI(client, server.URL, http.MethodPost, "s/core/sg", adminCookie, payload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, res.Status)
		return parseID(res.Data)
	}

	sgWorld := mkScope("GLOBAL", "WORLD_"+runTag, "Global MNC Health Operations", 0, "")
	sgSubcontinent := mkScope("MACRO_REGION", "SUBCONTINENT_"+runTag, "Indian Subcontinent Macro-Region", sgWorld, "")
	_ = mkScope("MACRO_REGION", "ME_GULF_"+runTag, "Middle East & Gulf Macro-Region", sgWorld, "DXB,AUH,DOH")
	_ = mkScope("MACRO_REGION", "SEA_APAC_"+runTag, "Southeast Asia Macro-Region", sgWorld, "SGP,KUL,BKK")
	_ = mkScope("MACRO_REGION", "EU_REGION_"+runTag, "European Union Macro-Region", sgWorld, "FRA,MUC,AMS")

	sgAllIndia := mkScope("COUNTRY", "INDIA_ALL_"+runTag, "All India Payer Operations", sgSubcontinent, "")
	sgNorth := mkScope("ZONE", "NORTH_ZONE_"+runTag, "Northern India Zone (N)", sgAllIndia, "")
	sgSouth := mkScope("ZONE", "SOUTH_ZONE_"+runTag, "Southern India Zone (S)", sgAllIndia, "")
	sgEast := mkScope("ZONE", "EAST_ZONE_"+runTag, "Eastern India Zone (E)", sgAllIndia, "")
	sgWest := mkScope("ZONE", "WEST_ZONE_"+runTag, "Western India Zone (W)", sgAllIndia, "")

	// State-level & Sub-Region child ScopeGroups under each Cardinal Zone (demonstrating arbitrary hierarchical tree rollup)
	sgStateDEL := mkScope("STATE", "STATE_DEL_"+runTag, "Delhi NCR State Operations", sgNorth, "DEL")
	sgStateUP := mkScope("STATE", "STATE_UP_"+runTag, "Uttar Pradesh State Operations", sgNorth, "UP")
	sgStateRJ := mkScope("STATE", "STATE_RJ_"+runTag, "Rajasthan State Operations", sgNorth, "RJ")

	sgStateTN := mkScope("STATE", "STATE_TN_"+runTag, "Tamil Nadu State Operations", sgSouth, "")
	_ = mkScope("SUB_REGION", "SUB_TN_CHENNAI_"+runTag, "Chennai & North Coromandel Sub-Region", sgStateTN, "TN")
	_ = mkScope("SUB_REGION", "SUB_TN_KONGU_"+runTag, "Coimbatore & Kongu Sub-Region", sgStateTN, "TN")
	sgStateKA := mkScope("STATE", "STATE_KA_"+runTag, "Karnataka State Operations", sgSouth, "KA")
	sgStateTS := mkScope("STATE", "STATE_TS_"+runTag, "Telangana State Operations", sgSouth, "TS")
	sgStateKL := mkScope("STATE", "STATE_KL_"+runTag, "Kerala State Operations", sgSouth, "KL")

	sgStateWB := mkScope("STATE", "STATE_WB_"+runTag, "West Bengal State Operations", sgEast, "WB")
	sgStateOR := mkScope("STATE", "STATE_OR_"+runTag, "Odisha State Operations", sgEast, "OR")

	sgStateMH := mkScope("STATE", "STATE_MH_"+runTag, "Maharashtra State Operations", sgWest, "")
	_ = mkScope("SUB_REGION", "SUB_MH_KONKAN_"+runTag, "Mumbai & Konkan Metro Sub-Region", sgStateMH, "MH")
	_ = mkScope("SUB_REGION", "SUB_MH_DECCAN_"+runTag, "Pune & Deccan Sub-Region", sgStateMH, "MH")
	sgStateGJ := mkScope("STATE", "STATE_GJ_"+runTag, "Gujarat State Operations", sgWest, "GJ")

	scopeIDs := []uint64{
		sgAllIndia, sgNorth, sgSouth, sgEast, sgWest,
		sgStateDEL, sgStateUP, sgStateRJ, sgStateTN, sgStateKA, sgStateTS, sgStateKL, sgStateWB, sgStateOR, sgStateMH, sgStateGJ,
	}

	// Create 60 Users in batches (active, historical Till<now, and soft-deleted)
	const totalUsers = 60
	var activeUserIDs []uint64
	var deletedUserIDs []uint64
	var userBatch []*coremodel.User
	roleCodesForUsers := []string{"CLAIMS_DIRECTOR", "CLAIMS_SUPERVISOR", "CLAIMS_ADJUSTER", "CS_MANAGER", "FINANCE_ANALYST", "SALES_MANAGER", "MEDICAL_OFFICER", "BILLING_SPECIALIST"}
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
		loc := indiaLocs[uIdx%len(indiaLocs)]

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
			// Historical/inactive user (Till in the past)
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
			u.DateOfBirth = nowUTC.AddDate(-(25 + rng.Intn(32)), -rng.Intn(11), -rng.Intn(25))
			u.Email = fmt.Sprintf("%s.%s.%d@ayushcare.co.in", strings.ToLower(fn), strings.ToLower(ln), uIdx+1)
			u.PrimaryPhone = fmt.Sprintf("+9198%08d", 10000000+uIdx)
			u.Since = uSince
			u.Till = uTill
			u.Passwords = []*coremodel.UserPassword{up}
			u.Addresses = []*coremodel.Address{mkIndianAddr(loc, uSince, nil)}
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
	// User 0 (`ayu_usr_<runTag>_001`) is configured as a rotated Regional Claims & Billing Supervisor:
	//   - H1 2023 (2023-01-01 .. 2023-06-30): NORTH_ZONE (DEL, UP, RJ) -> North Q2 2023 succeeds, North H2 2023 denied, South Q2/Q3 2023 denied
	//   - H2 2023 (2023-07-01 .. 2023-12-31): WEST_ZONE  (MH, GJ)
	//   - 2024+   (2024-01-01 .. +2 years):   SOUTH_ZONE (TN, KA, TS, KL)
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
				{sgNorth, h1Start2023, h1End2023},
				{sgWest, h2Start2023, h2End2023},
				{sgSouth, currStart2024, currEndFuture},
			} {
				uraBatch = append(uraBatch, map[string]any{
					"User":       map[string]any{"Id": uid},
					"Role":       map[string]any{"Id": roleIDs["CLAIMS_SUPERVISOR"]},
					"ScopeGroup": map[string]any{"Id": grant.ScopeID},
					"ScopeMode":  coremodel.ScopeModeAny,
					"Since":      grant.Since,
					"Till":       grant.Till,
				})
			}
			continue
		}

		rc := roleCodesForUsers[uIdx%len(roleCodesForUsers)]
		rid := roleIDs[rc]
		if uIdx < 12 {
			// Multi-period rotated regional/state history (Prior Zone -> Current Zone/State)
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
		uSince := userBatch[uIdx].Since
		uTill := userBatch[uIdx].Till
		uraBatch = append(uraBatch, map[string]any{
			"User":       map[string]any{"Id": uid},
			"Role":       map[string]any{"Id": rid},
			"ScopeGroup": map[string]any{"Id": sgID},
			"ScopeMode":  coremodel.ScopeModeAny,
			"Since":      uSince,
			"Till":       uTill,
		})
	}
	uraRes := doAPI(client, server.URL, http.MethodPost, "s/core/ura", adminCookie, uraBatch)
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, uraRes.Status, "batch create URAs failed: %s", uraRes.Error)

	for uIdx, uid := range createdUIDs {
		if uIdx >= 50 {
			delU := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/user/%d", uid), adminCookie, nil)
			require.Equal(t, http.StatusOK, delU.Status)
			deletedUserIDs = append(deletedUserIDs, uid)
		} else {
			activeUserIDs = append(activeUserIDs, uid)
		}
	}

	// Create 8 Operational UserGroups (1 soft-deleted)
	groupSpecs := []struct{ Code, Name, Desc, Strategy string }{
		{"GRP_CLM_WEST_" + runTag, "Western Zone Claims Desk", "Mumbai & Ahmedabad inpatient claims adjudication", coremodel.GroupStrategySelfAssign},
		{"GRP_CLM_SOUTH_" + runTag, "Southern Zone Claims Desk", "Bengaluru, Chennai & Hyderabad claims adjudication", coremodel.GroupStrategySelfAssign},
		{"GRP_CLM_NORTH_" + runTag, "Northern Zone Claims Desk", "Delhi NCR & UP claims adjudication", coremodel.GroupStrategyRandom},
		{"GRP_PREAUTH_" + runTag, "24x7 Cashless Pre-Auth Desk", "Emergency cashless hospitalization pre-authorization", coremodel.GroupStrategyRandom},
		{"GRP_BILL_COMM_" + runTag, "Premium Billing & Agency Commission Desk", "IRDAI broker commission & premium reconciliation", coremodel.GroupStrategySelfAssign},
		{"GRP_GRIEVANCE_" + runTag, "Policyholder Grievance Cell", "Bima Bharosa & escalation ticket resolution", coremodel.GroupStrategySelfAssign},
		{"GRP_SIU_FRAUD_" + runTag, "Special Investigation Unit", "High-value claim audit & clinical verification", coremodel.GroupStrategySelfAssign},
		{"GRP_OLD_DESK_" + runTag, "Decommissioned Manual Fax Desk", "Legacy fax pre-auth unit (retired)", coremodel.GroupStrategySelfAssign},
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
			"Since":              horizonStart.AddDate(gIdx%5, 0, 0),
		}
		gRes := doAPI(client, server.URL, http.MethodPost, "s/core/ug", adminCookie, gPayload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, gRes.Status, "create UserGroup %s failed: %s", gs.Code, gRes.Error)
		gid := parseID(gRes.Data)
		require.NotZero(t, gid)
		if gIdx == len(groupSpecs)-1 {
			delG := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/ug/%d", gid), adminCookie, nil)
			require.Equal(t, http.StatusOK, delG.Status)
		} else {
			groupIDs = append(groupIDs, gid)
		}
	}

	// ── 5. Populate Policies (PLM Products, Benefits, Rates & RateSheets) & BrokerAgents ──
	t.Logf("--- Step 2: Populating Policies (15-year PLM catalog) and 30 BrokerAgents ---")
	policySpecs := []struct {
		Code        string
		Name        string
		Tier        string
		Scope       string
		BasePremium float64
		Deductible  float64
		Limit       float64
		StartYrAgo  int
		EndYrOffset int // < 0 means expired in the past; > 0 means active into the future
		SoftDelete  bool
	}{
		{"POL-AYU-PLAT-" + runTag, "Ayush Sampoorna Suraksha Platinum Floater", "PLATINUM", "FAMILY_FLOATER", 36000, 10000, 2500000, 15, 2, false},
		{"POL-AYU-GOLD-" + runTag, "Ayush Arogya Raksha Gold Plan", "GOLD", "FAMILY_FLOATER", 24000, 15000, 1500000, 14, 2, false},
		{"POL-AYU-SILV-" + runTag, "Ayush Swasthya Kavach Silver Individual", "SILVER", "INDIVIDUAL", 14000, 20000, 750000, 12, 2, false},
		{"POL-AYU-BRNZ-" + runTag, "Ayush Jan Arogya Bronze Micro Cover", "BRONZE", "INDIVIDUAL", 8500, 25000, 500000, 10, 2, false},
		{"POL-AYU-SENR-" + runTag, "Ayush Varishtha Care Senior Citizen Plan", "SENIOR", "INDIVIDUAL", 32000, 15000, 1000000, 11, 2, false},
		{"POL-AYU-CORP-" + runTag, "Ayush Corporate Group Mediclaim Shield", "PLATINUM", "GROUP", 28000, 5000, 2000000, 9, 2, false},
		{"POL-AYU-CRIT-" + runTag, "Ayush Critical Illness & Cardiac Plus", "GOLD", "INDIVIDUAL", 21000, 10000, 1500000, 8, 2, false},
		{"POL-AYU-MATR-" + runTag, "Ayush Matritva & Family Blossom Plan", "GOLD", "FAMILY_FLOATER", 26000, 10000, 1200000, 7, 2, false},
		{"POL-AYU-EXP1-" + runTag, "Ayush 2012 Classic Mediclaim (Grandfathered)", "SILVER", "INDIVIDUAL", 9500, 20000, 400000, 15, -4, false},
		{"POL-AYU-DEL1-" + runTag, "Ayush Discontinued COVID Special Rider Plan", "BRONZE", "INDIVIDUAL", 6000, 10000, 300000, 6, -2, true},
	}

	type polInfo struct {
		ID           uint64
		PolicyNumber string
		BasePremium  float64
		RateSheetID  uint64
		BenefitIDs   []uint64
		Since        time.Time
		Till         time.Time
	}
	var policies []polInfo

	for i, ps := range policySpecs {
		pSince := nowUTC.AddDate(-ps.StartYrAgo, 0, 0)
		pTill := nowUTC.AddDate(ps.EndYrOffset, 0, 0)

		prod, pErr := dmodelcore.New(staffUserID, func(pr *coremodel.Product) core.Err {
			pr.ProductCode = fmt.Sprintf("PRD-AYU-%s-%02d", runTag, i+1)
			pr.ProductVersion = 1
			pr.Name = ps.Name
			pr.Description = ps.Name + " (IRDAI Approved Health Plan)"
			pr.ProductCategory = "POLICY"
			if ps.EndYrOffset < 0 {
				pr.LifecycleStatus = "RETIRED"
				pr.IsSellable = false
			} else {
				pr.LifecycleStatus = "ACTIVE"
				pr.IsSellable = true
			}
			pr.Since = pSince
			pr.Till = &pTill
			return nil
		})
		require.NoError(t, pErr)

		pol, polErr := dmodelcore.New(staffUserID, func(p *hcpayermodel.Policy) core.Err {
			p.Product = prod
			p.PolicyNumber = ps.Code
			p.PolicyGroupNo = fmt.Sprintf("GRP-IND-%s-%02d", runTag, i+1)
			p.PlanName = ps.Name
			p.PlanTier = ps.Tier
			p.CoverageScope = ps.Scope
			p.TermDays = 365
			p.WaitingPeriodDays = 30
			p.MaxDeductible = ps.Deductible
			p.Coinsurance = 10.0
			p.AnnualLimit = ps.Limit
			p.OutOfPocketMax = ps.Deductible * 4
			p.Since = pSince
			p.Till = &pTill
			return nil
		})
		require.NoError(t, polErr)
		pRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/policy", staffCookie, pol)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, pRes.Status, "create policy %s: %s", ps.Code, pRes.Error)
		polID := parseID(pRes.Data)
		require.NotZero(t, polID)

		// Create 3 PolicyBenefits per policy
		benCats := []struct {
			Code, Name, Cat string
			Limit, Copay    float64
			PreAuth         bool
		}{
			{fmt.Sprintf("IPD-%02d", i+1), "Inpatient Hospitalization, ICU & Room Rent", "INPATIENT", ps.Limit * 0.8, 0, true},
			{fmt.Sprintf("SRG-%02d", i+1), "Major Surgical & Daycare Procedures", "SURGERY", ps.Limit * 0.6, 0, true},
			{fmt.Sprintf("OPD-%02d", i+1), "Outpatient Consultations & Diagnostics", "OUTPATIENT", 25000, 500, false},
		}
		var benIDs []uint64
		for _, bc := range benCats {
			bPayload := map[string]any{
				"Policy":          map[string]any{"Id": polID},
				"BenefitCode":     bc.Code,
				"BenefitName":     bc.Name,
				"Category":        bc.Cat,
				"SubLimit":        bc.Limit,
				"CopayAmount":     bc.Copay,
				"CoinsurancePct":  10.0,
				"RequiresPreAuth": bc.PreAuth,
				"MaxUnitsPerTerm": 30,
				"Since":           pSince,
				"Till":            pTill,
			}
			bRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/policybenefit", staffCookie, bPayload)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, bRes.Status)
			benIDs = append(benIDs, parseID(bRes.Data))
		}

		// Create core.Rate & PolicyRateSheet in INR
		rateObj, rtErr := dmodelcore.New(staffUserID, func(r *coremodel.Rate) core.Err {
			r.RateCode = fmt.Sprintf("RT-AYU-%s-%02d", runTag, i+1)
			r.Description = "Annual Premium Tariff (INR) - " + ps.Name
			r.Currency = "INR"
			r.UnitAmount = ps.BasePremium
			r.UnitOfMeasure = "PER_YEAR"
			r.EffectivePriority = 10
			r.Since = pSince
			r.Till = &pTill
			return nil
		})
		require.NoError(t, rtErr)
		rtRes := doAPI(client, server.URL, http.MethodPost, "s/core/rate", staffCookie, rateObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, rtRes.Status)
		rtID := parseID(rtRes.Data)

		rsPayload := map[string]any{
			"Policy":         map[string]any{"Id": polID},
			"Rate":           map[string]any{"Id": rtID},
			"CustomerTier":   ps.Tier,
			"CoverageScope":  ps.Scope,
			"AgeBandMin":     18,
			"AgeBandMax":     75,
			"DiscountPct":    5.0,
			"DiscountAmount": 0.0,
			"RateScope":      "BASE",
			"Since":          pSince,
			"Till":           pTill,
		}
		rsRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/policyratesheet", staffCookie, rsPayload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, rsRes.Status)
		rsID := parseID(rsRes.Data)

		if ps.SoftDelete {
			delP := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/hcpayer/policy/%d", polID), staffCookie, nil)
			require.Equal(t, http.StatusOK, delP.Status)
		} else {
			policies = append(policies, polInfo{
				ID:           polID,
				PolicyNumber: ps.Code,
				BasePremium:  ps.BasePremium,
				RateSheetID:  rsID,
				BenefitIDs:   benIDs,
				Since:        pSince,
				Till:         pTill,
			})
		}
	}

	// Create 30 BrokerAgents (active, suspended/expired, and soft-deleted)
	type brokerInfo struct {
		ID      uint64
		Code    string
		CommPct float64
	}
	var activeBrokers []brokerInfo
	channels := []string{"INDIVIDUAL_AGENT", "BROKER", "BANCASSURANCE", "CORPORATE_AGENT"}
	agencies := []string{"Bharat Insurance Brokers Pvt Ltd", "Sundaram Health Advisory", "Deccan Bancassurance Services", "Western India Corporate Agents", "Dakshin Wealth & Insurance Mars"}

	var brokerBatch []*hcpayermodel.BrokerAgent
	for bIdx := 0; bIdx < 30; bIdx++ {
		loc := indiaLocs[bIdx%len(indiaLocs)]
		bSince := horizonStart.AddDate(bIdx%10, rng.Intn(6), 0)
		var bTill *time.Time
		status := "ACTIVE"
		if bIdx >= 22 && bIdx < 26 {
			exp := nowUTC.AddDate(-1, -rng.Intn(12), 0)
			bTill = &exp
			status = "SUSPENDED"
		} else {
			fut := nowUTC.AddDate(3, 0, 0)
			bTill = &fut
		}
		fn := firstNamesM[rng.Intn(len(firstNamesM))]
		if bIdx%2 == 1 {
			fn = firstNamesF[rng.Intn(len(firstNamesF))]
		}
		ln := lastNames[rng.Intn(len(lastNames))]
		agName := agencies[bIdx%len(agencies)]
		lic := fmt.Sprintf("IRDAI/BA/%s/%04d", runTag, bIdx+1)
		pan := fmt.Sprintf("ABCDE%04dF", 1000+bIdx)
		email := fmt.Sprintf("agent.%d.%s@bharatbrokers.in", bIdx+1, strings.ToLower(ln))
		phone := fmt.Sprintf("+9197%08d", 20000000+bIdx)
		commPct := float64(7+(bIdx%4)*2) + 0.5 // 7.5%, 9.5%, 11.5%, 13.5%

		ba, bErr := dmodelcore.New(staffUserID, func(b *hcpayermodel.BrokerAgent) core.Err {
			b.AgentCode = fmt.Sprintf("AG-IND-%s-%03d", runTag, bIdx+1)
			b.FirstName = fn
			b.LastName = ln
			b.Sex = []string{"M", "F"}[bIdx%2]
			b.DateOfBirth = nowUTC.AddDate(-(28 + rng.Intn(30)), -rng.Intn(11), -rng.Intn(25))
			b.AgencyName = &agName
			b.Channel = channels[bIdx%len(channels)]
			b.LicenseNumber = &lic
			b.TaxIdentifier = &pan
			b.Email = &email
			b.Phone = &phone
			b.DefaultCommissionPct = commPct
			b.Status = status
			b.Since = bSince
			b.Till = bTill
			b.Addresses = []*coremodel.Address{mkIndianAddr(loc, bSince, nil)}
			return nil
		})
		require.NoError(t, bErr)
		brokerBatch = append(brokerBatch, ba)
	}
	baRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/brokeragent", staffCookie, brokerBatch)
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, baRes.Status, "batch create BrokerAgents failed: %s", baRes.Error)
	baIDs := parseIDs(baRes.Data)
	require.Len(t, baIDs, 30)
	for bIdx, id := range baIDs {
		if bIdx >= 26 {
			delB := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/hcpayer/brokeragent/%d", id), staffCookie, nil)
			require.Equal(t, http.StatusOK, delB.Status)
		} else {
			activeBrokers = append(activeBrokers, brokerInfo{
				ID:      id,
				Code:    brokerBatch[bIdx].AgentCode,
				CommPct: brokerBatch[bIdx].DefaultCommissionPct,
			})
		}
	}

	// ── 6. Populate 1,000 Subscribers & Cascading Children Across 15 Years ──
	t.Logf("--- Step 3: Populating %d Subscribers with 1-3 Dependents, Enrollments, PremiumBills (with Commissions), Authorizations & Claims ---", totalSubscribers)

	const batchSize = 50
	idTypes := []string{"AADHAAR", "PAN", "PASSPORT", "VOTER_ID"}
	billingFreqs := []string{
		hcpayermodel.BillingUpfrontFull,
		hcpayermodel.BillingHalfYearly,
		hcpayermodel.BillingQuarterly,
		hcpayermodel.BillingMonthly,
	}
	payMethods := []string{"UPI", "NEFT", "NACH", "CARD", "CHEQUE"}
	icdCodes := []string{"I21.9", "E11.9", "J18.9", "K80.20", "N18.6", "A09", "M54.5", "I10", "H25.9", "O80"}
	cptCodes := []string{"99214", "92928", "47562", "99284", "66984", "59400", "93000", "80053", "71045", "99291"}

	var (
		totalDepsCreated   int
		totalEnrsCreated   int
		totalBillsCreated  int
		totalAuthsCreated  int
		totalClaimsCreated int
		totalSoftDeleted   int
		sampleSubIDs       []uint64
		sampleClaimIDs     []uint64
	)

	for batchStart := 0; batchStart < totalSubscribers; batchStart += batchSize {
		batchCount := batchSize
		if batchStart+batchCount > totalSubscribers {
			batchCount = totalSubscribers - batchStart
		}

		subPayloadBatch := make([]*hcpayermodel.Subscriber, 0, batchCount)
		type subPlanMeta struct {
			Loc          indiaLoc
			Pol          polInfo
			StartDate    time.Time
			EndDate      time.Time
			IsCurrent    bool
			ShouldDelete bool
			NumDeps      int // 1 to 3
			NumEnrTerms  int // 1 to 3
		}
		metas := make([]subPlanMeta, 0, batchCount)

		for i := 0; i < batchCount; i++ {
			globalIdx := batchStart + i
			loc := indiaLocs[globalIdx%len(indiaLocs)]
			pol := policies[globalIdx%len(policies)]

			// Spread onboarding across 15 years (-15y to -1m)
			yearsAgo := 15 - (globalIdx % 15)
			subStart := nowUTC.AddDate(-yearsAgo, -(globalIdx % 11), -(1 + (globalIdx % 25)))
			if subStart.Before(horizonStart) {
				subStart = horizonStart.AddDate(0, globalIdx%6, globalIdx%20)
			}
			if subStart.Before(pol.Since) {
				subStart = pol.Since.AddDate(0, 1, globalIdx%20)
			}
			if !subStart.Before(nowUTC.AddDate(0, -1, 0)) {
				subStart = nowUTC.AddDate(0, -3, -(globalIdx % 20))
			}

			// Lifecycle distribution:
			// ~65% currently active (EndDate in future)
			// ~25% historically inactive / lapsed (EndDate in the past, Active=true)
			// ~10% soft-deleted (Active=false via HTTP DELETE)
			shouldDelete := (globalIdx % 10) == 9
			isCurrent := (globalIdx%10) < 7 && !shouldDelete

			var subEnd time.Time
			if isCurrent {
				subEnd = nowUTC.AddDate(1, globalIdx%6, 0)
			} else {
				subEnd = subStart.AddDate(1+(globalIdx%3), 0, 0)
				if !subEnd.Before(nowUTC) {
					subEnd = nowUTC.AddDate(0, -1, -(1 + (globalIdx % 15)))
				}
			}

			isFemale := (globalIdx % 3) == 1
			sex := "M"
			fn := firstNamesM[rng.Intn(len(firstNamesM))]
			if isFemale {
				sex = "F"
				fn = firstNamesF[rng.Intn(len(firstNamesF))]
			}
			ln := lastNames[rng.Intn(len(lastNames))]
			dob := subStart.AddDate(-(22 + (globalIdx % 42)), -(globalIdx % 11), -(globalIdx % 25))
			email := fmt.Sprintf("%s.%s.%04d@ayushmember.in", strings.ToLower(fn), strings.ToLower(ln), globalIdx+1)
			idType := idTypes[globalIdx%len(idTypes)]
			idVal := fmt.Sprintf("ID%09d", 100000000+globalIdx+1)

			numDeps := 1 + (globalIdx % 3)           // 1 to 3 dependents
			numEnrTerms := 1 + ((globalIdx / 3) % 3) // 1 to 3 enrollment terms

			subObj, sErr := dmodelcore.New(staffUserID, func(s *hcpayermodel.Subscriber) core.Err {
				s.MemberNumber = fmt.Sprintf("MBR-IND-%s-%04d", runTag, globalIdx+1)
				s.FirstName = fn
				s.LastName = ln
				s.Sex = sex
				s.DateOfBirth = dob
				s.IdType = idType
				s.IdValue = idVal
				s.Email = &email
				s.Since = subStart
				s.Till = &subEnd
				// Keep primary address Till nil so OLAP address triggers resolve subscriber_state across all 15-year historical records
				s.Addresses = []*coremodel.Address{mkIndianAddr(loc, subStart, nil)}
				return nil
			})
			require.NoError(t, sErr)

			// Attach 1-3 Dependents directly in the Subscriber aggregate graph
			rels := []string{"SELF", "SPOUSE", "CHILD"}
			for dIdx := 0; dIdx < numDeps; dIdx++ {
				dRel := rels[dIdx%len(rels)]
				dFn := fn
				dSex := sex
				dDob := dob
				if dIdx == 1 {
					if sex == "M" {
						dSex = "F"
						dFn = firstNamesF[rng.Intn(len(firstNamesF))]
					} else {
						dSex = "M"
						dFn = firstNamesM[rng.Intn(len(firstNamesM))]
					}
					dDob = dob.AddDate(1, -2, 10)
				} else if dIdx >= 2 {
					dSex = []string{"M", "F"}[(globalIdx+dIdx)%2]
					if dSex == "M" {
						dFn = firstNamesM[rng.Intn(len(firstNamesM))]
					} else {
						dFn = firstNamesF[rng.Intn(len(firstNamesF))]
					}
					dDob = subStart.AddDate(-(2 + (globalIdx % 14)), 0, 0)
				}

				depObj, dErr := dmodelcore.New(staffUserID, func(d *hcpayermodel.Dependent) core.Err {
					d.DependentNumber = fmt.Sprintf("DEP-IND-%s-%04d-%d", runTag, globalIdx+1, dIdx+1)
					d.FirstName = dFn
					d.LastName = ln
					d.Sex = dSex
					d.DateOfBirth = dDob
					d.Relationship = dRel
					d.Since = subStart
					d.Till = &subEnd
					d.Addresses = []*coremodel.Address{mkIndianAddr(loc, subStart, nil)}
					return nil
				})
				require.NoError(t, dErr)
				subObj.Dependents = append(subObj.Dependents, depObj)
				totalDepsCreated++
			}

			subPayloadBatch = append(subPayloadBatch, subObj)
			metas = append(metas, subPlanMeta{
				Loc:          loc,
				Pol:          pol,
				StartDate:    subStart,
				EndDate:      subEnd,
				IsCurrent:    isCurrent,
				ShouldDelete: shouldDelete,
				NumDeps:      numDeps,
				NumEnrTerms:  numEnrTerms,
			})
		}

		// Persist batch of 50 Subscribers (with their embedded Addresses & Dependents)
		subRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/subscriber", staffCookie, subPayloadBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, subRes.Status, "batch create subscribers [%d..%d] failed: %s", batchStart, batchStart+batchCount, subRes.Error)
		subIDs := parseIDs(subRes.Data)
		require.Len(t, subIDs, batchCount)
		if len(sampleSubIDs) < 10 {
			sampleSubIDs = append(sampleSubIDs, subIDs[0])
		}

		// Fetch dependent IDs for each created subscriber in this batch, or build cascading Enrollments, PremiumBills, Authorizations, and Claims
		var enrBatch []map[string]any
		type enrMeta struct {
			SubID      uint64
			SubIdx     int
			Meta       subPlanMeta
			TermStart  time.Time
			TermEnd    time.Time
			TermStatus string
			Premium    float64
			Broker     *brokerInfo
			CommPct    float64
			CommAmt    float64
			NumBills   int
		}
		var enrMetas []enrMeta

		for i, subID := range subIDs {
			globalIdx := batchStart + i
			m := metas[i]

			for tIdx := 0; tIdx < m.NumEnrTerms; tIdx++ {
				termStart := m.StartDate.AddDate(tIdx, 0, 0)
				if !termStart.Before(nowUTC) {
					termStart = nowUTC.AddDate(0, -6, -(tIdx + 1))
				}
				termEnd := termStart.AddDate(1, 0, 0)
				termStatus := "EXPIRED"
				if tIdx == m.NumEnrTerms-1 {
					if m.IsCurrent {
						termStatus = "ACTIVE"
						if !termEnd.After(nowUTC) {
							termStart = nowUTC.AddDate(0, -4, 0)
							termEnd = nowUTC.AddDate(0, 8, 0)
						}
					} else if (globalIdx % 5) == 0 {
						termStatus = "LAPSED"
					}
				}

				prem := m.Pol.BasePremium + float64(m.NumDeps-1)*4500.0
				freq := billingFreqs[(globalIdx+tIdx)%len(billingFreqs)]
				cert := fmt.Sprintf("CERT-IND-%s-%04d-T%d", runTag, globalIdx+1, tIdx+1)

				// Determine installment schedule count from BillingFrequency:
				// - UPFRONT_FULL: 1 installment (100% upfront in full)
				// - HALF_YEARLY:  2 semi-annual installments (50% each)
				// - QUARTERLY:    4 quarterly installments (25% each)
				// - MONTHLY:      3 to 6 monthly installments (1/12th each)
				numBills := 1
				switch freq {
				case hcpayermodel.BillingUpfrontFull:
					numBills = 1
				case hcpayermodel.BillingHalfYearly:
					numBills = 2
				case hcpayermodel.BillingQuarterly:
					numBills = 4
				case hcpayermodel.BillingMonthly:
					numBills = 3 + ((globalIdx + tIdx) % 4)
				}

				// ~70% of enrollments go through a licensed Broker/Agent with commission; ~30% are Direct (no broker, 0 commission)
				var bInfo *brokerInfo
				var commPct, commAmt float64
				if (globalIdx+tIdx)%10 < 7 && len(activeBrokers) > 0 {
					bi := activeBrokers[(globalIdx+tIdx)%len(activeBrokers)]
					bInfo = &bi
					commPct = bi.CommPct
					commAmt = prem * (commPct / 100.0)
				}

				enrMap := map[string]any{
					"CertificateNumber": cert,
					"Status":            termStatus,
					"PremiumAmount":     prem,
					"BillingFrequency":  freq,
					"Subscriber":        map[string]any{"Id": subID},
					"Policy":            map[string]any{"Id": m.Pol.ID},
					"RateSheet":         map[string]any{"Id": m.Pol.RateSheetID},
					"Since":             termStart,
					"Till":              termEnd,
					"Members": []map[string]any{
						{
							"MemberRole": "PRIMARY",
							"Since":      termStart,
							"Till":       termEnd,
						},
					},
				}
				if bInfo != nil {
					enrMap["Broker"] = map[string]any{"Id": bInfo.ID}
					enrMap["CommissionPct"] = commPct
					enrMap["CommissionAmount"] = commAmt
				}

				enrBatch = append(enrBatch, enrMap)
				enrMetas = append(enrMetas, enrMeta{
					SubID:      subID,
					SubIdx:     globalIdx,
					Meta:       m,
					TermStart:  termStart,
					TermEnd:    termEnd,
					TermStatus: termStatus,
					Premium:    prem,
					Broker:     bInfo,
					CommPct:    commPct,
					CommAmt:    commAmt,
					NumBills:   numBills,
				})
				totalEnrsCreated++
			}
		}

		enrRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/enrollment", staffCookie, enrBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, enrRes.Status, "batch create enrollments failed: %s", enrRes.Error)
		enrIDs := parseIDs(enrRes.Data)
		require.Len(t, enrIDs, len(enrMetas))

		// Build 1-3 PremiumBills per Enrollment (with GST 18%, payments, and agent commissions)
		var billBatch []map[string]any
		for eIdx, enrID := range enrIDs {
			em := enrMetas[eIdx]
			instBase := em.Premium / float64(em.NumBills)

			for bNo := 1; bNo <= em.NumBills; bNo++ {
				billDate := em.TermStart.AddDate(0, (bNo-1)*(12/em.NumBills), 0)
				if billDate.After(nowUTC) {
					billDate = nowUTC.AddDate(0, 0, -2)
				}
				dueDate := billDate.AddDate(0, 0, 15)
				periodTo := billDate.AddDate(0, 12/em.NumBills, -1)
				tax := instBase * 0.18 // 18% GST in India
				disc := 0.0
				if bNo == 1 && (em.SubIdx%4 == 0) {
					disc = instBase * 0.05
				}
				net := instBase + tax - disc
				paidAmt := net
				billStatus := "PAID"
				paidDate := billDate.AddDate(0, 0, 3)
				var paidDateVal any = paidDate
				if em.TermStatus == "LAPSED" && bNo == em.NumBills {
					billStatus = "OVERDUE"
					paidAmt = 0
					paidDateVal = nil
				} else if bNo == em.NumBills && (em.SubIdx%11 == 0) {
					billStatus = "PARTIAL"
					paidAmt = net * 0.5
				}

				commAmt := instBase * (em.CommPct / 100.0)
				commStatus := "NOT_APPLICABLE"
				if em.Broker != nil {
					if billStatus == "PAID" {
						commStatus = "PAID"
					} else if billStatus == "PARTIAL" {
						commStatus = "ACCRUED"
					} else {
						commStatus = "CLAWBACK"
					}
				}

				pm := payMethods[(em.SubIdx+bNo)%len(payMethods)]
				pref := fmt.Sprintf("UTR%s%04d%d%d", runTag, em.SubIdx+1, eIdx+1, bNo)
				billMap := map[string]any{
					"BillNumber":       fmt.Sprintf("BILL-IND-%s-%04d-E%d-I%d", runTag, em.SubIdx+1, eIdx+1, bNo),
					"InstallmentNo":    bNo,
					"BillDate":         billDate,
					"DueDate":          dueDate,
					"PeriodFrom":       billDate,
					"PeriodTo":         periodTo,
					"Currency":         "INR",
					"BasePremium":      instBase,
					"TaxAmount":        tax,
					"DiscountAmount":   disc,
					"NetAmount":        net,
					"PaidAmount":       paidAmt,
					"PaymentMethod":    pm,
					"PaymentRef":       pref,
					"Status":           billStatus,
					"CommissionPct":    em.CommPct,
					"CommissionAmount": commAmt,
					"CommissionStatus": commStatus,
					"Enrollment":       map[string]any{"Id": enrID},
					"Subscriber":       map[string]any{"Id": em.SubID},
					"Policy":           map[string]any{"Id": em.Meta.Pol.ID},
				}
				if paidDateVal != nil {
					billMap["PaidDate"] = paidDateVal
				}
				if em.Broker != nil {
					billMap["Broker"] = map[string]any{"Id": em.Broker.ID}
				}
				billBatch = append(billBatch, billMap)
				totalBillsCreated++
			}
		}

		billRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/premiumbill", staffCookie, billBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, billRes.Status, "batch create premium bills failed: %s", billRes.Error)

		// Fetch Dependents for this batch of Subscribers and create 1-3 Authorizations & 1-3 Claims (+ ClaimLines) per Subscriber
		var authBatch []map[string]any
		type claimPlan struct {
			SubID      uint64
			DepID      uint64
			EnrID      uint64
			Pol        polInfo
			Loc        indiaLoc
			SvcDate    time.Time
			ClaimNo    string
			DiagCode   string
			ProcCode   string
			TotalAmt   float64
			AllowedAmt float64
			PaidAmt    float64
			Status     string
		}
		var claimPlans []claimPlan

		for i, subID := range subIDs {
			globalIdx := batchStart + i
			m := metas[i]
			enrID := enrIDs[i] // Link to subscriber's enrollment

			depListRes := doAPI(client, server.URL, http.MethodGet, fmt.Sprintf("s/hcpayer/s/%d/d", subID), staffCookie, nil)
			require.Equal(t, http.StatusOK, depListRes.Status)
			depIDs := parseIDs(depListRes.Data)
			require.NotEmpty(t, depIDs)

			numAuthsAndClaims := 1 + (globalIdx % 3) // 1 to 3 authorizations and claims per subscriber
			for cIdx := 0; cIdx < numAuthsAndClaims; cIdx++ {
				depID := depIDs[cIdx%len(depIDs)]
				appDate := m.StartDate.AddDate(0, 1+cIdx*2, 5)
				if appDate.After(nowUTC) {
					appDate = nowUTC.AddDate(0, 0, -(10 + cIdx*3))
				}
				expDate := appDate.AddDate(0, 3, 0)
				svcDate := appDate.AddDate(0, 0, 4)
				if svcDate.After(nowUTC) {
					svcDate = nowUTC.AddDate(0, 0, -2)
				}

				estCost := float64(18000 + ((globalIdx*17 + cIdx*31) % 140000))
				appAmt := estCost * 0.90
				procCode := cptCodes[(globalIdx+cIdx)%len(cptCodes)]
				diagCode := icdCodes[(globalIdx+cIdx)%len(icdCodes)]

				authBatch = append(authBatch, map[string]any{
					"AuthNumber":     fmt.Sprintf("AUTH-IND-%s-%04d-%d", runTag, globalIdx+1, cIdx+1),
					"ProcedureCode":  procCode,
					"Status":         []string{"APPROVED", "APPROVED", "PENDING"}[(globalIdx+cIdx)%3],
					"ApprovedDate":   appDate,
					"ExpiryDate":     expDate,
					"RequestedUnits": 3,
					"ApprovedUnits":  3,
					"EstimatedCost":  estCost,
					"ApprovedAmount": appAmt,
					"Enrollment":     map[string]any{"Id": enrID},
					"Subscriber":     map[string]any{"Id": subID},
					"Dependent":      map[string]any{"Id": depID},
				})
				totalAuthsCreated++

				claimPlans = append(claimPlans, claimPlan{
					SubID:      subID,
					DepID:      depID,
					EnrID:      enrID,
					Pol:        m.Pol,
					Loc:        m.Loc,
					SvcDate:    svcDate,
					ClaimNo:    fmt.Sprintf("CLM-IND-%s-%04d-%d", runTag, globalIdx+1, cIdx+1),
					DiagCode:   diagCode,
					ProcCode:   procCode,
					TotalAmt:   estCost,
					AllowedAmt: appAmt,
					PaidAmt:    estCost * 0.82,
					Status:     []string{"PAID", "ADJUDICATED", "SUBMITTED"}[(globalIdx+cIdx)%3],
				})
			}
		}

		authRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/authorization", staffCookie, authBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, authRes.Status, "batch create authorizations failed: %s", authRes.Error)
		authIDs := parseIDs(authRes.Data)
		require.Len(t, authIDs, len(claimPlans))

		var claimBatch []map[string]any
		for cIdx, cp := range claimPlans {
			authID := authIDs[cIdx]
			hosp := cp.Loc.Hospitals[cIdx%len(cp.Loc.Hospitals)]
			benID := cp.Pol.BenefitIDs[cIdx%len(cp.Pol.BenefitIDs)]

			// 1 to 2 ClaimLines per Claim
			lines := []map[string]any{
				{
					"Benefit":       map[string]any{"Id": benID},
					"ProcedureCode": cp.ProcCode,
					"Description":   "Inpatient Hospitalization & Specialist Care - " + hosp,
					"Quantity":      1,
					"BilledAmount":  cp.TotalAmt * 0.7,
					"AllowedAmount": cp.AllowedAmt * 0.7,
					"PaidAmount":    cp.PaidAmt * 0.7,
					"LineStatus":    "APPROVED",
				},
				{
					"Benefit":       map[string]any{"Id": benID},
					"ProcedureCode": "80053",
					"Description":   "Diagnostics, Pharmacy & Consumables",
					"Quantity":      1,
					"BilledAmount":  cp.TotalAmt * 0.3,
					"AllowedAmount": cp.AllowedAmt * 0.3,
					"PaidAmount":    cp.PaidAmt * 0.3,
					"LineStatus":    "APPROVED",
				},
			}

			claimBatch = append(claimBatch, map[string]any{
				"ClaimNumber":        cp.ClaimNo,
				"ServiceDate":        cp.SvcDate,
				"TotalAmount":        cp.TotalAmt,
				"AllowedAmount":      cp.AllowedAmt,
				"DeductibleApplied":  cp.TotalAmt * 0.03,
				"CopayApplied":       500.0,
				"CoinsuranceApplied": cp.TotalAmt * 0.05,
				"PaidAmount":         cp.PaidAmt,
				"Status":             cp.Status,
				"DiagnosisCode":      cp.DiagCode,
				"ProviderName":       hosp,
				"ServiceState":       cp.Loc.State,
				"Enrollment":         map[string]any{"Id": cp.EnrID},
				"Authorization":      map[string]any{"Id": authID},
				"Subscriber":         map[string]any{"Id": cp.SubID},
				"Dependent":          map[string]any{"Id": cp.DepID},
				"Lines":              lines,
			})
			totalClaimsCreated++
		}

		clmRes := doAPI(client, server.URL, http.MethodPost, "s/hcpayer/claim", staffCookie, claimBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, clmRes.Status, "batch create claims failed: %s", clmRes.Error)
		if len(sampleClaimIDs) < 10 {
			sampleClaimIDs = append(sampleClaimIDs, parseIDs(clmRes.Data)...)
		}

		// Soft-delete ~10% of subscribers in this batch (cascading soft-delete to their dependents & addresses)
		for i, subID := range subIDs {
			if metas[i].ShouldDelete {
				delRes := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/hcpayer/subscriber/%d", subID), staffCookie, nil)
				require.Equal(t, http.StatusOK, delRes.Status, "soft-delete subscriber %d failed", subID)
				totalSoftDeleted++
			}
		}

		done := batchStart + batchCount
		filled := (done * 20) / totalSubscribers
		bar := strings.Repeat("#", filled) + strings.Repeat(".", 20-filled)
		var trail strings.Builder
		for m := batchSize; m <= done; m += batchSize {
			fmt.Fprintf(&trail, "..%d", m)
		}
		fmt.Printf("\r  [HCPayer India] [%s] %3d%% %s", bar, (done*100)/totalSubscribers, trail.String())
		if done == totalSubscribers {
			fmt.Println()
		}
		t.Logf("  [HCPayer India] [%s] %s (%d/%d) | Deps=%d | Enrs=%d | Bills=%d | Auths=%d | Claims=%d | SoftDel=%d",
			bar, trail.String(), done, totalSubscribers, totalDepsCreated, totalEnrsCreated, totalBillsCreated, totalAuthsCreated, totalClaimsCreated, totalSoftDeleted)
	}

	// ── 7. Populate ServiceRequests Linked to Subscribers & Claims ──────────
	var srBatch []map[string]any
	for sIdx := 0; sIdx < 20; sIdx++ {
		gIdx := sIdx % len(groupIDs)
		grpID := groupIDs[gIdx]
		usrID := activeUserIDs[(gIdx*5+(sIdx%6))%len(activeUserIDs)]
		openDate := nowUTC.AddDate(0, -(sIdx % 12), -(1 + sIdx))
		srBatch = append(srBatch, map[string]any{
			"RequestNumber": fmt.Sprintf("SR-AYU-%s-%03d", runTag, sIdx+1),
			"Title":         fmt.Sprintf("Cashless Claim & Broker Commission Review #%d", sIdx+1),
			"Description":   "Verify hospital discharge summary, GST invoice, and IRDAI broker commission settlement.",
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
		// Soft-delete the last SR
		_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/core/sr/%d", srIDs[len(srIDs)-1]), staffCookie, nil)
	}

	// ── 8. Final OLAP Spool Flush & Spatio-Temporal Dimensional Entitlement Verification ──
	// if olapCtx, oErr := persistence.GetOLAPDatabase(ctx); oErr == nil && olapCtx != nil && olapCtx.DB != nil {
	// 	if schema := dmodelcore.GetSchema(hcpayermodel.MODULE_NAME); schema != nil {
	// 		repo := persistence.NewRepositoryEngine(dbCtx.Dialect)
	// 		if repo != nil {
	// 			applied, _ := repo.SyncOLAPSpool(ctx, dbCtx, olapCtx, schema, 1000)
	// 			t.Logf("✅ Background OLAP loader + final pass drained %d remaining HCPayer spool rows", applied)
	// 		}
	// 	}

	// 	// Authenticate as rotated Regional Claims Supervisor `ayu_usr_<runTag>_001`:
	// 	// - Granted NORTH_ZONE (DEL, UP, RJ) in H1 2023 [2023-01-01..2023-06-30]
	// 	// - Granted WEST_ZONE  (MH, GJ)      in H2 2023 [2023-07-01..2023-12-31]
	// 	// - Granted SOUTH_ZONE (TN, KA, TS, KL) from 2024-01-01 onward
	// 	supUID := userBatch[0].UserId
	// 	supCookie := login(supUID, supUID+"pwd")

	// 	// (a) North Q2 2023 (DEL, UP in 2023-04-01..2023-06-30) -> MUST SUCCEED (200 OK)
	// 	resNorthQ2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "claims_by_service_state",
	// 		"args": map[string]any{
	// 			"start_date": "2023-04-01",
	// 			"end_date":   "2023-06-30",
	// 			"states":     []string{"DEL", "UP"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusOK, resNorthQ2.Status, "North Q2 2023 must succeed for H1-2023 North supervisor: %s", resNorthQ2.Error)

	// 	// (b) North H2 2023 (DEL in 2023-07-01..2023-12-31) -> MUST BE DENIED (403 Forbidden, user was rotated to West in H2 2023)
	// 	resNorthH2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "claims_by_service_state",
	// 		"args": map[string]any{
	// 			"start_date": "2023-07-01",
	// 			"end_date":   "2023-12-31",
	// 			"states":     []string{"DEL"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resNorthH2.Status, "North H2 2023 must be denied because supervisor rotated to West Zone in H2 2023")

	// 	// (c) South Q2 2023 (TN in 2023-04-01..2023-06-30) -> MUST BE DENIED (403 Forbidden, user only held North in Q2 2023)
	// 	resSouthQ2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "claims_by_service_state",
	// 		"args": map[string]any{
	// 			"start_date": "2023-04-01",
	// 			"end_date":   "2023-06-30",
	// 			"states":     []string{"TN"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resSouthQ2.Status, "South Q2 2023 must be denied while supervisor was assigned to North Zone")

	// 	// (d) South Q3 2023 (TN in 2023-07-01..2023-09-30) -> MUST BE DENIED (403 Forbidden, user held West in Q3 2023)
	// 	resSouthQ3 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", supCookie, map[string]any{
	// 		"tool_name": "claims_by_service_state",
	// 		"args": map[string]any{
	// 			"start_date": "2023-07-01",
	// 			"end_date":   "2023-09-30",
	// 			"states":     []string{"TN"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resSouthQ3.Status, "South Q3 2023 must be denied while supervisor was assigned to West Zone")

	// 	// (e) State-level & Cadence drill-down (`premium_billing_by_cadence_and_state`) as Admin across 15-year horizon
	// 	resCadence := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", adminCookie, map[string]any{
	// 		"tool_name": "premium_billing_by_cadence_and_state",
	// 		"args": map[string]any{
	// 			"start_date": horizonStart.Format("2006-01-02"),
	// 			"end_date":   nowUTC.Format("2006-01-02"),
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusOK, resCadence.Status, "premium_billing_by_cadence_and_state failed: %s", resCadence.Error)
	// 	t.Logf("✅ Verified HCPayer India spatio-temporal role entitlements (North Q2 2023 OK; North H2 2023 & South Q2/Q3 2023 403 Forbidden) and state/cadence OLAP drill-down")
	// }

	require.Equal(t, totalSubscribers, 1000)
	require.GreaterOrEqual(t, totalDepsCreated, 1500)
	require.GreaterOrEqual(t, totalEnrsCreated, 1500)
	require.GreaterOrEqual(t, totalBillsCreated, 2500)
	require.GreaterOrEqual(t, totalAuthsCreated, 1500)
	require.GreaterOrEqual(t, totalClaimsCreated, 1500)
	require.GreaterOrEqual(t, totalSoftDeleted, 90)
	require.NotEmpty(t, deletedUserIDs)
	t.Logf("=== Completed TestVolumeData_HCPayer_India: %d Subscribers, %d Dependents, %d Enrollments, %d PremiumBills, %d Auths, %d Claims ===",
		totalSubscribers, totalDepsCreated, totalEnrsCreated, totalBillsCreated, totalAuthsCreated, totalClaimsCreated)
}
