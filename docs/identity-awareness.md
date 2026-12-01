# Tenant and User Identity Awareness

## Overview
All services in **AnBB valluvapp** propagate tenant, user, and locale identity through `context.Context` using compile-time typed keys (`shared.TypedContextKey[T]`, re-exported in `core`). This keeps domain modules, persistence queries, logging, and tenant hooks completely transport-agnostic across HTTP (`thesvcs`), offline batch (`runbatch`), and background daemons (`loadolap`).

---

## 1. Context Identity Keys & Accessors (`shared` / `core`)

| Key / Helper | Purpose |
| :--- | :--- |
| `core.WithTenantMnemonic` / `core.GetTenantMnemonic` | Active tenant mnemonic (lowercase, never prefixed with `sys`). |
| `core.WithTenantConfig` / `core.GetTenantConfig` | Loaded `core.TenantConfig` (enabled modules, pagination, timeout limits, `password_validity_days`, `auth_mode`/`oidc`, LLM settings). |
| `coremodel.TenantKey` | Hydrated `coremodel.Tenant` record (used by persistence to inject `tenant_id` on all tenanted tables). |
| `core.WithUserId` / `core.GetUserId` | Authenticated actor `UserId` (stamps `CreatedBy`/`LastUpdatedBy`, scopes chat history & RBAC). |
| `core.WithLocale` / `core.GetLocale` | Request locale (e.g., `en_US`, `ta_IN`) for localized logging and tenant hook messages. |
| `core.WithIdentity(ctx, mnemonic, userId, locale)` | Convenience helper binding tenant, user, and locale in one call. |

---

## 2. HTTP Authentication & Plane Isolation (`thesvcs`)
- **Binary Per-Tenant Business Auth (`local` | `oidc`)**: Controlled via `TenantConfig.auth_mode` (defaults to `local`; no hybrid mode). `GET /api/:mnemonic/auth/config` publishes `{ authMode, ssoLabel }` so `theapp` adapts per tenant.
- **Control-Plane vs. Business-Plane Isolation (`thesvcs/admin.go`)**:
  - Tenant admins (`userId == mnemonic`) authenticate **only** via local password on the dedicated admin server (`startadmin` / `theadminsvcs`, default `:9480`) at `/api/:mnemonic/admin/*`, and are rejected (`403`) on `theapp` (`/creds`, `/creds/change-password`, and OIDC callback).
  - Non-admin users are rejected (`403`) on `/api/:mnemonic/admin/creds`.
  - Admin sessions emit an `HttpOnly`, `SameSite=Lax`, `HS256`-pinned `admin_token` cookie scoped to `Path=/api/:mnemonic/admin` with JWT `realm: "admin"` (`core.REALM_ADMIN`), while business sessions use `auth_token` (`Path=/api/:mnemonic`, `realm: "app"` / `core.REALM_APP`), preventing cross-plane token replay. Cookie `Secure` is derived dynamically from request transport (`TLS` or `X-Forwarded-Proto: https`) across `auth_token`, `admin_token`, and `oidc_txn`.
  - `theadminsvcs` exposes `core` CRUD/info endpoints plus read-only `batch` endpoints (`GET` and `POST /library` on `/api/:mnemonic/admin/s/batch/*`, plus `/i/batch*`). On the business plane (`/api/:mnemonic/s/core/*`), `checkBusinessCorePath` inspects every path segment (blocking all methods on `u`, `up`, `r`, `ura`, `sg` and all mutations/nested traversals on `ug`, while capping read-only `GET /ug` at `depth=1` so `User.Passwords` never hydrates) and `validateBusinessCoreLibrarySpec` recursively blocks admin-only entities in `POST /library` while enforcing an explicit safe-field allowlist (`librarySafeUserFields`) on projections, `where` predicates, and `sort` clauses (including joined aliases and isolated subqueries) for business-plane `User` lookups.
- **Local Login & Transactional Password Lifecycle**:
  - `POST /api/:mnemonic/creds` (business) and `POST /api/:mnemonic/admin/creds` (admin) validate credentials through `modules.ValidateCredentials` against the user's latest `coremodel.UserPassword` row (`ORDER BY id DESC LIMIT 1`). Business `/creds` and `/creds/change-password` both return `403` when `auth_mode == "oidc"`.
  - Password rotation (`POST /user_password` / `up`, invoked by both `modules.ChangePassword` and `theadmin`) is handled in a single explicit transaction by `CoreModule.handleSetUserPassword` (matching `sr/transfer` in `modules/core/core.go`): it checks hash non-reuse against the latest row, end-dates prior active/open-ended rows (clamped via `CASE WHEN since > ? THEN since ELSE ? END` so same-day rotations never create `till < since`), and inserts the new row with `Till` capped at `max(Since, today) + password_validity_days` (default and max `90` days). `userLifecycleHook.BeforeCreate` enforces mandatory initial `Passwords` for `local` tenants and for the tenant admin (`userId == mnemonic`) on `oidc` tenants, while bypassing it for non-admin SSO users. `userPasswordLifecycleHook.BeforeCreate` remains pure date-window normalization for initial inline passwords on new user creation; inline `Passwords` updates on existing users via `POST /u` are rejected.
  - Expired passwords return `403` with `{"code": "PASSWORD_EXPIRED"}` (only when the current password hash matches, avoiding expiry leaks on wrong passwords).
  - `POST /api/:mnemonic/creds/change-password` and `/admin/creds/change-password` preserve validation error codes (`400` on hash reuse) and clear the session cookie on success, forcing re-authentication.
- **OIDC + PKCE SSO (`thesvcs/oidc.go`)**:
  - `GET /api/:mnemonic/auth/oidc/login` initiates Authorization Code + PKCE (`S256`) with `state`/`nonce`/`verifier`/`redirect_uri` stored in an HMAC-SHA256-signed `HttpOnly`, `SameSite=Lax` `oidc_txn` cookie (signed with the tenant signing key). When `OIDCConfig.RedirectURL` is unset, `X-Forwarded-Host` fallback is sanitized and validated against `Request.Host`.
  - `GET /api/:mnemonic/auth/oidc/callback` verifies the `oidc_txn` HMAC signature before token exchange, exchanges the code (supporting optional `internal_issuer_url` for Docker back-channel calls), verifies the `id_token` signature against cached RSA/ECDSA JWKS plus `iss`/`aud`/`exp`/`nonce`, resolves the active, in-window `coremodel.User` via `modules.ResolveSSOUser` (`UserId` or `Email`, no `UserPassword` required), mints `auth_token` (`AuthProvider: "oidc"`, `Realm: "app"`), and redirects to `/<mnemonic>/theapp/`.
  - `GET /api/:mnemonic/auth/session` hydrates SPA session metadata from an existing `auth_token` cookie after OIDC redirect.
- **Tenant-Scoped Cookies & Stateless Logout**: `POST /api/:mnemonic/auth/logout` and `POST /api/:mnemonic/admin/logout` clear cookies server-side while keeping both servers fully stateless.
- **Middleware Context Injection**: Authenticated requests to `/api/:mnemonic/s/:module/*path`, `/api/:mnemonic/lr/s/:module/*path`, `/api/:mnemonic/admin/s/core/*path`, and `/api/:mnemonic/admin/s/batch/*path` validate the realm-matched JWT, load the active tenant via `modules.InitializeContextForTenant`, and bind tenant, user, and locale into `ctx` before invoking `DomainModule.Execute`.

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
