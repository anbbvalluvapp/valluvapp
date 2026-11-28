package modhcpayer

import "valluvapp/core"

const (
	ErrSubNotFound        = "ErrSubNotFound"
	ErrDepNotFound        = "ErrDepNotFound"
	ErrPolicyNotFound     = "ErrPolicyNotFound"
	ErrClaimNotFound      = "ErrClaimNotFound"
	ErrAuthNotFound       = "ErrAuthNotFound"
	ErrPathInvalid        = "ErrPathInvalid"
	ErrMethodNotSupported = "ErrMethodNotSupported"
	ErrInvalidMemberNum   = "ErrInvalidMemberNum"
	ErrIneligible         = "ErrIneligible"
	ErrNotCovered         = "ErrNotCovered"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrSubNotFound:        {HttpStatus: 404, DefaultMessage: "Subscriber not found"},
	ErrDepNotFound:        {HttpStatus: 404, DefaultMessage: "Dependent not found"},
	ErrPolicyNotFound:     {HttpStatus: 404, DefaultMessage: "Policy not found"},
	ErrClaimNotFound:      {HttpStatus: 404, DefaultMessage: "Claim not found"},
	ErrAuthNotFound:       {HttpStatus: 404, DefaultMessage: "Authorization not found"},
	ErrPathInvalid:        {HttpStatus: 400, DefaultMessage: "Path invalid: malformed hcpayer path"},
	ErrMethodNotSupported: {HttpStatus: 405, DefaultMessage: "Method not supported for this entity"},
	ErrInvalidMemberNum:   {HttpStatus: 400, DefaultMessage: "Invalid member number format"},
	ErrIneligible:         {HttpStatus: 422, DefaultMessage: "Member ineligible for requested service"},
	ErrNotCovered:         {HttpStatus: 403, DefaultMessage: "Policy does not cover this service"},
}
