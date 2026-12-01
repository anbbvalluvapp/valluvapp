package persistence

import "valluvapp/core"

const (
	ErrNoSchemaFound         = "ErrNoSchemaFound"
	ErrNotUpdatable          = "ErrNotUpdatable"
	ErrNoPrimaryKey          = "ErrNoPrimaryKey"
	ErrNotDeletable          = "ErrNotDeletable"
	ErrRelationNotFound      = "ErrRelationNotFound"
	ErrSchemaMissing         = "ErrSchemaMissing"
	ErrTableNoPK             = "ErrTableNoPK"
	ErrColumnResolveFail     = "ErrColumnResolveFail"
	ErrSchemaNil             = "ErrRegistryNil"
	ErrDialectUnsupported    = "ErrDialectUnsupported"
	ErrConnectionFail        = "ErrConnectionFail"
	ErrPingFail              = "ErrPingFail"
	ErrNormalizationFail     = "ErrNormalizationFail"
	ErrInvalidWhereClause    = "ErrInvalidWhereClause"
	ErrJoinSpecInvalid       = "ErrJoinSpecInvalid"
	ErrEntitySpecInvalid     = "ErrEntitySpecInvalid"
	ErrAndElementInvalid     = "ErrAndElementInvalid"
	ErrOrElementInvalid      = "ErrOrElementInvalid"
	ErrAliasNotFound         = "ErrAliasNotFound"
	ErrTableResolveFail      = "ErrTableResolveFail"
	ErrFieldNotFound         = "ErrFieldNotFound"
	ErrOperatorUnsupported   = "ErrOperatorUnsupported"
	ErrFKJoinFail            = "ErrFKJoinFail"
	ErrRootAliasNotFound     = "ErrRootAliasNotFound"
	ErrRootEntityResolveFail = "ErrRootEntityResolveFail"
	ErrM2MJoinTableMissing   = "ErrM2MJoinTableMissing"
	ErrPredicateCompileFail  = "ErrPredicateCompileFail"
	ErrEntityNotFound        = "ErrEntityNotFound"
	ErrHydrationFail         = "ErrHydrationFail"
	ErrGraphHydrationFail    = "ErrGraphHydrationFail"
	ErrTooManyPKs            = "ErrTooManyPKs"
	ErrTenantNotFound        = "ErrTenantNotFound"
	ErrDeltaUnsafeChange     = "ErrDeltaUnsafeChange"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrNoSchemaFound:         {HttpStatus: 500, DefaultMessage: "No schema found for the entity type"},
	ErrNotUpdatable:          {HttpStatus: 400, DefaultMessage: "Entity modified but does not implement IsUpdatable"},
	ErrNoPrimaryKey:          {HttpStatus: 500, DefaultMessage: "Model has no primary key defined for operation"},
	ErrNotDeletable:          {HttpStatus: 400, DefaultMessage: "Entity does not implement IsDeletable"},
	ErrRelationNotFound:      {HttpStatus: 500, DefaultMessage: "Relation field not found in struct"},
	ErrSchemaMissing:         {HttpStatus: 500, DefaultMessage: "Could not find schema for related type"},
	ErrTableNoPK:             {HttpStatus: 500, DefaultMessage: "Related table has no primary key"},
	ErrColumnResolveFail:     {HttpStatus: 500, DefaultMessage: "Could not resolve value for column"},
	ErrSchemaNil:             {HttpStatus: 500, DefaultMessage: "Schema registry cannot be nil"},
	ErrDialectUnsupported:    {HttpStatus: 400, DefaultMessage: "Unsupported database dialect"},
	ErrConnectionFail:        {HttpStatus: 500, DefaultMessage: "Error connecting to database"},
	ErrPingFail:              {HttpStatus: 500, DefaultMessage: "Error pinging the database"},
	ErrNormalizationFail:     {HttpStatus: 500, DefaultMessage: "Query normalization failed"},
	ErrInvalidWhereClause:    {HttpStatus: 400, DefaultMessage: "Invalid WHERE and clause for alias"},
	ErrJoinSpecInvalid:       {HttpStatus: 400, DefaultMessage: "JOIN specification must be a map"},
	ErrEntitySpecInvalid:     {HttpStatus: 400, DefaultMessage: "Entity specification must be a map"},
	ErrAndElementInvalid:     {HttpStatus: 400, DefaultMessage: "AND element must be a map"},
	ErrOrElementInvalid:      {HttpStatus: 400, DefaultMessage: "OR element must be a map"},
	ErrAliasNotFound:         {HttpStatus: 500, DefaultMessage: "Could not resolve entity alias"},
	ErrTableResolveFail:      {HttpStatus: 500, DefaultMessage: "Could not resolve table for entity type"},
	ErrFieldNotFound:         {HttpStatus: 500, DefaultMessage: "Field not found in entity/table"},
	ErrOperatorUnsupported:   {HttpStatus: 400, DefaultMessage: "Unsupported operator specified"},
	ErrFKJoinFail:            {HttpStatus: 500, DefaultMessage: "Could not resolve physical FK join condition"},
	ErrRootAliasNotFound:     {HttpStatus: 500, DefaultMessage: "Root alias not found in query"},
	ErrRootEntityResolveFail: {HttpStatus: 500, DefaultMessage: "Could not resolve root entity type"},
	ErrM2MJoinTableMissing:   {HttpStatus: 500, DefaultMessage: "Many-to-many relation defined but join table missing"},
	ErrPredicateCompileFail:  {HttpStatus: 500, DefaultMessage: "Failed to compile predicate for alias"},
	ErrEntityNotFound:        {HttpStatus: 404, DefaultMessage: "Entity not found in database"},
	ErrHydrationFail:         {HttpStatus: 500, DefaultMessage: "Hydration failed for entity"},
	ErrGraphHydrationFail:    {HttpStatus: 500, DefaultMessage: "Graph hydration failed for entity"},
	ErrTooManyPKs:            {HttpStatus: 500, DefaultMessage: "Table has more than one primary key column defined"},
	ErrTenantNotFound:        {HttpStatus: 500, DefaultMessage: "Tenant not found"},
	ErrDeltaUnsafeChange:     {HttpStatus: 400, DefaultMessage: "Unsafe non-additive schema evolution rejected"},
}
