package runner

import "valluvapp/core"

const (
	ErrMissingArgs         = "ErrMissingArgs"
	ErrInvalidCommandType  = "ErrInvalidCommandType"
	ErrConfigReadFail      = "ErrConfigReadFail"
	ErrConfigParseFail     = "ErrConfigParseFail"
	ErrSchemaNotRegistered = "ErrSchemaNotRegistered"
	ErrInsertPlanFail      = "ErrInsertPlanFail"
	ErrTenantNotFound      = "ErrTenantNotFound"
	ErrUpdatePlanFail      = "ErrUpdatePlanFail"
	ErrAdminUserNotFound   = "ErrAdminUserNotFound"
	ErrInvalidPassword     = "ErrInvalidPassword"
	ErrDbContextFail       = "ErrDbContextFail"
	ErrInvalidAction       = "ErrInvalidAction"
	ErrUnsupportedDialect  = "ErrUnsupportedDialect"
	ErrConnectionFail      = "ErrConnectionFail"
	ErrReadFileFail        = "ErrReadFileFail"
	ErrExecutionFail       = "ErrExecutionFail"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrMissingArgs:         {HttpStatus: 400, DefaultMessage: "Command is missing mandatory arguments"},
	ErrInvalidCommandType:  {HttpStatus: 500, DefaultMessage: "Internal error: registry item for command is of invalid type"},
	ErrConfigReadFail:      {HttpStatus: 500, DefaultMessage: "Failed to read configuration file"},
	ErrConfigParseFail:     {HttpStatus: 400, DefaultMessage: "Failed to parse configuration JSON"},
	ErrSchemaNotRegistered: {HttpStatus: 404, DefaultMessage: "Tenant schema not registered in system"},
	ErrInsertPlanFail:      {HttpStatus: 500, DefaultMessage: "Failed to execute database insert plan"},
	ErrTenantNotFound:      {HttpStatus: 404, DefaultMessage: "Target tenant not found for update"},
	ErrUpdatePlanFail:      {HttpStatus: 500, DefaultMessage: "Failed to execute database update plan"},
	ErrAdminUserNotFound:   {HttpStatus: 404, DefaultMessage: "Administrator user not found"},
	ErrInvalidPassword:     {HttpStatus: 401, DefaultMessage: "The provided current password is invalid"},
	ErrDbContextFail:       {HttpStatus: 500, DefaultMessage: "Failed to setup database context"},
	ErrInvalidAction:       {HttpStatus: 400, DefaultMessage: "Invalid action specified for tenant management"},
	ErrUnsupportedDialect:  {HttpStatus: 400, DefaultMessage: "Unsupported database dialect specified"},
	ErrConnectionFail:      {HttpStatus: 500, DefaultMessage: "Database connection error"},
	ErrReadFileFail:        {HttpStatus: 500, DefaultMessage: "Error reading input file from disk"},
	ErrExecutionFail:       {HttpStatus: 500, DefaultMessage: "SQL execution error during DDL generation"},
}
