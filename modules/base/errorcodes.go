package modbase

import "valluvapp/core"

const (
	ErrPKNotDefined       = "ErrPKNotDefined"
	ErrDbContextMissing   = "ErrDbContextMissing"
	ErrQueryBuildFail     = "ErrQueryBuildFail"
	ErrExecutionFail      = "ErrExecutionFail"
	ErrEntityNotFound     = "ErrEntityNotFound"
	ErrInvalidPath        = "ErrInvalidPath"
	ErrPathTooDeep        = "ErrPathTooDeep"
	ErrUnknownEntity      = "ErrUnknownEntity"
	ErrRelationNotFound   = "ErrRelationNotFound"
	ErrPathEmpty          = "ErrPathEmpty"
	ErrFKPropagationFail  = "ErrFKPropagationFail"
	ErrMethodNotSupported = "ErrMethodNotSupported"
	ErrModuleNotFound     = "ErrModuleNotFound"
	ErrPayloadDecodeFail  = "ErrPayloadDecodeFail"
	ErrTooManyMatches     = "ErrTooManyMatches"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrPKNotDefined:       {HttpStatus: 400, DefaultMessage: "Primary key column not defined for table"},
	ErrDbContextMissing:   {HttpStatus: 500, DefaultMessage: "Persistence DBContext not provided in context"},
	ErrQueryBuildFail:     {HttpStatus: 500, DefaultMessage: "Failed building query"},
	ErrExecutionFail:      {HttpStatus: 500, DefaultMessage: "Failed executing SQL query"},
	ErrEntityNotFound:     {HttpStatus: 404, DefaultMessage: "Entity not found"},
	ErrInvalidPath:        {HttpStatus: 400, DefaultMessage: "Invalid path provided"},
	ErrPathTooDeep:        {HttpStatus: 400, DefaultMessage: "Path exceeds maximum allowed depth"},
	ErrUnknownEntity:      {HttpStatus: 400, DefaultMessage: "Unknown entity specified in path"},
	ErrRelationNotFound:   {HttpStatus: 400, DefaultMessage: "Entity is not related to the parent entity"},
	ErrPathEmpty:          {HttpStatus: 400, DefaultMessage: "Path segments cannot be empty"},
	ErrFKPropagationFail:  {HttpStatus: 400, DefaultMessage: "Failed propagating parent foreign key"},
	ErrMethodNotSupported: {HttpStatus: 405, DefaultMessage: "Unsupported HTTP method"},
	ErrModuleNotFound:     {HttpStatus: 500, DefaultMessage: "Required internal module not found"},
	ErrPayloadDecodeFail:  {HttpStatus: 400, DefaultMessage: "Failed to decode request payload"},
	ErrTooManyMatches:     {HttpStatus: 400, DefaultMessage: "Selector matched more than one row where exactly one was expected"},
}
