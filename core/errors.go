package core

import (
	"valluvapp/shared"
)

type Err = shared.Err
type Info = shared.Info
type Error = shared.Error
type ErrorDef = shared.ErrorDef

var RegisterErrors = shared.RegisterErrors
var ResolveHttpStatus = shared.ResolveHttpStatus
var GetDefaultMessage = shared.GetDefaultMessage
var GetErrorDef = shared.GetErrorDef
var AsErr = shared.AsErr
