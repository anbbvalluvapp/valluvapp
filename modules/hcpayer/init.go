package modhcpayer

import (
	"context"
	"embed"
	"reflect"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/hcpayermodel"
	"valluvapp/logging"
	"valluvapp/modules"
)

type HCPayerModule struct {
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

const description = `The Healthcare Payer (hcpayer) module manages insurance plans, member eligibility, claims processing, and payments.
It is backed by the hcpayermodel including the following entities:
- Subscriber: The primary policyholder of the healthcare account.
- Dependent: Family members covered under a subscriber's policy.
- Policy: Insurance terms, group contracts, and coverage limits.
- Claim: Medical billing requests for services rendered.
- Authorization: Prior approvals required for specific medical procedures.

Data Retrieval Patterns:
1. Direct ID Fetch (Specific Record):
   - Path: /entity/{id}
   - Example: /subscriber/123, /policy/456
   - Result: Returns a single record matching the Primary Key.

2. Criteria Filter (Recursive Search):
   - Path: /entity/{criteria} (Criteria must be a string containing '=')
   - Example: /subscriber/Status=ACTIVE, /claim/Status=PENDING&Amount>1000
   - Result: Returns a list of records matching the filter within the current context.

3. Global Module Search (/library):
   - GET Path: /library/{criteria} (Criteria is passed as part of the path)
   - Example: /library/MemberNumber=SN98765, /library/FirstName=John&LastName=Doe
   - POST Path: /library/ (For complex searches)
   - Result: Performs a high-level search on the module's root entity (Subscriber).

4. Recursive Relationship Navigation:
   Paths are recursive and can alternate between specific IDs ({id}) and criteria filters ({criteria}), allowing for deep traversal following entity relationships.
   - Example 1: /subscriber/{id}/dependent (All dependents for a subscriber)
   - Example 2: /subscriber/Status=ACTIVE/dependent/Relationship=SPOUSE (Dependents of active subscribers filtered by relationship)
   - Example 3: /subscriber/{id}/dependent/{id}/claim/Status=PAID (Paid claims for a specific dependent of a specific subscriber)
   - Example 4: /subscriber/{id}/policy/{id} (A specific policy for a specific subscriber)

Complex Search (POST):
The /library endpoint supports complex search specifications in the POST body.
Unlike standard fetches, this returns "projected data" — flattened records containing only the fields requested across multiple joined entities (e.g., a combined view of Subscriber and Claim details), rather than mapping to a single entity object.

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
		"s":   core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.Subscriber]()).Name(),
		"d":   core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.Dependent]()).Name(),
		"c":   core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.Claim]()).Name(),
		"cl":  core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.ClaimLine]()).Name(),
		"a":   core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.Authorization]()).Name(),
		"p":   core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.Policy]()).Name(),
		"pb":  core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.PolicyBenefit]()).Name(),
		"prs": core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.PolicyRateSheet]()).Name(),
		"e":   core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.Enrollment]()).Name(),
		"em":  core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.EnrollmentMember]()).Name(),
		"ba":  core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.BrokerAgent]()).Name(),
		"prb": core.GetUnderlyingType(reflect.TypeFor[hcpayermodel.PremiumBill]()).Name(),
	}
	module := &HCPayerModule{
		BaseModule: modules.BaseModule{
			Description: description,
			EntitiesMap: entitiesMap,
			ModuleInfo:  metadata,
			Schema:      dmodelcore.GetSchema(hcpayermodel.MODULE_NAME),
		},
	}
	modules.RegisterModule(module)
	logger.Info("modules", "module.registered", context.Background(), module.GetModuleInfo())
}
