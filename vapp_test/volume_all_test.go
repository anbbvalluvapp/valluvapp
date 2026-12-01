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
	"net/url"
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
	isAdmin  bool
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

func startVolAdminTestServer(t *testing.T) (string, func()) {
	t.Helper()
	if baseURL := strings.TrimRight(os.Getenv("VAPP_TEST_ADMIN_URL"), "/"); baseURL != "" {
		return baseURL, func() {}
	}
	sysCtx := core.GetSysContext()
	sysCfg := sysCtx.GetConfig()
	gin.SetMode(gin.TestMode)
	_, engine, _ := thesvcs.CreateAdminEngine(sysCtx, common.GinConfig{
		Port:          "0",
		Mode:          gin.TestMode,
		Recover:       true,
		DefaultLocale: "en-US",
	}, sysCfg)
	require.NotNil(t, engine, "thesvcs.CreateAdminEngine returned nil gin.Engine")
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

func newVolAdminHTTPClient(t *testing.T, adminBaseURL, mnemonic string) *volHTTPClient {
	t.Helper()
	c := newVolHTTPClient(t, adminBaseURL, mnemonic)
	c.isAdmin = true
	return c
}

func (c *volHTTPClient) credsURL() string {
	if c.isAdmin {
		return fmt.Sprintf("%s/api/%s/admin/creds", c.baseURL, c.mnemonic)
	}
	return fmt.Sprintf("%s/api/%s/creds", c.baseURL, c.mnemonic)
}

func (c *volHTTPClient) svcURL(module, path string) string {
	if c.isAdmin {
		return fmt.Sprintf("%s/api/%s/admin/s/%s/%s", c.baseURL, c.mnemonic, module, strings.TrimLeft(path, "/"))
	}
	return fmt.Sprintf("%s/api/%s/s/%s/%s", c.baseURL, c.mnemonic, module, strings.TrimLeft(path, "/"))
}

func (c *volHTTPClient) loginRaw(t *testing.T, userID, password string) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"mnemonic": c.mnemonic,
		"userId":   userID,
		"password": password,
	})
	require.NoError(t, err)

	resp, err := c.client.Post(
		c.credsURL(),
		"application/json",
		bytes.NewReader(body),
	)
	require.NoError(t, err, "login %s/%s failed", c.mnemonic, userID)
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (c *volHTTPClient) login(t *testing.T, userID, password string) {
	t.Helper()
	code, raw := c.loginRaw(t, userID, password)
	require.Equal(t, http.StatusOK, code, "login %s/%s failed: %s", c.mnemonic, userID, string(raw))
}

// loginOIDC resolves an SSO user via modules.ResolveSSOUser and attaches an
// auth_token cookie (AuthProvider: "oidc") to the test HTTP client jar, then
// verifies GET /api/:mnemonic/auth/session returns 200 OK.
func (c *volHTTPClient) loginOIDC(t *testing.T, userID string) {
	t.Helper()
	sysCtx := core.GetSysContext()
	tCtx, cerr := modules.InitializeContextForTenant(core.WithIdentity(sysCtx, c.mnemonic, userID, "en_US"), c.mnemonic, time.Now().UTC())
	require.Nil(t, cerr, "InitializeContextForTenant(%s) failed", c.mnemonic)

	user, cerr := modules.ResolveSSOUser(tCtx, c.mnemonic, userID, "")
	require.Nil(t, cerr, "ResolveSSOUser(%s/%s) failed", c.mnemonic, userID)

	sid := fmt.Sprintf("%s_%d", user.UserID, time.Now().UTC().UnixNano())
	token, terr := common.GenerateTokenWithProvider(tCtx, user.UserID, user.Username, 15*time.Minute, sid, core.AUTH_MODE_OIDC)
	require.Nil(t, terr, "GenerateTokenWithProvider failed for %s/%s", c.mnemonic, userID)

	parsedURL, err := url.Parse(fmt.Sprintf("%s/api/%s/", c.baseURL, c.mnemonic))
	require.NoError(t, err)
	c.client.Jar.SetCookies(parsedURL, []*http.Cookie{
		{
			Name:     "auth_token",
			Value:    token,
			Path:     "/api/" + c.mnemonic,
			HttpOnly: true,
		},
	})

	resp, err := c.client.Get(fmt.Sprintf("%s/api/%s/auth/session", c.baseURL, c.mnemonic))
	require.NoError(t, err, "GET auth/session failed for %s/%s", c.mnemonic, userID)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, "OIDC session bootstrap failed for %s/%s: %s", c.mnemonic, userID, string(raw))
}

func (c *volHTTPClient) get(t *testing.T, module, path string) (int, []byte) {
	t.Helper()
	url := c.svcURL(module, path)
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

	url := c.svcURL(module, path)
	resp, err := c.client.Post(url, "application/json", bytes.NewReader(body))
	require.NoError(t, err, "POST %s failed", url)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (c *volHTTPClient) del(t *testing.T, module, path string) int {
	t.Helper()
	url := c.svcURL(module, path)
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
	Since     *time.Time
	Till      *time.Time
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
	volEnsureTenantAndCoreUsersWithAuth(t, rng, mnemonic, name, brand, domicile, moduleName, since, core.AUTH_MODE_LOCAL, nil)
}

func volEnsureTenantAndCoreUsersWithAuth(t *testing.T, rng *rand.Rand, mnemonic, name, brand, domicile, moduleName string, since time.Time, authMode string, oidcCfg *core.OIDCConfig) {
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
			AuthMode:      authMode,
			OIDC:          oidcCfg,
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

// volEnsureUserViaCore leaves an existing user untouched (except refreshing an
// expired password so idempotent volume runs always have an active credential);
// otherwise creates the user with its initial active password inline.
func volEnsureUserViaCore(t *testing.T, ctx context.Context, coreMod modules.DomainModule, u volUserSpec, since, till time.Time) (*coremodel.User, bool) {
	t.Helper()
	if existing := volFindUser(ctx, coreMod, u.UserID); existing != nil {
		t.Logf("[user:%s] already exists (id=%d), ensuring active password", u.UserID, existing.Id)
		volEnsureActivePassword(t, ctx, coreMod, existing, u.UserID, u.Password)
		return existing, false
	}

	nowUTC := core.ToDate(time.Now().UTC())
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
				"Since":        nowUTC.Format(time.RFC3339),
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

// volEnsureActivePassword checks whether an existing test user's deterministic password
// has expired (e.g. from an older DB seed) and refreshes its Till to today + validityDays.
func volEnsureActivePassword(t *testing.T, ctx context.Context, coreMod modules.DomainModule, existing *coremodel.User, userID, password string) {
	t.Helper()
	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	if !tok || tenant.GetId() == 0 || existing == nil || existing.Id == 0 {
		return
	}
	_, cerr := modules.ValidateCredentials(ctx, tenant.Mnemonic, userID, password)
	if cerr == nil || cerr.Code() != common.ErrPasswordExpired {
		return
	}

	dbctx, derr := persistence.GetDatabase(ctx)
	require.Nil(t, derr, "GetDatabase failed while refreshing password for %s", userID)
	table := coreMod.GetEntityDefinition("UserPassword")
	require.NotNil(t, table, "UserPassword table definition not found")

	newTill := core.ToDate(time.Now().UTC()).AddDate(0, 0, core.ResolvePasswordValidityDays(ctx))
	tillCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Till"))
	tenantCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName())
	userCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("UserId"))
	idCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Id"))

	var latestID uint64
	selectQ := fmt.Sprintf(
		"SELECT %s FROM %s WHERE %s = %s AND %s = %s ORDER BY %s DESC LIMIT 1",
		idCol, table.FullTableName(),
		tenantCol, dbctx.Dialect.Placeholder(1),
		userCol, dbctx.Dialect.Placeholder(2),
		idCol,
	)
	if err := dbctx.DB.QueryRowContext(ctx, selectQ, tenant.GetId(), existing.Id).Scan(&latestID); err != nil || latestID == 0 {
		return
	}
	updateQ := dbctx.Dialect.BuildUpdate(
		table.FullTableName(),
		[]string{fmt.Sprintf("%s = %s", tillCol, dbctx.Dialect.Placeholder(1))},
		fmt.Sprintf("%s = %s AND %s = %s", idCol, dbctx.Dialect.Placeholder(2), tenantCol, dbctx.Dialect.Placeholder(3)),
	)
	_, err := dbctx.DB.ExecContext(ctx, updateQ, newTill, latestID, tenant.GetId())
	require.NoError(t, err, "failed to refresh expired password Till for %s", userID)
	t.Logf("[user:%s] refreshed expired password id=%d Till -> %s", userID, latestID, newTill.Format(time.DateOnly))
}

func volRoleCategory(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "ADMIN":
		return "SYSTEM"
	case "FINANCE_ANALYST":
		return "FINANCE"
	case "AUDITOR":
		return "AUDIT"
	case "WARD_SUPERVISOR", "CLINICAL_LEAD":
		return "CLINICAL"
	default:
		return "OPERATIONS"
	}
}

func volProvisionScopesAndUsers(t *testing.T, hc *volHTTPClient, scopes []volScopeNodeSpec, users []volUserSpec, tenantSince time.Time) map[string]uint64 {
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
				"Category":    volRoleCategory(g.Role),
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

	userIDs := make(map[string]uint64, len(users))
	userTill := time.Now().UTC().AddDate(3, 0, 0)
	for _, u := range users {
		uSince := tenantSince
		if u.Since != nil && !u.Since.IsZero() {
			uSince = *u.Since
		}
		uTill := userTill
		if u.Till != nil && !u.Till.IsZero() {
			uTill = *u.Till
		}
		createdUser, newlyCreated := volEnsureUserViaCore(t, tCtx, coreMod, u, uSince, uTill)
		userIDs[u.UserID] = createdUser.Id
		if !newlyCreated && volUserHasURAs(t, hc, createdUser.Id) {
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
	return userIDs
}

type volSubCatSpec struct {
	Code        string
	Name        string
	Description string
}

type volCategorySpec struct {
	Code          string
	Name          string
	Description   string
	SubCategories []volSubCatSpec
}

type volUserGroupSpec struct {
	Code        string
	Name        string
	Description string
	Strategy    string // SELF_ASSIGN | RANDOM
}

// volProvisionOpsData idempotently seeds ReferenceData, Categories/SubCategories,
// operational UserGroups (with Managers and M2M business user memberships), and
// a realistic mix of ServiceRequests/tickets exercising RANDOM, SELF_ASSIGN,
// explicit group-member, and direct-user routing.
func volProvisionOpsData(
	t *testing.T,
	adminHC *volHTTPClient,
	hc *volHTTPClient,
	rng *rand.Rand,
	mnemonic string,
	tenantSince, now time.Time,
	users []volUserSpec,
	userIDs map[string]uint64,
	groups []volUserGroupSpec,
	categories []volCategorySpec,
) {
	t.Helper()

	// 1. Standard ReferenceData (PRIORITY, SEVERITY, STATUS, KIND)
	refSeeds := []struct {
		Category string
		Code     string
		Label    string
		Seq      int
		Color    string
	}{
		{"PRIORITY", "P1", "Urgent (P1)", 1, "#dc2626"},
		{"PRIORITY", "P2", "High (P2)", 2, "#ea580c"},
		{"PRIORITY", "P3", "Medium (P3)", 3, "#ca8a04"},
		{"PRIORITY", "P4", "Low (P4)", 4, "#2563eb"},
		{"SEVERITY", "CRITICAL", "Critical", 1, "#991b1b"},
		{"SEVERITY", "HIGH", "High", 2, "#dc2626"},
		{"SEVERITY", "MEDIUM", "Medium", 3, "#d97706"},
		{"SEVERITY", "LOW", "Low", 4, "#059669"},
		{"STATUS", "OPEN", "Open", 1, "#2563eb"},
		{"STATUS", "IN_PROGRESS", "In Progress", 2, "#7c3aed"},
		{"STATUS", "PENDING", "Pending", 3, "#d97706"},
		{"STATUS", "RESOLVED", "Resolved", 4, "#059669"},
		{"STATUS", "CLOSED", "Closed", 5, "#475569"},
		{"KIND", "REQUEST", "Service Request", 1, "#2563eb"},
		{"KIND", "TASK", "Operational Task", 2, "#0891b2"},
		{"KIND", "INCIDENT", "Incident", 3, "#dc2626"},
		{"KIND", "CHANGE", "Change Request", 4, "#7c3aed"},
	}
	for _, rf := range refSeeds {
		if gCode, gRaw := adminHC.get(t, "core", "ref/Code="+rf.Code); gCode == http.StatusOK && extractIDFromJSON(gRaw) > 0 {
			continue
		}
		code, raw := adminHC.post(t, "core", "ref", map[string]any{
			"Category":   rf.Category,
			"Code":       rf.Code,
			"Label":      rf.Label,
			"DisplaySeq": rf.Seq,
			"ColorCode":  rf.Color,
		})
		require.Contains(t, volWriteOKStatuses, code, "create ReferenceData %s/%s failed: %s", rf.Category, rf.Code, string(raw))
	}

	// 2. Domain-Tailored Categories & SubCategories
	type catPair struct {
		CatID    uint64
		SubCatID uint64
		CatName  string
		SubName  string
	}
	catPairs := make([]catPair, 0, len(categories)*3)
	for ci, cat := range categories {
		var catID uint64
		if gCode, gRaw := adminHC.get(t, "core", "cat/Code="+cat.Code); gCode == http.StatusOK {
			catID = extractIDFromJSON(gRaw)
		}
		if catID == 0 {
			code, raw := adminHC.post(t, "core", "cat", map[string]any{
				"Code":        cat.Code,
				"Name":        cat.Name,
				"Description": cat.Description,
				"DisplaySeq":  ci + 1,
			})
			require.Contains(t, volWriteOKStatuses, code, "create Category %s failed: %s", cat.Code, string(raw))
			catID = extractIDFromJSON(raw)
		}
		require.NotZero(t, catID, "Category %s returned zero id", cat.Code)

		for si, sc := range cat.SubCategories {
			var subID uint64
			if gCode, gRaw := adminHC.get(t, "core", "scat/Code="+sc.Code); gCode == http.StatusOK {
				subID = extractIDFromJSON(gRaw)
			}
			if subID == 0 {
				code, raw := adminHC.post(t, "core", "scat", map[string]any{
					"Category":    map[string]any{"Id": catID},
					"Code":        sc.Code,
					"Name":        sc.Name,
					"Description": sc.Description,
					"DisplaySeq":  si + 1,
				})
				require.Contains(t, volWriteOKStatuses, code, "create SubCategory %s failed: %s", sc.Code, string(raw))
				subID = extractIDFromJSON(raw)
			}
			if subID > 0 {
				catPairs = append(catPairs, catPair{CatID: catID, SubCatID: subID, CatName: cat.Name, SubName: sc.Name})
			}
		}
	}

	// 3. Collect active business users (exclude tenant admin <mnemonic> to preserve control/business separation)
	bizUIDs := make([]uint64, 0, len(users))
	for _, u := range users {
		if core.IsTenantAdminUser(u.UserID, mnemonic) {
			continue
		}
		if id := userIDs[u.UserID]; id > 0 {
			bizUIDs = append(bizUIDs, id)
		}
	}
	if len(bizUIDs) == 0 || len(groups) == 0 {
		return
	}

	// 4. Provision Operational UserGroups with Manager and M2M User Memberships
	type groupRecord struct {
		ID        uint64
		Code      string
		Strategy  string
		MemberIDs []uint64
	}
	provisionedGroups := make([]groupRecord, 0, len(groups))
	for gi, g := range groups {
		memberCount := min(7, len(bizUIDs))
		memberIDs := make([]uint64, 0, memberCount)
		memberRefs := make([]map[string]any, 0, memberCount)
		seen := make(map[uint64]bool, memberCount)
		for m := 0; m < memberCount; m++ {
			uid := bizUIDs[(gi*5+m)%len(bizUIDs)]
			if !seen[uid] {
				seen[uid] = true
				memberIDs = append(memberIDs, uid)
				memberRefs = append(memberRefs, map[string]any{"Id": uid})
			}
		}
		managerID := memberIDs[0]

		var gid uint64
		if gCode, gRaw := adminHC.get(t, "core", "ug/Code="+g.Code); gCode == http.StatusOK {
			gid = extractIDFromJSON(gRaw)
		}
		if gid == 0 {
			code, raw := adminHC.post(t, "core", "ug", map[string]any{
				"Code":               g.Code,
				"Name":               g.Name,
				"Description":        g.Description,
				"AssignmentStrategy": g.Strategy,
				"Manager":            map[string]any{"Id": managerID},
				"Users":              memberRefs,
				"Since":              tenantSince.Format(time.RFC3339),
			})
			require.Contains(t, volWriteOKStatuses, code, "create UserGroup %s failed: %s", g.Code, string(raw))
			gid = extractIDFromJSON(raw)
		}
		require.NotZero(t, gid, "UserGroup %s returned zero id", g.Code)
		provisionedGroups = append(provisionedGroups, groupRecord{
			ID:        gid,
			Code:      g.Code,
			Strategy:  g.Strategy,
			MemberIDs: memberIDs,
		})
	}

	// 5. Provision 24 Realistic ServiceRequests/Tickets with Varied Routing, Statuses & Priorities
	prefix := strings.ToUpper(mnemonic[:min(3, len(mnemonic))])
	kinds := []string{"REQUEST", "TASK", "INCIDENT", "CHANGE"}
	statuses := []string{"OPEN", "IN_PROGRESS", "PENDING", "RESOLVED", "CLOSED"}
	priorities := []string{"P1", "P2", "P3", "P4"}
	severities := []string{"CRITICAL", "HIGH", "MEDIUM", "LOW"}

	var randomGroups, selfGroups []groupRecord
	for _, gr := range provisionedGroups {
		if strings.EqualFold(gr.Strategy, coremodel.GroupStrategyRandom) {
			randomGroups = append(randomGroups, gr)
		} else {
			selfGroups = append(selfGroups, gr)
		}
	}

	const numTickets = 24
	for i := 0; i < numTickets; i++ {
		reqNum := fmt.Sprintf("SR-%s-%04d", prefix, i+1)
		if gCode, gRaw := hc.get(t, "core", "sr/RequestNumber="+reqNum); gCode == http.StatusOK && extractIDFromJSON(gRaw) > 0 {
			continue
		}
		openDate := now.AddDate(0, 0, -(1 + rng.Intn(180)))
		status := statuses[i%len(statuses)]
		kind := kinds[i%len(kinds)]
		prio := priorities[i%len(priorities)]
		sev := severities[i%len(severities)]

		cp := catPairs[i%len(catPairs)]
		srPayload := map[string]any{
			"RequestNumber": reqNum,
			"OpeningDate":   openDate.Format(time.RFC3339),
			"Kind":          kind,
			"Status":        status,
			"Severity":      sev,
			"Priority":      prio,
			"Category":      map[string]any{"Id": cp.CatID},
			"SubCategory":   map[string]any{"Id": cp.SubCatID},
			"Title":         fmt.Sprintf("[%s] %s - Case #%02d", cp.CatName, cp.SubName, i+1),
			"Description":   fmt.Sprintf("Operational %s for %s / %s seeded for tenant %s.", strings.ToLower(kind), cp.CatName, cp.SubName, mnemonic),
		}
		if status == "RESOLVED" || status == "CLOSED" {
			closeDate := openDate.AddDate(0, 0, 1+rng.Intn(14))
			if closeDate.After(now) {
				closeDate = now
			}
			srPayload["ClosingDate"] = closeDate.Format(time.RFC3339)
		}

		switch i % 4 {
		case 0: // RANDOM group -> auto-assigned to a random active group member by srLifecycleHook
			gr := provisionedGroups[i%len(provisionedGroups)]
			if len(randomGroups) > 0 {
				gr = randomGroups[(i/4)%len(randomGroups)]
			}
			srPayload["AssignedGroup"] = map[string]any{"Id": gr.ID}
		case 1: // SELF_ASSIGN group -> queued for member self-assignment
			gr := provisionedGroups[i%len(provisionedGroups)]
			if len(selfGroups) > 0 {
				gr = selfGroups[(i/4)%len(selfGroups)]
			}
			srPayload["AssignedGroup"] = map[string]any{"Id": gr.ID}
		case 2: // Explicit group + active member user
			gr := provisionedGroups[i%len(provisionedGroups)]
			srPayload["AssignedGroup"] = map[string]any{"Id": gr.ID}
			srPayload["AssignedUser"] = map[string]any{"Id": gr.MemberIDs[i%len(gr.MemberIDs)]}
		case 3: // Direct user assignment (no group)
			srPayload["AssignedUser"] = map[string]any{"Id": bizUIDs[i%len(bizUIDs)]}
		}

		code, raw := hc.post(t, "core", "sr", srPayload)
		require.Contains(t, volWriteOKStatuses, code, "create ServiceRequest %s failed: %s", reqNum, string(raw))
	}
}

func volUserHasURAs(t *testing.T, hc *volHTTPClient, userIDPK uint64) bool {
	t.Helper()
	if userIDPK == 0 {
		return false
	}
	code, raw := hc.get(t, "core", fmt.Sprintf("ura/UserId=%d", userIDPK))
	return code == http.StatusOK && extractIDFromJSON(raw) > 0
}

// volCoreUserSpecs builds full-history concurrent-with-tenant.Since URA grants for
// <mnemonic> (tenant admin) and <mnemonic>s (tenant staff) so OLAP queries across
// the full tenant timeline work seamlessly.
func volCoreUserSpecs(mnemonic, rootScopeCode, allStates, allBranches, allFacilities string, tenantSince, now time.Time, staffRoles []string) []volUserSpec {
	futureTill := volDatePtr(now.Year()+2, 12, 31)
	adminGrants := []volRoleGrantSpec{
		{Role: "ADMIN", ScopeCode: rootScopeCode, ScopeMode: "ANY", States: allStates, Branches: allBranches, Facilities: allFacilities, Since: tenantSince, Till: futureTill},
		{Role: "MANAGER", ScopeCode: rootScopeCode, ScopeMode: "ANY", States: allStates, Branches: allBranches, Facilities: allFacilities, Since: tenantSince, Till: futureTill},
		{Role: "FINANCE_ANALYST", ScopeCode: rootScopeCode, ScopeMode: "ANY", States: allStates, Branches: allBranches, Facilities: allFacilities, Since: tenantSince, Till: futureTill},
	}
	staffGrants := make([]volRoleGrantSpec, 0, len(staffRoles))
	for _, r := range staffRoles {
		staffGrants = append(staffGrants, volRoleGrantSpec{
			Role: r, ScopeCode: rootScopeCode, ScopeMode: "ANY",
			States: allStates, Branches: allBranches, Facilities: allFacilities,
			Since: tenantSince, Till: futureTill,
		})
	}
	return []volUserSpec{
		{UserID: mnemonic, Password: volPasswordFor(mnemonic), Grants: adminGrants},
		{UserID: mnemonic + "s", Password: volPasswordFor(mnemonic + "s"), Grants: staffGrants},
	}
}

// volGenerateCohortUsers creates a deterministic cohort of `count` users per tenant
// with a rich mix of roles, regional/local ScopeGroups, ScopeModes (ANY/OPS/PARTY),
// and temporal windows (full-tenure, overlapping, contiguous, gapped, expired, recent).
func volGenerateCohortUsers(
	rng *rand.Rand,
	domicile, domain string,
	baseSeq int,
	tenantSince, now time.Time,
	scopes []volScopeNodeSpec,
	rolePool []string,
	count int,
) []volUserSpec {
	scopeModes := []string{"ANY", "OPS", "PARTY"}
	// Prefer non-global scopes with actual geo codes when available
	geoScopes := make([]volScopeNodeSpec, 0, len(scopes))
	for _, s := range scopes {
		if s.States != "" || s.Branches != "" || s.Facilities != "" {
			geoScopes = append(geoScopes, s)
		}
	}
	if len(geoScopes) == 0 {
		geoScopes = scopes
	}

	pickCSVSubset := func(csv string, idx int) string {
		if csv == "" {
			return ""
		}
		parts := strings.Split(csv, ",")
		if len(parts) <= 2 {
			return csv
		}
		a := strings.TrimSpace(parts[idx%len(parts)])
		b := strings.TrimSpace(parts[(idx+1)%len(parts)])
		if a == b {
			return a
		}
		return a + "," + b
	}

	spanYears := int(now.Sub(tenantSince).Hours() / (24 * 365))
	if spanYears < 4 {
		spanYears = 4
	}
	futureTill := volDatePtr(now.Year()+2, 12, 31)
	users := make([]volUserSpec, 0, count)

	for i := 0; i < count; i++ {
		sc1 := geoScopes[i%len(geoScopes)]
		sc2 := geoScopes[(i+1)%len(geoScopes)]
		r1 := rolePool[i%len(rolePool)]
		r2 := rolePool[(i+2)%len(rolePool)]
		mode1 := scopeModes[i%len(scopeModes)]
		mode2 := scopeModes[(i+1)%len(scopeModes)]

		var grants []volRoleGrantSpec
		var uSince *time.Time
		switch i % 6 {
		case 0: // Full-tenure active across a regional scope
			grants = []volRoleGrantSpec{
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: "ANY", States: sc1.States, Branches: sc1.Branches, Facilities: sc1.Facilities, Since: tenantSince, Till: futureTill},
			}
		case 1: // Overlapping multi-role across two scopes and modes
			s1 := tenantSince.AddDate(1+(i%3), 0, 0)
			t1 := now.AddDate(-1, 0, 0)
			s2 := now.AddDate(-3, 0, 0)
			grants = []volRoleGrantSpec{
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: mode1, States: sc1.States, Branches: sc1.Branches, Facilities: sc1.Facilities, Since: s1, Till: &t1},
				{Role: r2, ScopeCode: sc2.Code, ScopeMode: mode2, States: sc2.States, Branches: sc2.Branches, Facilities: sc2.Facilities, Since: s2, Till: futureTill},
			}
		case 2: // Contiguous back-to-back stitched tenures
			mid := tenantSince.AddDate(spanYears/2, 0, 0)
			midEnd := mid.AddDate(0, 0, -1)
			grants = []volRoleGrantSpec{
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: mode1, States: sc1.States, Branches: sc1.Branches, Facilities: sc1.Facilities, Since: tenantSince.AddDate(1, 0, 0), Till: &midEnd},
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: mode1, States: sc1.States, Branches: sc1.Branches, Facilities: sc1.Facilities, Since: mid, Till: futureTill},
			}
		case 3: // Gapped historical + current tenure
			s1 := tenantSince.AddDate(1, 0, 0)
			t1 := tenantSince.AddDate(spanYears/2-1, 0, 0)
			s2 := now.AddDate(-2, 0, 0)
			grants = []volRoleGrantSpec{
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: mode1, States: pickCSVSubset(sc1.States, i), Branches: pickCSVSubset(sc1.Branches, i), Facilities: pickCSVSubset(sc1.Facilities, i), Since: s1, Till: &t1},
				{Role: r2, ScopeCode: sc2.Code, ScopeMode: mode2, States: pickCSVSubset(sc2.States, i+1), Branches: pickCSVSubset(sc2.Branches, i+1), Facilities: pickCSVSubset(sc2.Facilities, i+1), Since: s2, Till: futureTill},
			}
		case 4: // Expired role grants (historical analyst/manager who moved out of role)
			s1 := tenantSince.AddDate(2, 0, 0)
			t1 := now.AddDate(-1-(i%2), -3, 0)
			grants = []volRoleGrantSpec{
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: mode1, States: sc1.States, Branches: sc1.Branches, Facilities: sc1.Facilities, Since: s1, Till: &t1},
			}
		case 5: // Recent hire scoped to a local state/branch/facility subset
			s1 := now.AddDate(-1, -(i % 6), 0)
			uSince = &s1
			grants = []volRoleGrantSpec{
				{Role: r1, ScopeCode: sc1.Code, ScopeMode: mode1, States: pickCSVSubset(sc1.States, i), Branches: pickCSVSubset(sc1.Branches, i), Facilities: pickCSVSubset(sc1.Facilities, i), Since: s1, Till: futureTill},
			}
		}

		u := volBuildPersonaUser(rng, domicile, domain, baseSeq+i, grants)
		u.Since = uSince
		users = append(users, u)
	}
	return users
}

// volVerifyNegativeAuthUsers provisions (without ever extending/refreshing) two
// negative-test users per tenant — one with an expired User record (<mnemonic>expu)
// and one with an expired UserPassword record (<mnemonic>expp) — and asserts the
// exact authentication failure contracts (401 vs 403 PASSWORD_EXPIRED).
func volVerifyNegativeAuthUsers(t *testing.T, baseURL, mnemonic, domicile, domain string, tenantSince time.Time) {
	t.Helper()
	sysCtx := core.GetSysContext()
	coreMod, cerr := modules.GetModule("core")
	require.Nil(t, cerr)
	tCtx, cerr := modules.InitializeContextForTenant(core.WithUserId(sysCtx, core.GetSysUserId()), mnemonic, time.Now().UTC())
	require.Nil(t, cerr)
	tCtx = core.WithUserId(tCtx, core.GetSysUserId())

	today := core.ToDate(time.Now().UTC())
	yesterday := today.AddDate(0, 0, -1)
	futureTill := today.AddDate(2, 0, 0)

	// 1. Expired User (<mnemonic>expu) with active password — NEVER extend user.Till
	expUserID := mnemonic + "expu"
	expUserPwd := volPasswordFor(expUserID)
	if volFindUser(tCtx, coreMod, expUserID) == nil {
		payload := map[string]any{
			"UserId":       expUserID,
			"FirstName":    "Expired",
			"LastName":     "User",
			"Sex":          "M",
			"Email":        fmt.Sprintf("%s@%s", expUserID, domain),
			"PrimaryPhone": "+1-555-010-0001",
			"Since":        tenantSince.Format(time.RFC3339),
			"Till":         yesterday.Format(time.RFC3339),
			"Passwords": []map[string]any{
				{
					"PasswordHash": common.HashWithSHA256(expUserPwd),
					"Since":        today.Format(time.RFC3339),
				},
			},
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		resp := coreMod.Execute(tCtx, &modules.Request{Path: "/u", Method: http.MethodPost, Body: body})
		require.NotNil(t, resp)
		require.Nil(t, resp.Error, "create expired user %s failed", expUserID)
	}

	// 2. Active User with Expired Password (<mnemonic>expp) — NEVER extend password.Till
	expPwdUserID := mnemonic + "expp"
	expPwd := volPasswordFor(expPwdUserID)
	if volFindUser(tCtx, coreMod, expPwdUserID) == nil {
		pwdSince := today.AddDate(0, 0, -120)
		pwdTill := today.AddDate(0, 0, -30)
		payload := map[string]any{
			"UserId":       expPwdUserID,
			"FirstName":    "Expired",
			"LastName":     "Password",
			"Sex":          "F",
			"Email":        fmt.Sprintf("%s@%s", expPwdUserID, domain),
			"PrimaryPhone": "+1-555-010-0002",
			"Since":        tenantSince.Format(time.RFC3339),
			"Till":         futureTill.Format(time.RFC3339),
			"Passwords": []map[string]any{
				{
					"PasswordHash": common.HashWithSHA256(expPwd),
					"Since":        pwdSince.Format(time.RFC3339),
					"Till":         pwdTill.Format(time.RFC3339),
				},
			},
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		resp := coreMod.Execute(tCtx, &modules.Request{Path: "/u", Method: http.MethodPost, Body: body})
		require.NotNil(t, resp)
		require.Nil(t, resp.Error, "create expired-password user %s failed", expPwdUserID)
	}

	negClient := newVolHTTPClient(t, baseURL, mnemonic)

	// Expired user must be rejected with 401 Unauthorized
	code, raw := negClient.loginRaw(t, expUserID, expUserPwd)
	assert.Equal(t, http.StatusUnauthorized, code, "expected 401 for expired user %s/%s, got %d: %s", mnemonic, expUserID, code, string(raw))

	// Active user with expired password + correct password must return 403 PASSWORD_EXPIRED
	code, raw = negClient.loginRaw(t, expPwdUserID, expPwd)
	assert.Equal(t, http.StatusForbidden, code, "expected 403 PASSWORD_EXPIRED for %s/%s, got %d: %s", mnemonic, expPwdUserID, code, string(raw))
	var errBody map[string]any
	if err := json.Unmarshal(raw, &errBody); err == nil {
		assert.Equal(t, "PASSWORD_EXPIRED", errBody["code"], "expected PASSWORD_EXPIRED code for %s/%s", mnemonic, expPwdUserID)
	}

	// Active user with expired password + WRONG password must return 401 (no expiry leak)
	code, raw = negClient.loginRaw(t, expPwdUserID, "wrongpassword123")
	assert.Equal(t, http.StatusUnauthorized, code, "expected 401 for wrong password on expired-pwd user %s/%s, got %d: %s", mnemonic, expPwdUserID, code, string(raw))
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
// TEST 1: HCPayer (Tenant: ayush [local] & kural [oidc], Since: 15 years ago, India Domicile)
// -----------------------------------------------------------------------------

func TestVolumes_HCPayer(t *testing.T) {
	runHCPayerVolumeSuite(t, "ayush", "Ayush Health Insurance India Ltd", "AyushHealth", "ayushhealth.in", 20261127, core.AUTH_MODE_LOCAL, nil)
}

func TestVolumes_HCPayer_Kural_OIDC(t *testing.T) {
	oidcCfg := &core.OIDCConfig{
		IssuerURL:         "http://localhost:8085/default",
		InternalIssuerURL: "http://oidc-mock:8080/default",
		ClientID:          "valluvapp-kural",
		UserIDClaim:       "sub",
		Label:             "Sign in with Mock OIDC",
	}
	runHCPayerVolumeSuite(t, "kural", "Kural Health Assurance Ltd", "Kural Health", "kuralhealth.in", 20261130, core.AUTH_MODE_OIDC, oidcCfg)
}

func runHCPayerVolumeSuite(t *testing.T, mnemonic, tenantName, brandName, domain string, seed int64, authMode string, oidcCfg *core.OIDCConfig) {
	const (
		domicile = "IN"
		numRoots = 1000 // 1,000 subscribers -> ~10,000+ dependents, enrollments, bills, claims
	)
	now := time.Now().UTC()
	tenantSince := now.AddDate(-15, 0, 0)
	runTag := fmt.Sprintf("%04d", now.Unix()%10000)
	rng := rand.New(rand.NewSource(seed))
	isOIDC := authMode == core.AUTH_MODE_OIDC
	polPrefix := strings.ToUpper(mnemonic[:min(3, len(mnemonic))])

	// 1. Ensure Tenant, Admin (<mnemonic>) & Staff (<mnemonic>s)
	volEnsureTenantAndCoreUsersWithAuth(t, rng, mnemonic, tenantName, brandName, domicile, "hcpayer", tenantSince, authMode, oidcCfg)
	baseURL, stopServer := startVolTestServer(t)
	defer stopServer()
	adminURL, stopAdmin := startVolAdminTestServer(t)
	defer stopAdmin()

	// Admin plane: <mnemonic> logs in via local password only; <mnemonic>s is rejected (403)
	adminHC := newVolAdminHTTPClient(t, adminURL, mnemonic)
	nonAdminCode, _ := adminHC.loginRaw(t, mnemonic+"s", volPasswordFor(mnemonic+"s"))
	assert.Equal(t, http.StatusForbidden, nonAdminCode, "expected 403 for non-admin %ss on admin plane", mnemonic)
	adminHC.login(t, mnemonic, volPasswordFor(mnemonic))

	// Business plane: <mnemonic> is rejected (403); <mnemonic>s logs in via local or OIDC
	hc := newVolHTTPClient(t, baseURL, mnemonic)
	adminOnAppCode, _ := hc.loginRaw(t, mnemonic, volPasswordFor(mnemonic))
	assert.Equal(t, http.StatusForbidden, adminOnAppCode, "expected 403 for tenant admin %s on business plane", mnemonic)
	if isOIDC {
		cfgResp, err := hc.client.Get(fmt.Sprintf("%s/api/%s/auth/config", baseURL, mnemonic))
		require.NoError(t, err)
		cfgRaw, _ := io.ReadAll(cfgResp.Body)
		cfgResp.Body.Close()
		require.Equal(t, http.StatusOK, cfgResp.StatusCode, "GET auth/config failed: %s", string(cfgRaw))
		var cfgBody map[string]any
		require.NoError(t, json.Unmarshal(cfgRaw, &cfgBody))
		assert.Equal(t, "oidc", cfgBody["authMode"])

		blockedCode, _ := hc.loginRaw(t, mnemonic+"s", volPasswordFor(mnemonic+"s"))
		assert.Equal(t, http.StatusForbidden, blockedCode, "expected 403 for local /creds on pure oidc tenant %s", mnemonic)

		hc.loginOIDC(t, mnemonic+"s")
	} else {
		hc.login(t, mnemonic+"s", volPasswordFor(mnemonic+"s"))
	}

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

	coreUsers := volCoreUserSpecs(mnemonic, "INDIA", "TN,KA,KL,AP,DL,UP,HR,PB,MH,GJ,RJ,WB,OR", "", "", tenantSince, now, []string{"MANAGER", "FINANCE_ANALYST", "CS_MANAGER"})
	cohortUsers := volGenerateCohortUsers(rng, domicile, domain, 100, tenantSince, now, scopes, []string{"MANAGER", "FINANCE_ANALYST", "CS_MANAGER", "CLAIMS_ADJUDICATOR", "AUDITOR"}, 24)
	allUsers := append(coreUsers, execUser, multiUser, stitchUser, histUser, dualModeUser, localUser)
	allUsers = append(allUsers, cohortUsers...)

	userIDs := volProvisionScopesAndUsers(t, adminHC, scopes, allUsers, tenantSince)
	volProvisionOpsData(t, adminHC, hc, rng, mnemonic, tenantSince, now, allUsers, userIDs,
		[]volUserGroupSpec{
			{Code: "CLAIMS_ADJ", Name: "Claims Adjudication Desk", Description: "Reviews medical claims, pre-authorizations, and denial appeals.", Strategy: coremodel.GroupStrategyRandom},
			{Code: "BILLING_OPS", Name: "Premium & Billing Operations", Description: "Handles premium invoices, payment reconciliation, and broker commissions.", Strategy: coremodel.GroupStrategySelfAssign},
			{Code: "MEMBER_CARE", Name: "Member Enrollment & Support", Description: "Manages subscriber onboarding, dependent updates, and policy renewals.", Strategy: coremodel.GroupStrategyRandom},
			{Code: "FRAUD_SIU", Name: "Special Investigations Unit", Description: "Audits anomalous claim spikes, duplicate filings, and provider compliance.", Strategy: coremodel.GroupStrategySelfAssign},
		},
		[]volCategorySpec{
			{Code: "CLAIMS", Name: "Claims & Adjudication", Description: "Medical claim processing and appeals", SubCategories: []volSubCatSpec{
				{Code: "PREAUTH", Name: "Pre-Authorization", Description: "Cashless hospitalization pre-auth review"},
				{Code: "REIMBURSEMENT", Name: "Claim Reimbursement", Description: "Post-discharge reimbursement adjudication"},
				{Code: "DENIAL_APPEAL", Name: "Denial Appeal", Description: "Escalated review of denied claims"},
			}},
			{Code: "BILLING", Name: "Premium & Billing", Description: "Subscriber billing and broker payouts", SubCategories: []volSubCatSpec{
				{Code: "INVOICE_DISPUTE", Name: "Invoice Dispute", Description: "Installment or tax calculation discrepancy"},
				{Code: "COMMISSION_PAYOUT", Name: "Commission Payout", Description: "Broker commission reconciliation"},
			}},
			{Code: "ENROLLMENT", Name: "Enrollment & Member Services", Description: "Policy and member lifecycle requests", SubCategories: []volSubCatSpec{
				{Code: "DEPENDENT_ADD", Name: "Dependent Addition", Description: "Add spouse, child, or parent to policy"},
				{Code: "POLICY_RENEWAL", Name: "Policy Renewal", Description: "Annual policy renewal and tier upgrade"},
			}},
		},
	)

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
		policyNum := fmt.Sprintf("%s-POL-%02d", polPrefix, p+1)
		if gCode, gRaw := hc.get(t, "hcpayer", "p/PolicyNumber="+policyNum); gCode == http.StatusOK {
			if existingID := extractIDFromJSON(gRaw); existingID > 0 {
				policyIDs = append(policyIDs, existingID)
				continue
			}
		}
		code, raw := hc.post(t, "hcpayer", "p", map[string]any{
			"PolicyNumber":      policyNum,
			"PolicyGroupNo":     fmt.Sprintf("GRP-%s-%02d", polPrefix, p+1),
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

	// 6. Verify Spatio-Temporal OLAP Entitlements (Business Staff + Concurrent Multi-Role User)
	code, raw := hc.execOLAPTool(t, "claims_analysis", map[string]any{"group_by": []string{"status"}}, "2024", "INDIA", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %ss INDIA 2024: %s", mnemonic, string(raw))

	multiClient := newVolHTTPClient(t, baseURL, mnemonic)
	if isOIDC {
		multiClient.loginOIDC(t, multiUser.UserID)
	} else {
		multiClient.login(t, multiUser.UserID, multiUser.Password)
	}

	code, raw = multiClient.execOLAPTool(t, "claims_analysis", map[string]any{"group_by": []string{"status"}}, "Q2 2023", "NORTH", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %s NORTH Q2 2023: %s", multiUser.UserID, string(raw))

	code, _ = multiClient.execOLAPTool(t, "claims_analysis", map[string]any{"group_by": []string{"status"}}, "H2 2025", "NORTH", "MANAGER")
	assert.Equal(t, http.StatusForbidden, code, "expected 403 Forbidden for %s NORTH H2 2025", multiUser.UserID)

	// 7. Negative Auth Tests (Expired User & Expired Password for local; Expired User SSO rejection for oidc)
	if isOIDC {
		sysCtx := core.GetSysContext()
		tCtx, cerr := modules.InitializeContextForTenant(core.WithIdentity(sysCtx, mnemonic, core.GetSysUserId(), "en_US"), mnemonic, time.Now().UTC())
		require.Nil(t, cerr)
		coreMod, _ := modules.GetModule("core")
		expUserID := mnemonic + "expu"
		if volFindUser(tCtx, coreMod, expUserID) == nil {
			today := core.ToDate(time.Now().UTC())
			body, _ := json.Marshal(map[string]any{
				"UserId": expUserID, "FirstName": "Expired", "LastName": "SSOUser", "Sex": "M",
				"Email": fmt.Sprintf("%s@%s", expUserID, domain), "PrimaryPhone": "+1-555-010-0009",
				"Since": tenantSince.Format(time.RFC3339), "Till": today.AddDate(0, 0, -1).Format(time.RFC3339),
			})
			resp := coreMod.Execute(tCtx, &modules.Request{Path: "/u", Method: http.MethodPost, Body: body})
			require.NotNil(t, resp)
			require.Nil(t, resp.Error)
		}
		_, ssoErr := modules.ResolveSSOUser(tCtx, mnemonic, expUserID, "")
		assert.NotNil(t, ssoErr, "expected ResolveSSOUser to reject expired user %s/%s", mnemonic, expUserID)
	} else {
		volVerifyNegativeAuthUsers(t, baseURL, mnemonic, domicile, domain, tenantSince)
	}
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
	adminURL, stopAdmin := startVolAdminTestServer(t)
	defer stopAdmin()
	adminHC := newVolAdminHTTPClient(t, adminURL, mnemonic)
	adminHC.login(t, mnemonic, volPasswordFor(mnemonic))
	hc := newVolHTTPClient(t, baseURL, mnemonic)
	hc.login(t, mnemonic+"s", volPasswordFor(mnemonic+"s"))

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

	coreUsers := volCoreUserSpecs(mnemonic, "INDIA", "TN,KA,KL,AP,MH,GJ,DL,WB", "CHN01,BLR01,KOC01,VIZ01,MUM01,AMD01,DEL01,KOL01", "", tenantSince, now, []string{"MANAGER", "FINANCE_ANALYST", "CS_MANAGER"})
	cohortUsers := volGenerateCohortUsers(rng, domicile, domain, 200, tenantSince, now, scopes, []string{"MANAGER", "FINANCE_ANALYST", "CS_MANAGER", "BRANCH_OFFICER", "AUDITOR"}, 24)
	allUsers := append(coreUsers, execUser, multiUser, stitchUser, histUser, dualModeUser, localUser)
	allUsers = append(allUsers, cohortUsers...)

	userIDs := volProvisionScopesAndUsers(t, adminHC, scopes, allUsers, tenantSince)
	volProvisionOpsData(t, adminHC, hc, rng, mnemonic, tenantSince, now, allUsers, userIDs,
		[]volUserGroupSpec{
			{Code: "RETAIL_OPS", Name: "Retail Banking Operations", Description: "Handles savings, checking, and term deposit servicing requests.", Strategy: coremodel.GroupStrategyRandom},
			{Code: "BRANCH_DESK", Name: "Branch Service Desk", Description: "Front-office branch escalations, nominee changes, and account reactivations.", Strategy: coremodel.GroupStrategySelfAssign},
			{Code: "KYC_COMPLIANCE", Name: "KYC & AML Compliance", Description: "Verifies customer identity updates, PAN/KYC renewals, and AML alerts.", Strategy: coremodel.GroupStrategyRandom},
			{Code: "TREASURY_OPS", Name: "Payments & Treasury Ops", Description: "Investigates wire delays, fee disputes, and term deposit pre-closures.", Strategy: coremodel.GroupStrategySelfAssign},
		},
		[]volCategorySpec{
			{Code: "ACCOUNTS", Name: "Deposits & Accounts", Description: "Account lifecycle and maintenance", SubCategories: []volSubCatSpec{
				{Code: "ACCT_OPENING", Name: "Account Opening", Description: "New retail or business account onboarding"},
				{Code: "DORMANT_REACTIVATION", Name: "Dormant Reactivation", Description: "Reactivating dormant deposit accounts"},
			}},
			{Code: "KYC_COMP", Name: "KYC & Compliance", Description: "Regulatory KYC and AML operations", SubCategories: []volSubCatSpec{
				{Code: "KYC_UPDATE", Name: "KYC Refresh", Description: "Periodic customer identity verification"},
				{Code: "AML_REVIEW", Name: "AML Alert Review", Description: "Compliance review of flagged transactions"},
			}},
			{Code: "PAYMENTS", Name: "Payments & Transfers", Description: "Funds transfer and fee resolution", SubCategories: []volSubCatSpec{
				{Code: "WIRE_DELAY", Name: "Transfer Delay", Description: "Delayed NEFT/RTGS/wire settlement"},
				{Code: "FEE_DISPUTE", Name: "Fee Dispute", Description: "Reversal request for maintenance or penalty fees"},
			}},
		},
	)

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

	// 6. Verify OLAP Entitlements (Business Staff + Concurrent Multi-Role User)
	code, raw := hc.execOLAPTool(t, "accounts_analysis", map[string]any{"group_by": []string{"status"}}, "2024", "INDIA", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %ss INDIA 2024: %s", mnemonic, string(raw))

	multiClient := newVolHTTPClient(t, baseURL, mnemonic)
	multiClient.login(t, multiUser.UserID, multiUser.Password)

	code, raw = multiClient.execOLAPTool(t, "accounts_analysis", map[string]any{"group_by": []string{"status"}}, "2024", "WEST", "FINANCE_ANALYST")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %s WEST 2024: %s", multiUser.UserID, string(raw))

	code, _ = multiClient.execOLAPTool(t, "accounts_analysis", map[string]any{"group_by": []string{"status"}, "states": "DL"}, "2024", "NORTH", "")
	assert.Equal(t, http.StatusForbidden, code, "expected 403 Forbidden for %s NORTH/DL 2024", multiUser.UserID)

	// 7. Negative Auth Tests (Expired User & Expired Password)
	volVerifyNegativeAuthUsers(t, baseURL, mnemonic, domicile, domain, tenantSince)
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
	adminURL, stopAdmin := startVolAdminTestServer(t)
	defer stopAdmin()
	adminHC := newVolAdminHTTPClient(t, adminURL, mnemonic)
	adminHC.login(t, mnemonic, volPasswordFor(mnemonic))
	hc := newVolHTTPClient(t, baseURL, mnemonic)
	hc.login(t, mnemonic+"s", volPasswordFor(mnemonic+"s"))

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

	coreUsers := volCoreUserSpecs(mnemonic, "US", "NY,NJ,PA,CA,WA,TX,FL", "", "FAC-NY1,FAC-NJ1,FAC-CA1,FAC-TX1,FAC-FL1", tenantSince, now, []string{"MANAGER", "FINANCE_ANALYST", "WARD_SUPERVISOR"})
	cohortUsers := volGenerateCohortUsers(rng, domicile, domain, 300, tenantSince, now, scopes, []string{"MANAGER", "FINANCE_ANALYST", "WARD_SUPERVISOR", "CLINICAL_LEAD", "AUDITOR"}, 24)
	allUsers := append(coreUsers, execUser, multiUser, stitchUser, histUser, dualModeUser, localUser)
	allUsers = append(allUsers, cohortUsers...)

	userIDs := volProvisionScopesAndUsers(t, adminHC, scopes, allUsers, tenantSince)
	volProvisionOpsData(t, adminHC, hc, rng, mnemonic, tenantSince, now, allUsers, userIDs,
		[]volUserGroupSpec{
			{Code: "PATIENT_ACCESS", Name: "Patient Access & Scheduling", Description: "Coordinates patient registration, referrals, and OPD/telehealth scheduling.", Strategy: coremodel.GroupStrategyRandom},
			{Code: "REV_CYCLE", Name: "Revenue Cycle & Billing", Description: "Manages encounter charge audits, payer denials, and patient statements.", Strategy: coremodel.GroupStrategySelfAssign},
			{Code: "CLINICAL_OPS", Name: "Clinical Operations Desk", Description: "Handles clinical escalations, lab follow-ups, and care coordination.", Strategy: coremodel.GroupStrategyRandom},
			{Code: "HIM_RECORDS", Name: "Health Information Management", Description: "Processes medical record releases, coding reviews, and chart corrections.", Strategy: coremodel.GroupStrategySelfAssign},
		},
		[]volCategorySpec{
			{Code: "CLINICAL", Name: "Clinical Operations", Description: "Care delivery and clinical coordination", SubCategories: []volSubCatSpec{
				{Code: "REFERRAL", Name: "Specialist Referral", Description: "Inter-department specialist referral routing"},
				{Code: "LAB_FOLLOWUP", Name: "Diagnostic Follow-up", Description: "Critical diagnostic result follow-up"},
			}},
			{Code: "REVCYCLE", Name: "Revenue Cycle & Billing", Description: "Encounter billing and payer reconciliation", SubCategories: []volSubCatSpec{
				{Code: "CHARGE_AUDIT", Name: "Charge Audit", Description: "Encounter charge accuracy and coding review"},
				{Code: "INSURER_DENIAL", Name: "Payer Denial Follow-up", Description: "Insurer payable denial appeal"},
			}},
			{Code: "ACCESS", Name: "Patient Access", Description: "Registration, scheduling, and records", SubCategories: []volSubCatSpec{
				{Code: "SCHEDULING", Name: "Appointment Scheduling", Description: "OPD/daycare/telehealth slot coordination"},
				{Code: "RECORDS_REQ", Name: "Medical Records Request", Description: "Patient or external provider chart release"},
			}},
		},
	)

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

	// 6. Verify OLAP Entitlements (Business Staff + Concurrent Multi-Role User)
	code, raw := hc.execOLAPTool(t, "clinical_revenue_analysis", map[string]any{"group_by": []string{"facility_code"}}, "2024", "US", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %ss US 2024: %s", mnemonic, string(raw))

	multiClient := newVolHTTPClient(t, baseURL, mnemonic)
	multiClient.login(t, multiUser.UserID, multiUser.Password)

	code, raw = multiClient.execOLAPTool(t, "clinical_revenue_analysis", map[string]any{"group_by": []string{"facility_code"}}, "2024", "MIDATLANTIC", "MANAGER")
	assert.Equal(t, http.StatusOK, code, "expected 200 OK for %s MIDATLANTIC 2024: %s", multiUser.UserID, string(raw))

	code, _ = multiClient.execOLAPTool(t, "clinical_revenue_analysis", map[string]any{"group_by": []string{"facility_code"}, "states": "TX"}, "2024", "SOUTH", "")
	assert.Equal(t, http.StatusForbidden, code, "expected 403 Forbidden for %s SOUTH/TX 2024", multiUser.UserID)

	// 7. Negative Auth Tests (Expired User & Expired Password)
	volVerifyNegativeAuthUsers(t, baseURL, mnemonic, domicile, domain, tenantSince)
}
