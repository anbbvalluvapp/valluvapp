#!/usr/bin/env bash
set -e

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
PROJECT_NAME="anbbvad"

show_help() {
    echo "Usage: $0 [up|down|pull|build|status|all] [options]"
    echo ""
    echo "Commands:"
    echo "  all       (Default) Ensures network and starts database containers"
    echo "  up        Starts database containers (e.g. $0 up or $0 up postgres)"
    echo "  down      Stops and removes database containers (pass -v to remove volumes)"
    echo "  pull      Pulls official database Docker images"
    echo "  build     Alias for pull (databases use pre-built official images)"
    echo "  status    Shows running status of database containers"
    exit 0
}

ensure_network() {
    if ! docker network inspect anbbvanet >/dev/null 2>&1; then
        echo "Creating Docker network 'anbbvanet'..."
        docker network create anbbvanet
    fi
}

do_up() {
    ensure_network
    echo "Launching database containers via dbdc.yml..."
    docker compose -p ${PROJECT_NAME} -f "${SCRIPT_DIR}/dbdc.yml" up -d "$@"
    echo ""
    echo "Database containers started:"
    echo "  - postgres   : localhost:5432 (PostgreSQL 18)"
    echo "  - mysql      : localhost:3306 (MySQL 9)"
    echo "  - mariadb    : localhost:3316 (MariaDB 13)"
    echo "  - lpostgres  : localhost:5532 (PostgreSQL 18 local)"
    echo "  - lmysql     : localhost:3406 (MySQL 9 local)"
    echo "  - lmariadb   : localhost:3416 (MariaDB 13 local)"
}

do_down() {
    echo "Stopping database containers..."
    docker compose -p ${PROJECT_NAME} -f "${SCRIPT_DIR}/dbdc.yml" down "$@"
}

do_pull() {
    echo "Pulling database Docker images..."
    docker compose -p ${PROJECT_NAME} -f "${SCRIPT_DIR}/dbdc.yml" pull "$@"
}

do_status() {
    docker compose -p ${PROJECT_NAME} -f "${SCRIPT_DIR}/dbdc.yml" ps "$@"
}

command="${1:-all}"
shift || true

case "$command" in
    up)
        do_up "$@"
        ;;
    down)
        do_down "$@"
        ;;
    pull|build)
        do_pull "$@"
        ;;
    status|ps)
        do_status "$@"
        ;;
    all)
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

