# Tenant and User Identity Awareness

## Overview
All services in **AnBB valluvapp** propagate tenant, user, and locale identity through `context.Context` using compile-time typed keys (`shared.TypedContextKey[T]`, re-exported in `core`). This keeps domain modules, persistence queries, logging, and tenant hooks completely transport-agnostic across HTTP (`thesvcs`), offline batch (`runbatch`), and background daemons (`loadolap`).

---

## 1. Context Identity Keys & Accessors (`shared` / `core`)

| Key / Helper | Purpose |
| :--- | :--- |
| `core.WithTenantMnemonic` / `core.GetTenantMnemonic` | Active tenant mnemonic (lowercase, never prefixed with `sys`). |
| `core.WithTenantConfig` / `core.GetTenantConfig` | Loaded `core.TenantConfig` (enabled modules, pagination, timeout limits, LLM settings). |
| `coremodel.TenantKey` | Hydrated `coremodel.Tenant` record (used by persistence to inject `tenant_id` on all tenanted tables). |
| `core.WithUserId` / `core.GetUserId` | Authenticated actor `UserId` (stamps `CreatedBy`/`LastUpdatedBy`, scopes chat history & RBAC). |
| `core.WithLocale` / `core.GetLocale` | Request locale (e.g., `en_US`, `ta_IN`) for localized logging and tenant hook messages. |
| `core.WithIdentity(ctx, mnemonic, userId, locale)` | Convenience helper binding tenant, user, and locale in one call. |

---

## 2. HTTP Authentication & Routing (`thesvcs`)
- **Login**: `POST /api/:mnemonic/creds` validates credentials through the domain model pipeline (`modules.ValidateCredentials`, backed by `coremodel.User` rather than any mock store).
- **Tenant-Scoped Cookies**: Successful login emits a single `HttpOnly`, `HS256`-pinned JWT cookie (`auth_token`) scoped to `Path=/api/:mnemonic`, allowing concurrent multi-tenant browser sessions without cookie collisions.
- **Middleware Context Injection**: Authenticated requests to `/api/:mnemonic/s/:module/*path` and `/api/:mnemonic/lr/s/:module/*path` validate the JWT, load the active tenant via `modules.InitializeContextForTenant`, and bind tenant, user, and locale into `ctx` before invoking `DomainModule.Execute`.

---

## 3. Non-HTTP Invocations (Batch & Background Workers)
Offline CLI commands (`runbatch`, `loadolap`, `managetenant`) construct an identity-enriched context and invoke the same domain modules and persistence engine directly:

```go
ctx := core.WithIdentity(context.Background(), mnemonic, userId, locale)
ctx, err := modules.InitializeContextForTenant(ctx, mnemonic, time.Now())
if err != nil {
    return err
}

mod, err := modules.GetModule("hcpayer")
if err != nil {
    return err
}
resp := mod.Execute(ctx, &modules.Request{
    Path:   "/subscriber",
    Method: http.MethodPost,
    Body:   payloadBytes,
})
```
