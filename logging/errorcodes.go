package logging

import (
	"net/http"
	"valluvapp/core"
)

const (
	ErrUnknownLogLevelString = "ErrUnknownLogLevelString"
	ErrUnknownLogLevelType   = "ErrUnknownLogLevelType"
	ErrUnknownLogLevelInt    = "ErrUnknownLogLevelInt"
	ErrUnsupportedLevelParam = "ErrUnsupportedLevelParam"
	ErrInvalidLoggerFS       = "ErrInvalidLoggerFS"
	ErrUnsupportedDatabase   = "ErrUnsupportedDatabase"
	ErrConnectingToDatabase  = "ErrConnectingToDatabase"
	ErrSettingUpDatabase     = "ErrSettingUpDatabase"
	ErrPreparingDatabase     = "ErrPreparingDatabase"
	ErrNamespaceNotFound     = "ErrNamespaceNotFound"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrUnknownLogLevelString: {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unknown log level string"},
	ErrUnknownLogLevelType:   {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unknown log level type"},
	ErrUnknownLogLevelInt:    {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unknown log level integer"},
	ErrUnsupportedLevelParam: {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unsupported type for log level parameter"},
	ErrInvalidLoggerFS:       {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Invalid logger filesystem registry item"},
	ErrUnsupportedDatabase:   {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unsupported logging database"},
	ErrConnectingToDatabase:  {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Error connecting to logging database"},
	ErrSettingUpDatabase:     {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Error setting up logging database"},
	ErrPreparingDatabase:     {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Error preparing write to logging database"},
	ErrNamespaceNotFound:     {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Error locating the logging namespace"},
}
