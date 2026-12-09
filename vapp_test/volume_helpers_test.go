package vapp_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/stretchr/testify/require"

	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"

	_ "valluvapp/dmodels/agentmodel"
	_ "valluvapp/dmodels/batchmodel"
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

type allInTenantInput struct {
	Mnemonic  string `json:"mnemonic"`
	Name      string `json:"name"`
	BrandName string `json:"brand_name,omitempty"`
	Modules   []struct {
		Name string `json:"name"`
	} `json:"modules"`
	Password string `json:"password,omitempty"`
}

var pwdSuffix = "pwd"

// resolveTenantConfigFileFor resolves the path to a specific tenant's config JSON file
// (e.g., "ayush", "selvam", "nalam") or falls back to a temporary file with the given module.
func resolveTenantConfigFileFor(t *testing.T, defaultMnemonic, defaultName, defaultBrand, defaultDomainModule string) (string, allInTenantInput) {
	t.Helper()

	candidates := []string{
		fmt.Sprintf("../../example/%s/%s.json", defaultMnemonic, defaultMnemonic),
		fmt.Sprintf("../example/%s/%s.json", defaultMnemonic, defaultMnemonic),
	}

	var foundPath string
	for _, p := range candidates {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			if _, statErr := os.Stat(abs); statErr == nil {
				foundPath = abs
				break
			}
		}
	}

	if foundPath == "" {
		tmpDir := t.TempDir()
		foundPath = filepath.Join(tmpDir, defaultMnemonic+".json")
		fallbackContent := fmt.Sprintf(`{
    "mnemonic": %q,
    "name": %q,
    "brand_name": %q,
    "modules": [
        {"name": %q},
        {"name": "agent"}
    ]
}`, defaultMnemonic, defaultName, defaultBrand, defaultDomainModule)
		err := os.WriteFile(foundPath, []byte(fallbackContent), 0644)
		require.NoError(t, err, "failed to create fallback tenant config")
	}

	content, err := os.ReadFile(foundPath)
	require.NoError(t, err, "failed to read tenant config file at %s", foundPath)

	var tenantInput allInTenantInput
	err = json.Unmarshal(content, &tenantInput)
	require.NoError(t, err, "failed to parse tenant config JSON from %s", foundPath)
	require.NotEmpty(t, tenantInput.Mnemonic, "tenant mnemonic must not be empty in %s", foundPath)
	if tenantInput.Name == "" {
		tenantInput.Name = defaultName
	}
	if tenantInput.BrandName == "" {
		tenantInput.BrandName = defaultBrand
	}

	return foundPath, tenantInput
}

func newUserPasswordForID(adminUserID, userid string) (*coremodel.UserPassword, core.Err) {
	hashed, hashErr := common.HashPassword(userid + pwdSuffix)
	if hashErr != nil {
		return nil, core.AsErr(core.ErrSystem, hashErr)
	}
	return dmodelcore.New(adminUserID, func(up *coremodel.UserPassword) core.Err {
		up.PasswordHash = hashed
		up.Since = time.Now().UTC().Truncate(time.Second)
		return nil
	})
}

func fakeUserAndPassword(adminUserID string) (*coremodel.UserPassword, string, string, string, core.Err) {
	fn, ln := gofakeit.FirstName(), gofakeit.LastName()
	userid := strings.ToLower(common.CreateUserID(fn, ln))
	userPassword, err := newUserPasswordForID(adminUserID, userid)
	if err != nil {
		return nil, "", "", "", err
	}
	return userPassword, fn, ln, userid, err
}

func newCoreProduct(
	t *testing.T,
	actor string,
	tenant *coremodel.Tenant,
	code string,
	name string,
	category string,
	status string,
	sellable bool,
	purchasable bool,
	since time.Time,
	till *time.Time,
) *coremodel.Product {
	t.Helper()
	prod, err := dmodelcore.New(actor, func(p *coremodel.Product) core.Err {
		p.Tenant = tenant
		p.ProductCode = code
		p.ProductVersion = 1
		p.Name = name
		p.Description = name + " - Master PLM Definition"
		p.ProductCategory = category
		p.LifecycleStatus = status
		p.IsSellable = sellable
		p.IsPurchasable = purchasable
		p.Since = since
		p.Till = till
		return nil
	})
	require.NoError(t, err, "failed to create coremodel.Product %s", code)
	return prod
}

func newCoreRate(
	t *testing.T,
	actor string,
	tenant *coremodel.Tenant,
	code string,
	desc string,
	currency string,
	unitAmt float64,
	ratePct float64,
	uom string,
	priority int,
	minAmt *float64,
	maxAmt *float64,
	since time.Time,
	till *time.Time,
) *coremodel.Rate {
	t.Helper()
	rate, err := dmodelcore.New(actor, func(r *coremodel.Rate) core.Err {
		r.Tenant = tenant
		r.RateCode = code
		r.Description = desc
		r.Currency = currency
		r.UnitAmount = unitAmt
		r.RatePercent = ratePct
		r.UnitOfMeasure = uom
		r.EffectivePriority = priority
		r.MinAmount = minAmt
		r.MaxAmount = maxAmt
		r.Since = since
		r.Till = till
		return nil
	})
	require.NoError(t, err, "failed to create coremodel.Rate %s", code)
	return rate
}

func ptrInt(v int) *int             { return &v }
func ptrFloat64(v float64) *float64 { return &v }
func ptrString(v string) *string    { return &v }
func ptrUint16(v uint16) *uint16    { return &v }
func ptrBool(v bool) *bool          { return &v }
