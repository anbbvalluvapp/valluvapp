---
trigger: always_on
---

# Workspace Agent Execution Rules & Repository Guide

This file provides the mandatory execution rules, architectural context, and engineering standards for working in the **AnBB valluvapp** repository. Read it fully before making changes. When instructions conflict with a user request, prioritize safety, backward compatibility, and correctness — and surface the conflict explicitly rather than silently choosing one.

---

## 1. Strict Workspace Execution Rules (Mandatory)

1. **KISS, DRY, YAGNI:** These are foundational principles never to be violated without sufficient reason. Any proposed violation requires a thorough evaluation of compliant alternatives, a clear justification for why violating them is necessary, and an articulation of the downsides and pitfalls.
2. **No Overengineering:** Overengineering is prohibited by default. Always evaluate against Rule #1 to ensure changes do not violate YAGNI.
3. **Mandatory Change Review:** Always present file changes for review so the user can accept or reject them. No edit shall remain unreviewed.
4. **Permissions & Autonomy:**
   - All read-only actions across the workspace and the user's `.gemini` folder (reading files, searching, directory inspection, `git status`, `git log`, `git diff`, etc.) are unconditionally permitted.
   - Do not ask conversational permission before performing read-only actions, searches, or in-workspace modifications.
   - Any command that mutates external state or installs software requires explicit approval.
5. **Tool Selection Over CLI:**
   - **NEVER** spawn shell processes (`cmd.exe`, `powershell`, `findstr`, `grep`, `dir`, `ls`) to search, read, or list files.
   - **Always** use native IDE workspace search and file-reading tools directly.
6. **Build & Compilation Restrictions:**
   - **NEVER** execute `go` commands directly to build, compile, or test the application (`go build`, `go run`, `go test`, `go vet`, etc.).
   - **NEVER** create a `gocache` or any temporary Go build/cache directory or artifact inside the workspace.
   - **ONLY** use `./vapp.sh` in the workspace root (`./vapp.sh build [server|local|all]`) for all compilation and builds (we standardize on Unix `.sh` scripting only).
   - **Windows Host Prerequisite (WSL `Ubuntu-26.04`):** On Windows, **always** launch all shell scripts (`./vapp.sh`, `../example/buildt.sh`, etc.) via WSL `Ubuntu-26.04` using an interactive bash shell from `<folder>/valluvapp` so `~/.bashrc` loads Go `1.26.4` and Node.js `24`/npm onto `PATH`:
     `wsl -d Ubuntu-26.04 bash -ic "cd <wsl_path_to_folder>/valluvapp && ./vapp.sh build [server|local|all]"`
7. **No Software Installation:** Do not directly install any software or global packages.
8. **Line-Ending Integrity:** All files in this repository MUST preserve their native EOL characters (`LF` or `CRLF` as appropriate). Never convert line endings when editing files.
9. **No sub agents:** There shall be no sub agents. One agent doing its job just right.
10. **No parallel agents:** Naturally, due to #9, there shall be no concurrent or parallel agents.
11. **Centralized Tests (`vapp_test/`):** All Go test files (`*_test.go`) MUST live exclusively under `vapp_test/` (package `vapp_test`). Never create or leave `*_test.go` files inside implementation packages (`core`, `common`, `logging`, `dmodelcore`, `dmodels`, `persistence`, `modules/*`, `thesvcs`, `runner`, `themain`, `theuserapp`, etc.). When unit-testing unexported package behavior from `vapp_test`, expose minimal, documented wrappers or type aliases in the corresponding public `<name>.go` file (matching `thesvcs/admin.go`).
---

## 2. What This Repo Is & Layout

**AnBB valluvapp** (`module valluvapp`, Go 1.26+) is a **Model-Driven Enterprise Framework** organized into three sibling repositories under `<folder>/` (`https://github.com/anbbvalluvapp/{shared,valluvapp,example}`):

```text
<folder>/
├── shared/           Sibling repo: tenant-facing SDK (shared/) & domain models (dmodels/).
├── example/          Sibling repo: example tenant hook packages (<mnemonic>/) & buildt.sh.
├── runtime/          Shared runtime & deployment root (vapps, vappu, <sysid>.env, logging.json, certs/, logs/, tenants/<mnemonic>/).
└── valluvapp/        Core framework repo (this workspace):
    ├── core/         Low-level infrastructural types, entity interfaces, and tenant context.
    ├── common/       Shared cryptographic, utility, and authorization functions.
    ├── logging/      Structured, ResourceBundle-like slog logging (stdout/stderr/file/DB) with per-module and per-tenant levels.
    ├── dmodelcore/   Core entity framework, metadata struct tags, base capabilities, and schema registry.
    ├── persistence/  Dialect-agnostic Repository Engine (PostgreSQL/MySQL/MariaDB) with row-level multi-tenancy, soft-deletes, batch hydration, and OLAP E+T/L.
    ├── modules/      Pluggable business modules, generic CRUD/graph pipeline (modules/base/), dual AI agents (modules/agent/), and offline batch engine (modules/batch/).
    ├── thesvcs/      Central REST API Gateway (Gin), sliding HttpOnly JWT auth, and service orchestration.
    ├── runner/       Administrative & daemon CLI runner (startsvcs, startadmin, startself, managetenant, translatetodb, runbatch, loadolap, geni18n, help, version).
    ├── themain/      Entry point for the central server executable (builds to ../runtime/vapps.<os>.<arch>).
    ├── theuserapp/   Lightweight local desktop runner embedding the compiled web UI (builds to ../runtime/vappu.<os>.<arch>).
    ├── theui/        Isolated React 18 Vite SPAs sharing one package.json: theapp/ (business UI -> dist-app/), theadmin/ (admin console -> dist-admin/), and theself/ (customer self-care -> dist-self/), zero shared React code.
    ├── vapp_test/    Centralized Go test suite (the ONLY directory permitted to contain *_test.go files; executed via ./vapp.sh <sysid> test).
    ├── zexec/        Environment templates (system.env_template, local.env_template), SQL init scripts, TLS cert generator (gencerts.sh), and Docker assets (sysdc.yml, tlsdc.yml, oidcdc.yml, dbdc.yml).
    ├── docs/         All architectural and design documentation (only README.md belongs in the repo root).
    ├── setup.sh      Clones sibling shared/ and example/ repositories into <folder>/.
    └── vapp.sh       Unified Unix build and execution script.
```

Both native execution (`./vapp.sh`, via WSL `Ubuntu-26.04` on Windows) and containerized execution (`docker-compose.yml` / `Dockerfile`) are first-class supported paths. Never introduce a change that works in only one environment without calling it out and providing a fallback.

---

## 3. Core Operating Principles

1. **Do Not Break Interfaces:** Public Go package APIs, model metadata contracts, REST endpoint protocols (`/api/:tenant/...`), database schemas, and UI component props are treated as stable contracts. Any breaking change requires:
   - Explicit surfacing to the user before implementation, explaining impact and migration path.
   - A backward-compatible or additive strategy where feasible.
   - Updating both backend and frontend consumers in the same change set.
2. **Prefer Additive, Backward-Compatible Change:** Extend rather than replace when possible — add optional struct tags/fields, new helper functions, or new UI capabilities without rewriting working code unless explicitly requested or fixing a proven bug/security flaw.
3. **Read Before Writing:** Always inspect existing patterns in surrounding packages (error handling, metadata registration, persistence queries, logging calls, React state/hooks) and match them rather than introducing foreign idioms.
4. **Small, Reviewable Diffs:** Prefer focused, scoped changes over sweeping refactors. Do not opportunistically refactor unrelated code in the same edit; note follow-up suggestions separately.
5. **Security, Performance, and Reliability by Default:** Apply the checklists in §6 to every non-trivial change and proactively flag out-of-scope risks you discover without unilaterally fixing unrelated files.
6. **Update Docs, Models, and UI Together:** A change is not complete if it leaves stale metadata definitions, out-of-sync UI handling, or outdated documentation in `docs/` or `README.md`.

---

## 4. Go Backend Standards

### Conventions
- Follow standard Go idioms and match existing repository patterns.
- **Dependency Injection & State:** Prefer explicit dependency passing over uncoordinated globals; follow `dmodelcore` and `persistence` registry conventions when working with domain models.
- **Context Propagation:** Pass `context.Context` (carrying tenant and identity awareness via `core`) through all I/O and persistence calls; never store contexts in structs.
- **Transaction & Hook Boundaries:** Never pass or smuggle `*sql.Tx` via `context.Context` or across package/pipeline boundaries. `Before*` hooks are strictly for validation/normalization and `After*` hooks are strictly for non-transactional post-commit side effects — neither shall ever share a DB transaction with `modules/base` CRUD execution. Multi-row atomic domain operations (e.g., `sr/transfer`, `user_password`) must own a single explicit transaction inside a dedicated module handler intercepted in `Module.Execute`, never inside lifecycle hooks.
- **Error Handling:** Handle every error explicitly (`if err != nil`), wrap with meaningful context (`fmt.Errorf("...: %w", err)`), and use `errors.Is`/`errors.As` rather than string matching. Never silently discard errors (`_ = err`) or panic in request-handling paths.
- **Concurrency:** Ensure goroutines have a clear lifecycle bounded by context cancellation or explicit shutdown; never hold locks across I/O or spawn unbounded per-request goroutines.
- **Logging:** Always use the repository's `logging` package (`slog`-based structured logging); never use `fmt.Println` in production code paths.
- **Configuration:** Load via environment variables and tenant config structs (`core.TenantConfig`), validated at startup with documented defaults.
- **Public/Private File Split (`xxxxx.go` vs. `xxxxxp.go`):** For each Go source unit `<name>.go` in core/runtime packages (`core`, `common`, `logging`, `dmodelcore`, `persistence`, `modules/*`, `thesvcs`, `runner`), keep exported declarations (`type`, `const`, `var`, `func`, and exported methods) in `<name>.go`, and place unexported/private declarations, helper types, vars, consts, functions, and unexported methods in `<name>p.go` (exempting `init.go`, `errorcodes.go`, `main.go`, `dmodels/*`, `../example/*`, and `vapp_test/*_test.go`).
- **Metadata & Shared Constants Over Hardcoded Literals:** Declare entity access/channel guardrails via `shared.HasAccessControl` on the model struct and resolve entity aliases via `DomainModule.ResolveEntityTable` instead of ad-hoc token maps or hardcoded alias switches; always reuse `shared.QueryKey*`, `shared.Op*`, `shared.Param*`, `core.*_ATTR_NAME`, and `common.MinPasswordLength` instead of repeating raw protocol, validation, or query strings across functions or packages.
- **Single-Source Shared Utilities:** Consolidate cross-plane and cross-module helpers into one canonical utility instead of duplicating logic across services or parallel entity types (e.g., `core.ResolveActor`, `core.ResolveLimitPerFetch`, `core.ResolvePageSize`, `TenantConfig.HasModule`, `modules.ResolveTenant`, `modules/password*.go`, and `thesvcs/utilsp.go`). Remove dead types, helper stubs, and debug output (`fmt.Printf`/`fmt.Println`) immediately.
- **Explicit Password & Auth Contracts:** Keep credential payloads explicit and uniform (`password` for login; `currentPassword`/`newPassword` for self-service change-password; dedicated `POST /api/:mnemonic/admin/set-password` with `{ targetType, id, newPassword }` for admin resets). Never rewrite raw HTTP JSON bodies as a CRUD middleware workaround for password resets (only `hashInitialUserPasswords` on initial `POST /u` and `POST /scu` user creation transforms inline initial passwords), never compare salted bcrypt hashes using string equality (`==` / `strings.EqualFold` — always verify plaintext via `common.VerifyPassword` against history), and never double-query or double-verify passwords within one request.

### Model-Driven & API Stability
- **3-Verb REST Pipeline:** Domain models automatically drive `GET`, `POST` (unified deep-diff upserts for single entities or collections), and `DELETE` (universal soft-delete) via `modules/base/`. Preserve existing response envelopes (`PagedResult`, hydration rules, `X-Session-TTL` headers).
- **Persistence Conventions:** Respect row-level multi-tenancy, optimistic concurrency control (versioned updates), UTC date normalization, and relationship conventions (`belongs_to`, `has_many`, and `schemaa.a_b` bridge tables).
- **Non-Destructive Additive DDL Evolution:** Incremental schema migrations (`translatetodb`, default when `-full`/`-drop` are omitted) MUST be strictly additive/expand-only. Never emit `DROP TABLE` or `DROP COLUMN` on live (`<schema>.*`), audit (`<schema>_a_.*`), OLAP spool (`olap.*`), or OLAP target (`<schema>_o_.*`) tables; retain removed objects in `translatedtodb_snapshot.json` (relaxing removed `NOT NULL` columns without default on both live and OLAP tables) and fail fast on new `NOT NULL` columns, `NULL → NOT NULL` tightening, narrowing, incompatible type changes, or dialect changes.

### Refactoring & Review Targets to Watch For
- N+1 queries (use `HydrateEntities` batch hydration instead of queries in loops), missing indexes, or unbounded queries without pagination.
- Missing context timeouts on outbound HTTP, LLM, or DB calls.
- Resource leaks: always verify `defer Close()` on HTTP bodies, SQL rows, files, and connections.

---

## 5. React Frontend Standards (`theui/`)

### Conventions
- **Stack:** React 18 (`react`, `react-dom`) built with Vite (`vite.config.js`), written in modern JavaScript/JSX. Do not introduce heavy third-party state libraries or unapproved dependencies when native React hooks/context and existing workspace patterns suffice.
- **Model-Driven UI:** Forms, projection grids, and workspaces render dynamically from backend runtime schema metadata (`describe_entity`, field constraints, virtual projections). Avoid hardcoding entity-specific schemas in the UI when metadata-driven rendering applies.
- **Component Design:** Use functional components and hooks. Ensure `useEffect` hooks have accurate dependency arrays, proper cleanup, and request cancellation where appropriate.
- **Session & Auth Integration:** Respect the global `fetch` interceptor for `HttpOnly` cookie auth (`auth_token`), `X-Session-TTL` sliding-window countdown updates, and in-place 401 re-authentication modals without losing user tab/form state.
- **Accessibility & UX:** Use semantic HTML, proper ARIA attributes, and keyboard navigability for forms, grids, and modals.

### Refactoring & Review Targets to Watch For
- Unnecessary re-renders from unstable inline object/function props or missing memoization (`useMemo`/`useCallback`).
- XSS risks: never render unvalidated or unsanitized user/LLM content via `dangerouslySetInnerHTML`.
- Breaking shared UI components (`Modal`, grids, form controls, Jeeboombaa chat widgets) without checking all call sites across `theui/theapp/src/` (and keeping `theui/theadmin/src/` and `theui/theself/src/` strictly isolated with zero shared React code).

---

## 6. Cross-Cutting Checklists

### Security
- **Authoritative Server Validation:** Validate inputs and model constraints at server trust boundaries (`thesvcs`, `modules/base/`, `persistence`); client-side validation is for UX only.
- **Tenant Isolation:** Never bypass row-level tenant filtering or server-side authorization checks. Remember that in `-local` / `-ollama` agent mode, only LLM inference runs locally — all CRUD and tool executions still route through `-serverUrl` (`thesvcs`).
* **Secrets Management:** Never hardcode secrets, API keys, or passwords in code, logs, or committed config. Use environment variables (`VAPP_JWT_KEY`, `VAPP_SYSPASSWORD`, `VAPP_*_API_KEY`) or tenant config (`gemini_api_key`, `claude_api_key`, `openai_api_key`, `oidc.client_secret_env`).
- **SQL Safety:** Use parameterized queries via the `persistence` engine exclusively; never string-concatenate SQL.
- **Auth & Cookies:** Preserve `HttpOnly`, `Secure`, `SameSite`, and `HS256` pinning when touching session/JWT code in `thesvcs`.

### Performance
- Avoid N+1 DB queries and sequential network calls that can be batched.
- Keep API payloads lean (suppress redundant tenant serialization on non-core entities and avoid deep nested child serialization in library/grid projections).
- Keep AI agent tool definitions compact (<600 tokens) by relying on JIT entity introspection (`execute_<module>_describe_entity`).

### Reliability
- Enforce timeouts and bounded retries on outbound network and LLM calls.
- Degrade gracefully on partial failures (e.g., LLM provider errors or validation rejections) by surfacing clear, actionable error messages rather than crashing the service or UI workspace.
- Ensure schema/DDL changes (`translatetodb` / `translatetodb -olap`) remain compatible with existing domain models and deployment rollouts.

---

## 7. Build, Verification & Execution Parity

Whenever verifying changes, always follow Rule #6:
1. **Build Verification:**
   - On Windows, always invoke `./vapp.sh` via WSL `Ubuntu-26.04` interactive bash from `<folder>/valluvapp` (which has Go `1.26.4` and Node.js `24`/npm installed): `wsl -d Ubuntu-26.04 bash -ic "cd <wsl_path_to_folder>/valluvapp && ./vapp.sh build [server|local|all]"`.
   - `./vapp.sh build server` compiles `./themain` and tenant hooks (`../example/buildt.sh`) into `../runtime/vapps.<os>.<arch>` and `../runtime/tenants/<mnemonic>/<mnemonic>.<os>.<arch>`.
   - `./vapp.sh build local` builds `theui/theapp` via Vite (`npm run build` → `theui/dist-app/`), stages assets into `theuserapp/dist/theapp`, and compiles `./theuserapp` into `../runtime/vappu.<os>.<arch>`. Build the admin console via `npm run build:admin` → `theui/dist-admin/` and the self-care portal via `npm run build:self` → `theui/dist-self/`.
2. **Safe Test Execution Policy:**
   - When verifying changes via `./vapp.sh <sysid> test`, execute **only** non-destructive tests that perform **no DDL changes, no database data mutations, no volume/load tests, and no tenant creation** (pass an explicit filter via `./vapp.sh <sysid> test "TestA,TestB"`). Only run isolated user or password management checks when explicitly needed for password-flow verification.
3. **Native & Container Parity:**
   - If a change introduces a new environment variable, port, or config file, update `zexec/*.env_template`, `Dockerfile`, `docker-compose.yml`, and `README.md` together.
   - Ensure multi-stage Docker builds stay minimal and do not leak build-time secrets or dev dependencies into runtime images.

---

## 8. Agentic Constraints

  - Keep the token counts optimal.
  - Analysis should be to the point, precise, concise; no verbosity for the sake of being verbose
  - Use the appropriate model for the task at hand instead of using the best models
