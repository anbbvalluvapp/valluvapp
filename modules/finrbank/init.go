package modfinrbank

import (
	"context"
	"embed"
	"reflect"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/finrbankmodel"
	"valluvapp/logging"
	"valluvapp/modules"
)

type FINRetailBankModule struct {
	modules.BaseModule
}

var (
	//go:embed resources/*
	embeddedResources embed.FS
	logger            *logging.Logger
	entitiesMap       map[string]string
)

var metadata = modules.ModuleInfo{
	Name:    MODULE_NAME,
	Version: "1.0.0",
	Status:  "ACTIVE",
}

const description = `The Financial Retail Bank (finrbank) module manages customer banking relationships, account lifecycles, deposits, credit facilities, and transaction ledgers.
It is backed by the finrbankmodel including the following entities:
- Customer: Master record of bank customers bound to a unique CIF.
- Account: Primary account record for savings, checking, or credit.
- AccountPlan: Product rate strategy and terms associated with accounts.
- InterestRateLedger: Historical and active interest rate changes for plans.
- Nominee: Designated beneficiaries for account proceeds.
- SavingsDetail: Specific attributes for savings accounts.
- DepositDetail: Extended properties for term deposits including maturity details.
- CreditDetail: Properties for credit facilities, limits, and secured/unsecured status.
- Collateral: Assets pledged as security for credit facilities.
- TransactionLedger: Immutable ledger of all financial movements within an account.

Data Retrieval Patterns:
1. Direct ID Fetch (Specific Record):
   - Path: /entity/{id}
   - Example: /customer/123, /account/456
   - Result: Returns a single record matching the Primary Key.

2. Criteria Filter (Recursive Search):
   - Path: /entity/{criteria} (Criteria must be a string containing '=')
   - Example: /customer/Status=ACTIVE, /txn/Amount>1000
   - Result: Returns a list of records matching the filter within the current context.

3. Global Module Search (/library):
   - GET Path: /library/{criteria} (Criteria is passed as part of the path)
   - Example: /library/CIF=CIF98765, /library/FirstName=John&LastName=Doe
   - POST Path: /library/ (For complex searches)
   - Result: Performs a high-level search on the module's root entity (Customer).

4. Recursive Relationship Navigation:
   Paths are recursive and can alternate between specific IDs ({id}) and criteria filters ({criteria}), allowing for deep traversal following entity relationships.
   - Example 1: /customer/{id}/account (All accounts for a customer)
   - Example 2: /customer/Status=ACTIVE/account/Type=SAVINGS (Savings accounts of active customers)
   - Example 3: /account/{id}/txn/Amount>500 (High value transactions for a specific account)
   - Example 4: /account/{id}/creditdetail/collateral (Collateral items for a credit account)

Complex Search (POST):
The /library endpoint supports complex search specifications in the POST body.
Unlike standard fetches, this returns "projected data" — flattened records containing only the fields requested across multiple joined entities (e.g., a combined view of Customer and Account details), rather than mapping to a single entity object.

These paths are used with HTTP methods to perform CRUD operations:
- GET: Retrieve data.
- POST: Create new records or perform complex searches via /library/.
- PUT: Update existing records.
- DELETE: Remove records.`

func init() {
	core.RegisterErrors(errorDefinitions)
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
	entitiesMap = map[string]string{
		"c":   core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.Customer]()).Name(),
		"a":   core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.Account]()).Name(),
		"p":   core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.AccountPlan]()).Name(),
		"brs": core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.BankRateSheet]()).Name(),
		"r":   core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.InterestRateLedger]()).Name(),
		"n":   core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.Nominee]()).Name(),
		"sd":  core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.SavingsDetail]()).Name(),
		"dd":  core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.DepositDetail]()).Name(),
		"cd":  core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.CreditDetail]()).Name(),
		"rs":  core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.RepaymentSchedule]()).Name(),
		"co":  core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.Collateral]()).Name(),
		"tl":  core.GetUnderlyingType(reflect.TypeFor[finrbankmodel.TransactionLedger]()).Name(),
	}
	module := &FINRetailBankModule{
		BaseModule: modules.BaseModule{
			Description: description,
			EntitiesMap: entitiesMap,
			ModuleInfo:  metadata,
			Schema:      dmodelcore.GetSchema(finrbankmodel.MODULE_NAME),
		},
	}
	modules.RegisterModule(module)
	logger.Info("modules", "module.registered", context.Background(), module.GetModuleInfo())
}
