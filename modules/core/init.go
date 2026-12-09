package modcore

import (
	"context"
	"embed"
	"reflect"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/logging"
	"valluvapp/modules"
)

type CoreModule struct {
	modules.BaseModule
}

var (
	//go:embed resources
	embeddedResources embed.FS
	logger            *logging.Logger
	entitiesMap       map[string]string
)

var moduleInfo = modules.ModuleInfo{
	Name:    MODULE_NAME,
	Version: "1.0.0",
	Status:  "ACTIVE",
}

const description = `The Core (core) module manages foundational system entities such as tenants, users, user groups, service requests, and reference data.
It is backed by the coremodel including the following entities:
- Tenant: The top-level organizational unit of the system.
- User: Individual identities with access to tenants and role assignments (USER, MANAGER, ADMIN).
- UserGroup: Operational groups (SELF_ASSIGN or RANDOM strategy) that users belong to for service request routing and triage.
- ServiceRequest: Hierarchical work items / service requests with group routing, user assignment, self-parenting, notes, and attachments.
- ServiceRequestNote: Immutable notes logged against service requests with optional attachments.
- Category: Top-level business classification for service requests.
- SubCategory: Refined classifications driven by a parent category.
- ReferenceData: Tenant-tailored canonical code to display label mappings.
- Attachment: Universal file storage for entities with attachments.

Data Retrieval Patterns:
1. Direct ID Fetch (Specific Record):
   - Path: /entity/{id}
   - Example: /tenant/123, /user/456
   - Result: Returns a single record matching the Primary Key.

2. Criteria Filter (Recursive Search):
   - Path: /entity/{criteria} (Criteria must be a string containing '=')
   - Example: /tenant/Name=AcmeCorp, /user/UserId=USR123
   - Result: Returns a list of records matching the filter within the current context.

3. Global Module Search (/library):
   - GET Path: /library/{criteria} (Criteria is passed as part of the path)
   - Example: /library/Name=AcmeCorp, /library/Mnemonic=ACME
   - POST Path: /library/ (For complex searches)
   - Result: Performs a high-level search on the module's root entity (Tenant).

4. Recursive Relationship Navigation:
   Paths are recursive and can alternate between specific IDs ({id}) and criteria filters ({criteria}), allowing for deep traversal following entity relationships.
   - Example 1: /tenant/{id}/user (All users for a tenant)
   - Example 2: /tenant/status=ACTIVE/user/status=ACTIVE (Active users of active tenants)
   - Example 3: /tenant/{id}/user/{id} (A specific user within a specific tenant)

Complex Search (POST):
The /library endpoint and related paths support complex search specifications in the POST body.
Unlike standard fetches, this returns "projected data" — flattened records containing only the fields requested across multiple joined entities (e.g., a combined view of Tenant and User details), rather than mapping to a single entity object.

These paths are used with HTTP methods to perform CRUD operations:
- GET: Retrieve data.
- POST: Create new records or perform complex searches via /library/.
- PUT: Update existing records.
- DELETE: Remove records.`

var tenantTypeName string

func init() {
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
	tenantTypeName = coremodel.TENANT_TYPE.Name()
	entitiesMap = map[string]string{
		"t":              tenantTypeName,
		"u":              core.GetUnderlyingType(reflect.TypeFor[coremodel.User]()).Name(),
		"users":          core.GetUnderlyingType(reflect.TypeFor[coremodel.User]()).Name(),
		"assigned_user":  core.GetUnderlyingType(reflect.TypeFor[coremodel.User]()).Name(),
		"manager":        core.GetUnderlyingType(reflect.TypeFor[coremodel.User]()).Name(),
		"r":                core.GetUnderlyingType(reflect.TypeFor[coremodel.Role]()).Name(),
		"role":             core.GetUnderlyingType(reflect.TypeFor[coremodel.Role]()).Name(),
		"roles":            core.GetUnderlyingType(reflect.TypeFor[coremodel.Role]()).Name(),
		"rp":               core.GetUnderlyingType(reflect.TypeFor[coremodel.RolePermission]()).Name(),
		"rolepermission":   core.GetUnderlyingType(reflect.TypeFor[coremodel.RolePermission]()).Name(),
		"role_permission":  core.GetUnderlyingType(reflect.TypeFor[coremodel.RolePermission]()).Name(),
		"sg":               core.GetUnderlyingType(reflect.TypeFor[coremodel.ScopeGroup]()).Name(),
		"scopegroup":       core.GetUnderlyingType(reflect.TypeFor[coremodel.ScopeGroup]()).Name(),
		"scope_group":      core.GetUnderlyingType(reflect.TypeFor[coremodel.ScopeGroup]()).Name(),
		"ura":              core.GetUnderlyingType(reflect.TypeFor[coremodel.UserRoleAssignment]()).Name(),
		"roleassignment":   core.GetUnderlyingType(reflect.TypeFor[coremodel.UserRoleAssignment]()).Name(),
		"role_assignments": core.GetUnderlyingType(reflect.TypeFor[coremodel.UserRoleAssignment]()).Name(),
		"ug":             core.GetUnderlyingType(reflect.TypeFor[coremodel.UserGroup]()).Name(),
		"g":              core.GetUnderlyingType(reflect.TypeFor[coremodel.UserGroup]()).Name(),
		"group":          core.GetUnderlyingType(reflect.TypeFor[coremodel.UserGroup]()).Name(),
		"usergroup":      core.GetUnderlyingType(reflect.TypeFor[coremodel.UserGroup]()).Name(),
		"assigned_group": core.GetUnderlyingType(reflect.TypeFor[coremodel.UserGroup]()).Name(),
		"up":               core.GetUnderlyingType(reflect.TypeFor[coremodel.UserPassword]()).Name(),
		"passwords":        core.GetUnderlyingType(reflect.TypeFor[coremodel.UserPassword]()).Name(),
		"scu":              core.GetUnderlyingType(reflect.TypeFor[coremodel.SelfCareUser]()).Name(),
		"selfcareuser":     core.GetUnderlyingType(reflect.TypeFor[coremodel.SelfCareUser]()).Name(),
		"self_care_user":   core.GetUnderlyingType(reflect.TypeFor[coremodel.SelfCareUser]()).Name(),
		"scp":              core.GetUnderlyingType(reflect.TypeFor[coremodel.SelfCarePassword]()).Name(),
		"selfcarepassword": core.GetUnderlyingType(reflect.TypeFor[coremodel.SelfCarePassword]()).Name(),
		"self_care_password": core.GetUnderlyingType(reflect.TypeFor[coremodel.SelfCarePassword]()).Name(),
		"att":            core.GetUnderlyingType(reflect.TypeFor[coremodel.Attachment]()).Name(),
		"attc":           core.GetUnderlyingType(reflect.TypeFor[coremodel.AttachmentContent]()).Name(),
		"addr":           core.GetUnderlyingType(reflect.TypeFor[coremodel.Address]()).Name(),
		"address":        core.GetUnderlyingType(reflect.TypeFor[coremodel.Address]()).Name(),
		"addresses":      core.GetUnderlyingType(reflect.TypeFor[coremodel.Address]()).Name(),
		"ref":            core.GetUnderlyingType(reflect.TypeFor[coremodel.ReferenceData]()).Name(),
		"cat":            core.GetUnderlyingType(reflect.TypeFor[coremodel.Category]()).Name(),
		"scat":           core.GetUnderlyingType(reflect.TypeFor[coremodel.SubCategory]()).Name(),
		"sr":             core.GetUnderlyingType(reflect.TypeFor[coremodel.ServiceRequest]()).Name(),
		"srn":            core.GetUnderlyingType(reflect.TypeFor[coremodel.ServiceRequestNote]()).Name(),
		"children":       core.GetUnderlyingType(reflect.TypeFor[coremodel.ServiceRequest]()).Name(),
		"parent":         core.GetUnderlyingType(reflect.TypeFor[coremodel.ServiceRequest]()).Name(),
		"notes":          core.GetUnderlyingType(reflect.TypeFor[coremodel.ServiceRequestNote]()).Name(),
		"prd":            core.GetUnderlyingType(reflect.TypeFor[coremodel.Product]()).Name(),
		"product":        core.GetUnderlyingType(reflect.TypeFor[coremodel.Product]()).Name(),
		"rt":             core.GetUnderlyingType(reflect.TypeFor[coremodel.Rate]()).Name(),
		"rate":           core.GetUnderlyingType(reflect.TypeFor[coremodel.Rate]()).Name(),
		"ul":             core.GetUnderlyingType(reflect.TypeFor[coremodel.UsageLedger]()).Name(),
		"usageledger":    core.GetUnderlyingType(reflect.TypeFor[coremodel.UsageLedger]()).Name(),
	}
	module := &CoreModule{
		BaseModule: modules.BaseModule{
			ModuleInfo:  moduleInfo,
			Description: description,
			Schema:      dmodelcore.GetSchema(coremodel.MODULE_NAME),
			EntitiesMap: entitiesMap,
		},
	}
	module.registerLifecycleHooks()
	modules.RegisterModule(module)
	logger.Info("modules", "module.registered", context.Background(), module.GetModuleInfo())
}
