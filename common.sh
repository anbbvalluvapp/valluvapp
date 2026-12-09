#!/bin/sh
# Shared runtime, OS/arch detection, and test runner helpers for Valluvapp shell scripts.

SCRIPT_DIR="${SCRIPT_DIR:-$(cd "$(dirname "$0")" && pwd)}"
WORKSPACE_DIR="${WORKSPACE_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"
RUNTIME_DIR="${RUNTIME_DIR:-${WORKSPACE_DIR}/runtime}"
DEPLOY_DIR="${DEPLOY_DIR:-${RUNTIME_DIR}}"
TENANT_DEPLOY_DIR="${TENANT_DEPLOY_DIR:-${RUNTIME_DIR}/tenants}"

HOST_OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$HOST_OS" in
    linux*) BIN_EXT=".linux" ;;
    darwin*) BIN_EXT=".darwin" ;;
    *) BIN_EXT=".${HOST_OS}" ;;
esac

RAW_ARCH="$(uname -m)"
case "$RAW_ARCH" in
    x86_64|amd64) HOST_ARCH="amd64" ;;
    arm64|aarch64) HOST_ARCH="arm64" ;;
    *) HOST_ARCH="amd64" ;;
esac

BIN_EXT="${BIN_EXT}.${HOST_ARCH}"
BUILD_TARGETS="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"

ensure_runtime_dir() {
    mkdir -p "${RUNTIME_DIR}" "${TENANT_DEPLOY_DIR}" "${RUNTIME_DIR}/logs"
    if [ ! -f "${RUNTIME_DIR}/logging.json" ] && [ -f "${SCRIPT_DIR}/zexec/logging.json" ]; then
        cp "${SCRIPT_DIR}/zexec/logging.json" "${RUNTIME_DIR}/logging.json"
    fi
    if [ ! -f "${RUNTIME_DIR}/system.env_template" ] && [ -f "${SCRIPT_DIR}/zexec/system.env_template" ]; then
        cp "${SCRIPT_DIR}/zexec/system.env_template" "${RUNTIME_DIR}/system.env_template"
    fi
}

resolve_server_bin() {
    if [ -n "${SERVERAPP:-}" ]; then
        VAPP_BIN="${SERVERAPP}"
    elif [ -f "${SCRIPT_DIR}/vapps${BIN_EXT}" ]; then
        VAPP_BIN="${SCRIPT_DIR}/vapps${BIN_EXT}"
    elif [ -f "${SCRIPT_DIR}/vapps" ]; then
        VAPP_BIN="${SCRIPT_DIR}/vapps"
    elif [ -n "${VAPP_TENANT_DIR:-}" ] && [ -x "${VAPP_TENANT_DIR}/vapps${BIN_EXT}" ]; then
        VAPP_BIN="${VAPP_TENANT_DIR}/vapps${BIN_EXT}"
    else
        VAPP_BIN="${DEPLOY_DIR}/vapps${BIN_EXT}"
    fi
}

load_test_env() {
    env_file="${1:-${RUNTIME_DIR}/syspgmamy.env}"
    if [ ! -f "${env_file}" ] && [ -f "${RUNTIME_DIR}/system.env" ]; then
        env_file="${RUNTIME_DIR}/system.env"
    fi
    set -a
    [ -f "${env_file}" ] && . "${env_file}"
    set +a
    export VAPP_TEST_DROP="${VAPP_TEST_DROP:-false}"
    export VAPP_TEST_OUTPUT="${VAPP_TEST_OUTPUT:-db}"
}

LOADOLAP_PID=""

stop_loadolap_bg() {
    if [ -n "${LOADOLAP_PID}" ] && kill -0 "${LOADOLAP_PID}" 2>/dev/null; then
        kill "${LOADOLAP_PID}" 2>/dev/null || true
        for _ in 1 2 3 4 5; do
            kill -0 "${LOADOLAP_PID}" 2>/dev/null || break
            sleep 0.2
        done
        if kill -0 "${LOADOLAP_PID}" 2>/dev/null; then
            kill -9 "${LOADOLAP_PID}" 2>/dev/null || true
        fi
        wait "${LOADOLAP_PID}" 2>/dev/null || true
    fi
}

start_loadolap_bg() {
    resolve_server_bin
    trap stop_loadolap_bg EXIT INT TERM
    if [ -x "${VAPP_BIN}" ]; then
        "${VAPP_BIN}" loadolap -interval=2s -batch=100 &
        LOADOLAP_PID=$!
    else
        echo "Warning: Server binary '${VAPP_BIN}' not found or not executable; skipping loadolap."
    fi
}
