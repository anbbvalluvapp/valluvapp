package common

import (
	"net/http"
	"valluvapp/core"
)

const (
	ErrMethodNotSupported = "ErrMethodNotSupported"
	ErrInvalidTenant      = "ErrInvalidTenant"
	ErrInvalidUser        = "ErrInvalidUser"
	ErrInvalidModule      = "ErrInvalidModule"
	ErrNotImplemented     = "ErrNotImplemented"
	ErrInvalidType        = "ErrInvalidType"
	ErrAuthentication     = "ErrAuthentication"
	ErrPasswordExpired    = "ErrPasswordExpired"
	ErrInvalidData        = "ErrInvalidData"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrMethodNotSupported: {HttpStatus: http.StatusMethodNotAllowed, DefaultMessage: "Method not supported"},
	ErrInvalidTenant:      {HttpStatus: http.StatusBadRequest, DefaultMessage: "Tenant invalid"},
	ErrInvalidUser:        {HttpStatus: http.StatusBadRequest, DefaultMessage: "User invalid"},
	ErrInvalidModule:      {HttpStatus: http.StatusBadRequest, DefaultMessage: "Module invalid"},
	ErrNotImplemented:     {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Not implemented"},
	ErrInvalidType:        {HttpStatus: http.StatusInternalServerError, DefaultMessage: "Mismatched types"},
	ErrAuthentication:     {HttpStatus: http.StatusUnauthorized, DefaultMessage: "Auth fail"},
	ErrPasswordExpired:    {HttpStatus: http.StatusForbidden, DefaultMessage: "Password has expired"},
	ErrInvalidData:        {HttpStatus: http.StatusBadRequest, DefaultMessage: "Invalid data"},
}
