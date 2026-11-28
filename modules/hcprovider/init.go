package modhcprovider

import (
	"context"
	"embed"
	"reflect"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/hcprovidermodel"
	"valluvapp/logging"
	"valluvapp/modules"
)

type HCProviderModule struct {
	modules.BaseModule
}

var (
	//go:embed resources/*
	embeddedResources embed.FS
	logger            *logging.Logger
	entitiesMap       map[string]string
)

var moduleInfo = modules.ModuleInfo{
	Name:    MODULE_NAME,
	Version: "1.0.0",
	Status:  "ACTIVE",
}

const description = `The Healthcare Provider (hcprovider) module manages clinical encounters, patient records, and treatment plans.
It is backed by the hcprovidermodel including the following entities:
- Patient: Master demographic and identity record for a healthcare patient.
- Staff: Hospital personnel including doctors, nurses, and administrative attendants.
- EpisodeOfCare: Groups of visits/treatments related to a specific health condition.
- Visit: An individual clinical encounter or appointment.
- CourseOfTreatment: A structured plan of medical therapies or procedures.
- Order: Clinical orders for medications, lab tests, etc.
- OrderItem: Individual line items within a clinical order.

Data Retrieval Patterns:
1. Direct ID Fetch (Specific Record):
   - Path: /entity/{id}
   - Example: /patient/789, /visit/101
   - Result: Returns a single record matching the Primary Key.

2. Criteria Filter (Recursive Search):
   - Path: /entity/{criteria} (Criteria must be a string containing '=')
   - Example: /patient/Gender=Female, /visit/VisitType=Emergency
   - Result: Returns a list of records matching the filter within the current context.

3. Global Module Search (/library):
   - GET Path: /library/{criteria} (Criteria is passed as part of the path)
   - Example: /library/MRN=MRN55443, /library/LastName=Smith&Gender=Male
   - POST Path: /library/ (For complex searches)
   - Result: Performs a high-level search on the module's root entity (Patient).

4. Recursive Relationship Navigation:
   Paths are recursive and can alternate between specific IDs ({id}) and criteria filters ({criteria}), allowing for deep traversal following entity relationships.
   - Example 1: /patient/{id}/visit (All visits for a patient)
   - Example 2: /patient/Gender=Female/visit/VisitType=Emergency (Emergency visits for female patients)
   - Example 3: /patient/{id}/episode/{id}/visit/{id}/order/{id}/orderitem (Deep traversal to order items of a specific visit in a specific episode of a patient)
   - Example 4: /staff/{id}/visit (Visits attended by a specific staff member)

Complex Search (POST):
The /library endpoint supports complex search specifications in the POST body.
Unlike standard fetches, this returns "projected data" — flattened records containing only the fields requested across multiple joined entities (e.g., a combined view of Patient and Visit details), rather than mapping to a single entity object.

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
		"s":    core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.Patient]()).Name(),
		"p":    core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.Patient]()).Name(),
		"st":   core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.Staff]()).Name(),
		"e":    core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.EpisodeOfCare]()).Name(),
		"v":    core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.Visit]()).Name(),
		"c":    core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.CourseOfTreatment]()).Name(),
		"o":    core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.Order]()).Name(),
		"oi":   core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.OrderItem]()).Name(),
		"si":   core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.ServiceItem]()).Name(),
		"tp":   core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.TreatmentPackage]()).Name(),
		"pc":   core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.PackageComponent]()).Name(),
		"crs":  core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.CareRateSheet]()).Name(),
		"adm":  core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.Admission]()).Name(),
		"ecov": core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.EncounterCoverage]()).Name(),
		"echg": core.GetUnderlyingType(reflect.TypeFor[hcprovidermodel.EncounterCharge]()).Name(),
	}
	module := &HCProviderModule{
		BaseModule: modules.BaseModule{
			Description: description,
			EntitiesMap: entitiesMap,
			ModuleInfo:  moduleInfo,
			Schema:      dmodelcore.GetSchema(hcprovidermodel.MODULE_NAME),
		},
	}
	modules.RegisterModule(module)
	logger.Info("modules", "module.registered", context.Background(), module.GetModuleInfo())
}
