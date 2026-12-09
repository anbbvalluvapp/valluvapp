#!/bin/sh

show_help() {
    echo "Usage: $0 build [server|local|all]"
    echo "       $0 geni18n [-strict] [args...]"
    echo "       $0 <sysid> run [args...]"
    echo "       $0 <sysid> test [\"CSV\"] [go-test-flags...]"
    echo "       $0 local run [args...]"
    echo "       $0 run docker"
    echo ""
    echo "Commands:"
    echo "  build [server|local|all]        Build binaries (server, local, or all; defaults to all)"
    echo "  geni18n [-strict]               Sync UI locales/<lang>/grid.json from domain schemas & OLAP catalogs"
    echo "  <sysid> run [args...]           Run central server with specified sysid"
    echo "  <sysid> test [\"CSV\"] [flags]    Run vapp_test (-count=1 -v -timeout=30m; CSV maps to -run)"
    echo "  local run [args...]             Run lightweight desktop host (vappu)"
    echo "  run docker                      Start DB containers (dbdc.sh) and rebuild/restart app stack (sysdc.sh)"
    exit 1
}

if [ $# -eq 0 ] || [ "$1" = "help" ] || [ "$1" = "--help" ] || [ "$1" = "-h" ]; then
    show_help
fi

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
. "${SCRIPT_DIR}/common.sh"

# Discover server binary location:
# 1. Container mode: /app/vapps${BIN_EXT} or /app/vapps
# 2. Host mode: $DEPLOY_DIR/vapps${BIN_EXT}
# 3. Custom environment variable override: $SERVERAPP
if [ -z "$SERVERAPP" ]; then
    resolve_server_bin
    SERVERAPP="${VAPP_BIN}"
fi
LOCALAPP="${LOCALAPP:-${DEPLOY_DIR}/vappu${BIN_EXT}}"

do_run_server() {
    target_sysid="$1"
    shift

    # Determine execution directory:
    # If ../runtime exists (host workspace mode), run from inside ../runtime so <sysid>.env, logging.json, ./tenants, and ./logs are discovered directly.
    # Otherwise (container/standalone mode), run directly from SCRIPT_DIR (/app).
    RUN_DIR="${SCRIPT_DIR}"
    if [ -d "${RUNTIME_DIR}" ]; then
        RUN_DIR="${RUNTIME_DIR}"
    fi

    if [ ! -f "${SERVERAPP}" ]; then
        echo "Error: Server executable '${SERVERAPP}' not found."
        exit 1
    fi

    (
        cd "${RUN_DIR}" || exit 1
        VAPP_SYSID="${target_sysid}" exec "${SERVERAPP}" "$@"
    )
    exit $?
}

do_run_test() {
    target_sysid="$1"
    shift

    env_file=""
    if [ -f "${RUNTIME_DIR}/${target_sysid}.env" ]; then
        env_file="${RUNTIME_DIR}/${target_sysid}.env"
    elif [ -f "${SCRIPT_DIR}/zexec/${target_sysid}.env" ]; then
        env_file="${SCRIPT_DIR}/zexec/${target_sysid}.env"
    elif [ -f "${SCRIPT_DIR}/${target_sysid}.env" ]; then
        env_file="${SCRIPT_DIR}/${target_sysid}.env"
    else
        echo "Error: Environment profile '${target_sysid}.env' not found in '${RUNTIME_DIR}', '${SCRIPT_DIR}/zexec', or '${SCRIPT_DIR}'."
        exit 1
    fi

    csv_patterns=""
    if [ $# -gt 0 ]; then
        case "$1" in
            -*) ;;
            *)
                csv_patterns="$1"
                shift
                ;;
        esac
    fi

    run_regex=""
    if [ -n "${csv_patterns}" ]; then
        run_regex="$(printf '%s' "${csv_patterns}" | awk -F',' '{
            out = ""
            for (i = 1; i <= NF; i++) {
                gsub(/^[[:space:]]+|[[:space:]]+$/, "", $i)
                if ($i != "") {
                    out = (out == "" ? $i : out "|" $i)
                }
            }
            print out
        }')"
    fi

    (
        load_test_env "${env_file}"
        export VAPP_SYSID="${target_sysid}"
        cd "${SCRIPT_DIR}/vapp_test" || exit 1
        if [ -n "${run_regex}" ]; then
            exec go test -count=1 -v -timeout=30m -run "${run_regex}" "$@" .
        else
            exec go test -count=1 -v -timeout=30m "$@" .
        fi
    )
    exit $?
}

# 1. Build command: compilation is independent of runtime sysid
if [ "$1" = "build" ]; then
    shift
    target="${1:-all}"
    version=$(git describe --tags --always 2>/dev/null || echo "unknown")
    builtat=$(TZ="Asia/Kolkata" date +"%F_%T_%z" 2>/dev/null || date +"%Y-%m-%d_%H:%M:%S")
    goversion=$(go version 2>/dev/null | cut -d' ' -f3 || echo "unknown")

    build_server() {
        if [ ! -d "${SCRIPT_DIR}/../shared/shared" ] || [ ! -d "${SCRIPT_DIR}/../shared/dmodels" ]; then
            echo "Error: Sibling repository '${SCRIPT_DIR}/../shared' not found."
            echo "Run './setup.sh' (or clone https://github.com/anbbvalluvapp/shared into the parent folder) first."
            exit 1
        fi
        echo "Building Server applications (Linux & Darwin, amd64 & arm64)..."
        ensure_runtime_dir
        mkdir -p "${DEPLOY_DIR}"
        for pair in ${BUILD_TARGETS}; do
            os="${pair%/*}"
            arch="${pair#*/}"
            CGO_ENABLED=0 GOOS="${os}" GOARCH="${arch}" go build -ldflags "-X main.GoVersion=${goversion} -X main.Version=${version} -X main.BuiltAt=${builtat}" -o "${DEPLOY_DIR}/vapps.${os}.${arch}" ./themain
            if [ $? -ne 0 ]; then
                echo "Error building ${os}/${arch} Server application."
                exit 1
            fi
            echo "Server binary built: ${DEPLOY_DIR}/vapps.${os}.${arch} (${os}/${arch})"
        done

        # Dynamically discover and build tenant hook executables from sibling example/ repo (or VAPP_TENANTS_REPO)
        TENANTS_REPO="${VAPP_TENANTS_REPO:-${SCRIPT_DIR}/../example}"
        if [ -f "${TENANTS_REPO}/buildt.sh" ]; then
            echo "Building tenant hook executables via ${TENANTS_REPO}/buildt.sh..."
            DEPLOY_DIR="${TENANT_DEPLOY_DIR}" "${TENANTS_REPO}/buildt.sh" all
            if [ $? -ne 0 ]; then
                echo "Error building tenant hook executables."
                exit 1
            fi
        else
            echo "Note: Tenant hook repository '${TENANTS_REPO}' not found; skipping tenant hook build (run './setup.sh' to clone example tenants)."
        fi
    }

    build_local() {
        if [ "${SKIP_GENI18N:-0}" != "1" ] && [ -x "${SERVERAPP}" ]; then
            echo "Syncing UI grid i18n catalogs (geni18n)..."
            VAPP_REQUIRE_SYSCONTEXT=false "${SERVERAPP}" geni18n -locales "${SCRIPT_DIR}/theui/theapp/src/locales" || exit 1
            if [ -d "${SCRIPT_DIR}/theui/theself/src/locales" ]; then
                VAPP_REQUIRE_SYSCONTEXT=false "${SERVERAPP}" geni18n -customer -locales "${SCRIPT_DIR}/theui/theself/src/locales" || exit 1
            fi
        fi
        echo "Building deployable web frontend (theui)..."
        (
            cd "${SCRIPT_DIR}/theui" || exit 1
            if [ ! -d "node_modules" ]; then
                echo "[System] node_modules not found in theui. Installing frontend dependencies..."
                npm install || exit 1
            fi
            npm run build || exit 1
        ) || {
            echo "Error: Frontend Vite build failed."
            exit 1
        }
        echo "Staging UI assets into theuserapp/dist/theapp..."
        rm -rf "${SCRIPT_DIR}/theuserapp/dist"
        mkdir -p "${SCRIPT_DIR}/theuserapp/dist/theapp"
        cp -r "${SCRIPT_DIR}/theui/dist-app/"* "${SCRIPT_DIR}/theuserapp/dist/theapp/"
        echo "Building lightweight local desktop executables (Linux & Darwin, amd64 & arm64, pure client, zero server bloat)..."
        ensure_runtime_dir
        mkdir -p "${DEPLOY_DIR}"
        for pair in ${BUILD_TARGETS}; do
            os="${pair%/*}"
            arch="${pair#*/}"
            CGO_ENABLED=0 GOOS="${os}" GOARCH="${arch}" go build -ldflags "-X main.GoVersion=${goversion} -X main.Version=${version} -X main.BuiltAt=${builtat}" -o "${DEPLOY_DIR}/vappu.${os}.${arch}" ./theuserapp
            if [ $? -ne 0 ]; then
                echo "Error building ${os}/${arch} local desktop application."
                exit 1
            fi
            echo "Local binary built: ${DEPLOY_DIR}/vappu.${os}.${arch} (${os}/${arch})"
        done
    }

    if [ "$target" = "local" ]; then
        build_local
    elif [ "$target" = "server" ]; then
        build_server
    else
        build_server
        build_local
    fi
    exit $?
fi

# 2. Offline i18n catalog sync command
if [ "$1" = "geni18n" ]; then
    shift
    if [ ! -x "${SERVERAPP}" ]; then
        echo "Error: ${SERVERAPP} binary not found. Run '$0 build server' first."
        exit 1
    fi
    VAPP_REQUIRE_SYSCONTEXT=false "${SERVERAPP}" geni18n -locales "${SCRIPT_DIR}/theui/theapp/src/locales" "$@" || exit 1
    if [ -d "${SCRIPT_DIR}/theui/theself/src/locales" ]; then
        VAPP_REQUIRE_SYSCONTEXT=false "${SERVERAPP}" geni18n -customer -locales "${SCRIPT_DIR}/theui/theself/src/locales" "$@" || exit 1
    fi
    exit 0
fi

# 3. Run command: sysid is the first parameter (<sysid> run [args...])
sysid="$1"
shift

if [ "$sysid" = "docker" ] || { [ "$sysid" = "run" ] && [ "$1" = "docker" ]; }; then
    if [ "$sysid" = "run" ]; then
        shift
    fi
    (
        cd "${SCRIPT_DIR}/zexec" || exit 1
        ./dbdc.sh && ./sysdc.sh down && ./sysdc.sh "$@"
    )
    exit $?
fi

if [ "$1" = "test" ]; then
    shift
    do_run_test "${sysid}" "$@"
fi

if [ "$1" = "run" ]; then
    shift
fi

if [ "$sysid" = "local" ]; then
    if [ -f "${LOCALAPP}" ]; then
        echo "Starting local desktop host (vappu)..."
        exec "${LOCALAPP}" "$@"
    else
        echo "Error: ${LOCALAPP} binary not found. Run '$0 build local' first."
        exit 1
    fi
fi

do_run_server "${sysid}" "$@"