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
	"valluvapp/dmodels/finrbankmodel"
	"valluvapp/persistence"
	"valluvapp/runner"
	"valluvapp/thesvcs"

	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/batchmodel"
	_ "valluvapp/dmodels/hcpayermodel"
	_ "valluvapp/dmodels/hcprovidermodel"
	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/batch"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"
)

// TestVolumeData_FINRBank_India populates 1,000 realistic Indian Retail Banking customers
// over a 15-year historical horizon (with currently active, matured/closed/inactive, and soft-deleted records),
// cascading 1-3 children down the line (Accounts across Savings, Checking, TermDeposit, and CreditFacility,
// Nominees, SavingsDetails, DepositDetails, CreditDetails, Collaterals, RepaymentSchedules, and
// TransactionLedgers in INR, plus extensive Roles, ScopeGroups, Users, UserGroups, and ServiceRequests).
// Completely self-contained with zero dependencies on any other test file or helper.
func TestVolumeData_FINRBank_India(t *testing.T) {
	ctx := context.Background()
	dbCtx, err := persistence.GetDatabase(ctx)
	if err != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.DB.Ping() != nil {
		t.Skip("Skipping TestVolumeData_FINRBank_India: OLTP database connection not available")
		return
	}

	const (
		tenantMnemonic = "selvam"
		tenantName     = "Selvam - Prosperity - Bank Ltd."
		tenantBrand    = "Selvam Bank"
		adminUserID    = "selvam"
		adminPassword  = "selvampwd"
		staffUserID    = "selvams"
		staffPassword  = "selvamspwd"
		totalCustomers = 1000
	)

	rng := rand.New(rand.NewSource(time.Now().UnixNano() + 202))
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
		cfgPath := filepath.Join(t.TempDir(), "selvam.json")
		cfgJSON := fmt.Sprintf(`{"mnemonic":%q,"name":%q,"brand_name":%q,"modules":[{"name":"finrbank"},{"name":"agent"}]}`,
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
			"--email=admin@selvambank.co.in",
			"--firstName=Selvam",
			"--lastName=Admin",
			"--primaryPhone=+919840000001",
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
			"--firstName=Sundar",
			"--lastName=Raghavan",
			"--email=staff@selvambank.co.in",
			"--primaryPhone=+919840000002",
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
		Port:          "8392",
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
		schema := dmodelcore.GetSchema(finrbankmodel.MODULE_NAME)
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

	// ── 3. India Geography, Bank Branches & Demographics ────────────────────
	type indiaBranchLoc struct {
		BranchCode string
		City       string
		District   string
		State      string
		PinPrefix  string
	}
	branchLocs := []indiaBranchLoc{
		{"DEL-CP", "New Delhi", "New Delhi", "DEL", "110"},
		{"DEL-SOUTH", "New Delhi", "South Delhi", "DEL", "110"},
		{"GGN-HUB", "Gurugram", "Gurugram", "HR", "122"},
		{"NOI-SEC18", "Noida", "Gautam Buddha Nagar", "UP", "201"},
		{"LKO-HAZ", "Lucknow", "Lucknow", "UP", "226"},
		{"CHD-SEC17", "Chandigarh", "Chandigarh", "PB", "160"},
		{"MUM-BKC", "Mumbai", "Mumbai Suburban", "MH", "400"},
		{"MUM-NAR", "Mumbai", "Mumbai City", "MH", "400"},
		{"PUN-KOT", "Pune", "Pune", "MH", "411"},
		{"AMD-CG", "Ahmedabad", "Ahmedabad", "GJ", "380"},
		{"CHN-ANN", "Chennai", "Chennai", "TN", "600"},
		{"CHN-TNGR", "Chennai", "Chennai", "TN", "600"},
		{"CBE-RS", "Coimbatore", "Coimbatore", "TN", "641"},
		{"BLR-MGR", "Bengaluru", "Bengaluru Urban", "KA", "560"},
		{"BLR-WFD", "Bengaluru", "Bengaluru Urban", "KA", "560"},
		{"HYD-BAN", "Hyderabad", "Hyderabad", "TS", "500"},
		{"COK-MGR", "Kochi", "Ernakulam", "KL", "682"},
		{"KOL-PRK", "Kolkata", "Kolkata", "WB", "700"},
		{"BBS-JNP", "Bhubaneswar", "Khordha", "OR", "751"},
	}

	firstNamesM := []string{
		"Aravind", "Bala", "Chandran", "Deepak", "Eshwar", "Gopal", "Harish", "Jagan", "Karthik", "Lakshman",
		"Madhavan", "Nitin", "Prabhu", "Raghu", "Sathish", "Tarun", "Uday", "Vasanth", "Yogesh", "Zubin",
		"Aarav", "Rohan", "Vikram", "Siddharth", "Pranav", "Rajesh", "Suresh", "Manoj", "Anil", "Sanjay",
		"Ashwin", "Bharath", "Chetan", "Dinesh", "Ganesh", "Hemant", "Ishaan", "Jayant", "Kiran", "Lokesh",
		"Murugan", "Naveen", "Omkar", "Pavan", "Rahul", "Sachin", "Senthil", "Umesh", "Varun", "Yash",
	}
	firstNamesF := []string{
		"Abirami", "Bhavani", "Chitra", "Deepa", "Eshwari", "Gayathri", "Hema", "Indira", "Janaki", "Kavitha",
		"Lakshmi", "Meenakshi", "Nandini", "Padma", "Revathi", "Saranya", "Thara", "Uma", "Vidya", "Yamini",
		"Ananya", "Diya", "Priya", "Divya", "Sneha", "Pooja", "Neha", "Swati", "Shruti", "Rekha",
		"Aadhya", "Anika", "Devika", "Gauri", "Kalpana", "Lavanya", "Madhavi", "Malini", "Mythili", "Navya",
		"Nithya", "Pari", "Pavithra", "Radha", "Ranjani", "Shalini", "Sunita", "Anita", "Vaishnavi", "Zoya",
	}
	lastNames := []string{
		"Subramanian", "Sundaram", "Natarajan", "Krishnamurthy", "Venkataraman", "Iyer", "Iyengar", "Pillai", "Menon", "Nair",
		"Reddy", "Rao", "Patel", "Shah", "Mehta", "Deshmukh", "Kulkarni", "Joshi", "Sharma", "Verma",
		"Gupta", "Agarwal", "Chatterjee", "Mukherjee", "Banerjee", "Singh", "Choudhary", "Mishra", "Bhat", "Hegde",
		"Raghavan", "Gopalan", "Kamath", "Pai", "Shetty", "Gowda", "Patil", "Pawar", "Shinde", "Chavan",
		"Bose", "Das", "Ghosh", "Sengupta", "Naidu", "Rathore", "Tiwari", "Kapoor", "Malhotra", "Khanna",
	}
	streets := []string{"Anna Salai", "MG Road", "Connaught Circus", "Bandra Kurla Complex", "Indiranagar 100ft Road", "Banjara Hills Road No 1", "Park Street", "CG Road", "Marine Drive", "T Nagar Usman Road", "Koramangala 80ft Road", "Hazratganj"}

	mkIndianAddr := func(loc indiaBranchLoc, since time.Time, till *time.Time) *coremodel.Address {
		addr, aErr := dmodelcore.New(staffUserID, func(a *coremodel.Address) core.Err {
			a.AddressType = "PRIMARY"
			a.IsPrimary = true
			a.AddressLine1 = fmt.Sprintf("No. %d, %s", 10+rng.Intn(900), streets[rng.Intn(len(streets))])
			a.AddressLine2 = fmt.Sprintf("%s Branch Circle", loc.City)
			a.City = loc.City
			a.District = loc.District
			a.State = loc.State
			a.PostalCode = fmt.Sprintf("%s%03d", loc.PinPrefix, 1+rng.Intn(95))
			a.Country = "IN"
			a.Since = since
			a.Till = till
			return nil
		})
		require.NoError(t, aErr)
		return addr
	}

	// ── 4. Populate Governance: Roles, ScopeGroups, 60 Users, URAs & UserGroups ──
	t.Logf("--- Step 1: Populating Selvam Bank India Governance (Roles, ScopeGroups, 60 Users, UserGroups) ---")
	roleSpecs := []struct{ Cat, Code, Name string }{
		{"MANAGEMENT", "CS_DIRECTOR", "National Retail Banking Director"},
		{"OPERATIONS", "SALES_MANAGER", "CASA & Wealth Acquisition Manager"},
		{"OPERATIONS", "CS_MANAGER", "Branch Customer Relationship Manager"},
		{"MANAGEMENT", "BRANCH_MANAGER", "Zonal & Branch Operations Manager"},
		{"FINANCE", "FINANCE_ANALYST", "Treasury, ALM & NII Analyst"},
		{"CREDIT", "CREDIT_UNDERWRITER", "Retail Loan & Mortgage Sanction Officer"},
		{"COMPLIANCE", "RBI_KYCAMLOFFICER", "RBI KYC, CERSAI & AML Compliance Officer"},
		{"OPERATIONS", "TREASURY_DEALER", "Fixed Deposit & Rates Desk Officer"},
		{"OPERATIONS", "COLLECTIONS_LEAD", "Retail NPA & EMI Recovery Lead"},
		{"OPERATIONS", fmt.Sprintf("UPI_RECON_%s", runTag), "NPCI UPI / IMPS Clearing Officer"},
		{"OPERATIONS", fmt.Sprintf("RETIRED_CHQ_%s", runTag), "Discontinued Manual Outstation Cheque Clerk"},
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
			r.Description = rs.Name + " - Selvam Retail Banking India"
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

	mkScope := func(kind, code, name string, parentID uint64, states, branches string) uint64 {
		getRes := doAPI(client, server.URL, http.MethodGet, "s/core/sg/Code="+code+"?includeDeleted=true", adminCookie, nil)
		if getRes.Status == http.StatusOK {
			if id := parseID(getRes.Data); id > 0 {
				return id
			}
		}
		payload := map[string]any{
			"Kind":     kind,
			"Code":     code,
			"Name":     name,
			"States":   states,
			"Branches": branches,
			"Since":    horizonStart,
		}
		if parentID > 0 {
			payload["Parent"] = map[string]any{"Id": parentID}
		}
		res := doAPI(client, server.URL, http.MethodPost, "s/core/sg", adminCookie, payload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, res.Status)
		return parseID(res.Data)
	}

	// Multi-Level Conceptual Geographic Hierarchy (`core.ScopeGroup`):
	// WORLD -> Macro-Regions (SUBCONTINENT, ME, SEA, EU) -> INDIA_CIRCLES -> 4 Cardinal Circles (N/S/E/W) -> States -> Sub-Regions / Branches
	sgWorld := mkScope("GLOBAL", "WORLD_"+runTag, "Global MNC Banking Operations", 0, "", "")
	sgSubcontinent := mkScope("MACRO_REGION", "SUBCONTINENT_"+runTag, "Indian Subcontinent Banking Division", sgWorld, "", "")
	_ = mkScope("MACRO_REGION", "ME_DIFC_"+runTag, "Middle East DIFC & Gulf Banking", sgWorld, "DXB,AUH", "")
	_ = mkScope("MACRO_REGION", "SEA_SG_"+runTag, "Southeast Asia Gift-City & SG Banking", sgWorld, "SGP,KUL", "")
	_ = mkScope("MACRO_REGION", "EU_FRANKFURT_"+runTag, "European Union Banking Desk", sgWorld, "FRA,AMS", "")

	sgAllCircles := mkScope("COUNTRY", "INDIA_CIRCLES_"+runTag, "All India Banking Circles", sgSubcontinent, "", "")
	sgNorth := mkScope("REGION", "NORTH_CIRCLE_"+runTag, "Northern Banking Circle (N)", sgAllCircles, "", "")
	sgSouth := mkScope("REGION", "SOUTH_CIRCLE_"+runTag, "Southern Banking Circle (S)", sgAllCircles, "", "")
	sgEast := mkScope("REGION", "EAST_CIRCLE_"+runTag, "Eastern Banking Circle (E)", sgAllCircles, "", "")
	sgWest := mkScope("REGION", "WEST_CIRCLE_"+runTag, "Western Banking Circle (W)", sgAllCircles, "", "")

	// State-level & Sub-Region child ScopeGroups under each Cardinal Circle
	sgStateDEL := mkScope("STATE", "STATE_DEL_NCR_"+runTag, "Delhi & NCR Banking State", sgNorth, "DEL,HR", "DEL-CP,DEL-SOUTH,GGN-HUB")
	sgStateUP := mkScope("STATE", "STATE_UP_"+runTag, "Uttar Pradesh Banking State", sgNorth, "UP", "NOI-SEC18,LKO-HAZ")
	sgStatePB := mkScope("STATE", "STATE_PB_"+runTag, "Punjab & Chandigarh Banking State", sgNorth, "PB", "CHD-SEC17")

	sgStateTN := mkScope("STATE", "STATE_TN_"+runTag, "Tamil Nadu Banking State", sgSouth, "", "")
	_ = mkScope("SUB_REGION", "SUB_TN_CHENNAI_"+runTag, "Chennai Metro Banking Sub-Region", sgStateTN, "TN", "CHN-ANN,CHN-TNGR")
	_ = mkScope("SUB_REGION", "SUB_TN_KONGU_"+runTag, "Coimbatore & Kongu Banking Sub-Region", sgStateTN, "TN", "CBE-RS")
	sgStateKA := mkScope("STATE", "STATE_KA_"+runTag, "Karnataka Banking State", sgSouth, "KA", "BLR-MGR,BLR-WFD")
	sgStateTS := mkScope("STATE", "STATE_TS_"+runTag, "Telangana Banking State", sgSouth, "TS", "HYD-BAN")
	sgStateKL := mkScope("STATE", "STATE_KL_"+runTag, "Kerala Banking State", sgSouth, "KL", "COK-MGR")

	sgStateWB := mkScope("STATE", "STATE_WB_"+runTag, "West Bengal Banking State", sgEast, "WB", "KOL-PRK")
	sgStateOR := mkScope("STATE", "STATE_OR_"+runTag, "Odisha Banking State", sgEast, "OR", "BBS-JNP")

	sgStateMH := mkScope("STATE", "STATE_MH_"+runTag, "Maharashtra Banking State", sgWest, "", "")
	_ = mkScope("SUB_REGION", "SUB_MH_MUM_"+runTag, "Mumbai Financial Hub Sub-Region", sgStateMH, "MH", "MUM-BKC,MUM-NAR")
	_ = mkScope("SUB_REGION", "SUB_MH_PUNE_"+runTag, "Pune Western Corridor Sub-Region", sgStateMH, "MH", "PUN-KOT")
	sgStateGJ := mkScope("STATE", "STATE_GJ_"+runTag, "Gujarat Banking State", sgWest, "GJ", "AMD-CG")

	scopeIDs := []uint64{
		sgAllCircles, sgNorth, sgSouth, sgEast, sgWest,
		sgStateDEL, sgStateUP, sgStatePB, sgStateTN, sgStateKA, sgStateTS, sgStateKL, sgStateWB, sgStateOR, sgStateMH, sgStateGJ,
	}

	const totalUsers = 60
	var activeUserIDs []uint64
	var deletedUserIDs []uint64
	var userBatch []*coremodel.User
	userRoleCodes := []string{"CS_DIRECTOR", "SALES_MANAGER", "CS_MANAGER", "BRANCH_MANAGER", "FINANCE_ANALYST", "CREDIT_UNDERWRITER", "RBI_KYCAMLOFFICER", "TREASURY_DEALER"}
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
		isFemale := uIdx%2 == 0
		sex := "M"
		fn := firstNamesM[rng.Intn(len(firstNamesM))]
		if isFemale {
			sex = "F"
			fn = firstNamesF[rng.Intn(len(firstNamesF))]
		}
		ln := lastNames[rng.Intn(len(lastNames))]
		uid := mkUserID(fn, ln)
		loc := branchLocs[uIdx%len(branchLocs)]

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
				tPast = nowUTC.AddDate(0, -4, 0)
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
			u.DateOfBirth = nowUTC.AddDate(-(24 + rng.Intn(34)), -rng.Intn(11), -rng.Intn(25))
			u.Email = fmt.Sprintf("%s.%s.%d@selvambank.co.in", strings.ToLower(fn), strings.ToLower(ln), uIdx+1)
			u.PrimaryPhone = fmt.Sprintf("+9194%08d", 30000000+uIdx)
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
	// User 0 (`slv_usr_<runTag>_001`) is configured as a rotated Zonal & Branch Operations Manager (`BRANCH_MANAGER`):
	//   - H1 2023 (2023-01-01 .. 2023-06-30): NORTH_CIRCLE (DEL, HR, UP, PB)
	//   - H2 2023 (2023-07-01 .. 2023-12-31): WEST_CIRCLE  (MH, GJ)
	//   - 2024+   (2024-01-01 .. +2 years):   SOUTH_CIRCLE (TN, KA, TS, KL)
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
					"Role":       map[string]any{"Id": roleIDs["BRANCH_MANAGER"]},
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
		{"GRP_CASA_OPS_" + runTag, "CASA Onboarding & Video-KYC Desk", "Savings and current account CKYC verification", coremodel.GroupStrategySelfAssign},
		{"GRP_FD_TREAS_" + runTag, "Term Deposit & Senior Citizen Desk", "Fixed deposit issuance, renewal, and premature closure", coremodel.GroupStrategySelfAssign},
		{"GRP_RETAIL_LOAN_" + runTag, "Retail Home & Auto Loan Sanction Cell", "CIBIL verification, legal valuation, and disbursement", coremodel.GroupStrategyRandom},
		{"GRP_UPI_NEFT_" + runTag, "Digital Channels & RTGS/NEFT Dispute Cell", "UPI chargebacks and failed IMPS reconciliation", coremodel.GroupStrategyRandom},
		{"GRP_NPA_COLL_" + runTag, "Credit Collections & Restructuring Desk", "Overdue EMI follow-up and SARFAESI notices", coremodel.GroupStrategySelfAssign},
		{"GRP_OLD_LOCKER_" + runTag, "Retired Manual Ledger Unit", "Decommissioned branch paper ledger desk", coremodel.GroupStrategySelfAssign},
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

	// ── 5. Populate AccountPlans (15-Year PLM Products, InterestRateLedgers & BankRateSheets) ──
	t.Logf("--- Step 2: Populating AccountPlans, InterestRateLedgers, and BankRateSheets in INR ---")
	savType := finrbankmodel.AccountSavings
	chkType := finrbankmodel.AccountChecking
	tdType := finrbankmodel.AccountTermDeposit
	crdType := finrbankmodel.AccountCreditFacility

	planSpecs := []struct {
		Mnemonic    string
		Name        string
		AcctType    *finrbankmodel.AccountType
		MinOpen     float64
		MinBal      float64
		RatePct     float64
		PenaltyPct  float64
		MinTerm     uint16
		MaxTerm     uint16
		Period      finrbankmodel.Periodicity
		Tier        string
		StartYrAgo  int
		EndYrOffset int
	}{
		{"SAV-SLV-PRM-" + runTag, "Selvam Unnati Premier Savings Account", &savType, 10000, 10000, 4.00, 0, 0, 3650, finrbankmodel.PeriodQuarterly, "AFFLUENT", 15, 3},
		{"SAV-SLV-REG-" + runTag, "Selvam Jan Dhan & Regular Savings Account", &savType, 1000, 500, 3.50, 0, 0, 3650, finrbankmodel.PeriodQuarterly, "MASS", 15, 3},
		{"CHK-SLV-BIZ-" + runTag, "Selvam Vyapar Plus Current Account", &chkType, 25000, 25000, 0.00, 0, 0, 3650, finrbankmodel.PeriodMonthly, "CORPORATE", 15, 3},
		{"TDP-SLV-1YR-" + runTag, "Selvam Samriddhi Cumulative Fixed Deposit", &tdType, 25000, 25000, 7.10, 1.00, 180, 1825, finrbankmodel.PeriodQuarterly, "AFFLUENT", 15, 3},
		{"TDP-SLV-SNR-" + runTag, "Selvam Varishtha Citizen High-Yield FD", &tdType, 10000, 10000, 7.65, 0.50, 90, 3650, finrbankmodel.PeriodQuarterly, "SENIOR_CITIZEN", 14, 3},
		{"CRD-SLV-HOM-" + runTag, "Selvam Griha Lakshmi Home Loan Facility", &crdType, 0, 0, 8.75, 2.00, 365, 5475, finrbankmodel.PeriodMonthly, "AFFLUENT", 15, 3},
		{"CRD-SLV-AUT-" + runTag, "Selvam Vahan Drive Auto & MSME Credit", &crdType, 0, 0, 9.40, 2.00, 365, 2555, finrbankmodel.PeriodMonthly, "MASS", 13, 3},
		{"TDP-SLV-OLD-" + runTag, "Selvam 2012 Tax-Saver 5Y FD (Discontinued)", &tdType, 15000, 15000, 8.25, 1.50, 1825, 1825, finrbankmodel.PeriodAnnual, "MASS", 15, -3},
	}

	type planInfo struct {
		ID          uint64
		Mnemonic    string
		AcctType    finrbankmodel.AccountType
		RateSheetID uint64
		RatePct     float64
		Since       time.Time
		Till        time.Time
	}
	var plansByType = make(map[finrbankmodel.AccountType][]planInfo)
	var allPlans []planInfo

	for i, ps := range planSpecs {
		pSince := nowUTC.AddDate(-ps.StartYrAgo, 0, 0)
		pTill := nowUTC.AddDate(ps.EndYrOffset, 0, 0)

		prod, prErr := dmodelcore.New(staffUserID, func(p *coremodel.Product) core.Err {
			p.ProductCode = fmt.Sprintf("BNK-PRD-%s-%02d", runTag, i+1)
			p.ProductVersion = 1
			p.Name = ps.Name
			p.Description = ps.Name + " (RBI Compliant Retail Banking Product)"
			p.ProductCategory = "BANK_PLAN"
			if ps.EndYrOffset < 0 {
				p.LifecycleStatus = "RETIRED"
				p.IsSellable = false
			} else {
				p.LifecycleStatus = "ACTIVE"
				p.IsSellable = true
			}
			p.Since = pSince
			p.Till = &pTill
			return nil
		})
		require.NoError(t, prErr)

		planObj, plErr := dmodelcore.New(staffUserID, func(p *finrbankmodel.AccountPlan) core.Err {
			p.Product = prod
			p.Mnemonic = ps.Mnemonic
			p.PlanName = ps.Name
			p.AccountType = ps.AcctType
			p.MinOpeningBalance = ps.MinOpen
			p.MinimumBalance = ps.MinBal
			p.PreClosable = true
			p.PreClosePenalty = ps.PenaltyPct
			p.MinimumTermDays = ps.MinTerm
			p.MaximumTermDays = ps.MaxTerm
			p.MarketSegments = coremodel.JSON{"segments": []string{ps.Tier, "INDIA_RETAIL"}}
			p.Cumulative = ps.Period
			p.Since = pSince
			p.Till = &pTill
			return nil
		})
		require.NoError(t, plErr)
		pRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/accountplan", staffCookie, planObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, pRes.Status, "create AccountPlan %s: %s", ps.Mnemonic, pRes.Error)
		planID := parseID(pRes.Data)
		require.NotZero(t, planID)

		// Create 2 chronological InterestRateLedger slices across the 15-year window
		midDate := pSince.AddDate(5, 0, 0)
		irlBatch := []map[string]any{
			{
				"Plan":         map[string]any{"Id": planID},
				"InterestRate": ps.RatePct + 0.50,
				"MarginRate":   0.25,
				"Since":        pSince,
				"Till":         midDate,
			},
			{
				"Plan":         map[string]any{"Id": planID},
				"InterestRate": ps.RatePct,
				"MarginRate":   0.35,
				"Since":        midDate,
				"Till":         pTill,
			},
		}
		irlRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/interestrateledger", staffCookie, irlBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, irlRes.Status)

		// Create core.Rate & BankRateSheet in INR
		rtObj, rtErr := dmodelcore.New(staffUserID, func(r *coremodel.Rate) core.Err {
			r.RateCode = fmt.Sprintf("RT-SLV-%s-%02d", runTag, i+1)
			r.Description = "INR Rate Schedule - " + ps.Name
			r.Currency = "INR"
			r.UnitAmount = 0
			r.RatePercent = ps.RatePct
			r.UnitOfMeasure = "PER_ANNUM"
			r.EffectivePriority = 10
			r.Since = pSince
			r.Till = &pTill
			return nil
		})
		require.NoError(t, rtErr)
		rtRes := doAPI(client, server.URL, http.MethodPost, "s/core/rate", staffCookie, rtObj)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, rtRes.Status)
		rtID := parseID(rtRes.Data)

		brsPayload := map[string]any{
			"Plan":         map[string]any{"Id": planID},
			"Rate":         map[string]any{"Id": rtID},
			"CustomerTier": ps.Tier,
			"MinBalance":   ps.MinBal,
			"MaxBalance":   50000000.0,
			"TenorDays":    ps.MaxTerm,
			"DiscountPct":  0.0,
			"MarginSpread": 0.25,
			"RateScope":    "INTEREST_BASE",
			"Since":        pSince,
			"Till":         pTill,
		}
		brsRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/bankratesheet", staffCookie, brsPayload)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, brsRes.Status)
		brsID := parseID(brsRes.Data)

		if ps.EndYrOffset < 0 {
			// Soft-delete the retired BankRateSheet so soft-deleted rate sheets exist in DB
			_ = doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/finrbank/bankratesheet/%d", brsID), staffCookie, nil)
		} else {
			pi := planInfo{
				ID:          planID,
				Mnemonic:    ps.Mnemonic,
				AcctType:    *ps.AcctType,
				RateSheetID: brsID,
				RatePct:     ps.RatePct,
				Since:       pSince,
				Till:        pTill,
			}
			plansByType[*ps.AcctType] = append(plansByType[*ps.AcctType], pi)
			allPlans = append(allPlans, pi)
		}
	}

	// ── 6. Populate 1,000 Customers & Cascading Accounts, Nominees, Details, Schedules & Txns ──
	t.Logf("--- Step 3: Populating %d Customers with 1-3 Accounts, Nominees, Details, RepaymentSchedules & INR Transactions ---", totalCustomers)

	const batchSize = 50
	acctTypesCycle := []finrbankmodel.AccountType{
		finrbankmodel.AccountSavings,
		finrbankmodel.AccountTermDeposit,
		finrbankmodel.AccountCreditFacility,
		finrbankmodel.AccountChecking,
	}
	collateralTypes := []string{"RESIDENTIAL_PROPERTY", "GOLD_ORNAMENTS", "COMMERCIAL_PLOT", "NSC_GOVT_BONDS"}

	var (
		totalAcctsCreated     int
		totalNomineesCreated  int
		totalSavingsCreated   int
		totalDepositsCreated  int
		totalCreditsCreated   int
		totalCollaterals      int
		totalSchedulesCreated int
		totalTxnsCreated      int
		totalSoftDeletedCusts int
	)

	for batchStart := 0; batchStart < totalCustomers; batchStart += batchSize {
		batchCount := batchSize
		if batchStart+batchCount > totalCustomers {
			batchCount = totalCustomers - batchStart
		}

		custBatch := make([]map[string]any, 0, batchCount)
		type custMeta struct {
			GlobalIdx    int
			Loc          indiaBranchLoc
			Since        time.Time
			Till         time.Time
			IsCurrent    bool
			ShouldDelete bool
			NumAccts     int // 1 to 3 accounts per customer
			LastName     string
			AcctNumbers  []finrbankmodel.AccountNumberType
			AcctTypes    []finrbankmodel.AccountType
			AcctPlans    []planInfo
			AcctBalances []float64
			AcctStatuses []string
		}
		metas := make([]custMeta, 0, batchCount)

		for i := 0; i < batchCount; i++ {
			globalIdx := batchStart + i
			loc := branchLocs[globalIdx%len(branchLocs)]

			yearsAgo := 15 - (globalIdx % 15)
			custSince := nowUTC.AddDate(-yearsAgo, -(globalIdx % 11), -(1 + (globalIdx % 25)))
			if custSince.Before(horizonStart) {
				custSince = horizonStart.AddDate(0, globalIdx%6, globalIdx%20)
			}
			if !custSince.Before(nowUTC.AddDate(0, -1, 0)) {
				custSince = nowUTC.AddDate(0, -3, -(globalIdx % 20))
			}

			shouldDelete := (globalIdx % 10) == 9
			isCurrent := (globalIdx%10) < 7 && !shouldDelete

			var custTill time.Time
			if isCurrent {
				custTill = nowUTC.AddDate(3, 0, 0)
			} else {
				custTill = custSince.AddDate(1+(globalIdx%4), 0, 0)
				if !custTill.Before(nowUTC) {
					custTill = nowUTC.AddDate(0, -2, -(1 + (globalIdx % 15)))
				}
			}

			isFemale := (globalIdx % 2) == 1
			sex := "M"
			fn := firstNamesM[rng.Intn(len(firstNamesM))]
			if isFemale {
				sex = "F"
				fn = firstNamesF[rng.Intn(len(firstNamesF))]
			}
			ln := lastNames[rng.Intn(len(lastNames))]
			dob := custSince.AddDate(-(21 + (globalIdx % 45)), -(globalIdx % 11), -(globalIdx % 25))
			email := fmt.Sprintf("%s.%s.%04d@selvamcustomer.in", strings.ToLower(fn), strings.ToLower(ln), globalIdx+1)

			numAccts := 1 + (globalIdx % 3) // 1 to 3 accounts per customer
			cm := custMeta{
				GlobalIdx:    globalIdx,
				Loc:          loc,
				Since:        custSince,
				Till:         custTill,
				IsCurrent:    isCurrent,
				ShouldDelete: shouldDelete,
				NumAccts:     numAccts,
				LastName:     ln,
			}

			var embeddedAccts []map[string]any
			for aIdx := 0; aIdx < numAccts; aIdx++ {
				aType := acctTypesCycle[(globalIdx+aIdx)%len(acctTypesCycle)]
				if aIdx == 0 && aType == finrbankmodel.AccountCreditFacility {
					aType = finrbankmodel.AccountSavings // Primary account is CASA/Deposit
				}
				candidates := plansByType[aType]
				plan := candidates[(globalIdx+aIdx)%len(candidates)]

				acctNo := finrbankmodel.AccountNumberType(fmt.Sprintf("SLV%s%04d%02d", runTag, globalIdx+1, aIdx+1))
				bal := float64(25000 + ((globalIdx*13 + aIdx*29) % 450000))
				if aType == finrbankmodel.AccountTermDeposit {
					bal = float64(100000 + ((globalIdx * 19) % 900000))
				} else if aType == finrbankmodel.AccountCreditFacility {
					bal = float64(350000 + ((globalIdx * 23) % 2500000))
				}

				status := "ACTIVE"
				if !isCurrent {
					if aType == finrbankmodel.AccountSavings || aType == finrbankmodel.AccountChecking {
						status = []string{"DORMANT", "CLOSED"}[(globalIdx+aIdx)%2]
					} else {
						status = "CLOSED"
					}
				}

				// 1 to 2 Nominees on the Account
				numNoms := 1 + ((globalIdx + aIdx) % 2)
				var noms []*finrbankmodel.Nominee
				for nIdx := 0; nIdx < numNoms; nIdx++ {
					nFn := firstNamesF[rng.Intn(len(firstNamesF))]
					nSex := "F"
					if nIdx%2 == 1 {
						nFn = firstNamesM[rng.Intn(len(firstNamesM))]
						nSex = "M"
					}
					nomObj, nErr := dmodelcore.New(staffUserID, func(n *finrbankmodel.Nominee) core.Err {
						n.FirstName = nFn
						n.LastName = ln
						n.Sex = nSex
						n.DateOfBirth = dob.AddDate(nIdx*18, 0, 0)
						n.Email = fmt.Sprintf("nominee.%d.%04d@selvamcustomer.in", nIdx+1, globalIdx+1)
						n.PhoneNumber = fmt.Sprintf("+9199%08d", 40000000+globalIdx*10+nIdx)
						n.Relationship = []string{"SPOUSE", "CHILD", "PARENT"}[(globalIdx+nIdx)%3]
						n.Since = custSince
						n.Till = &custTill
						n.Addresses = []*coremodel.Address{mkIndianAddr(loc, custSince, nil)}
						return nil
					})
					require.NoError(t, nErr)
					noms = append(noms, nomObj)
					totalNomineesCreated++
				}

				embeddedAccts = append(embeddedAccts, map[string]any{
					"AccountNumber":    acctNo,
					"BranchCode":       loc.BranchCode,
					"AccountType":      aType,
					"Status":           status,
					"Currency":         "INR",
					"CurrentBalance":   bal,
					"AvailableBalance": bal * 0.95,
					"HoldBalance":      bal * 0.05,
					"OperationMode":    []finrbankmodel.OperationMode{finrbankmodel.OpModeSingle, finrbankmodel.OpModeEitherOr, finrbankmodel.OpModeJoint}[(globalIdx+aIdx)%3],
					"Plan":             map[string]any{"Id": plan.ID},
					"AppliedRateSheet": map[string]any{"Id": plan.RateSheetID},
					"Instructions":     "NACH/UPI Auto-Pay & e-Statement enabled",
					"Nominees":         noms,
					"IsMinor":          false,
					"Since":            custSince,
					"Till":             custTill,
				})
				totalAcctsCreated++

				cm.AcctNumbers = append(cm.AcctNumbers, acctNo)
				cm.AcctTypes = append(cm.AcctTypes, aType)
				cm.AcctPlans = append(cm.AcctPlans, plan)
				cm.AcctBalances = append(cm.AcctBalances, bal)
				cm.AcctStatuses = append(cm.AcctStatuses, status)
			}

			custBatch = append(custBatch, map[string]any{
				"CIF":         fmt.Sprintf("CIF-IND-%s-%04d", runTag, globalIdx+1),
				"FirstName":   fn,
				"LastName":    ln,
				"Sex":         sex,
				"DateOfBirth": dob,
				"Email":       email,
				"Since":       custSince,
				"Till":        custTill,
				// Keep primary address Till nil so OLAP address triggers resolve customer_state across all 15-year historical records
				"Addresses": []*coremodel.Address{mkIndianAddr(loc, custSince, nil)},
				"Accounts":  embeddedAccts,
			})
			metas = append(metas, cm)
		}

		// Persist batch of 50 Customers (with their M2M Accounts, Nominees, and Addresses)
		custRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/customer", staffCookie, custBatch)
		require.Contains(t, []int{http.StatusCreated, http.StatusOK}, custRes.Status, "batch create customers [%d..%d] failed: %s", batchStart, batchStart+batchCount, custRes.Error)
		custIDs := parseIDs(custRes.Data)
		require.Len(t, custIDs, batchCount)

		// Resolve Account IDs and build cascading SavingsDetail, DepositDetail, CreditDetail (+ Collateral & RepaymentSchedule), and TransactionLedger
		var (
			savingsBatch []map[string]any
			depositBatch []map[string]any
			creditBatch  []map[string]any
			txnBatch     []map[string]any
		)

		for i, custID := range custIDs {
			cm := metas[i]
			acctListRes := doAPI(client, server.URL, http.MethodGet, fmt.Sprintf("s/finrbank/c/%d/a", custID), staffCookie, nil)
			require.Equal(t, http.StatusOK, acctListRes.Status)
			acctIDs := parseIDs(acctListRes.Data)
			require.Len(t, acctIDs, cm.NumAccts)

			for aIdx, acctID := range acctIDs {
				aType := cm.AcctTypes[aIdx]
				bal := cm.AcctBalances[aIdx]
				plan := cm.AcctPlans[aIdx]

				switch aType {
				case finrbankmodel.AccountSavings:
					savingsBatch = append(savingsBatch, map[string]any{
						"Account":        map[string]any{"Id": acctID},
						"OpeningBalance": bal * 0.4,
						"Since":          cm.Since,
						"Till":           cm.Till,
					})
					totalSavingsCreated++

				case finrbankmodel.AccountTermDeposit:
					depMap := map[string]any{
						"Account":                map[string]any{"Id": acctID},
						"ClosurePlan":            map[string]any{"Id": plansByType[finrbankmodel.AccountSavings][0].ID},
						"PrincipalAmount":        bal,
						"ExpectedMaturityAmount": bal * (1.0 + plan.RatePct/100.0),
						"PartialWithdrawable":    true,
						"Since":                  cm.Since,
						"Till":                   cm.Till,
					}
					if cm.AcctStatuses[aIdx] == "CLOSED" {
						closedOn := cm.Since.AddDate(0, 6, 0)
						depMap["ClosedOn"] = closedOn
						depMap["ClosureReason"] = "Matured / Premature liquidity transfer to primary CASA"
					}
					depositBatch = append(depositBatch, depMap)
					totalDepositsCreated++

				case finrbankmodel.AccountCreditFacility:
					// 1 to 2 Collateral items & 2 to 3 RepaymentSchedule installments
					colType := collateralTypes[(cm.GlobalIdx+aIdx)%len(collateralTypes)]
					collaterals := []map[string]any{
						{
							"CollateralType": colType,
							"AssessedValue":  bal * 1.5,
							"Since":          cm.Since,
							"Till":           cm.Till,
						},
					}
					totalCollaterals++

					numScheds := 2 + ((cm.GlobalIdx + aIdx) % 2) // 2 to 3 schedules
					var schedules []map[string]any
					instPrincipal := (bal * 0.15) / float64(numScheds)
					for sNo := 1; sNo <= numScheds; sNo++ {
						dueDate := cm.Since.AddDate(0, sNo*3, 0)
						if dueDate.After(nowUTC) && sNo < numScheds {
							dueDate = nowUTC.AddDate(0, -(numScheds - sNo), 0)
						}
						intDue := instPrincipal * 0.22
						feeDue := 250.0
						totalDue := instPrincipal + intDue + feeDue
						st := "PAID"
						paidAmt := totalDue
						paidDate := dueDate.AddDate(0, 0, -1)
						var paidDateVal any = paidDate
						if sNo == numScheds && cm.IsCurrent {
							if (cm.GlobalIdx % 5) == 0 {
								st = "OVERDUE"
								paidAmt = 0
								paidDateVal = nil
							} else {
								st = "DUE"
								paidAmt = 0
								paidDateVal = nil
								dueDate = nowUTC.AddDate(0, 1, 5)
							}
						}
						schedMap := map[string]any{
							"InstallmentNo": sNo,
							"DueDate":       dueDate,
							"PrincipalDue":  instPrincipal,
							"InterestDue":   intDue,
							"FeeDue":        feeDue,
							"PaidAmount":    paidAmt,
							"Status":        st,
						}
						if paidDateVal != nil {
							schedMap["PaidDate"] = paidDateVal
						}
						schedules = append(schedules, schedMap)
						totalSchedulesCreated++
					}

					creditBatch = append(creditBatch, map[string]any{
						"Account":         map[string]any{"Id": acctID},
						"FacilityType":    []finrbankmodel.CreditType{finrbankmodel.CreditHousing, finrbankmodel.CreditAuto, finrbankmodel.CreditPersonal, finrbankmodel.CreditBusiness}[(cm.GlobalIdx+aIdx)%4],
						"SecuredType":     finrbankmodel.Secured,
						"LimitAmount":     bal * 1.25,
						"Since":           cm.Since,
						"Till":            cm.Till,
						"CollateralItems": collaterals,
						"Schedules":       schedules,
					})
					totalCreditsCreated++
				}

				// 1 to 3 TransactionLedger entries per Account
				numTxns := 1 + ((cm.GlobalIdx + aIdx) % 3)
				for tIdx := 0; tIdx < numTxns; tIdx++ {
					tDate := cm.Since.AddDate(0, tIdx*2, 1+tIdx*3)
					if tDate.After(nowUTC) {
						tDate = nowUTC.AddDate(0, 0, -(1 + tIdx))
					}
					txnType := finrbankmodel.CreditTransaction
					txnCat := finrbankmodel.DepositCategory
					amt := bal * 0.25
					narr := "NEFT/UPI Inward Remittance"
					if tIdx == 1 {
						txnType = finrbankmodel.CreditTransaction
						txnCat = finrbankmodel.InterestCategory
						amt = bal * 0.0175
						narr = "Quarterly Interest Credit Payout"
					} else if tIdx == 2 {
						txnType = finrbankmodel.DebitTransaction
						txnCat = finrbankmodel.TransferCategory
						amt = bal * 0.10
						narr = "IMPS/UPI Outward Merchant Payment"
					}
					txnBatch = append(txnBatch, map[string]any{
						"Account":         map[string]any{"Id": acctID},
						"TxnType":         txnType,
						"TxnCategory":     txnCat,
						"Amount":          amt,
						"TransactionDate": tDate,
						"IncomingDetails": fmt.Sprintf("NPCI/UTR/%s/%04d/%d", runTag, cm.GlobalIdx+1, tIdx+1),
						"Narration":       narr,
						"Details":         narr + " - Branch " + cm.Loc.BranchCode,
						"RewardPoints":    25 * (tIdx + 1),
						"Meta":            map[string]any{"branch": cm.Loc.BranchCode, "currency": "INR"},
						"Since":           tDate,
					})
					totalTxnsCreated++
				}
			}
		}

		if len(savingsBatch) > 0 {
			sRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/savingsdetail", staffCookie, savingsBatch)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, sRes.Status, "batch create SavingsDetail failed: %s", sRes.Error)
		}
		if len(depositBatch) > 0 {
			dRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/depositdetail", staffCookie, depositBatch)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, dRes.Status, "batch create DepositDetail failed: %s", dRes.Error)
		}
		if len(creditBatch) > 0 {
			cRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/creditdetail", staffCookie, creditBatch)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, cRes.Status, "batch create CreditDetail failed: %s", cRes.Error)
		}
		if len(txnBatch) > 0 {
			tRes := doAPI(client, server.URL, http.MethodPost, "s/finrbank/transactionledger", staffCookie, txnBatch)
			require.Contains(t, []int{http.StatusCreated, http.StatusOK}, tRes.Status, "batch create TransactionLedger failed: %s", tRes.Error)
		}

		// Soft-delete ~10% of Customers in this batch
		for i, custID := range custIDs {
			if metas[i].ShouldDelete {
				delRes := doAPI(client, server.URL, http.MethodDelete, fmt.Sprintf("s/finrbank/customer/%d", custID), staffCookie, nil)
				require.Equal(t, http.StatusOK, delRes.Status, "soft-delete customer %d failed", custID)
				totalSoftDeletedCusts++
			}
		}

		done := batchStart + batchCount
		filled := (done * 20) / totalCustomers
		bar := strings.Repeat("#", filled) + strings.Repeat(".", 20-filled)
		var trail strings.Builder
		for m := batchSize; m <= done; m += batchSize {
			fmt.Fprintf(&trail, "..%d", m)
		}
		fmt.Printf("\r  [FINRBank India] [%s] %3d%% %s", bar, (done*100)/totalCustomers, trail.String())
		if done == totalCustomers {
			fmt.Println()
		}
		t.Logf("  [FINRBank India] [%s] %s (%d/%d) | Accts=%d | Noms=%d | Sav=%d | Dep=%d | Cred=%d | Sched=%d | Txns=%d | SoftDel=%d",
			bar, trail.String(), done, totalCustomers, totalAcctsCreated, totalNomineesCreated, totalSavingsCreated, totalDepositsCreated, totalCreditsCreated, totalSchedulesCreated, totalTxnsCreated, totalSoftDeletedCusts)
	}

	// ── 7. Populate ServiceRequests for Banking Operations ──────────────────
	var srBatch []map[string]any
	for sIdx := 0; sIdx < 20; sIdx++ {
		gIdx := sIdx % len(groupIDs)
		grpID := groupIDs[gIdx]
		usrID := activeUserIDs[(gIdx*5+(sIdx%6))%len(activeUserIDs)]
		openDate := nowUTC.AddDate(0, -(sIdx % 12), -(1 + sIdx))
		srBatch = append(srBatch, map[string]any{
			"RequestNumber": fmt.Sprintf("SR-SLV-%s-%03d", runTag, sIdx+1),
			"Title":         fmt.Sprintf("CKYC Periodic Re-Verification & NACH Mandate #%d", sIdx+1),
			"Description":   "Verify PAN-Aadhaar linkage, updated CERSAI collateral charge, and NACH auto-debit mandate.",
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
	// 	if schema := dmodelcore.GetSchema(finrbankmodel.MODULE_NAME); schema != nil {
	// 		repo := persistence.NewRepositoryEngine(dbCtx.Dialect)
	// 		if repo != nil {
	// 			applied, _ := repo.SyncOLAPSpool(ctx, dbCtx, olapCtx, schema, 1000)
	// 			t.Logf("✅ Background OLAP loader + final pass drained %d remaining FINRBank spool rows", applied)
	// 		}
	// 	}

	// 	// Authenticate as rotated Zonal & Branch Operations Manager `slv_usr_<runTag>_001`:
	// 	// - Granted NORTH_CIRCLE (DEL, HR, UP, PB) in H1 2023 [2023-01-01..2023-06-30]
	// 	// - Granted WEST_CIRCLE  (MH, GJ)          in H2 2023 [2023-07-01..2023-12-31]
	// 	// - Granted SOUTH_CIRCLE (TN, KA, TS, KL)  from 2024-01-01 onward
	// 	mgrUID := userBatch[0].UserId
	// 	mgrCookie := login(mgrUID, mgrUID+"pwd")

	// 	// (a) North Q2 2023 (DEL, UP in 2023-04-01..2023-06-30) -> MUST SUCCEED (200 OK)
	// 	resNorthQ2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", mgrCookie, map[string]any{
	// 		"tool_name": "txn_volume_monthly_trend",
	// 		"args": map[string]any{
	// 			"start_date": "2023-04-01",
	// 			"end_date":   "2023-06-30",
	// 			"states":     []string{"DEL", "UP"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusOK, resNorthQ2.Status, "North Q2 2023 must succeed for H1-2023 North Circle manager: %s", resNorthQ2.Error)

	// 	// (b) North H2 2023 (DEL in 2023-07-01..2023-12-31) -> MUST BE DENIED (403 Forbidden, rotated to West Circle in H2 2023)
	// 	resNorthH2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", mgrCookie, map[string]any{
	// 		"tool_name": "txn_volume_monthly_trend",
	// 		"args": map[string]any{
	// 			"start_date": "2023-07-01",
	// 			"end_date":   "2023-12-31",
	// 			"states":     []string{"DEL"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resNorthH2.Status, "North H2 2023 must be denied because manager rotated to West Circle in H2 2023")

	// 	// (c) South Q2 2023 (TN in 2023-04-01..2023-06-30) -> MUST BE DENIED (403 Forbidden, held North Circle in Q2 2023)
	// 	resSouthQ2 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", mgrCookie, map[string]any{
	// 		"tool_name": "txn_volume_monthly_trend",
	// 		"args": map[string]any{
	// 			"start_date": "2023-04-01",
	// 			"end_date":   "2023-06-30",
	// 			"states":     []string{"TN"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resSouthQ2.Status, "South Q2 2023 must be denied while manager was assigned to North Circle")

	// 	// (d) South Q3 2023 (TN in 2023-07-01..2023-09-30) -> MUST BE DENIED (403 Forbidden, held West Circle in Q3 2023)
	// 	resSouthQ3 := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", mgrCookie, map[string]any{
	// 		"tool_name": "txn_volume_monthly_trend",
	// 		"args": map[string]any{
	// 			"start_date": "2023-07-01",
	// 			"end_date":   "2023-09-30",
	// 			"states":     []string{"TN"},
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusForbidden, resSouthQ3.Status, "South Q3 2023 must be denied while manager was assigned to West Circle")

	// 	// (e) State-level & Branch-level delinquency/outstandings drill-down (`delinquency_and_outstandings_by_state`) as Admin
	// 	resStateDelinq := doAPI(client, server.URL, http.MethodPost, "s/agent/aa/execute", adminCookie, map[string]any{
	// 		"tool_name": "delinquency_and_outstandings_by_state",
	// 		"args": map[string]any{
	// 			"start_date": horizonStart.Format("2006-01-02"),
	// 			"end_date":   nowUTC.AddDate(1, 0, 0).Format("2006-01-02"),
	// 		},
	// 	})
	// 	require.Equal(t, http.StatusOK, resStateDelinq.Status, "delinquency_and_outstandings_by_state failed: %s", resStateDelinq.Error)
	// 	t.Logf("✅ Verified FINRBank India spatio-temporal role entitlements (North Q2 2023 OK; North H2 2023 & South Q2/Q3 2023 403 Forbidden) and state/branch OLAP drill-down")
	// }

	require.Equal(t, totalCustomers, 1000)
	require.GreaterOrEqual(t, totalAcctsCreated, 1500)
	require.GreaterOrEqual(t, totalNomineesCreated, 1500)
	require.GreaterOrEqual(t, totalTxnsCreated, 2500)
	require.GreaterOrEqual(t, totalSoftDeletedCusts, 90)
	require.NotEmpty(t, deletedUserIDs)
	t.Logf("=== Completed TestVolumeData_FINRBank_India: %d Customers, %d Accounts, %d Nominees, %d Credits/Schedules, %d Txns ===",
		totalCustomers, totalAcctsCreated, totalNomineesCreated, totalSchedulesCreated, totalTxnsCreated)
}
