# ValluvApp CLI, Utilities & Configuration Guide

This reference covers all build scripts, Docker Compose helpers, TLS tooling, central server CLI commands (`vapps`), desktop client (`vappu`), environment variables, and logging overlays. For high-level architecture, see [README.md](../README.md) and [docs/ARCHITECTURE.md](ARCHITECTURE.md).

> [!NOTE]
> **Illustrative Example Values:** Hostnames (`localhost`, `127.0.0.1`), ports (`8080`, `9180`, `9280`, `9443`), and `<sysid>` / `<mnemonic>` examples below are illustrative defaults from `zexec/`. Substitute your deployment's actual values as needed.

---

## 1. Prerequisites & Windows WSL Convention

- **Shell Environment:** Native Linux/macOS/Unix, or **WSL (`Ubuntu-26.04`)** on Windows (all build and runner scripts are standardized on Unix `.sh` scripts).
- **Go:** `1.26.4+` with CGO enabled. **Strict Server/Hook Parity:** `vapps` and all tenant hook executables must be compiled with the **exact same Go version down to the minor and patch release** (e.g., both built on Go `1.26.8`).
- **Node.js & npm:** `Node.js 24+` with `npm`.
- **OpenSSL:** `3.5+` (required only when generating self-signed ML-KEM/P-384 local TLS certificates via `zexec/gencerts.sh`).
- **Database:** PostgreSQL, MySQL, or MariaDB.
- **Docker:** Docker Engine / Docker Compose v2 (for containerized stacks).

On Windows hosts, always invoke shell scripts from `<folder>/valluvapp` inside WSL interactive bash so Go and Node.js are loaded onto `PATH`:
```bash
wsl -d Ubuntu-26.04 bash -ic "cd <wsl_path_to_folder>/valluvapp && ./vapp.sh build all"
```

---

## 2. Development Workspace vs. Production Deployment Layout

In development, `./vapp.sh` and `../example/buildt.sh` build binaries into `../runtime/` (sibling to `shared/`, `valluvapp/`, and `example/`). In production, everything runs from a single `<deploy_root>/` directory:

- `<deploy_root>/vapps.<os>.<arch>`: Central server & CLI runner (`./themain`).
- `<deploy_root>/tenants/<mnemonic>/<mnemonic>.<os>.<arch>` (addressed via `VAPP_TENANT_DIR`): Out-of-process tenant hook binary compiled via `../example/buildt.sh`, alongside `logging.json`, `theme.css`, and `batch/{incoming,processing,finished,failed}`. Source files stay isolated under `../example/<mnemonic>/`.
- `<deploy_root>/vappu.<os>.<arch>`: Desktop client embedding `theui/theapp` (`./theuserapp`).
- `<deploy_root>/<sysid>.env`, optional `logging.json`, and `logs/` (or `VAPP_LOG_DIR`): Environment profile, logging overlay, and rotating logs.

Target platforms compiled by `./vapp.sh build` and `../example/buildt.sh`: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`.

---

## 3. Unified Build & Runner Scripts (`./vapp.sh` & `../example/buildt.sh`)

```bash
./vapp.sh build [server|local|all]        # Compile binaries (defaults to all)
./vapp.sh geni18n [-strict] [args...]     # Sync UI grid.json from schemas & OLAP catalogs
./vapp.sh <sysid> run <command> [flags]   # Run a vapps CLI command under <sysid>.env
./vapp.sh <sysid> test ["CSV"] [flags]    # Run vapp_test (-count=1 -v -timeout=30m; CSV -> -run)
./vapp.sh local run [vappu-flags...]      # Run desktop host vappu.<os>.<arch>
./vapp.sh run docker [--tls]              # Start DBs (dbdc.sh) and rebuild/restart app stack (sysdc.sh)
```

### Build Targets
```bash
./vapp.sh build all             # Build server + tenant hooks + UI + desktop client (default)
./vapp.sh build server          # Build vapps.<os>.<arch> and invoke ../example/buildt.sh all
./vapp.sh build local           # Run geni18n (skip with SKIP_GENI18N=1), Vite build (theapp), stage assets, build vappu.<os>.<arch>
../example/buildt.sh [dir|all]  # Build one tenant hook (e.g. ../example/buildt.sh <mnemonic>) or all under ../example/
```
*(Build the admin console and customer self-care portal inside `theui/` via `npm run build:admin` → `theui/dist-admin/` and `npm run build:self` → `theui/dist-self/`.)*

### Running `vapp_test`
```bash
# Run selected tests (comma-separated regex patterns mapped to -run "A|B"):
./vapp.sh syspgmamy test "TestGenI18n_,TestSearchColumns_"
./vapp.sh syspgmamy test "TestTLS"

# Run the entire vapp_test suite:
./vapp.sh syspgmamy test
```

---

## 4. Docker Compose & Local Self-Signed TLS (`zexec/`)

### Database Stack (`./zexec/dbdc.sh`)
```bash
./zexec/dbdc.sh [up|down|pull|status|all] [options]
```
Creates the external Docker network `anbbvanet` (if missing) and manages the 6 database containers from `zexec/dbdc.yml`:
- `postgres` (`localhost:5432`, PostgreSQL 18) and `lpostgres` (`localhost:5532`)
- `mysql` (`localhost:3306`, MySQL 9) and `lmysql` (`localhost:3406`)
- `mariadb` (`localhost:3316`, MariaDB 13) and `lmariadb` (`localhost:3416`)

### Application Stack (`./zexec/sysdc.sh`)
```bash
./zexec/sysdc.sh [--tls] [build|up|down|scale N|all]
```
Launches `thesvcs`, `theadminsvcs` (`startadmin`), `theselfsvcs` (`startself`), `olaploader` (`loadolap`), `theui-1`, `theui-2`, `theadmin`, `theself`, and `oidc-mock` (`:8085`, `zexec/oidcdc.yml`), mounting `../runtime/{tenants,logs,logging.json,system.env}` (and `../runtime/certs/` in TLS mode):

| Mode | Command | Business UI (`theapp`) | Admin Console (`theadmin`) | Self-Care UI (`theself`) | Transport Security |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Plain HTTP (default)** | `./zexec/sysdc.sh up` (or `all`) | `http://localhost:9180/<mnem>/theapp/` (`:9181` secondary) | `http://localhost:9380/<mnem>/theadmin/` | `http://localhost:9580/<mnem>/theself/` | Plain HTTP across Nginx and Go backends (local dev default) |
| **E2E TLS 1.3 (`--tls`)** | `./zexec/sysdc.sh up --tls` (or `all --tls`, or `VAPP_TLS=true`) | `https://localhost:9443/<mnem>/theapp/` (`:9444` secondary) | `https://localhost:9343/<mnem>/theadmin/` | `https://localhost:9543/<mnem>/theself/` | Leg 1: TLS 1.3 + `SecP384r1MLKEM1024`/`X25519MLKEM768`<br/>Leg 2: TLS 1.3 + strict ML-KEM + `TLS_AES_256_GCM_SHA384` + mTLS (`zexec/tlsdc.yml`) |

Other `sysdc.sh` commands:
- `./zexec/sysdc.sh build`: Sequentially builds `valluvapp/thesvcs:latest`, `valluvapp/theui:latest`, `valluvapp/theadmin:latest`, and `valluvapp/theself:latest`.
- `./zexec/sysdc.sh scale N`: Scales `thesvcs` to `N` replicas (pass `--tls` if running in TLS mode).
- `./zexec/sysdc.sh down`: Stops and removes the `anbbvas` application containers.

### Local Self-Signed Certificate Generator (`./zexec/gencerts.sh`)
```bash
./zexec/gencerts.sh [--force] [certs_dir]
```
Uses OpenSSL 3.5+ to generate an **ECDSA P-384 (`secp384r1`) / SHA-384** certificate bundle under `../runtime/certs/` (or `VAPP_CERTS_DIR`), automatically invoked by `./zexec/sysdc.sh --tls` if missing:
- `local-ca.crt` / `local-ca.key`: Self-signed Root CA (`CN=Valluvapp-Local-CA`, `CA:TRUE`).
- `nginx-edge.crt` / `nginx-edge.key`: Edge server cert (`SAN: DNS:localhost,IP:127.0.0.1,IP:::1`).
- `backend.crt` / `backend.key`: Backend server cert (`SAN: DNS:thesvcs,DNS:theadminsvcs,DNS:theselfsvcs,DNS:localhost,IP:127.0.0.1,IP:::1`).
- `nginx-client.crt` / `nginx-client.key`: mTLS client cert (`CN=nginx-proxy`, `clientAuth`).

Set `VAPP_TLS_EXTRA_SANS="DNS:dev.local,IP:192.168.1.10"` before running `--force` to include additional hostnames or IPs.

---

## 5. Desktop Client (`vappu`)

`vappu.<os>.<arch>` embeds `theui/theapp` and relays all REST/CRUD/tool/audit calls to `-serverUrl`.

> [!WARNING]
> **`-serverUrl` is Required in ALL Modes:** Even with `-local` / `-ollama`, only LLM inference runs locally on Ollama; `vappu` holds no database connection and relies on `-serverUrl` for all persistence and domain logic.

```bash
# Remote Mode (inference & CRUD on central server):
./vapp.sh local run -remote -serverUrl http://localhost:9180

# Local Ollama Mode (on-device LLM, CRUD relayed to central server):
./vapp.sh local run -local -modelId gemma4:e4b -serverUrl http://localhost:9180

# Against self-signed HTTPS Nginx (--tls) or direct mTLS backend:
../runtime/vappu.linux.amd64 -local \
  -serverUrl https://localhost:9443 \
  -tlsCaFile ../runtime/certs/local-ca.crt
```

Configuration precedence: **CLI flags > OS environment > `.env` file** (`local.env` or `vappu.env`, or `VAPP_LOCAL_ENV=<filename>` discovered via `shared.LoadEnvFromFile`; see `zexec/local.env_template`).

| Flag | Env Variable | Default | Description |
| :--- | :--- | :--- | :--- |
| `-remote` | — | `true` (if no `-local`) | Use backend `agent` module at `-serverUrl` |
| `-local`, `-ollama` | `VAPP_OLLAMA` | `false` | Run DataAgent & AnalyticAgent locally via Ollama |
| `-serverUrl` | `VAPP_SERVER_URL` | `http://127.0.0.1:8000` | Central server base URL (HTTP or HTTPS) |
| `-tlsCaFile` | `VAPP_TLS_CA_FILE` | `""` | Root CA PEM file for trusting self-signed HTTPS `-serverUrl` |
| `-tlsCertFile` | `VAPP_TLS_CLIENT_CERT_FILE` | `""` | Client certificate PEM for mTLS upstream connections |
| `-tlsKeyFile` | `VAPP_TLS_CLIENT_KEY_FILE` | `""` | Client private key PEM for mTLS upstream connections |
| `-uiPort` | `VAPP_UI_PORT` | `11080` | Port for embedded web UI (`http://127.0.0.1:<uiPort>`) |
| `-aiPort` | `VAPP_AI_PORT` | `11180` | Port for managed local Ollama daemon |
| `-modelId` | `VAPP_MODEL_ID` / `VAPP_LLM_MODEL` | `gemma4:26b-it-q4_K_M` | Shared local Ollama model identifier |
| `-dataModelId` | `VAPP_DATA_LLM_MODEL` | `""` | DataAgent local model override |
| `-olapModelId` | `VAPP_OLAP_LLM_MODEL` | `""` | AnalyticAgent local model override |
| `-tenantsDir` | `VAPP_TENANT_DIR` | `""` (auto-discovery) | Custom folder for per-tenant `theme.css` overrides (auto-discovers `tenants/<mnemonic>/theme.css`) |
| `-ollamaMaxPulls` | `VAPP_OLLAMA_MAX_PULLS` | `1` | Max concurrent Ollama model pulls |
| `-ollamaNumParallel` | `VAPP_OLLAMA_NUM_PARALLEL` | `1` | Max parallel Ollama inference requests |
| `-ollamaMaxLoadedModels` | `VAPP_OLLAMA_MAX_LOADED_MODELS` | `1` | Max simultaneously loaded Ollama models |
| `-ollamaNoUpdate` | `VAPP_OLLAMA_NO_UPDATE` | `true` | Disable Ollama self-update checks |

`vappu` also honors `VAPP_LOCAL_INFERENCE_URL`, `VAPP_DATA_LOCAL_INFERENCE_URL`, and `VAPP_OLAP_LOCAL_INFERENCE_URL` to point local inference at an external Ollama endpoint instead of the managed daemon.

---

## 6. Central Server CLI (`vapps`)

```bash
./vapp.sh <sysid> run <command> [flags...]
```

- `<sysid>` selects `<sysid>.env` (falling back to `system.env`) discovered recursively via `core.FindAndLoadContents` from `.` (`../runtime/`). **System IDs must be lowercase and start with `sys`** (e.g. `syspgmamy`), whereas tenant mnemonics must never start with `sys`.
- Operational commands prompt for `VAPP_SYSPASSWORD` on interactive TTYs; diagnostic commands (`help`, `version`, `healthcheck`) and `geni18n` execute immediately without `VAPP_SYSPASSWORD`.

### Built-In Diagnostic Commands
- **`help [all | * | <command>...]`**: Displays available commands and flags (`./vapp.sh syspgmamy run help all`).
- **`version`**: Displays `Name`, `Version`, `BuiltAt`, and `GoVersion`.
- **`healthcheck [-port 9280] [-v]`**: Zero-DB HTTP/HTTPS probe to `http(s)://127.0.0.1:<port>/health`. Uses HTTPS when `VAPP_TLS_CERT_FILE`/`VAPP_TLS_KEY_FILE` are set, trusts `VAPP_TLS_CA_FILE` (or `VAPP_TLS_CLIENT_CA_FILE`), and presents `VAPP_TLS_HEALTH_CERT_FILE`/`VAPP_TLS_HEALTH_KEY_FILE` (or `VAPP_TLS_CLIENT_*`) for mTLS. Intended to run with `VAPP_REQUIRE_SYSCONTEXT=false`:
  ```bash
  VAPP_REQUIRE_SYSCONTEXT=false ../runtime/vapps.linux.amd64 healthcheck -port 9280 -v
  ```

### Registered Runner Commands

#### 1. `startsvcs`
Starts the business-plane REST API gateway (`thesvcs`):
- `<-port>` (env `VAPP_SVCS_PORT`, default `9280`): Listen port.
- `[-mode]` (env `VAPP_GIN_MODE`, default `release`): `release`, `debug`, or `test`.
- `[-defaultLocale]` (env `VAPP_DEFAULT_LOCALE`, default `""`): Default locale.
- `[-recover]` (env `VAPP_GIN_RECOVER`, default `true`): Gin panic recovery middleware.
```bash
./vapp.sh syspgmamy run startsvcs -port 9280 -mode release
```

#### 2. `startadmin`
Starts the isolated tenant administration control-plane server (`core` module + read-only `batch` runs; local admin auth only):
- `<-port>` (env `VAPP_ADMIN_PORT`, default `9480`): Listen port.
- `[-mode]`, `[-defaultLocale]`, `[-recover]`: Same defaults as `startsvcs`.
```bash
./vapp.sh syspgmamy run startadmin -port 9480
```

#### 2b. `startself`
Starts the isolated customer self-care REST + chat gateway (`theselfsvcs`, `/api/:mnemonic/sc/*`, `REALM_SELF`):
- `<-port>` (env `VAPP_SELF_PORT`, default `9680`): Listen port.
- `[-mode]`, `[-defaultLocale]`, `[-recover]`: Same defaults as `startsvcs`.
```bash
./vapp.sh syspgmamy run startself -port 9680
```

#### 3. `translatetodb`
Generates dialect-tailored SQL DDL (`Postgres`, `MySQL`, `MariaDB`) from domain models and optionally executes them:
- `[-outpath]` (default `"./ddls"`): Output root for timestamped SQL folders and `translatedtodb_snapshot.json`.
- `[-outsuffix]` (default `"20060102-150405"`): Go `time.Format` timestamp suffix.
- `[-delta]` (default when `-full` and `-drop` are omitted): Non-destructive incremental expand-only migration assembling prior `translatedtodb_snapshot.json` state.
- `[-full]` (default `false`): Full DDL generation from scratch.
- `[-drop]` (default `false`): Emit `DROP` statements before creation (implies `-full`).
- `[-olap]` (default `false`): Also generate OLAP spool (`olap.<schema>_<table>`), E+T triggers, and `<schema>_o_.*` analytical DDLs.
- `[-execute]` (default `false`): Execute generated DDL against configured OLTP/OLAP databases.
```bash
./vapp.sh syspgmamy run translatetodb -drop -olap -execute   # Full bootstrap
./vapp.sh syspgmamy run translatetodb -delta -olap           # Incremental dry-run
./vapp.sh syspgmamy run translatetodb -delta -olap -execute  # Apply incremental delta
```

#### 4. `managetenant`
Provisions and updates tenants, users, and passwords:
- `<-action>`: `add-tenant` | `update-tenant` | `remove-tenant` | `add-user` | `change-password`.
- `<-mnemonic>`: Tenant mnemonic (lowercase, cannot start with `sys`).
- `[-name]`, `[-config]` (JSON file), `[-meta]` (JSON object string): Tenant metadata (required for `add-tenant`).
- `[-firstName]`, `[-lastName]`, `[-email]`, `[-primaryPhone]`, `[-secondaryPhone]`: Admin/user profile fields.
- `[-username]`: Target `UserId` (required for `add-user`; defaults to mnemonic for `change-password`).
- `[-since]`, `[-till]`: Effective window (`YYYY-MM-DD`).
```bash
./vapp.sh syspgmamy run managetenant -action add-tenant -mnemonic <mnemonic> -name "Tenant Name" -config ../example/<mnemonic>/<mnemonic>.json -meta '{"Domicile":"IN"}' -firstName Admin -lastName User -email admin@example.com -primaryPhone 9999999999
```

#### 5. `runbatch`
Offline tenant-isolated batch ingestion from `<VAPP_TENANT_DIR>/<mnemonic>/batch/incoming` (`csv`, `json`, `ndjson`) with `.ckpt` checkpoint recovery:
- `<-mnemonic>`: Target tenant mnemonic.
- `[-module]`, `[-entity]`, `[-dir]` (overrides `VAPP_TENANT_DIR`), `[-workers]` (default `4`), `[-chunkSize]` (default `50`), `[-force]` (`false`), `[-json]` (`false`).
- **Exit codes:** `0` (`COMPLETED`/`NOOP`), `1` (`FAILED`), `2` (`PARTIAL`), `3` (`INTERRUPTED`).
```bash
./vapp.sh syspgmamy run runbatch -mnemonic <mnemonic> -workers 4 -chunkSize 50 -json
```

#### 6. `loadolap`
Standalone **L (Load)** worker draining `olap.<schema>_<table>` on `VAPP_OLTP_*` into `<schema>_o_.<table>` on `VAPP_OLAP_*`:
- `[-once]` (`false`), `[-interval]` (default `5s` / `VAPP_OLAP_SYNC_INTERVAL`), `[-batch]` (`500`), `[-batchDelay]` (`0s`), `[-modules]` (CSV filter).
```bash
./vapp.sh syspgmamy run loadolap -once
```

#### 7. `geni18n`
Offline schema & OLAP i18n key extractor syncing `theui/theapp/src/locales/<lang>/grid.json` (and `theui/theself/src/locales/<lang>/grid.json` with `-customer`) across `en`, `de`, `es`, `fr`, and `ta`:
- `[-locales]` (default `"theui/theapp/src/locales"`), `[-customer]` (`false`), `[-strict]` (`false`), `[-olap-dir]` (CSV custom catalog dirs), `[-no-prune]` (`false`).
```bash
./vapp.sh geni18n -strict
```

---

## 7. Other Repository Helper Scripts

| Script | Purpose |
| :--- | :--- |
| `./setup.sh [--ssh]` | Clones sibling `../shared` and `../example` repositories and initializes `../runtime/`. |
| `./testvolumes.sh [sysid\|env_file]` | Runs the 15-year volume/RBAC suites (`TestVolumes_HCProvider`, `TestVolumes_HCPayer*`, `TestVolumes_FINRBank`) followed by self-care user provisioning (`TestSelf_ProvisionThirtyPercent`). |
| `./genddl.sh <sysid>` | Legacy helper wrapper; prefer `./vapp.sh <sysid> run translatetodb -drop -execute` (or `-delta`). |

---

## 8. Environment Variables & Layered `logging.json`

See [zexec/system.env_template](../zexec/system.env_template) and [zexec/local.env_template](../zexec/local.env_template) for copy-ready templates.

### Key `VAPP_*` Environment Variables
- **Core & Runtime:** `VAPP_SYSID`, `TZ`, `VAPP_DEFAULT_LOCALE`, `VAPP_TENANT_DIR`, `VAPP_LOG_DIR`, `VAPP_SHOW_STARTUP_LOGS`, `VAPP_MCSV` (enabled domain modules CSV, default `hcpayer,hcprovider,finrbank`; `core,batch,agent` auto-enabled), `VAPP_PTMD` (max path depth, default `8`), `VAPP_REQUIRE_SYSCONTEXT` (defaults to `true`; set `false` for offline `geni18n`/`healthcheck`).
- **Security & HTTP/IPC:** `VAPP_JWT_KEY`, `VAPP_SYSPASSWORD`, `VAPP_SVCS_PORT` (`9280`), `VAPP_ADMIN_PORT` (`9480`), `VAPP_SELF_PORT` (`9680`), `VAPP_GIN_MODE` (`release`), `VAPP_GIN_RECOVER` (`true`), `VAPP_TRUSTED_PROXIES` (defaults to loopback + RFC1918; set `none`/`-` to disable), `VAPP_IPC_NET`, `VAPP_IPC_ADDR`, `VAPP_HOOK_RELOAD_INTERVAL_MINUTES` (`1`–`10`, default `10`, `<0` disables), `VAPP_HOOK_CB_THRESHOLD` (`5`, `<=0` disables), `VAPP_HOOK_CB_COOLDOWN_SECONDS` (`15`), `VAPP_RATE_LIMIT_ENABLED` (`true`), `VAPP_RATE_LIMIT_{RPS,BURST,USER_RPS,USER_BURST,LR_RPS,LR_BURST,LR_USER_RPS,LR_USER_BURST,AUTH_RPS,AUTH_BURST,AUTH_TENANT_RPS,AUTH_TENANT_BURST}`.
- **TLS 1.3, PQC & mTLS:**
  - `VAPP_TLS_CERT_FILE`, `VAPP_TLS_KEY_FILE`: Opt-in server cert/key PEM paths for `startsvcs`/`startadmin`/`startself` (plain HTTP when unset; fails closed if partial).
  - `VAPP_TLS_CLIENT_CA_FILE`: Optional CA PEM enabling mTLS (`RequireAndVerifyClientCert`).
  - `VAPP_TLS_PQC_STRICT`: Default `true` when TLS is enabled; restricts key exchange to `SecP384r1MLKEM1024`, `X25519MLKEM768`, `SecP256r1MLKEM768`.
  - `VAPP_TLS_CA_FILE`, `VAPP_TLS_HEALTH_CERT_FILE`, `VAPP_TLS_HEALTH_KEY_FILE`, `VAPP_TLS_CLIENT_CERT_FILE`, `VAPP_TLS_CLIENT_KEY_FILE`: Client trust/mTLS credentials for `vapps healthcheck` and `vappu`.
- **Databases:** `VAPP_OLTP_{DBU,DBP,DBS,DBCS}` (mandatory), `VAPP_OLAP_{DBU,DBP,DBS,DBCS}` (optional; shares OLTP if unset), `VAPP_OLAP_SYNC_INTERVAL` (`5s`), `VAPP_LOG_{DBU,DBP,DBS,DBCS}` (optional async DB log sink).
- **AI / LLM (Precedence: `TenantConfig` > `VAPP_DATA_*` / `VAPP_OLAP_*` > Global `VAPP_*`; auto-detected `gemini > claude > chatgpt > ollama`):**
  - Global: `VAPP_GEMINI_API_KEY`, `VAPP_CLAUDE_API_KEY`, `VAPP_OPENAI_API_KEY`, `VAPP_LLM_MODEL`, `VAPP_LOCAL_INFERENCE_URL` (`http://localhost:11434`), `VAPP_EMBEDDING_MODEL`.
  - Per-Agent overrides: `VAPP_DATA_{GEMINI_API_KEY,CLAUDE_API_KEY,OPENAI_API_KEY,LLM_MODEL,LOCAL_INFERENCE_URL}` and `VAPP_OLAP_{...}`.

### Layered Logging (`logging.json`)
1. **Embedded Baseline (`logging/resources/logging.json`):** Compiled-in defaults (`max_size_mb: 64`, `max_backups: 8`, `max_age_days: 28`, `shorten_prefix_length: 1`, `code_forensics: true`, `include_std: true`, `reload_interval_minutes: 5` capped at `10`). `VAPP_LOG_DIR` and `VAPP_LOG_DBCS` are injected from env.
2. **External Global Overlay (`logging.json`):** Discovered via `core.FindAndLoadContents` from `.` (`../runtime/`) and merged on top of the baseline (specify only overridden keys/levels, e.g. `{"levels": {"agent": "DETAIL", "base": "INFO", "runner.olap": "INFO"}}`).
3. **Per-Tenant Additive Levels (`<VAPP_TENANT_DIR>/<mnemonic>/logging.json`):** Layered additively and hot-reloaded using 4-tier precedence: `Tenant Namespace > Global Namespace > Tenant Root > Global Root`.
