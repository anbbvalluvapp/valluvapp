#!/usr/bin/env bash
set -e

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
PROJECT_NAME="anbbvas"

show_help() {
    echo "Usage: $0 [build|up|down|scale N|all]"
    echo ""
    echo "Commands:"
    echo "  all       (Default) Sequentially builds images and launches the stack"
    echo "  build     Sequentially builds server and UI Docker images"
    echo "  up        Starts containers using existing pre-built images"
    echo "  down      Stops and removes the running containers"
    echo "  scale N   Launches or scales thesvcs to N backend replicas (e.g. $0 scale 2)"
    exit 0
}

ensure_network() {
    if ! docker network inspect anbbvanet >/dev/null 2>&1; then
        echo "Creating Docker network 'anbbvanet'..."
        docker network create anbbvanet
    fi
}

do_build() {
    SHARED_DIR="$(cd "${REPO_ROOT}/.." && pwd)/shared"
    if [ ! -d "${SHARED_DIR}/shared" ] || [ ! -d "${SHARED_DIR}/dmodels" ]; then
        echo "Error: Sibling repository '${SHARED_DIR}' not found. Run '${REPO_ROOT}/setup.sh' first."
        exit 1
    fi

    echo "========================================================"
    echo "1/3. Building Server Image (valluvapp/thesvcs:latest)..."
    echo "========================================================"
    docker build \
        -t valluvapp/thesvcs:latest \
        --build-context shared="${SHARED_DIR}" \
        -f "${REPO_ROOT}/thesvcs/Dockerfile" \
        "${REPO_ROOT}"

    echo ""
    echo "========================================================"
    echo "2/3. Building UI Image (valluvapp/theui:latest)..."
    echo "========================================================"
    docker build \
        -t valluvapp/theui:latest \
        -f "${REPO_ROOT}/theui/theapp/Dockerfile" \
        "${REPO_ROOT}/theui"

    echo ""
    echo "========================================================"
    echo "3/3. Building Admin Console Image (valluvapp/theadmin:latest)..."
    echo "========================================================"
    docker build \
        -t valluvapp/theadmin:latest \
        -f "${REPO_ROOT}/theui/theadmin/Dockerfile" \
        "${REPO_ROOT}/theui"

    echo ""
    echo "All images built successfully."
}

COMPOSE_FILES=(-f "${SCRIPT_DIR}/sysdc.yml" -f "${SCRIPT_DIR}/oidcdc.yml")

ensure_runtime() {
    RUNTIME_DIR="$(cd "${REPO_ROOT}/.." && pwd)/runtime"
    mkdir -p "${RUNTIME_DIR}/tenants" "${RUNTIME_DIR}/logs"
    if [ ! -f "${RUNTIME_DIR}/logging.json" ] && [ -f "${SCRIPT_DIR}/logging.json" ]; then
        cp "${SCRIPT_DIR}/logging.json" "${RUNTIME_DIR}/logging.json"
    fi
    if [ ! -f "${RUNTIME_DIR}/system.env" ]; then
        echo "Error: '${RUNTIME_DIR}/system.env' not found."
        echo "Copy '${SCRIPT_DIR}/system.env_template' to '${RUNTIME_DIR}/system.env' and configure it before starting containers."
        exit 1
    fi
}

do_up() {
    ensure_network
    ensure_runtime
    echo "Launching containers via sysdc.yml + oidcdc.yml..."
    docker compose -p ${PROJECT_NAME} "${COMPOSE_FILES[@]}" up -d "$@"
    echo ""
    echo "ValluvApp System running:"
    echo "  - UI Primary   : http://localhost:9180/ayush/theapp/"
    echo "  - UI Secondary : http://localhost:9181/ayush/theapp/"
    echo "  - Kural SSO UI : http://localhost:9180/kural/theapp/"
    echo "  - Admin Console: http://localhost:9380/ayush/theadmin/"
    echo "  - Mock OIDC    : http://localhost:8085/default/.well-known/openid-configuration"
}

command="${1:-all}"
shift || true

case "$command" in
    build)
        do_build
        ;;
    up)
        do_up "$@"
        ;;
    down)
        docker compose -p ${PROJECT_NAME} "${COMPOSE_FILES[@]}" down "$@"
        ;;
    scale)
        replicas="${1:-2}"
        ensure_network
        ensure_runtime
        echo "Scaling thesvcs to ${replicas} instances..."
        docker compose -p ${PROJECT_NAME} "${COMPOSE_FILES[@]}" up -d --scale thesvcs="${replicas}"
        ;;
    all)
        do_build
        do_up "$@"
        ;;
    help|--help|-h)
        show_help
        ;;
    *)
        echo "Unknown command: ${command}"
        show_help
        ;;
esac
