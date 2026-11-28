package vapp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"
	"valluvapp/persistence"
	"valluvapp/thesvcs"
)

// -----------------------------------------------------------------------------
// Realistic Synthetic Data Generator (India & US Domiciles, Zero External Deps)
// -----------------------------------------------------------------------------

const volAlphaCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

var volWriteOKStatuses = []int{http.StatusOK, http.StatusCreated}

type volPersonSeed struct {
	FirstName   string
	LastName    string
	Sex         string // "M" | "F"
	Gender      string // "Male" | "Female"
	DateOfBirth time.Time
	Email       string
	Phone       string
}

type volGeoLocation struct {
	State      string
	City       string
	PostalCode string
	Country    string
	Code       string // BranchCode or FacilityCode
}

var (
	inMaleFirstNames = []string{
		"Aarav", "Vivaan", "Aditya", "Vihaan", "Arjun", "Sai", "Reyansh", "Ayaan", "Krishna", "Ishaan",
		"Karthik", "Pranav", "Rohan", "Siddharth", "Vikram", "Nikhil", "Arvind", "Sundar", "Ramesh", "Suresh",
		"Mahesh", "Rajesh", "Deepak", "Gaurav", "Harish", "Kiran", "Manoj", "Naveen", "Prakash", "Rahul",
		"Sanjay", "Tarun", "Varun", "Yogesh", "Abhishek", "Anirudh", "Bharath", "Chandan", "Dinesh", "Ganesh",
		"Hemant", "Jayanth", "Keshav", "Lokesh", "Madhav", "Nitin", "Omkar", "Pankaj", "Raghav", "Shankar",
	}
	inFemaleFirstNames = []string{
		"Aadhya", "Diya", "Saanvi", "Ananya", "Myra", "Aaradhya", "Navya", "Ira", "Meera", "Priya",
		"Divya", "Kavya", "Neha", "Pooja", "Shreya", "Swathi", "Lakshmi", "Revathi", "Deepika", "Nandini",
		"Anjali", "Bhavna", "Chitra", "Gayathri", "Harini", "Indira", "Janani", "Keerthi", "Lavanya", "Malini",
		"Nithya", "Padma", "Radhika", "Sandhya", "Shalini", "Sneha", "Sujatha", "Uma", "Vaishnavi", "Vidya",
		"Archana", "Devika", "Gowri", "Hema", "Jyothi", "Kalpana", "Madhuri", "Pallavi", "Roshni", "Sangeetha",
	}
	inLastNames = []string{
		"Subramanian", "Venkataraman", "Natarajan", "Krishnamurthy", "Sundaram", "Ramaswamy", "Balasubramanian", "Iyer", "Iyengar", "Nair",
		"Menon", "Pillai", "Reddy", "Rao", "Naidu", "Deshmukh", "Kulkarni", "Joshi", "Patil", "Sawant",
		"Sharma", "Verma", "Gupta", "Agarwal", "Bansal", "Chopra", "Kapoor", "Malhotra", "Mehta", "Patel",
		"Shah", "Desai", "Parekh", "Chatterjee", "Banerjee", "Mukherjee", "Sen", "Bose", "Ghosh", "Das",
		"Mishra", "Tiwari", "Pandey", "Singh", "Chauhan", "Rathore", "Bhat", "Hegde", "Shetty", "Gowda",
	}
	inStreetNames = []string{
		"Anna Salai", "MG Road", "Indiranagar 100ft Rd", "Mount Road", "Banjara Hills Rd",
		"Marine Drive", "Linking Road", "Connaught Circus", "Park Street", "SG Highway",
		"OMR IT Corridor", "Velachery Main Rd", "Koramangala 4th Block", "Jubilee Hills", "FC Road",
		"Nehru Place", "Salt Lake Sector V", "Ashram Road", "Lavelle Road", "Besant Nagar 2nd Ave",
	}
	inAgencyPrefixes = []string{
		"Deccan", "Coromandel", "Sahyadri", "Vindhya", "Kaveri",
		"Narmada", "Malabar", "Nilgiri", "Surya", "Bharathi",
		"Navaratna", "Pragati", "Suraksha", "Arogya", "Kalyani",
	}
	inAgencySuffixes = []string{
		"Shield Insurance Brokers", "Health Advisory Services", "Assurance Partners",
		"Risk & Benefits Pvt Ltd", "Cover Solutions India", "Care Intermediaries",
	}
	inPlanNames = []string{
		"Ayush Swasthya Silver", "Ayush Parivar Gold", "Ayush Suraksha Platinum",
		"Ayush Senior Care Plus", "Ayush Bharat Essential", "Ayush Premier Advantage",
	}
	inLocations = []volGeoLocation{
		{State: "TN", City: "Chennai", PostalCode: "600001", Country: "IN", Code: "CHN01"},
		{State: "TN", City: "Coimbatore", PostalCode: "641001", Country: "IN", Code: "CHN01"},
		{State: "KA", City: "Bengaluru", PostalCode: "560001", Country: "IN", Code: "BLR01"},
		{State: "KA", City: "Mysuru", PostalCode: "570001", Country: "IN", Code: "BLR01"},
		{State: "KL", City: "Kochi", PostalCode: "682001", Country: "IN", Code: "KOC01"},
		{State: "AP", City: "Visakhapatnam", PostalCode: "530001", Country: "IN", Code: "VIZ01"},
		{State: "DL", City: "New Delhi", PostalCode: "110001", Country: "IN", Code: "DEL01"},
		{State: "UP", City: "Lucknow", PostalCode: "226001", Country: "IN", Code: "DEL01"},
		{State: "HR", City: "Gurugram", PostalCode: "122001", Country: "IN", Code: "DEL01"},
		{State: "PB", City: "Chandigarh", PostalCode: "160001", Country: "IN", Code: "DEL01"},
		{State: "MH", City: "Mumbai", PostalCode: "400001", Country: "IN", Code: "MUM01"},
		{State: "MH", City: "Pune", PostalCode: "411001", Country: "IN", Code: "MUM01"},
		{State: "GJ", City: "Ahmedabad", PostalCode: "380001", Country: "IN", Code: "AMD01"},
		{State: "RJ", City: "Jaipur", PostalCode: "302001", Country: "IN", Code: "AMD01"},
		{State: "WB", City: "Kolkata", PostalCode: "700001", Country: "IN", Code: "KOL01"},
		{State: "OR", City: "Bhubaneswar", PostalCode: "751001", Country: "IN", Code: "KOL01"},
	}

	usMaleFirstNames = []string{
		"Liam", "Noah", "Oliver", "Elijah", "James", "William", "Benjamin", "Lucas", "Henry", "Theodore",
		"Jack", "Levi", "Alexander", "Jackson", "Mateo", "Daniel", "Michael", "Mason", "Sebastian", "Ethan",
		"Logan", "Owen", "Samuel", "Jacob", "Asher", "Aiden", "John", "Joseph", "Wyatt", "David",
		"Leo", "Luke", "Julian", "Hudson", "Grayson", "Matthew", "Ezra", "Gabriel", "Carter", "Isaac",
		"Marcus", "Nathan", "Caleb", "Ryan", "Adrian", "Christian", "Maverick", "Colton", "Elias", "Aaron",
	}
	usFemaleFirstNames = []string{
		"Olivia", "Emma", "Charlotte", "Amelia", "Ava", "Sophia", "Isabella", "Mia", "Evelyn", "Harper",
		"Luna", "Camila", "Gianna", "Elizabeth", "Eleanor", "Ella", "Abigail", "Sofia", "Avery", "Scarlett",
		"Emily", "Aria", "Penelope", "Chloe", "Layla", "Mila", "Nora", "Hazel", "Madison", "Ellie",
		"Lily", "Nova", "Isla", "Grace", "Violet", "Aurora", "Riley", "Zoey", "Willow", "Emilia",
		"Elena", "Hannah", "Maya", "Natalie", "Audrey", "Claire", "Savannah", "Brooklyn", "Leah", "Stella",
	}
	usLastNames = []string{
		"Anderson", "Bennett", "Brooks", "Campbell", "Carter", "Collins", "Cooper", "Davis", "Edwards", "Evans",
		"Fisher", "Foster", "Gallagher", "Garcia", "Gomez", "Gonzalez", "Gray", "Green", "Hall", "Harris",
		"Henderson", "Hernandez", "Hill", "Howard", "Hughes", "Jackson", "Jenkins", "Johnson", "Jones", "Kelly",
		"Kim", "Kowalski", "Lee", "Lewis", "Lindqvist", "Lopez", "Martin", "Martinez", "Miller", "Mitchell",
		"Moore", "Morales", "Morgan", "Morris", "Murphy", "Nelson", "Nguyen", "Parker", "Patel", "Vancewell",
	}
	usStreetNames = []string{
		"Madison Ave", "Lexington Ave", "Oakridge Blvd", "Peachtree St", "Market St",
		"Sunset Blvd", "Congress Ave", "Biscayne Blvd", "Chestnut St", "Pinehurst Way",
		"Cedar Park Dr", "Maple Grove Ln", "Riverside Pkwy", "Harbor View Rd", "Highland Ave",
	}
	usLocations = []volGeoLocation{
		{State: "NY", City: "New York", PostalCode: "10016", Country: "US", Code: "FAC-NY1"},
		{State: "NY", City: "Buffalo", PostalCode: "14202", Country: "US", Code: "FAC-NY1"},
		{State: "NJ", City: "Newark", PostalCode: "07102", Country: "US", Code: "FAC-NJ1"},
		{State: "PA", City: "Philadelphia", PostalCode: "19103", Country: "US", Code: "FAC-NJ1"},
		{State: "CA", City: "San Francisco", PostalCode: "94107", Country: "US", Code: "FAC-CA1"},
		{State: "CA", City: "San Diego", PostalCode: "92101", Country: "US", Code: "FAC-CA1"},
		{State: "WA", City: "Seattle", PostalCode: "98101", Country: "US", Code: "FAC-CA1"},
		{State: "TX", City: "Austin", PostalCode: "78701", Country: "US", Code: "FAC-TX1"},
		{State: "TX", City: "Houston", PostalCode: "77002", Country: "US", Code: "FAC-TX1"},
		{State: "FL", City: "Miami", PostalCode: "33131", Country: "US", Code: "FAC-FL1"},
		{State: "FL", City: "Orlando", PostalCode: "32801", Country: "US", Code: "FAC-FL1"},
	}
)

// volPasswordFor enforces the deterministic password rule: <userid> + "pwd".
func volPasswordFor(userID string) string {
	return userID + "pwd"
}

// volMakeUserID builds non-mnemonic user IDs using:
// first-3-of-first-name + first-4-of-last-name + 2-random-characters-of[a..zA..Z].
func volMakeUserID(rng *rand.Rand, firstName, lastName string) string {
	cleanAlpha := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	fn := cleanAlpha(firstName)
	ln := cleanAlpha(lastName)
	if len(fn) > 3 {
		fn = fn[:3]
	}
	if len(ln) > 4 {
		ln = ln[:4]
	}
	r1 := volAlphaCharset[rng.Intn(len(volAlphaCharset))]
	r2 := volAlphaCharset[rng.Intn(len(volAlphaCharset))]
	return fn + ln + string([]byte{r1, r2})
}

func volGenPerson(rng *rand.Rand, domicile, domain string, seq int, minAge, maxAge int) volPersonSeed {
	isMale := rng.Intn(2) == 0
	sex, gender := "F", "Female"
	if isMale {
		sex, gender = "M", "Male"
	}

	var first, last, phone string
	if strings.EqualFold(domicile, "US") {
		if isMale {
			first = usMaleFirstNames[rng.Intn(len(usMaleFirstNames))]
		} else {
			first = usFemaleFirstNames[rng.Intn(len(usFemaleFirstNames))]
		}
		last = usLastNames[rng.Intn(len(usLastNames))]
		phone = fmt.Sprintf("+1-%03d-555-%04d", 200+rng.Intn(700), rng.Intn(10000))
	} else {
		if isMale {
			first = inMaleFirstNames[rng.Intn(len(inMaleFirstNames))]
		} else {
			first = inFemaleFirstNames[rng.Intn(len(inFemaleFirstNames))]
		}
		last = inLastNames[rng.Intn(len(inLastNames))]
		phone = fmt.Sprintf("+91-9%04d%05d", 1000+rng.Intn(8999), rng.Intn(100000))
	}

	ageSpan := max(maxAge-minAge, 1)
	ageYears := minAge + rng.Intn(ageSpan+1)
	dob := time.Now().UTC().AddDate(-ageYears, -rng.Intn(12), -rng.Intn(28)).Truncate(24 * time.Hour)
	email := fmt.Sprintf("%s.%s%d@%s", strings.ToLower(first), strings.ToLower(last), seq, domain)

	return volPersonSeed{
		FirstName:   first,
		LastName:    last,
		Sex:         sex,
		Gender:      gender,
		DateOfBirth: dob,
		Email:       email,
		Phone:       phone,
	}
}

func volGenAddress(rng *rand.Rand, loc volGeoLocation, since time.Time) map[string]any {
	var street string
	if loc.Country == "US" {
		street = fmt.Sprintf("%d %s", 100+rng.Intn(8900), usStreetNames[rng.Intn(len(usStreetNames))])
	} else {
		street = fmt.Sprintf("No. %d, %s", 1+rng.Intn(450), inStreetNames[rng.Intn(len(inStreetNames))])
	}
	return map[string]any{
		"AddressType":  "PRIMARY",
		"AddressLine1": street,
		"City":         loc.City,
		"State":        loc.State,
		"PostalCode":   loc.PostalCode,
		"Country":      loc.Country,
		"IsPrimary":    true,
		"Since":        since.Format(time.RFC3339),
	}
}

// -----------------------------------------------------------------------------
// HTTP Client Helpers (Zero External Test Dependency, Testify Assertions)
// -----------------------------------------------------------------------------

type volHTTPClient struct {
	baseURL  string
	mnemonic string
	client   *http.Client
}

// startVolTestServer returns VAPP_TEST_BASE_URL if explicitly configured, otherwise starts
// an in-process Gin httptest.Server (matching all_* and volume_data_* tests).
func startVolTestServer(t *testing.T) (string, func()) {
	t.Helper()
	if baseURL := strings.TrimRight(os.Getenv("VAPP_TEST_BASE_URL"), "/"); baseURL != "" {
		return baseURL, func() {}
	}
	sysCtx := core.GetSysContext()
	sysCfg := sysCtx.GetConfig()
	gin.SetMode(gin.TestMode)
	_, engine, _ := thesvcs.CreateEngine(sysCtx, common.GinConfig{
		Port:          "0",
		Mode:          gin.TestMode,
		Recover:       true,
		DefaultLocale: "en-US",
	}, sysCfg)
	require.NotNil(t, engine, "thesvcs.CreateEngine returned nil gin.Engine")
	srv := httptest.NewServer(engine)
	return srv.URL, srv.Close
}

func newVolHTTPClient(t *testing.T, baseURL, mnemonic string) *volHTTPClient {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err, "cookiejar init failed")
	return &volHTTPClient{
		baseURL:  strings.TrimRight(baseURL, "/"),
		mnemonic: mnemonic,
		client:   &http.Client{Timeout: 60 * time.Second, Jar: jar},
	}
}

func (c *volHTTPClient) login(t *testing.T, userID, password string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"mnemonic": c.mnemonic,
		"userId":   userID,
		"password": password,
	})
	require.NoError(t, err)

	resp, err := c.client.Post(
		fmt.Sprintf("%s/api/%s/creds", c.baseURL, c.mnemonic),
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err, "login %s/%s failed", c.mnemonic, userID)
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, "login %s/%s failed: %s", c.mnemonic, userID, string(raw))
}

func (c *volHTTPClient) get(t *testing.T, module, path string) (int, []byte) {
	t.Helper()
	url := fmt.Sprintf("%s/api/%s/s/%s/%s", c.baseURL, c.mnemonic, module, strings.TrimLeft(path, "/"))
	resp, err := c.client.Get(url)
	require.NoError(t, err, "GET %s failed", url)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (c *volHTTPClient) post(t *testing.T, module, path string, payload any) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err, "marshal payload for %s/%s", module, path)

	url := fmt.Sprintf("%s/api/%s/s/%s/%s", c.baseURL, c.mnemonic, module, strings.TrimLeft(path, "/"))
	resp, err := c.client.Post(url, "application/json", bytes.NewReader(body))
	require.NoError(t, err, "POST %s failed", url)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (c *volHTTPClient) del(t *testing.T, module, path string) int {
	t.Helper()
	url := fmt.Sprintf("%s/api/%s/s/%s/%s", c.baseURL, c.mnemonic, module, strings.TrimLeft(path, "/"))
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	require.NoError(t, err)
	resp, err := c.client.Do(req)
	require.NoError(t, err, "DELETE %s failed", url)
	defer resp.Body.Close()
	return resp.StatusCode
}

func (c *volHTTPClient) execOLAPTool(t *testing.T, toolName string, args map[string]any, periodExpr, geoExpr, roleHint string) (int, []byte) {
	t.Helper()
	reqBody := map[string]any{
		"tool_name": toolName,
		"args":      args,
	}
	if periodExpr != "" {
		reqBody["period_expr"] = periodExpr
	}
	if geoExpr != "" {
		reqBody["geo_expr"] = geoExpr
	}
	if roleHint != "" {
		reqBody["role_hint"] = roleHint
	}
	return c.post(t, "agent", "aa/execute", reqBody)
}

// unwrapEnvelopeData extracts the "data" payload from standard API envelopes
// ({"status":"...","data":...}), falling back to raw bytes when not enveloped.
func unwrapEnvelopeData(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return trimmed
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &env); err == nil && len(bytes.TrimSpace(env.Data)) > 0 {
		return env.Data
	}
	return trimmed
}

func extractIDFromJSON(raw []byte) uint64 {
	raw = unwrapEnvelopeData(raw)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		if id, ok := m["Id"].(float64); ok {
			return uint64(id)
		}
		if id, ok := m["id"].(float64); ok {
			return uint64(id)
		}
		if recs, ok := m["records"].([]any); ok && len(recs) > 0 {
			if recMap, ok := recs[0].(map[string]any); ok {
				if id, ok := recMap["Id"].(float64); ok {
					return uint64(id)
				}
			}
		}
	}
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		if id, ok := arr[0]["Id"].(float64); ok {
			return uint64(id)
		}
		if id, ok := arr[0]["id"].(float64); ok {
			return uint64(id)
		}
	}
	return 0
}

func extractChildIDFromJSON(raw []byte, childField string) uint64 {
	raw = unwrapEnvelopeData(raw)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return 0
	}
	children, ok := m[childField].([]any)
	if !ok || len(children) == 0 {
		return 0
	}
	if childMap, ok := children[0].(map[string]any); ok {
		if id, ok := childMap["Id"].(float64); ok {
			return uint64(id)
		}
		if id, ok := childMap["id"].(float64); ok {
			return uint64(id)
		}
	}
	return 0
}

// -----------------------------------------------------------------------------
// Idempotent Tenant, ScopeGroup & Multi-Role User Provisioning
// -----------------------------------------------------------------------------

type volRoleGrantSpec struct {
	Role       string
	ScopeCode  string
	ScopeMode  string // ANY | OPS | PARTY
	States     string // CSV
	Branches   string // CSV
	Facilities string // CSV
	Since      time.Time
	Till       *time.Time
}

type volUserSpec struct {
	UserID    string
	Password  string
	FirstName string
	LastName  string
	Sex       string
	Email     string
	Phone     string
	Grants    []volRoleGrantSpec
}

type volScopeNodeSpec struct {
	Kind       string
	Code       string
	Name       string
	ParentCode string
	States     string
	Branches   string
	Facilities string
}

func volDate(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func volDatePtr(y int, m time.Month, d int) *time.Time {
	t := volDate(y, m, d)
	return &t
}

// volRandomDateBetween spreads 60% evenly across [since..now] and 40% in the
// most recent 3 years to guarantee both 15-year historical depth and dense recent charts.
func volRandomDateBetween(rng *rand.Rand, since, now time.Time) time.Time {
	if !since.Before(now) {
		return now
	}
	recentFloor := now.AddDate(-3, 0, 0)
	if recentFloor.Before(since) {
		recentFloor = since
	}
	start := since
	if rng.Float64() < 0.40 {
		start = recentFloor
	}
	spanDays := int(now.Sub(start).Hours() / 24)
	if spanDays <= 0 {
		return start
	}
	return start.AddDate(0, 0, rng.Intn(spanDays+1))
}

func volFindTenant(ctx context.Context, coreMod modules.DomainModule, mnemonic string) *coremodel.Tenant {
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/t/Mnemonic=" + mnemonic,
		Method: http.MethodGet,
	})
	if resp == nil || resp.Error != nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil
	}
	tenants, count, err := modules.Extract[coremodel.Tenant](resp.Payload)
	if err != nil || count == 0 || tenants[0] == nil {
		return nil
	}
	return tenants[0]
}

func volFindUser(ctx context.Context, coreMod modules.DomainModule, userID string) *coremodel.User {
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/u/UserId=" + userID,
		Method: http.MethodGet,
	})
	if resp == nil || resp.Error != nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil
	}
	users, count, err := modules.Extract[coremodel.User](resp.Payload)
	if err != nil || count == 0 || users[0] == nil {
		return nil
	}
	return users[0]
}

// volEnsureTenantAndCoreUsers leaves an existing tenant, admin (<mnemonic>),
// or staff (<mnemonic>s) untouched; creates only what is missing.
func volEnsureTenantAndCoreUsers(t *testing.T, rng *rand.Rand, mnemonic, name, brand, domicile, moduleName string, since time.Time) {
	t.Helper()
	if core.GetSysMnemonic() == "" {
		t.Skip("system context not initialized; run via vapp test harness with <sysid>.env loaded")
	}

	sysCtx := core.GetSysContext()
	coreMod, cerr := modules.GetModule("core")
	require.Nil(t, cerr, "core module lookup failed")
	require.NotNil(t, coreMod, "core module is nil")

	ctx := core.WithUserId(sysCtx, core.GetSysUserId())
	till := time.Now().UTC().AddDate(5, 0, 0)

	if existing := volFindTenant(ctx, coreMod, mnemonic); existing != nil {
		t.Logf("[tenant:%s] already exists (id=%d), leaving untouched", mnemonic, existing.Id)
	} else {
		cfg := core.VerifyConfig(&core.TenantConfig{
			Mnemonic:      mnemonic,
			Name:          name,
			BrandName:     brand,
			DefaultLocale: "en_US",
			Modules: []core.ModuleConfig{
				{Name: "core"},
				{Name: "agent"},
				{Name: moduleName},
			},
		})
		tenantPayload := map[string]any{
			"Mnemonic":  mnemonic,
			"Name":      name,
			"BrandName": brand,
			"Since":     since.Format(time.RFC3339),
			"Till":      till.Format(time.RFC3339),
			"Meta":      map[string]any{"domicile": domicile, "brand": brand, "volume_suite": true},
			"Config":    cfg,
		}
		body, err := json.Marshal(tenantPayload)
		require.NoError(t, err)

		resp := coreMod.Execute(ctx, &modules.Request{
			Path:   "/t",
			Method: http.MethodPost,
			Body:   body,
		})
		require.NotNil(t, resp, "tenant %s create returned nil response", mnemonic)
		require.Nil(t, resp.Error, "tenant %s create failed", mnemonic)
		require.Contains(t, volWriteOKStatuses, resp.StatusCode, "tenant %s create unexpected status", mnemonic)
		t.Logf("[tenant:%s] created (status=%d, since=%s)", mnemonic, resp.StatusCode, since.Format(time.DateOnly))
	}

	tCtx, cerr := modules.InitializeContextForTenant(ctx, mnemonic, time.Now().UTC())
	require.Nil(t, cerr, "InitializeContextForTenant(%s) failed", mnemonic)
	tCtx = core.WithUserId(tCtx, core.GetSysUserId())

	domain := mnemonic + ".example.com"
	adminPerson := volGenPerson(rng, domicile, domain, 1, 35, 55)
	volEnsureUserViaCore(t, tCtx, coreMod, volUserSpec{
		UserID:    mnemonic,
		Password:  volPasswordFor(mnemonic),
		FirstName: adminPerson.FirstName,
		LastName:  adminPerson.LastName,
		Sex:       adminPerson.Sex,
		Email:     fmt.Sprintf("admin@%s", domain),
		Phone:     adminPerson.Phone,
	}, since, till)

	staffID := mnemonic + "s"
	staffPerson := volGenPerson(rng, domicile, domain, 2, 28, 45)
	volEnsureUserViaCore(t, tCtx, coreMod, volUserSpec{
		UserID:    staffID,
		Password:  volPasswordFor(staffID),
		FirstName: staffPerson.FirstName,
		LastName:  staffPerson.LastName,
		Sex:       staffPerson.Sex,
		Email:     fmt.Sprintf("staff@%s", domain),
		Phone:     staffPerson.Phone,
	}, since, till)
}

// volEnsureUserViaCore leaves an existing user untouched; otherwise creates the user with its initial password inline.
func volEnsureUserViaCore(t *testing.T, ctx context.Context, coreMod modules.DomainModule, u volUserSpec, since, till time.Time) (*coremodel.User, bool) {
	t.Helper()
	if existing := volFindUser(ctx, coreMod, u.UserID); existing != nil {
		t.Logf("[user:%s] already exists (id=%d), leaving untouched", u.UserID, existing.Id)
		return existing, false
	}

	userPayload := map[string]any{
		"UserId":       u.UserID,
		"FirstName":    u.FirstName,
		"LastName":     u.LastName,
		"Sex":          u.Sex,
		"Email":        u.Email,
		"PrimaryPhone": u.Phone,
		"Since":        since.Format(time.RFC3339),
		"Till":         till.Format(time.RFC3339),
		"Passwords": []map[string]any{
			{
				"PasswordHash": common.HashWithSHA256(u.Password),
				"Since":        since.Format(time.RFC3339),
				"Till":         till.Format(time.RFC3339),
			},
		},
	}
	userBody, err := json.Marshal(userPayload)
	require.NoError(t, err)

	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/u",
		Method: http.MethodPost,
		Body:   userBody,
	})
	require.NotNil(t, resp, "create user %s returned nil response", u.UserID)
	require.Nil(t, resp.Error, "create user %s failed", u.UserID)
	require.Contains(t, volWriteOKStatuses, resp.StatusCode, "create user %s unexpected status", u.UserID)

	created, ok := resp.Payload.(*coremodel.User)
	require.True(t, ok, "create user %s did not return *coremodel.User", u.UserID)
	require.NotZero(t, created.Id, "create user %s returned zero id", u.UserID)

	return created, true
}

func volProvisionScopesAndUsers(t *testing.T, hc *volHTTPClient, scopes []volScopeNodeSpec, users []volUserSpec, tenantSince time.Time) {
	t.Helper()
	scopeIDs := make(map[string]uint64, len(scopes))
	for _, s := range scopes {
		// Reuse existing ScopeGroup if already provisioned
		if gCode, gRaw := hc.get(t, "core", "sg/Code="+s.Code); gCode == http.StatusOK {
			if existingID := extractIDFromJSON(gRaw); existingID > 0 {
				scopeIDs[s.Code] = existingID
				continue
			}
		}
		kind := s.Kind
		if kind == "" {
			kind = "REGION"
		}
		payload := map[string]any{
			"Kind":       kind,
			"Code":       s.Code,
			"Name":       s.Name,
			"States":     s.States,
			"Branches":   s.Branches,
			"Facilities": s.Facilities,
			"Since":      tenantSince.Format(time.RFC3339),
		}
		if s.ParentCode != "" && scopeIDs[s.ParentCode] > 0 {
			payload["Parent"] = map[string]any{"Id": scopeIDs[s.ParentCode]}
		}
		code, raw := hc.post(t, "core", "sg", payload)
		require.Contains(t, volWriteOKStatuses, code, "create ScopeGroup %s failed: %s", s.Code, string(raw))
		scopeIDs[s.Code] = extractIDFromJSON(raw)
		require.NotZero(t, scopeIDs[s.Code], "ScopeGroup %s returned zero id", s.Code)
	}

	// Ensure all referenced Role entities exist before creating UserRoleAssignments
	roleIDs := make(map[string]uint64)
	for _, u := range users {
		for _, g := range u.Grants {
			if _, ok := roleIDs[g.Role]; ok {
				continue
			}
			if gCode, gRaw := hc.get(t, "core", "r/Code="+g.Role); gCode == http.StatusOK {
				if existingID := extractIDFromJSON(gRaw); existingID > 0 {
					roleIDs[g.Role] = existingID
					continue
				}
			}
			code, raw := hc.post(t, "core", "r", map[string]any{
				"Category":    "SYSTEM",
				"Code":        g.Role,
				"Name":        g.Role,
				"Description": g.Role + " role",
				"Since":       tenantSince.Format(time.RFC3339),
			})
			require.Contains(t, volWriteOKStatuses, code, "create Role %s failed: %s", g.Role, string(raw))
			roleIDs[g.Role] = extractIDFromJSON(raw)
			require.NotZero(t, roleIDs[g.Role], "Role %s returned zero id", g.Role)
		}
	}

	sysCtx := core.GetSysContext()
	coreMod, cerr := modules.GetModule("core")
	require.Nil(t, cerr)
	require.NotNil(t, coreMod)

	tCtx, cerr := modules.InitializeContextForTenant(core.WithUserId(sysCtx, core.GetSysUserId()), hc.mnemonic, time.Now().UTC())
	require.Nil(t, cerr)
	tCtx = core.WithUserId(tCtx, core.GetSysUserId())

	userTill := time.Now().UTC().AddDate(3, 0, 0)
	for _, u := range users {
		createdUser, newlyCreated := volEnsureUserViaCore(t, tCtx, coreMod, u, tenantSince, userTill)
		if !newlyCreated {
			continue
		}
		for _, g := range u.Grants {
			ura := map[string]any{
				"User":       map[string]any{"Id": createdUser.Id},
				"Role":       map[string]any{"Id": roleIDs[g.Role]},
				"ScopeMode":  g.ScopeMode,
				"States":     g.States,
				"Branches":   g.Branches,
				"Facilities": g.Facilities,
				"Since":      g.Since.Format(time.RFC3339),
			}
			if g.Till != nil {
				ura["Till"] = g.Till.Format(time.RFC3339)
			}
			if sid := scopeIDs[g.ScopeCode]; sid > 0 {
				ura["ScopeGroup"] = map[string]any{"Id": sid}
			}
			code, raw := hc.post(t, "core", "ura", ura)
			require.Contains(t, volWriteOKStatuses, code,
				"assign URA %s/%s@%s failed: %s", u.UserID, g.Role, g.ScopeCode, string(raw))
		}
	}
}

func volBuildPersonaUser(rng *rand.Rand, domicile, domain string, seq int, grants []volRoleGrantSpec) volUserSpec {
	p := volGenPerson(rng, domicile, domain, seq, 28, 56)
	uid := volMakeUserID(rng, p.FirstName, p.LastName)
	return volUserSpec{
		UserID:    uid,
		Password:  volPasswordFor(uid),
		FirstName: p.FirstName,
		LastName:  p.LastName,
		Sex:       p.Sex,
		Email:     p.Email,
		Phone:     p.Phone,
		Grants:    grants,
	}
}

// startBackgroundOLAPDrainer continuously drains olap.* spools into <schema>_o_
// while volume generation runs, then drains all remaining batches on stop().
func startBackgroundOLAPDrainer(t *testing.T, modelName string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var stopOnce sync.Once

	drainBatch := func() int {
		if core.GetSysMnemonic() == "" {
			return 0
		}
		sysCtx := core.GetSysContext()
		oltpDB, err := persistence.GetDatabase(sysCtx)
		if err != nil || oltpDB == nil {
			return 0
		}
		olapDB := oltpDB
		if sep, err := persistence.GetOLAPDatabase(sysCtx); err == nil && sep != nil {
			olapDB = sep
		}
		schema := dmodelcore.GetSchema(modelName)
		if schema == nil {
			return 0
		}
		repo := persistence.NewRepositoryEngine(oltpDB.Dialect)
		n, err := repo.SyncOLAPSpool(sysCtx, oltpDB, olapDB, schema, 500)
		if err != nil {
			return 0
		}
		return n
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				drainBatch()
			}
		}
	}()

	return func() {
		stopOnce.Do(func() {
			cancel()
			wg.Wait()
			for iter := 0; iter < 200; iter++ {
				if drainBatch() == 0 {
					break
				}
			}
		})
	}
}

func volProgress(t *testing.T, label string, current, total int) {
	if current%100 == 0 || current == total {
		t.Logf("[%s] progress ..%d/%d..", label, current, total)
	}
}

// -----------------------------------------------------------------------------
// TEST 1: HCPayer (Tenant: ayush, Since: 15 years ago, India Domicile)
// -----------------------------------------------------------------------------

func TestVolumes_HCPayer(t *testing.T) {
	const (
		mnemonic = "ayush"
		domicile = "IN"
		domain   = "ayushhealth.in"
		numRoots = 1000 // 1,000 subscribers -> ~10,000+ dependents, enrollments, bills, claims
	)
	now := time.Now().UTC()
	tenantSince := now.AddDate(-15, 0, 0)
	runTag := fmt.Sprintf("%04d", now.Unix()%10000)
	rng := rand.New(rand.NewSource(20261127))

	// 1. Ensure Tenant, Admin (ayush / ayushpwd) & Staff (ayushs / ayushspwd)
	volEnsureTenantAndCoreUsers(t, rng, mnemonic, "Ayush Health Insurance India Ltd", "AyushHealth", domicile, "hcpayer", tenantSince)
	baseURL, stopServer := startVolTestServer(t)
	defer stopServer()
	hc := newVolHTTPClient(t, baseURL, mnemonic)
	hc.login(t, mnemonic, volPasswordFor(mnemonic))

	// 2. Provision Hierarchical ScopeGroups (WORLD -> INDIA -> Zones -> States)
	scopes := []volScopeNodeSpec{
		{Kind: "GLOBAL", Code: "WORLD", Name: "Global"},
		{Kind: "COUNTRY", Code: "INDIA", Name: "India National", ParentCode: "WORLD", States: "TN,KA,KL,AP,DL,UP,HR,PB,MH,GJ,RJ,WB,OR"},
		{Kind: "ZONE", Code: "SOUTH", Name: "South Zone", ParentCode: "INDIA", States: "TN,KA,KL,AP"},
		{Kind: "ZONE", Code: "NORTH", Name: "North Zone", ParentCode: "INDIA", States: "DL,UP,HR,PB"},
		{Kind: "ZONE", Code: "WEST", Name: "West Zone", ParentCode: "INDIA", States: "MH,GJ,RJ"},
		{Kind: "ZONE", Code: "EAST", Name: "East Zone", ParentCode: "INDIA", States: "WB,OR"},
	}

	// 3. Provision 6 Realistic Multi-Persona Users (Concurrent, Overlapping, Contiguous & Gapped Tenures)
	execUser := volBuildPersonaUser(rng, domicile, domain, 10, []volRoleGrantSpec{
		{Role: "ADMIN", ScopeCode: "INDIA", ScopeMode: "ANY", States: "TN,KA,KL,AP,DL,UP,HR,PB,MH,GJ,RJ,WB,OR", Since: tenantSince, Till: volDatePtr(now.Year()+2, 12, 31)},
	})
	multiUser := volBuildPersonaUser(rng, domicile, domain, 11, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "NORTH", ScopeMode: "ANY", States: "DL,UP,HR,PB", Since: volDate(2018, 1, 1), Till: volDatePtr(2024, 6, 30)},
		{Role: "FINANCE_ANALYST", ScopeCode: "SOUTH", ScopeMode: "PARTY", States: "TN,KA,KL,AP", Since: volDate(2021, 7, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
		{Role: "CS_MANAGER", ScopeCode: "WEST", ScopeMode: "OPS", States: "MH,GJ,RJ", Since: volDate(2022, 1, 1), Till: volDatePtr(2023, 12, 31)},
	})
	stitchUser := volBuildPersonaUser(rng, domicile, domain, 12, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "SOUTH", ScopeMode: "ANY", States: "TN,KA,KL,AP", Since: volDate(2020, 1, 1), Till: volDatePtr(2023, 6, 30)},
		{Role: "MANAGER", ScopeCode: "SOUTH", ScopeMode: "ANY", States: "TN,KA,KL,AP", Since: volDate(2023, 7, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
	})
	histUser := volBuildPersonaUser(rng, domicile, domain, 13, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "NORTH", ScopeMode: "ANY", States: "DL,UP", Since: volDate(2019, 1, 1), Till: volDatePtr(2021, 12, 31)},
		{Role: "FINANCE_ANALYST", ScopeCode: "EAST", ScopeMode: "ANY", States: "WB,OR", Since: volDate(2023, 1, 1), Till: volDatePtr(2024, 6, 30)},
	})
	dualModeUser := volBuildPersonaUser(rng, domicile, domain, 14, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "WEST", ScopeMode: "OPS", States: "MH,GJ", Since: volDate(2021, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
		{Role: "MANAGER", ScopeCode: "EAST", ScopeMode: "PARTY", States: "WB,OR", Since: volDate(2022, 7, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
	})
	localUser := volBuildPersonaUser(rng, domicile, domain, 15, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "SOUTH", ScopeMode: "PARTY", States: "TN", Since: now.AddDate(-2, 0, 0), Till: volDatePtr(now.Year()+1, 12, 31)},
	})

	volProvisionScopesAndUsers(t, hc, scopes, []volUserSpec{
		execUser, multiUser, stitchUser, histUser, dualModeUser, localUser,
	}, tenantSince)

	// 4. Start Background OLAP Drainer
	stopDrain := startBackgroundOLAPDrainer(t, "hcpayermodel")
	defer stopDrain()

	// 5. Generate High-Volume 15-Year Realistic HCPayer Data
	cadences := []string{"UPFRONT_FULL", "HALF_YEARLY", "QUARTERLY", "MONTHLY"}
	claimStatuses := []string{"APPROVED", "DENIED", "PENDING", "PAID"}
	brokerChannels := []string{"BROKER", "INDIVIDUAL_AGENT", "CORPORATE_AGENT", "BANCASSURANCE"}
	depRelations := []string{"SPOUSE", "CHILD", "PARENT"}
	planTiers := []string{"SILVER", "GOLD", "PLATINUM", "GOLD", "SILVER", "PLATINUM"}
	icdCodes := []string{"J06.9", "I10", "E11.9", "M54.5", "K21.9", "J45.909"}

	policyIDs := make([]uint64, 0, len(inPlanNames))
	for p, planName := range inPlanNames {
		policyNum := fmt.Sprintf("AYU-POL-%02d", p+1)
		if gCode, gRaw := hc.get(t, "hcpayer", "p/PolicyNumber="+policyNum); gCode == http.StatusOK {
			if existingID := extractIDFromJSON(gRaw); existingID > 0 {
				policyIDs = append(policyIDs, existingID)
				continue
			}
		}
		code, raw := hc.post(t, "hcpayer", "p", map[string]any{
			"PolicyNumber":      policyNum,
			"PolicyGroupNo":     fmt.Sprintf("GRP-AYU-%02d", p+1),
			"PlanName":          planName,
			"PlanTier":          planTiers[p%len(planTiers)],
			"CoverageScope":     "FAMILY_FLOATER",
			"TermDays":          365,
			"WaitingPeriodDays": 30,
			"MaxDeductible":     5000.0,
			"Coinsurance":       10.0,
			"AnnualLimit":       1000000.0,
			"OutOfPocketMax":    50000.0,
			"Since":             tenantSince.Format(time.RFC3339),
		})
		require.Contains(t, volWriteOKStatuses, code, "create policy %s failed: %s", policyNum, string(raw))
		if id := extractIDFromJSON(raw); id > 0 {
			policyIDs = append(policyIDs, id)
		}
	}
	require.NotEmpty(t, policyIDs, "at least one policy is required")

	brokerIDs := make([]uint64, 0, 12)
	for b := 1; b <= 12; b++ {
		agentCode := fmt.Sprintf("BRK-%03d", b)
		if gCode, gRaw := hc.get(t, "hcpayer", "ba/AgentCode="+agentCode); gCode == http.StatusOK {
			if existingID := extractIDFromJSON(gRaw); existingID > 0 {
				brokerIDs = append(brokerIDs, existingID)
				continue
			}
		}
		loc := inLocations[b%len(inLocations)]
		agentPerson := volGenPerson(rng, domicile, "agencybrokers.in", b, 30, 58)
		agencyName := fmt.Sprintf("%s %s", inAgencyPrefixes[b%len(inAgencyPrefixes)], inAgencySuffixes[b%len(inAgencySuffixes)])
		code, raw := hc.post(t, "hcpayer", "ba", map[string]any{
			"FirstName":            agentPerson.FirstName,
			"LastName":             agentPerson.LastName,
			"Sex":                  agentPerson.Sex,
			"DateOfBirth":          agentPerson.DateOfBirth.Format(time.RFC3339),
			"AgentCode":            agentCode,
			"AgencyName":           agencyName,
			"Channel":              brokerChannels[b%len(brokerChannels)],
			"LicenseNumber":        fmt.Sprintf("IRDAI-%06d", 100000+b*137),
			"DefaultCommissionPct": 8.5,
			"Status":               "ACTIVE",
			"Since":                tenantSince.Format(time.RFC3339),
			"Addresses":            []map[string]any{volGenAddress(rng, loc, tenantSince)},
		})
		require.Contains(t, volWriteOKStatuses, code, "create broker %s failed: %s", agentCode, string(raw))
		if id := extractIDFromJSON(raw); id > 0 {
			brokerIDs = append(brokerIDs, id)
		}
	}

	for i := 1; i <= numRoots; i++ {
		loc := inLocations[rng.Intn(len(inLocations))]
		person := volGenPerson(rng, domicile, domain, 1000+i, 22, 72)
		enrStart := volRandomDateBetween(rng, tenantSince, now.AddDate(0, -1, 0))
		enrEnd := enrStart.AddDate(1, 0, 0)
		cadence := cadences[rng.Intn(len(cadences))]
		basePrem := float64(12000 + rng.Intn(48000))
		policyID := policyIDs[i%len(policyIDs)]
		var brokerID uint64
		if len(brokerIDs) > 0 && i%3 != 0 {
			brokerID = brokerIDs[i%len(brokerIDs)]
		}

		numDeps := 1 + rng.Intn(2)
		deps := make([]map[string]any, 0, numDeps)
		for dIdx := 0; dIdx < numDeps; dIdx++ {
			rel := depRelations[dIdx%len(depRelations)]
			depMinAge, depMaxAge := 20, 65
			if rel == "CHILD" {
				depMinAge, depMaxAge = 1, 19
			} else if rel == "PARENT" {
				depMinAge, depMaxAge = 55, 82
			}
			depPerson := volGenPerson(rng, domicile, domain, i*10+dIdx, depMinAge, depMaxAge)
			deps = append(deps, map[string]any{
				"DependentNumber": fmt.Sprintf("DEP-%s-%05d-%d", runTag, i, dIdx+1),
				"FirstName":       depPerson.FirstName,
				"LastName":        person.LastName,
				"Sex":             depPerson.Sex,
				"DateOfBirth":     depPerson.DateOfBirth.Format(time.RFC3339),
				"Relationship":    rel,
				"Since":           enrStart.Format(time.RFC3339),
			})
		}

		enr := map[string]any{
			"CertificateNumber": fmt.Sprintf("ENR-%s-%05d", runTag, i),
			"Status":            "ACTIVE",
			"PremiumAmount":     basePrem,
			"BillingFrequency":  cadence,
			"Since":             enrStart.Format(time.RFC3339),
			"Till":              enrEnd.Format(time.RFC3339),
			"Policy":            map[string]any{"Id": policyID},
		}
		if brokerID > 0 {
			enr["Broker"] = map[string]any{"Id": brokerID}
			enr["CommissionPct"] = 8.5
			enr["CommissionAmount"] = basePrem * 0.085
		}

		subPayload := map[string]any{
			"MemberNumber": fmt.Sprintf("SUB-%s-%05d", runTag, i),
			"FirstName":    person.FirstName,
			"LastName":     person.LastName,
			"Sex":          person.Sex,
			"DateOfBirth":  person.DateOfBirth.Format(time.RFC3339),
			"IdType":       "PAN",
			"IdValue":      fmt.Sprintf("ABCDE%04dF", i%10000),
			"Email":        person.Email,
			"Since":        enrStart.Format(time.RFC3339),
			"Addresses":    []map[string]any{volGenAddress(rng, loc, enrStart)},
			"Dependents":   deps,
			"Enrollments":  []map[string]any{enr},
		}
		code, raw := hc.post(t, "hcpayer", "subscriber", subPayload)
		require.Contains(t, volWriteOKStatuses, code,
			"create subscriber %d (%s %s) failed: %s", i, person.FirstName, person.LastName, string(raw))

		subID := extractIDFromJSON(raw)
		depID := extractChildIDFromJSON(raw, "Dependents")
		enrID := extractChildIDFromJSON(raw, "Enrollments")

		if subID > 0 && enrID > 0 {
			billPayload := map[string]any{
				"BillNumber":       fmt.Sprintf("BILL-%s-%05d-1", runTag, i),
				"InstallmentNo":    1,
				"BillDate":         enrStart.Format(time.RFC3339),
				"DueDate":          enrStart.AddDate(0, 0, 15).Format(time.RFC3339),
				"PeriodFrom":       enrStart.Format(time.RFC3339),
				"PeriodTo":         enrEnd.Format(time.RFC3339),
				"Currency":         "INR",
				"BasePremium":      basePrem,
				"TaxAmount":        basePrem * 0.18,
				"DiscountAmount":   0.0,
				"NetAmount":        basePrem * 1.18,
				"PaidAmount":       basePrem * 1.18,
				"Status":           "PAID",
				"CommissionStatus": "NOT_APPLICABLE",
				"Enrollment":       map[string]any{"Id": enrID},
				"Subscriber":       map[string]any{"Id": subID},
				"Policy":           map[string]any{"Id": policyID},
			}
			if brokerID > 0 {
				billPayload["Broker"] = map[string]any{"Id": brokerID}
				billPayload["CommissionPct"] = 8.5
				billPayload["CommissionAmount"] = basePrem * 0.085
				billPayload["CommissionStatus"] = "PAID"
			}
			bCode, bRaw := hc.post(t, "hcpayer", "prb", billPayload)
			require.Contains(t, volWriteOKStatuses, bCode, "create premium bill %d failed: %s", i, string(bRaw))
		}

		if subID > 0 && depID > 0 {
			numClaims := 1 + rng.Intn(3)
			for cIdx := 0; cIdx < numClaims; cIdx++ {
				cDate := volRandomDateBetween(rng, enrStart, now)
				billed := float64(2500 + rng.Intn(95000))
				claimPayload := map[string]any{
					"ClaimNumber":   fmt.Sprintf("CLM-%s-%05d-%d", runTag, i, cIdx+1),
					"ServiceDate":   cDate.Format(time.RFC3339),
					"TotalAmount":   billed,
					"AllowedAmount": billed * 0.85,
					"PaidAmount":    billed * 0.80,
					"Status":        claimStatuses[rng.Intn(len(claimStatuses))],
					"DiagnosisCode": icdCodes[rng.Intn(len(icdCodes))],
					"ServiceState":  loc.State,
					"Subscriber":    map[string]any{"Id": subID},
					"Dependent":     map[string]any{"Id": depID},
				}
				if enrID > 0 {
					claimPayload["Enrollment"] = map[string]any{"Id": enrID}
				}
				cCode, cRaw := hc.post(t, "hcpayer", "c", claimPayload)
				require.Contains(t, volWriteOKStatuses, cCode, "create claim %d-%d failed: %s", i, cIdx+1, string(cRaw))
			}
		}

		if i%33 == 0 && subID > 0 {
			delCode := hc.del(t, "hcpayer", fmt.Sprintf("subscriber/%d", subID))
			assert.Equal(t, http.StatusOK, delCode, "soft-delete subscriber %d", subID)
		}
		volProgress(t, "hcpayer", i, numRoots)
	}

	stopDrain()

	// 6. Verify Spatio-Temporal OLAP Entitlements for Concurrent Multi-Role User
	multiClient := newVolHTTPClient(t, baseURL, mnemonic)
	multiClient.login(t, multiUser.UserID, multiUser.Password)

	code, raw := multiClient.execOLAPTool(t, "claims_analysis", map[string]any{"group_by": []string{"status"}}, "Q2 2023", "NORTH", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %s NORTH Q2 2023: %s", multiUser.UserID, string(raw))

	code, _ = multiClient.execOLAPTool(t, "claims_analysis", map[string]any{"group_by": []string{"status"}}, "H2 2025", "NORTH", "MANAGER")
	assert.Equal(t, http.StatusForbidden, code, "expected 403 Forbidden for %s NORTH H2 2025", multiUser.UserID)
}

// -----------------------------------------------------------------------------
// TEST 2: FINRBank (Tenant: selvam, Since: 12 years ago, India Domicile)
// -----------------------------------------------------------------------------

func TestVolumes_FINRBank(t *testing.T) {
	const (
		mnemonic = "selvam"
		domicile = "IN"
		domain   = "selvambank.in"
		numRoots = 1000 // 1,000 customers -> ~10,000+ accounts & nominees
	)
	now := time.Now().UTC()
	tenantSince := now.AddDate(-12, 0, 0)
	runTag := fmt.Sprintf("%04d", now.Unix()%10000)
	rng := rand.New(rand.NewSource(20261128))

	// 1. Ensure Tenant, Admin (selvam / selvampwd) & Staff (selvams / selvamspwd)
	volEnsureTenantAndCoreUsers(t, rng, mnemonic, "Selvam Retail Bank Ltd", "SelvamBank", domicile, "finrbank", tenantSince)
	baseURL, stopServer := startVolTestServer(t)
	defer stopServer()
	hc := newVolHTTPClient(t, baseURL, mnemonic)
	hc.login(t, mnemonic, volPasswordFor(mnemonic))

	// 2. Provision Hierarchical ScopeGroups (INDIA -> Zones -> States -> Branches)
	scopes := []volScopeNodeSpec{
		{Kind: "COUNTRY", Code: "INDIA", Name: "India Network", States: "TN,KA,KL,AP,MH,GJ,DL,WB", Branches: "CHN01,BLR01,KOC01,VIZ01,MUM01,AMD01,DEL01,KOL01"},
		{Kind: "CIRCLE", Code: "SOUTH", Name: "South Circle", ParentCode: "INDIA", States: "TN,KA,KL,AP", Branches: "CHN01,BLR01,KOC01,VIZ01"},
		{Kind: "CIRCLE", Code: "WEST", Name: "West Circle", ParentCode: "INDIA", States: "MH,GJ", Branches: "MUM01,AMD01"},
		{Kind: "CIRCLE", Code: "NORTH", Name: "North Circle", ParentCode: "INDIA", States: "DL", Branches: "DEL01"},
		{Kind: "CIRCLE", Code: "EAST", Name: "East Circle", ParentCode: "INDIA", States: "WB", Branches: "KOL01"},
	}

	// 3. Provision 6 Realistic Multi-Persona Users (Concurrent Overlapping Roles + OPS/PARTY)
	execUser := volBuildPersonaUser(rng, domicile, domain, 20, []volRoleGrantSpec{
		{Role: "ADMIN", ScopeCode: "INDIA", ScopeMode: "ANY", States: "TN,KA,KL,AP,MH,GJ,DL,WB", Branches: "CHN01,BLR01,KOC01,VIZ01,MUM01,AMD01,DEL01,KOL01", Since: tenantSince, Till: volDatePtr(now.Year()+2, 12, 31)},
	})
	multiUser := volBuildPersonaUser(rng, domicile, domain, 21, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "SOUTH", ScopeMode: "OPS", States: "TN,KA,KL", Branches: "CHN01,BLR01", Since: volDate(2020, 1, 1), Till: volDatePtr(2025, 12, 31)},
		{Role: "FINANCE_ANALYST", ScopeCode: "WEST", ScopeMode: "PARTY", States: "MH,GJ", Branches: "MUM01,AMD01", Since: volDate(2023, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
		{Role: "CS_MANAGER", ScopeCode: "EAST", ScopeMode: "ANY", States: "WB", Branches: "KOL01", Since: volDate(2022, 6, 1), Till: volDatePtr(2024, 5, 31)},
	})
	stitchUser := volBuildPersonaUser(rng, domicile, domain, 22, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "SOUTH", ScopeMode: "ANY", States: "TN,KA,KL,AP", Branches: "CHN01,BLR01,KOC01,VIZ01", Since: volDate(2019, 1, 1), Till: volDatePtr(2022, 12, 31)},
		{Role: "MANAGER", ScopeCode: "SOUTH", ScopeMode: "ANY", States: "TN,KA,KL,AP", Branches: "CHN01,BLR01,KOC01,VIZ01", Since: volDate(2023, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
	})
	histUser := volBuildPersonaUser(rng, domicile, domain, 23, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "NORTH", ScopeMode: "OPS", States: "DL", Branches: "DEL01", Since: volDate(2018, 1, 1), Till: volDatePtr(2021, 6, 30)},
		{Role: "FINANCE_ANALYST", ScopeCode: "WEST", ScopeMode: "OPS", States: "MH", Branches: "MUM01", Since: volDate(2022, 7, 1), Till: volDatePtr(2024, 12, 31)},
	})
	dualModeUser := volBuildPersonaUser(rng, domicile, domain, 24, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "WEST", ScopeMode: "OPS", States: "MH", Branches: "MUM01", Since: volDate(2021, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
		{Role: "FINANCE_ANALYST", ScopeCode: "SOUTH", ScopeMode: "PARTY", States: "TN,KA", Branches: "CHN01,BLR01", Since: volDate(2022, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
	})
	localUser := volBuildPersonaUser(rng, domicile, domain, 25, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "SOUTH", ScopeMode: "OPS", States: "TN", Branches: "CHN01", Since: now.AddDate(-2, 0, 0), Till: volDatePtr(now.Year()+1, 12, 31)},
	})

	volProvisionScopesAndUsers(t, hc, scopes, []volUserSpec{
		execUser, multiUser, stitchUser, histUser, dualModeUser, localUser,
	}, tenantSince)

	// 4. Start Background OLAP Drainer
	stopDrain := startBackgroundOLAPDrainer(t, "finrbankmodel")
	defer stopDrain()

	// 5. Generate High-Volume 12-Year Realistic FINRBank Data
	acctStatuses := []string{"ACTIVE", "DORMANT", "CLOSED"}
	acctTypes := []string{"SAVINGS", "CHECKING", "TERM_DEPOSIT"}
	nomRelations := []string{"SPOUSE", "CHILD", "PARENT"}

	type bankPlanSeed struct {
		Mnemonic    string
		PlanName    string
		AccountType string
	}
	bankPlanSeeds := []bankPlanSeed{
		{Mnemonic: "SLV-SAV-01", PlanName: "Selvam Savings Plus", AccountType: "SAVINGS"},
		{Mnemonic: "SLV-CHK-01", PlanName: "Selvam Business Checking", AccountType: "CHECKING"},
		{Mnemonic: "SLV-TD-01", PlanName: "Selvam Term Deposit", AccountType: "TERM_DEPOSIT"},
	}
	acctPlanIDs := make(map[string]uint64, len(bankPlanSeeds))
	for _, ps := range bankPlanSeeds {
		if gCode, gRaw := hc.get(t, "finrbank", "p/Mnemonic="+ps.Mnemonic); gCode == http.StatusOK {
			if existingID := extractIDFromJSON(gRaw); existingID > 0 {
				acctPlanIDs[ps.AccountType] = existingID
				continue
			}
		}
		code, raw := hc.post(t, "finrbank", "p", map[string]any{
			"Mnemonic":          ps.Mnemonic,
			"PlanName":          ps.PlanName,
			"AccountType":       ps.AccountType,
			"MinOpeningBalance": 1000.0,
			"MinimumBalance":    500.0,
			"PreClosable":       true,
			"PreClosePenalty":   1.0,
			"MinimumTermDays":   30,
			"MaximumTermDays":   3650,
			"MarketSegments":    map[string]any{"segments": []string{"RETAIL", "MASS"}},
			"Cumulative":        "MONTHLY",
			"Since":             tenantSince.Format(time.RFC3339),
		})
		require.Contains(t, volWriteOKStatuses, code, "create account plan %s failed: %s", ps.Mnemonic, string(raw))
		id := extractIDFromJSON(raw)
		require.NotZero(t, id, "account plan %s returned zero id", ps.Mnemonic)
		acctPlanIDs[ps.AccountType] = id
	}

	for i := 1; i <= numRoots; i++ {
		loc := inLocations[rng.Intn(len(inLocations))]
		person := volGenPerson(rng, domicile, domain, 5000+i, 21, 74)
		openDate := volRandomDateBetween(rng, tenantSince, now.AddDate(0, -1, 0))
		numAccts := 1 + rng.Intn(2)
		acctRefs := make([]map[string]any, 0, numAccts)
		for a := 0; a < numAccts; a++ {
			acctType := acctTypes[rng.Intn(len(acctTypes))]
			bal := float64(5000 + rng.Intn(500000))
			nomPerson := volGenPerson(rng, domicile, domain, 9000+i*2+a, 18, 70)
			acctPayload := map[string]any{
				"AccountNumber":    fmt.Sprintf("ACC-%s-%05d-%d", runTag, i, a+1),
				"AccountType":      acctType,
				"BranchCode":       loc.Code,
				"Status":           acctStatuses[rng.Intn(len(acctStatuses))],
				"Currency":         "INR",
				"CurrentBalance":   bal,
				"AvailableBalance": bal * 0.95,
				"HoldBalance":      bal * 0.05,
				"OperationMode":    "SINGLE",
				"Plan":             map[string]any{"Id": acctPlanIDs[acctType]},
				"Since":            openDate.Format(time.RFC3339),
				"Nominees": []map[string]any{
					{
						"FirstName":    nomPerson.FirstName,
						"LastName":     person.LastName,
						"Sex":          nomPerson.Sex,
						"DateOfBirth":  nomPerson.DateOfBirth.Format(time.RFC3339),
						"Email":        nomPerson.Email,
						"PhoneNumber":  nomPerson.Phone,
						"Relationship": nomRelations[rng.Intn(len(nomRelations))],
						"Since":        openDate.Format(time.RFC3339),
					},
				},
			}
			aCode, aRaw := hc.post(t, "finrbank", "a", acctPayload)
			require.Contains(t, volWriteOKStatuses, aCode, "create account %d-%d failed: %s", i, a+1, string(aRaw))
			if acctID := extractIDFromJSON(aRaw); acctID > 0 {
				acctRefs = append(acctRefs, map[string]any{"Id": acctID})
			}
		}

		custPayload := map[string]any{
			"CIF":         fmt.Sprintf("CIF-%s-%05d", runTag, i),
			"FirstName":   person.FirstName,
			"LastName":    person.LastName,
			"Sex":         person.Sex,
			"DateOfBirth": person.DateOfBirth.Format(time.RFC3339),
			"Email":       person.Email,
			"Since":       openDate.Format(time.RFC3339),
			"Addresses":   []map[string]any{volGenAddress(rng, loc, openDate)},
			"Accounts":    acctRefs,
		}
		code, raw := hc.post(t, "finrbank", "c", custPayload)
		require.Contains(t, volWriteOKStatuses, code,
			"create customer %d (%s %s) failed: %s", i, person.FirstName, person.LastName, string(raw))

		if i%33 == 0 {
			if id := extractIDFromJSON(raw); id > 0 {
				delCode := hc.del(t, "finrbank", fmt.Sprintf("c/%d", id))
				assert.Equal(t, http.StatusOK, delCode, "soft-delete customer %d", id)
			}
		}
		volProgress(t, "finrbank", i, numRoots)
	}

	stopDrain()

	// 6. Verify OLAP Entitlements
	multiClient := newVolHTTPClient(t, baseURL, mnemonic)
	multiClient.login(t, multiUser.UserID, multiUser.Password)

	code, raw := multiClient.execOLAPTool(t, "accounts_analysis", map[string]any{"group_by": []string{"status"}}, "2024", "WEST", "FINANCE_ANALYST")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %s WEST 2024: %s", multiUser.UserID, string(raw))

	code, _ = multiClient.execOLAPTool(t, "accounts_analysis", map[string]any{"group_by": []string{"status"}, "states": "DL"}, "2024", "NORTH", "")
	assert.Equal(t, http.StatusForbidden, code, "expected 403 Forbidden for %s NORTH/DL 2024", multiUser.UserID)
}

// -----------------------------------------------------------------------------
// TEST 3: HCProvider (Tenant: nalam, Since: 10 years ago, US Domicile)
// -----------------------------------------------------------------------------

func TestVolumes_HCProvider(t *testing.T) {
	const (
		mnemonic = "nalam"
		domicile = "US"
		domain   = "nalamcare.org"
		numRoots = 1000 // 1,000 patients -> ~10,000+ visits, episodes, charges
	)
	now := time.Now().UTC()
	tenantSince := now.AddDate(-10, 0, 0)
	runTag := fmt.Sprintf("%04d", now.Unix()%10000)
	rng := rand.New(rand.NewSource(20261129))

	// 1. Ensure Tenant, Admin (nalam / nalampwd) & Staff (nalams / nalamspwd)
	volEnsureTenantAndCoreUsers(t, rng, mnemonic, "Nalam Health Systems US", "NalamCare", domicile, "hcprovider", tenantSince)
	baseURL, stopServer := startVolTestServer(t)
	defer stopServer()
	hc := newVolHTTPClient(t, baseURL, mnemonic)
	hc.login(t, mnemonic, volPasswordFor(mnemonic))

	// 2. Provision Hierarchical ScopeGroups (US -> Divisions -> States -> Facilities)
	scopes := []volScopeNodeSpec{
		{Kind: "COUNTRY", Code: "US", Name: "US National", States: "NY,NJ,PA,CA,WA,TX,FL", Facilities: "FAC-NY1,FAC-NJ1,FAC-CA1,FAC-TX1,FAC-FL1"},
		{Kind: "DIVISION", Code: "MIDATLANTIC", Name: "Mid-Atlantic", ParentCode: "US", States: "NY,NJ,PA", Facilities: "FAC-NY1,FAC-NJ1"},
		{Kind: "DIVISION", Code: "WEST", Name: "West Coast", ParentCode: "US", States: "CA,WA", Facilities: "FAC-CA1"},
		{Kind: "DIVISION", Code: "SOUTH", Name: "Southern Region", ParentCode: "US", States: "TX,FL", Facilities: "FAC-TX1,FAC-FL1"},
	}

	// 3. Provision 6 Realistic Multi-Persona Users (Concurrent Overlapping Roles of Varying Lengths)
	execUser := volBuildPersonaUser(rng, domicile, domain, 30, []volRoleGrantSpec{
		{Role: "ADMIN", ScopeCode: "US", ScopeMode: "ANY", States: "NY,NJ,PA,CA,WA,TX,FL", Facilities: "FAC-NY1,FAC-NJ1,FAC-CA1,FAC-TX1,FAC-FL1", Since: tenantSince, Till: volDatePtr(now.Year()+2, 12, 31)},
	})
	multiUser := volBuildPersonaUser(rng, domicile, domain, 31, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "MIDATLANTIC", ScopeMode: "OPS", States: "NY,NJ,PA", Facilities: "FAC-NY1,FAC-NJ1", Since: volDate(2019, 6, 1), Till: volDatePtr(2025, 5, 31)},
		{Role: "FINANCE_ANALYST", ScopeCode: "WEST", ScopeMode: "ANY", States: "CA,WA", Facilities: "FAC-CA1", Since: volDate(2023, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
		{Role: "WARD_SUPERVISOR", ScopeCode: "MIDATLANTIC", ScopeMode: "PARTY", States: "NY,NJ", Facilities: "FAC-NY1", Since: volDate(2021, 1, 1), Till: volDatePtr(2022, 12, 31)},
	})
	stitchUser := volBuildPersonaUser(rng, domicile, domain, 32, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "WEST", ScopeMode: "ANY", States: "CA,WA", Facilities: "FAC-CA1", Since: volDate(2020, 1, 1), Till: volDatePtr(2023, 6, 30)},
		{Role: "MANAGER", ScopeCode: "WEST", ScopeMode: "ANY", States: "CA,WA", Facilities: "FAC-CA1", Since: volDate(2023, 7, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
	})
	histUser := volBuildPersonaUser(rng, domicile, domain, 33, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "SOUTH", ScopeMode: "OPS", States: "TX,FL", Facilities: "FAC-TX1,FAC-FL1", Since: volDate(2018, 1, 1), Till: volDatePtr(2021, 12, 31)},
		{Role: "FINANCE_ANALYST", ScopeCode: "MIDATLANTIC", ScopeMode: "OPS", States: "NY", Facilities: "FAC-NY1", Since: volDate(2023, 1, 1), Till: volDatePtr(2024, 6, 30)},
	})
	dualModeUser := volBuildPersonaUser(rng, domicile, domain, 34, []volRoleGrantSpec{
		{Role: "MANAGER", ScopeCode: "SOUTH", ScopeMode: "OPS", States: "TX,FL", Facilities: "FAC-TX1", Since: volDate(2021, 1, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
		{Role: "FINANCE_ANALYST", ScopeCode: "MIDATLANTIC", ScopeMode: "PARTY", States: "NY,PA", Facilities: "FAC-NY1,FAC-NJ1", Since: volDate(2022, 6, 1), Till: volDatePtr(now.Year()+1, 12, 31)},
	})
	localUser := volBuildPersonaUser(rng, domicile, domain, 35, []volRoleGrantSpec{
		{Role: "FINANCE_ANALYST", ScopeCode: "WEST", ScopeMode: "OPS", States: "CA", Facilities: "FAC-CA1", Since: now.AddDate(-2, 0, 0), Till: volDatePtr(now.Year()+1, 12, 31)},
	})

	volProvisionScopesAndUsers(t, hc, scopes, []volUserSpec{
		execUser, multiUser, stitchUser, histUser, dualModeUser, localUser,
	}, tenantSince)

	// 4. Start Background OLAP Drainer
	stopDrain := startBackgroundOLAPDrainer(t, "hcprovidermodel")
	defer stopDrain()

	// 5. Generate High-Volume 10-Year Realistic HCProvider Data
	complaints := []string{"CHEST_PAIN", "FEVER", "HYPERTENSION", "DIABETES_FOLLOWUP", "FRACTURE", "MIGRAINE", "ASTHMA_EXACERBATION"}
	idTypes := []string{"DRIVERS_LICENSE", "PASSPORT", "NATIONAL_ID"}
	visitSettings := []string{"OPD", "ER", "DAYCARE", "TELEHEALTH"}
	visitTypes := []string{"Initial Consultation", "Follow-up", "Emergency OPD"}

	type svcSeed struct {
		Code       string
		Name       string
		Category   string
		Department string
	}
	svcSeeds := []svcSeed{
		{Code: "SRV-OPD-01", Name: "OPD Consultation", Category: "OPD_CONSULT", Department: "Cardiology"},
		{Code: "SRV-ER-01", Name: "Emergency Assessment", Category: "OPD_CONSULT", Department: "Emergency"},
		{Code: "SRV-DIAG-01", Name: "Diagnostic Panel", Category: "DIAGNOSTIC", Department: "Diagnostics"},
	}
	serviceItemIDs := make([]uint64, 0, len(svcSeeds))
	for _, s := range svcSeeds {
		if gCode, gRaw := hc.get(t, "hcprovider", "si/ServiceCode="+s.Code); gCode == http.StatusOK {
			if existingID := extractIDFromJSON(gRaw); existingID > 0 {
				serviceItemIDs = append(serviceItemIDs, existingID)
				continue
			}
		}
		code, raw := hc.post(t, "hcprovider", "si", map[string]any{
			"ServiceCode":     s.Code,
			"ServiceName":     s.Name,
			"ServiceCategory": s.Category,
			"Department":      s.Department,
			"Since":           tenantSince.Format(time.RFC3339),
		})
		require.Contains(t, volWriteOKStatuses, code, "create service item %s failed: %s", s.Code, string(raw))
		if id := extractIDFromJSON(raw); id > 0 {
			serviceItemIDs = append(serviceItemIDs, id)
		}
	}
	require.NotEmpty(t, serviceItemIDs, "at least one service item is required")

	for i := 1; i <= numRoots; i++ {
		loc := usLocations[rng.Intn(len(usLocations))]
		person := volGenPerson(rng, domicile, domain, 15000+i, 5, 86)
		regDate := volRandomDateBetween(rng, tenantSince, now.AddDate(0, -1, 0))
		numEnc := 1 + rng.Intn(3)
		visits := make([]map[string]any, 0, numEnc)
		var firstEncDate time.Time
		var firstBilled float64
		for e := 0; e < numEnc; e++ {
			encDate := volRandomDateBetween(rng, regDate, now)
			billed := float64(450 + rng.Intn(18000))
			if e == 0 {
				firstEncDate = encDate
				firstBilled = billed
			}
			visits = append(visits, map[string]any{
				"VisitNumber":  fmt.Sprintf("ENC-%s-%05d-%d", runTag, i, e+1),
				"FacilityCode": loc.Code,
				"Setting":      visitSettings[rng.Intn(len(visitSettings))],
				"Status":       "COMPLETED",
				"VisitType":    visitTypes[rng.Intn(len(visitTypes))],
				"Notes":        complaints[rng.Intn(len(complaints))],
				"Since":        encDate.Format(time.RFC3339),
			})
		}

		patPayload := map[string]any{
			"MRN":         fmt.Sprintf("MRN-%s-%05d", runTag, i),
			"FirstName":   person.FirstName,
			"LastName":    person.LastName,
			"Sex":         person.Sex,
			"Gender":      person.Gender,
			"DateOfBirth": person.DateOfBirth.Format(time.RFC3339),
			"IdType":      idTypes[rng.Intn(len(idTypes))],
			"IdValue":     fmt.Sprintf("US-%s-%s-%05d", loc.State, runTag, i),
			"Phone":       person.Phone,
			"Email":       person.Email,
			"Since":       regDate.Format(time.RFC3339),
			"Addresses":   []map[string]any{volGenAddress(rng, loc, regDate)},
			"Visits":      visits,
		}
		code, raw := hc.post(t, "hcprovider", "patient", patPayload)
		require.Contains(t, volWriteOKStatuses, code,
			"create patient %d (%s %s) failed: %s", i, person.FirstName, person.LastName, string(raw))

		patID := extractIDFromJSON(raw)
		visitID := extractChildIDFromJSON(raw, "Visits")
		if patID > 0 && visitID > 0 {
			chgPayload := map[string]any{
				"Patient":              map[string]any{"Id": patID},
				"Visit":                map[string]any{"Id": visitID},
				"ServiceItem":          map[string]any{"Id": serviceItemIDs[i%len(serviceItemIDs)]},
				"ChargeDate":           firstEncDate.Format(time.RFC3339),
				"Quantity":             1.0,
				"UnitPrice":            firstBilled,
				"GrossAmount":          firstBilled,
				"DiscountAmount":       firstBilled * 0.05,
				"PackageCoveredAmount": 0.0,
				"InsurerPayableAmount": firstBilled * 0.75,
				"PatientPayableAmount": firstBilled * 0.20,
				"BillableStatus":       "BILLED",
			}
			cCode, cRaw := hc.post(t, "hcprovider", "echg", chgPayload)
			require.Contains(t, volWriteOKStatuses, cCode, "create encounter charge %d failed: %s", i, string(cRaw))
		}
		volProgress(t, "hcprovider", i, numRoots)
	}

	stopDrain()

	// 6. Verify OLAP Entitlements
	multiClient := newVolHTTPClient(t, baseURL, mnemonic)
	multiClient.login(t, multiUser.UserID, multiUser.Password)

	code, raw := multiClient.execOLAPTool(t, "clinical_revenue_analysis", map[string]any{"group_by": []string{"facility_code"}}, "2024", "MIDATLANTIC", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %s MIDATLANTIC 2024: %s", multiUser.UserID, string(raw))

	code, _ = multiClient.execOLAPTool(t, "clinical_revenue_analysis", map[string]any{"group_by": []string{"facility_code"}, "states": "TX"}, "2024", "SOUTH", "")
	assert.Equal(t, http.StatusForbidden, code, "expected 403 Forbidden for %s SOUTH/TX 2024", multiUser.UserID)
}
