package vapp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/agentmodel"
	"valluvapp/dmodels/coremodel"
	"valluvapp/dmodels/finrbankmodel"
	"valluvapp/dmodels/hcpayermodel"
	"valluvapp/dmodels/hcprovidermodel"
	"valluvapp/persistence"
	"valluvapp/thesvcs"

	_ "valluvapp/modules/agent"
	_ "valluvapp/modules/core"
	_ "valluvapp/modules/finrbank"
	_ "valluvapp/modules/hcpayer"
	_ "valluvapp/modules/hcprovider"
)

var (
	baseURL         = getEnv("SERVICES_BASE_URL", "http://localhost:8292")
	testTenantID    = getEnv("TEST_TENANT_ID", "nalam")
	testUserID      = getEnv("TEST_USERID", "chrlopezoB")
	testPassword, _ = strconv.Unquote(`"` + getEnv("TEST_PASSWORD", "chrlopezoB"+"pwd") + `"`)
)

func init() {
	gofakeit.Seed(0)
}

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

// ── HTTP API Test Harness ───────────────────────────────────────────────

type apiResult struct {
	Status int
	Data   json.RawMessage
	Error  string
}

func setupTestServer(t *testing.T) (*httptest.Server, *http.Client, *http.Cookie, core.TenantConfig) {
	t.Helper()

	// Check whether database is reachable before attempting live server setup
	dbCtx, err := persistence.GetDatabase(context.Background())
	if err != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.DB.Ping() != nil {
		t.Skip("Skipping live API integration test: database connection not available")
		return nil, nil, nil, core.TenantConfig{}
	}

	systemConfig := core.GetSysContext().GetConfig()
	gin.SetMode(gin.TestMode)

	ginCfg := common.GinConfig{
		Port:          "8292",
		Mode:          gin.TestMode,
		Recover:       true,
		DefaultLocale: "en-US",
	}

	_, engine, _ := thesvcs.CreateEngine(core.GetSysContext(), ginCfg, systemConfig)
	require.NotNil(t, engine)

	server := httptest.NewServer(engine)
	client := server.Client()

	authPayload := map[string]string{
		"mnemonic": testTenantID,
		"userId":   testUserID,
		"password": testPassword,
	}
	body, marshalErr := json.Marshal(authPayload)
	require.NoError(t, marshalErr)

	loginURL := fmt.Sprintf("%s/api/%s/creds", server.URL, testTenantID)
	resp, postErr := client.Post(loginURL, "application/json", bytes.NewBuffer(body))
	if postErr != nil || resp.StatusCode != http.StatusOK {
		server.Close()
		t.Skipf("Skipping test: credentials authentication failed (status: %v, err: %v)", resp.StatusCode, postErr)
		return nil, nil, nil, systemConfig
	}
	defer resp.Body.Close()

	var authCookie *http.Cookie
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "auth_token" {
			authCookie = cookie
			break
		}
	}
	require.NotNil(t, authCookie, "auth_token cookie missing from authentication response")

	return server, client, authCookie, systemConfig
}

func callAPI(t *testing.T, client *http.Client, baseURL, method, path string, authCookie *http.Cookie, payload any) apiResult {
	t.Helper()

	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		require.NoError(t, err, "failed to marshal request body")
		bodyReader = bytes.NewBuffer(b)
	}

	targetURL := fmt.Sprintf("%s/api/%s/%s", baseURL, testTenantID, strings.TrimPrefix(path, "/"))
	req, err := http.NewRequest(method, targetURL, bodyReader)
	require.NoError(t, err)

	if method != http.MethodGet && bodyReader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authCookie != nil {
		req.AddCookie(authCookie)
	}

	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var envelope struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
		Error  string          `json:"error"`
	}
	if len(respBody) > 0 && respBody[0] == '{' {
		_ = json.Unmarshal(respBody, &envelope)
	}

	data := envelope.Data
	if len(data) == 0 {
		data = respBody
	}

	return apiResult{Status: resp.StatusCode, Data: data, Error: envelope.Error}
}

func extract[T any](message json.RawMessage) ([]T, error) {
	var slice []T
	if err := json.Unmarshal(message, &slice); err == nil {
		return slice, nil
	}

	var paged struct {
		Records []T `json:"records"`
	}
	if err := json.Unmarshal(message, &paged); err == nil && paged.Records != nil {
		return paged.Records, nil
	}

	var single T
	if err := json.Unmarshal(message, &single); err != nil {
		return nil, err
	}

	return []T{single}, nil
}

func extractEntityID(data json.RawMessage) uint64 {
	var m map[string]any
	var l []any
	var err error

	if err = json.Unmarshal(data, &m); err != nil {
		if err = json.Unmarshal(data, &l); err != nil || len(l) == 0 {
			return 0
		}
		if first, ok := l[0].(map[string]any); ok {
			m = first
		} else {
			return 0
		}
	}

	for _, key := range []string{"id", "ID", "Id"} {
		if idVal, ok := m[key]; ok {
			switch v := idVal.(type) {
			case float64:
				return uint64(v)
			case string:
				if u, err := strconv.ParseUint(v, 10, 64); err == nil {
					return u
				}
			}
		}
	}

	return 0
}

func getOrCreateTenant(t *testing.T, client *http.Client, baseURL string, authCookie *http.Cookie) coremodel.Tenant {
	t.Helper()
	res := callAPI(t, client, baseURL, http.MethodGet, "s/core/t/Mnemonic="+testTenantID, authCookie, nil)
	if res.Status == http.StatusOK {
		v, err := extract[coremodel.Tenant](res.Data)
		if err == nil && len(v) > 0 {
			return v[0]
		}
	}

	tenant, _ := fakeTenant()
	tenant.Mnemonic = testTenantID
	createRes := callAPI(t, client, baseURL, http.MethodPost, "s/core/t", authCookie, tenant)
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, createRes.Status)
	tenant.Id = extractEntityID(createRes.Data)
	return *tenant
}

// ── Realistic Date Generators ───────────────────────────────────────────

func realisticBirthDate(minAge, maxAge int) time.Time {
	yearsAgo := gofakeit.Number(minAge, maxAge)
	daysAgo := gofakeit.Number(0, 364)
	return time.Now().AddDate(-yearsAgo, 0, -daysAgo).UTC().Truncate(24 * time.Hour)
}

func realisticPastEffectiveSince() time.Time {
	daysAgo := gofakeit.Number(90, 365*3) // 3 months to 3 years ago
	return time.Now().AddDate(0, 0, -daysAgo).UTC().Truncate(time.Second)
}

func realisticFutureEffectiveTill() time.Time {
	daysAhead := gofakeit.Number(365, 365*3) // 1 to 3 years in the future
	return time.Now().AddDate(0, 0, daysAhead).UTC().Truncate(time.Second)
}

func realisticRecentServiceDate() time.Time {
	daysAgo := gofakeit.Number(1, 90) // within the last 90 days
	return time.Now().AddDate(0, 0, -daysAgo).UTC().Truncate(time.Minute)
}

// ── Domain Model Mock Data Generators ───────────────────────────────────

// Core
func fakeTenant() (*coremodel.Tenant, *coremodel.User) {
	since := realisticPastEffectiveSince()
	till := realisticFutureEffectiveTill()
	tenant, _ := dmodelcore.New("sys", func(t *coremodel.Tenant) core.Err {
		t.Mnemonic = strings.ToLower(gofakeit.LetterN(6))
		t.Name = fmt.Sprintf("%s Healthcare Inc.", gofakeit.Company())
		t.BrandName = gofakeit.BuzzWord()
		t.Since = since
		t.Till = &till
		t.Meta = map[string]any{
			"region":     gofakeit.State(),
			"created_by": gofakeit.Username(),
		}
		t.Config = map[string]any{
			"timezone": gofakeit.TimeZone(),
			"locale":   "en-US",
			"active":   true,
		}
		return nil
	})

	user, _ := dmodelcore.New("sys", func(u *coremodel.User) core.Err {
		u.Tenant = tenant
		u.UserId = strings.ToLower(gofakeit.Username())
		u.FirstName = gofakeit.FirstName()
		u.LastName = gofakeit.LastName()
		u.Email = gofakeit.Email()
		u.PrimaryPhone = gofakeit.Phone()
		u.Since = since
		u.Till = &till
		return nil
	})

	return tenant, user
}

// HCPayer
func fakePolicy() *hcpayermodel.Policy {
	since := realisticPastEffectiveSince()
	till := realisticFutureEffectiveTill()
	p, _ := dmodelcore.New("sys", func(p *hcpayermodel.Policy) core.Err {
		p.PolicyNumber = fmt.Sprintf("POL-%s", gofakeit.Numerify("#####-##"))
		p.PolicyGroupNo = fmt.Sprintf("GRP-%s", gofakeit.Numerify("######"))
		p.PlanName = fmt.Sprintf("%s Comprehensive Care Plan", gofakeit.Company())
		p.MaxDeductible = float64(gofakeit.Number(500, 5000))
		p.Coinsurance = float64(gofakeit.Number(10, 30))
		p.Since = since
		p.Till = &till
		return nil
	})
	return p
}

func fakeSubscriber() *hcpayermodel.Subscriber {
	email := gofakeit.Email()
	since := realisticPastEffectiveSince()
	till := realisticFutureEffectiveTill()
	s, _ := dmodelcore.New("sys", func(s *hcpayermodel.Subscriber) core.Err {
		s.MemberNumber = fmt.Sprintf("MBR-%s", strings.ToUpper(uuid.NewString()[:8]))
		s.FirstName = gofakeit.FirstName()
		s.LastName = gofakeit.LastName()
		s.IdType = "SSN"
		s.IdValue = gofakeit.Numerify("#########")
		s.DateOfBirth = realisticBirthDate(22, 65)
		s.Since = since
		s.Till = &till
		s.Email = &email
		return nil
	})
	return s
}

func fakeDependent() *hcpayermodel.Dependent {
	since := realisticPastEffectiveSince()
	till := realisticFutureEffectiveTill()
	d, _ := dmodelcore.New("sys", func(d *hcpayermodel.Dependent) core.Err {
		d.DependentNumber = fmt.Sprintf("DEP-%s", strings.ToUpper(uuid.NewString()[:8]))
		d.FirstName = gofakeit.FirstName()
		d.LastName = gofakeit.LastName()
		d.Relationship = gofakeit.RandomString([]string{"SPOUSE", "CHILD", "DEPENDENT"})
		d.DateOfBirth = realisticBirthDate(2, 21)
		d.Since = since
		d.Till = &till
		return nil
	})
	return d
}

func fakeClaim() *hcpayermodel.Claim {
	serviceDate := realisticRecentServiceDate()
	total := float64(gofakeit.Number(100, 2500))
	paid := total * 0.8
	c, _ := dmodelcore.New("sys", func(c *hcpayermodel.Claim) core.Err {
		c.ClaimNumber = fmt.Sprintf("CLM-%s", strings.ToUpper(uuid.NewString()[:10]))
		c.ServiceDate = serviceDate
		c.TotalAmount = total
		c.PaidAmount = paid
		c.Status = gofakeit.RandomString([]string{"SUBMITTED", "ADJUDICATED", "PAID"})
		c.DiagnosisCode = fmt.Sprintf("%s%02d.%d", gofakeit.RandomString([]string{"A", "E", "I", "J", "M"}), gofakeit.Number(0, 99), gofakeit.Number(0, 9))
		return nil
	})
	return c
}

func fakeAuthorization() *hcpayermodel.Authorization {
	approved := realisticRecentServiceDate()
	expiry := approved.AddDate(0, 6, 0)
	a, _ := dmodelcore.New("sys", func(a *hcpayermodel.Authorization) core.Err {
		a.AuthNumber = fmt.Sprintf("AUTH-%s", strings.ToUpper(uuid.NewString()[:10]))
		a.ProcedureCode = gofakeit.Numerify("#####")
		a.Status = "APPROVED"
		a.ApprovedDate = &approved
		a.ExpiryDate = &expiry
		return nil
	})
	return a
}

// HCProvider
func fakeStaff() *hcprovidermodel.Staff {
	specialization := gofakeit.RandomString([]string{"Cardiology", "Neurology", "Pediatrics", "Internal Medicine", "General Surgery"})
	license := fmt.Sprintf("LIC-%s", gofakeit.Numerify("#####"))
	s, _ := dmodelcore.New("sys", func(s *hcprovidermodel.Staff) core.Err {
		s.StaffNumber = fmt.Sprintf("STF-%s", strings.ToUpper(uuid.NewString()[:8]))
		s.FirstName = gofakeit.FirstName()
		s.LastName = gofakeit.LastName()
		s.Role = "DOCTOR"
		s.Specialization = &specialization
		s.LicenseNumber = &license
		s.Since = realisticPastEffectiveSince()
		return nil
	})
	return s
}

func fakePatient() *hcprovidermodel.Patient {
	email := gofakeit.Email()
	phone := gofakeit.Phone()
	p, _ := dmodelcore.New("sys", func(p *hcprovidermodel.Patient) core.Err {
		p.MRN = fmt.Sprintf("MRN-%s", strings.ToUpper(uuid.NewString()[:8]))
		p.FirstName = gofakeit.FirstName()
		p.LastName = gofakeit.LastName()
		p.IdType = "PASSPORT"
		p.IdValue = fmt.Sprintf("P%s", gofakeit.Numerify("#######"))
		p.DateOfBirth = realisticBirthDate(18, 75)
		p.Gender = gofakeit.RandomString([]string{"MALE", "FEMALE", "OTHER"})
		p.Email = &email
		p.Phone = &phone
		p.Since = realisticPastEffectiveSince()
		return nil
	})
	return p
}

func fakeEpisodeOfCare() *hcprovidermodel.EpisodeOfCare {
	complaint := gofakeit.RandomString([]string{
		"Persistent cough and mild fever",
		"Acute lumbar discomfort following exertion",
		"Routine chronic hypertension checkup",
		"Mild seasonal allergy exacerbation",
	})
	e, _ := dmodelcore.New("sys", func(e *hcprovidermodel.EpisodeOfCare) core.Err {
		e.ChiefComplaint = &complaint
		e.Status = "ACTIVE"
		e.Since = realisticRecentServiceDate()
		return nil
	})
	return e
}

func fakeVisit() *hcprovidermodel.Visit {
	vitals := fmt.Sprintf("BP: %d/%d, Pulse: %d, Temp: 98.6F", gofakeit.Number(110, 130), gofakeit.Number(70, 85), gofakeit.Number(60, 90))
	notes := "Patient examined in ambulatory outpatient clinic. Vitals stable."
	v, _ := dmodelcore.New("sys", func(v *hcprovidermodel.Visit) core.Err {
		v.VisitType = gofakeit.RandomString([]string{"Initial Consultation", "Follow-up", "Preventive Screening"})
		v.Vitals = &vitals
		v.Notes = &notes
		v.Since = realisticRecentServiceDate()
		return nil
	})
	return v
}

func fakeCourseOfTreatment() *hcprovidermodel.CourseOfTreatment {
	desc := "Standard conservative therapeutic management regimen."
	c, _ := dmodelcore.New("sys", func(c *hcprovidermodel.CourseOfTreatment) core.Err {
		c.TreatmentName = gofakeit.RandomString([]string{
			"Antibiotic Therapy Regimen",
			"Physical Rehabilitation Protocol",
			"Hypertension Stabilization Course",
		})
		c.Description = &desc
		c.Status = "Active"
		c.Since = realisticRecentServiceDate()
		return nil
	})
	return c
}

func fakeOrder() *hcprovidermodel.Order {
	o, _ := dmodelcore.New("sys", func(o *hcprovidermodel.Order) core.Err {
		o.OrderType = "MEDICATION"
		o.Status = "ISSUED"
		o.Priority = "ROUTINE"
		o.Since = realisticRecentServiceDate()
		return nil
	})
	return o
}

func fakeOrderItem() hcprovidermodel.OrderItem {
	dosage := "500mg"
	freq := "Twice daily"
	dur := "7 days"
	inst := "Take orally after meals with full glass of water"
	item, _ := dmodelcore.New("sys", func(i *hcprovidermodel.OrderItem) core.Err {
		i.ItemName = "Amoxicillin 500mg Capsule"
		i.Category = "PHARMACEUTICAL"
		i.Dosage = &dosage
		i.Frequency = &freq
		i.Duration = &dur
		i.Instructions = &inst
		i.Since = realisticRecentServiceDate()
		return nil
	})
	return *item
}

// FINRBank
func fakeAccountPlan() *finrbankmodel.AccountPlan {
	p, _ := dmodelcore.New("sys", func(p *finrbankmodel.AccountPlan) core.Err {
		p.Mnemonic = fmt.Sprintf("PLN-%s", strings.ToUpper(uuid.NewString()[:6]))
		p.PlanName = fmt.Sprintf("%s Premier Savings Product", gofakeit.Company())
		p.PreClosable = true
		p.PreClosePenalty = 0.50
		p.MinimumTermDays = 30
		p.MaximumTermDays = 365
		p.MarketSegments = coremodel.JSON{"segments": []string{"RETAIL"}}
		p.Cumulative = finrbankmodel.PeriodMonthly
		p.Since = realisticPastEffectiveSince()
		return nil
	})
	return p
}

func fakeCustomer() *finrbankmodel.Customer {
	c, _ := dmodelcore.New("sys", func(c *finrbankmodel.Customer) core.Err {
		c.CIF = fmt.Sprintf("CIF-%s", strings.ToUpper(uuid.NewString()[:8]))
		c.FirstName = gofakeit.FirstName()
		c.LastName = gofakeit.LastName()
		c.Email = gofakeit.Email()
		c.Since = realisticPastEffectiveSince()
		return nil
	})
	return c
}

func fakeAccount() *finrbankmodel.Account {
	inst := "Quarterly electronic account statement dispatched via email"
	a, _ := dmodelcore.New("sys", func(a *finrbankmodel.Account) core.Err {
		a.AccountNumber = finrbankmodel.AccountNumberType(fmt.Sprintf("ACC-%s", gofakeit.Numerify("##########")))
		a.AccountType = finrbankmodel.AccountSavings
		a.CurrentBalance = float64(gofakeit.Number(1000, 50000))
		a.OperationMode = finrbankmodel.OpModeSingle
		a.Instructions = inst
		a.IsMinor = false
		a.Since = realisticPastEffectiveSince()
		return nil
	})
	return a
}

func fakeNominee() *finrbankmodel.Nominee {
	n, _ := dmodelcore.New("sys", func(n *finrbankmodel.Nominee) core.Err {
		n.FirstName = gofakeit.FirstName()
		n.LastName = gofakeit.LastName()
		n.DateOfBirth = realisticBirthDate(21, 60)
		n.Sex = gofakeit.RandomString([]string{"M", "F", "T"})
		n.Email = gofakeit.Email()
		n.PhoneNumber = gofakeit.Phone()
		n.Relationship = gofakeit.RandomString([]string{"SPOUSE", "CHILD", "PARENT"})
		n.Since = realisticPastEffectiveSince()
		return nil
	})
	return n
}

func fakeSavingsDetail() *finrbankmodel.SavingsDetail {
	sd, _ := dmodelcore.New("sys", func(s *finrbankmodel.SavingsDetail) core.Err {
		s.OpeningBalance = float64(gofakeit.Number(500, 5000))
		s.Since = realisticPastEffectiveSince()
		return nil
	})
	return sd
}

func fakeTransactionLedger() *finrbankmodel.TransactionLedger {
	tDate := realisticRecentServiceDate()
	narr := "Standard cash credit deposit"
	details := "Branch deposit counter transaction authenticated"
	tl, _ := dmodelcore.New("sys", func(t *finrbankmodel.TransactionLedger) core.Err {
		t.TxnType = finrbankmodel.CreditTransaction
		t.TxnCategory = finrbankmodel.DepositCategory
		t.Amount = float64(gofakeit.Number(100, 10000))
		t.TransactionDate = tDate
		t.Narration = narr
		t.Details = details
		t.RewardPoints = uint32(gofakeit.Number(10, 250))
		t.Since = tDate
		return nil
	})
	return tl
}

// Agent
func fakeConversation() *agentmodel.Conversation {
	c, _ := dmodelcore.New("sys", func(c *agentmodel.Conversation) core.Err {
		c.ConversationId = fmt.Sprintf("data_%s", gofakeit.UUID())
		title := fmt.Sprintf("Inquiry: %s", gofakeit.Sentence(4))
		if len(title) > 128 {
			title = title[:128]
		}
		c.Title = title
		return nil
	})
	return c
}

func fakePromptAndResponse() *agentmodel.PromptAndResponse {
	pr, _ := dmodelcore.New("sys", func(p *agentmodel.PromptAndResponse) core.Err {
		p.Prompt = "What is the deductible on my health policy?"
		p.Response = "Your standard annual deductible is $1,500.00 as per policy terms."
		return nil
	})
	return pr
}
