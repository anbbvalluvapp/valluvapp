package modhcprovider

import "valluvapp/core"

const (
	ErrPatientNotFound    = "ErrPatientNotFound"
	ErrStaffNotFound      = "ErrStaffNotFound"
	ErrVisitNotFound      = "ErrVisitNotFound"
	ErrEpisodeNotFound    = "ErrEpisodeNotFound"
	ErrPathInvalid        = "ErrPathInvalid"
	ErrMethodNotSupported = "ErrMethodNotSupported"
	ErrInvalidMRN         = "ErrInvalidMRN"
	ErrSchedulingConflict = "ErrSchedulingConflict"
	ErrPermissionDenied   = "ErrPermissionDenied"
	ErrOrderItemInvalid   = "ErrOrderItemInvalid"
)

var errorDefinitions = map[string]core.ErrorDef{
	ErrPatientNotFound:    {HttpStatus: 404, DefaultMessage: "Patient not found"},
	ErrStaffNotFound:      {HttpStatus: 404, DefaultMessage: "Staff member not found"},
	ErrVisitNotFound:      {HttpStatus: 404, DefaultMessage: "Visit record not found"},
	ErrEpisodeNotFound:    {HttpStatus: 404, DefaultMessage: "Episode of care not found"},
	ErrPathInvalid:        {HttpStatus: 400, DefaultMessage: "Path invalid: malformed hcprovider path"},
	ErrMethodNotSupported: {HttpStatus: 405, DefaultMessage: "Method not supported for this entity"},
	ErrInvalidMRN:         {HttpStatus: 400, DefaultMessage: "Invalid MRN format"},
	ErrSchedulingConflict: {HttpStatus: 422, DefaultMessage: "Patient cannot be scheduled for this visit type"},
	ErrPermissionDenied:   {HttpStatus: 403, DefaultMessage: "Staff member lacks permission to view this record"},
	ErrOrderItemInvalid:   {HttpStatus: 400, DefaultMessage: "Order item invalid for specified order type"},
}
