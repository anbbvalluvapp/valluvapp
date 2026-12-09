#!/bin/sh
set -e

# Clones the sibling 'shared' and 'example' repositories alongside this 'valluvapp'
# checkout so the 3-repository workspace is immediately ready to build and run.

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PARENT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
GIT_BASE="${VAPP_GIT_BASE:-https://github.com/anbbvalluvapp}"
USE_SSH=0

show_help() {
    echo "Usage: $0 [--ssh] [--base <git-base-url>]"
    echo ""
    echo "Clones 'shared' and 'example' into the parent directory of 'valluvapp':"
    echo "  ${PARENT_DIR}/shared"
    echo "  ${PARENT_DIR}/example"
    echo ""
    echo "Options:"
    echo "  --ssh                 Clone using SSH (git@github.com:anbbvalluvapp)"
    echo "  --base <url>          Override Git base URL (default: https://github.com/anbbvalluvapp)"
    echo "  -h, --help            Show this help message"
    exit 0
}

while [ $# -gt 0 ]; do
    case "$1" in
        --ssh)
            USE_SSH=1
            shift
            ;;
        --base)
            GIT_BASE="$2"
            shift 2
            ;;
        -h|--help|help)
            show_help
            ;;
        *)
            echo "Unknown option: $1"
            show_help
            ;;
    esac
done

clone_repo() {
    repo="$1"
    target="${PARENT_DIR}/${repo}"

    if [ -d "${target}" ]; then
        echo "[SKIP] ${target} already exists."
        return 0
    fi

    if [ "$USE_SSH" -eq 1 ]; then
        url="git@github.com:anbbvalluvapp/${repo}.git"
    else
        url="${GIT_BASE%/}/${repo}.git"
    fi

    echo "[CLONE] ${url} -> ${target}"
    git clone "${url}" "${target}"
}

echo "Setting up AnBB valluvapp 3-repository workspace in: ${PARENT_DIR}"
clone_repo "shared"
clone_repo "example"

RUNTIME_DIR="${PARENT_DIR}/runtime"
mkdir -p "${RUNTIME_DIR}/tenants" "${RUNTIME_DIR}/logs" "${RUNTIME_DIR}/certs"
if [ ! -f "${RUNTIME_DIR}/logging.json" ] && [ -f "${SCRIPT_DIR}/zexec/logging.json" ]; then
    cp "${SCRIPT_DIR}/zexec/logging.json" "${RUNTIME_DIR}/logging.json"
fi
if [ ! -f "${RUNTIME_DIR}/system.env_template" ] && [ -f "${SCRIPT_DIR}/zexec/system.env_template" ]; then
    cp "${SCRIPT_DIR}/zexec/system.env_template" "${RUNTIME_DIR}/system.env_template"
fi

echo ""
echo "Workspace ready:"
echo "  ${PARENT_DIR}/shared"
echo "  ${PARENT_DIR}/valluvapp"
echo "  ${PARENT_DIR}/example"
echo "  ${PARENT_DIR}/runtime   (binaries, <sysid>.env, logging.json, logs/, tenants/)"
echo ""
echo "Next steps:"
echo "  1. Copy ${RUNTIME_DIR}/system.env_template to ${RUNTIME_DIR}/<sysid>.env (e.g. system.env) and configure DB/security settings."
echo "  2. Run './vapp.sh build all' from ${SCRIPT_DIR}"
