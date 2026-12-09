#!/bin/sh
set -e

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
. "${SCRIPT_DIR}/common.sh"

show_help() {
    echo "Usage: $0 [sysid|env_file]"
    echo ""
    echo "Loads volume data, tenants, staff/RBAC/ops fixtures, and provisions self-care users."
    echo "Defaults to ${RUNTIME_DIR}/syspgmamy.env (falling back to ${RUNTIME_DIR}/system.env)."
    exit 0
}

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ] || [ "${1:-}" = "help" ]; then
    show_help
fi

if [ $# -gt 0 ] && [ -n "$1" ]; then
    if [ -f "$1" ]; then
        load_test_env "$1"
    elif [ -f "${RUNTIME_DIR}/$1.env" ]; then
        load_test_env "${RUNTIME_DIR}/$1.env"
    elif [ -f "${SCRIPT_DIR}/zexec/$1.env" ]; then
        load_test_env "${SCRIPT_DIR}/zexec/$1.env"
    else
        echo "Error: Environment file or sysid '$1' not found in '${RUNTIME_DIR}' or '${SCRIPT_DIR}/zexec'." >&2
        exit 1
    fi
else
    load_test_env
fi

# Disable HTTP rate limiting during high-throughput local volume seeding unless explicitly overridden
export VAPP_RATE_LIMIT_ENABLED="${VAPP_RATE_LIMIT_ENABLED:-false}"

cd "${SCRIPT_DIR}/vapp_test" || exit 1

go test -count=1 -timeout=30m -v -run "^TestVolumes_HCProvider$" .
go test -count=1 -timeout=30m -v -run "^TestVolumes_HCPayer" .
go test -count=1 -timeout=30m -v -run "^TestVolumes_FINRBank$" .
go test -count=1 -timeout=30m -v -run "^TestSelf_ProvisionThirtyPercent$" .
