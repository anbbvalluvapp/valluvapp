package dmodelcore

import (
	"net/http"
	"valluvapp/core"
)

const (
	ErrBlueprintWriteFail   = "ErrBlueprintWriteFail"
	ErrBlueprintEncodeFail  = "ErrBlueprintEncodeFail"
	ErrBlueprintDecodeFail  = "ErrBlueprintDecodeFail"
	ErrModelNameInvalid     = "ErrModelNameInvalid"
	ErrRegistryTypeMismatch = "ErrRegistryTypeMismatch"
	ErrSchemaNotFound       = "ErrSchemaNotFound"
	ErrEntityNotFound       = "ErrEntityNotFound"
	ErrSQLScanFail          = "ErrSQLScanFail"
	ErrMissing              = "ErrMissing"
	ErrNotFound             = "ErrNotFound"
	ErrInvalidInput         = "ErrInvalidInput"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrBlueprintWriteFail:   {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Failed to write schema blueprint to disk"},
	ErrBlueprintEncodeFail:  {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Failed to encode schema blueprint"},
	ErrBlueprintDecodeFail:  {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Failed to decode schema blueprint"},
	ErrModelNameInvalid:     {HttpStatus: http.StatusBadRequest, DefaultMessage: "Model name is invalid or missing required suffix"},
	ErrRegistryTypeMismatch: {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Registry item type mismatch for model registry"},
	ErrSchemaNotFound:       {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Required schema definition is missing"},
	ErrEntityNotFound:       {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Required entity definition is missing"},
	ErrSQLScanFail:          {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Failed to scan SQL result into entity"},
	ErrMissing:              {HttpStatus: http.StatusBadRequest, DefaultMessage: "Value is missing"},
	ErrNotFound:             {HttpStatus: http.StatusBadRequest, DefaultMessage: "Not found"},
	ErrInvalidInput:         {HttpStatus: http.StatusBadRequest, DefaultMessage: "Invalid value"},
}
