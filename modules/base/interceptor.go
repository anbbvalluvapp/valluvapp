package modbase

import (
	"context"
	"valluvapp/dmodelcore"
	"valluvapp/shared"
)

// ValidationInterceptor is a standard interceptor that validates payloads
// based on the metadata defined in the domain model's schema.
type ValidationInterceptor struct {
	BaseInterceptor
	Schema *dmodelcore.Schema
}

// NewValidationInterceptor creates a new instance of a validation interceptor.
func NewValidationInterceptor(schema *dmodelcore.Schema) *ValidationInterceptor {
	return &ValidationInterceptor{
		Schema: schema,
	}
}

// ContextBindingInterceptor handles path-to-payload inference and enrichment in AfterParse.
type ContextBindingInterceptor struct {
	BaseInterceptor
}

// NewContextBindingInterceptor creates a new context binding interceptor.
func NewContextBindingInterceptor() *ContextBindingInterceptor {
	return &ContextBindingInterceptor{}
}

// RegisterCommonInterceptor registers a global interceptor that runs across all tenants.
var RegisterCommonInterceptor = shared.RegisterCommonInterceptor

// RegisterTenantInterceptor registers an interceptor for a specific tenant mnemonic.
var RegisterTenantInterceptor = shared.RegisterTenantInterceptor

// BuildInterceptorChain constructs the ordered list of interceptors for a request:
// Common Interceptors (OOTB) -> Tenant Interceptors.
// Schema validation runs per persisted entity inside persistSingleEntity after BeforeCreate/BeforeUpdate.
func BuildInterceptorChain(ctx context.Context, mnemonic string, schema *dmodelcore.Schema) []Interceptor {
	shared.EnsureTenantHooksLoaded(ctx, mnemonic)
	commonIcs := shared.GetCommonInterceptors()
	tics := shared.GetTenantInterceptors(mnemonic)
	chain := make([]Interceptor, 0, len(commonIcs)+len(tics))
	chain = append(chain, commonIcs...)
	chain = append(chain, tics...)
	return chain
}
