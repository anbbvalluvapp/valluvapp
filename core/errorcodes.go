package core

import (
	"net/http"
	"valluvapp/shared"
)

const (
	ErrSystem              = shared.ErrSystem
	ErrInvalidMnemonic     = shared.ErrInvalidMnemonic
	ErrInvalidName         = shared.ErrInvalidName
	ErrNameRegistered      = shared.ErrNameRegistered
	ErrNotFound            = shared.ErrNotFound
	ErrMissingEnviron      = shared.ErrMissingEnviron
	ErrReadingEnvFile      = shared.ErrReadingEnvFile
	ErrInvalidValue        = shared.ErrInvalidValue
	ErrInvalidDatabase     = shared.ErrInvalidDatabase
	ErrUnsupportedDatabase = shared.ErrUnsupportedDatabase
	ErrUser                = shared.ErrUser
	ErrIndeterminate       = shared.ErrIndeterminate
	ErrAuthorization       = shared.ErrAuthorization
)

var errorDefinitions = map[string]ErrorDef{
	ErrSystem:              {HttpStatus: http.StatusInternalServerError, DefaultMessage: "System error"},
	ErrInvalidMnemonic:     {HttpStatus: http.StatusBadRequest, DefaultMessage: "Invalid tenant mnemonic"},
	ErrInvalidName:         {HttpStatus: http.StatusBadRequest, DefaultMessage: "Invalid name"},
	ErrNameRegistered:      {HttpStatus: http.StatusBadRequest, DefaultMessage: "Duplicate name"},
	ErrNotFound:            {HttpStatus: http.StatusNotFound, DefaultMessage: "Not found"},
	ErrMissingEnviron:      {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Env variables not set"},
	ErrReadingEnvFile:      {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Error reading env file"},
	ErrInvalidValue:        {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Invalid value"},
	ErrInvalidDatabase:     {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unsupported database"},
	ErrUnsupportedDatabase: {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unsupported database"},
	ErrUser:                {HttpStatus: http.StatusBadRequest, DefaultMessage: "User error"},
	ErrIndeterminate:       {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Unknown err"},
	ErrAuthorization:       {HttpStatus: http.StatusForbidden, DefaultMessage: "Access denied"},
}
