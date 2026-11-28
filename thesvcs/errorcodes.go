package thesvcs

import "valluvapp/core"

const (
	ErrAuthTokenMissing = "ErrAuthTokenMissing"
	ErrInvalidMnemonic  = "ErrInvalidMnemonic"
	ErrModuleNotFound   = "ErrModuleNotFound"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrAuthTokenMissing: {HttpStatus: 401, DefaultMessage: "Authorization token is missing or invalid"},
	ErrInvalidMnemonic:  {HttpStatus: 400, DefaultMessage: "The provided tenant mnemonic is incorrect"},
	ErrModuleNotFound:   {HttpStatus: 404, DefaultMessage: "Requested service module not found"},
}
