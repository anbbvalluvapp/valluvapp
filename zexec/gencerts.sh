#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEFAULT_CERTS_DIR="$(cd "${SCRIPT_DIR}/../.." && pwd)/runtime/certs"

FORCE=0
CERTS_DIR="${VAPP_CERTS_DIR:-}"

for arg in "$@"; do
    case "$arg" in
        --force|-f)
            FORCE=1
            ;;
        --help|-h)
            echo "Usage: $0 [--force] [certs_dir]"
            echo ""
            echo "Generates local ECDSA P-384 self-signed CA, edge, backend, and mTLS client"
            echo "certificates under ${DEFAULT_CERTS_DIR} (or VAPP_CERTS_DIR / [certs_dir])."
            echo ""
            echo "Environment options:"
            echo "  VAPP_CERTS_DIR       Target directory for generated certs/keys"
            echo "  VAPP_TLS_EXTRA_SANS  Optional comma-separated extra SANs (e.g. DNS:dev.local,IP:192.168.1.10)"
            exit 0
            ;;
        *)
            if [ -z "${CERTS_DIR}" ]; then
                CERTS_DIR="$arg"
            else
                echo "Unexpected argument: $arg" >&2
                exit 1
            fi
            ;;
    esac
done

CERTS_DIR="${CERTS_DIR:-${DEFAULT_CERTS_DIR}}"

if ! command -v openssl >/dev/null 2>&1; then
    echo "Error: openssl is required to generate certificates." >&2
    exit 1
fi

REQUIRED_FILES=(
    "local-ca.crt"
    "local-ca.key"
    "nginx-edge.crt"
    "nginx-edge.key"
    "backend.crt"
    "backend.key"
    "nginx-client.crt"
    "nginx-client.key"
)

if [ "${FORCE}" -eq 0 ]; then
    all_exist=1
    for f in "${REQUIRED_FILES[@]}"; do
        if [ ! -s "${CERTS_DIR}/${f}" ]; then
            all_exist=0
            break
        fi
    done
    if [ "${all_exist}" -eq 1 ]; then
        echo "TLS certificates already exist in ${CERTS_DIR}. Pass --force to regenerate."
        exit 0
    fi
fi

mkdir -p "${CERTS_DIR}"
cd "${CERTS_DIR}"
rm -f ./*.csr ./*.ext ./*.srl

EXTRA_SANS=""
if [ -n "${VAPP_TLS_EXTRA_SANS:-}" ]; then
    EXTRA_SANS=",${VAPP_TLS_EXTRA_SANS#,}"
fi

echo "Generating ValluvApp local TLS 1.3 / mTLS certificate bundle in ${CERTS_DIR}..."

# 1A. Local Root CA (ECDSA P-384)
openssl ecparam -name secp384r1 -genkey -noout -out local-ca.key
openssl req -x509 -new -nodes -key local-ca.key -sha384 -days 365 \
    -subj "/CN=Valluvapp-Local-CA" \
    -addext "basicConstraints=critical,CA:TRUE" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -addext "subjectKeyIdentifier=hash" \
    -out local-ca.crt

# 1B. Nginx edge server cert (Leg 1: Browser/CLI <-> Nginx)
openssl ecparam -name secp384r1 -genkey -noout -out nginx-edge.key
openssl req -new -key nginx-edge.key -subj "/CN=localhost" -out nginx-edge.csr
cat > nginx-edge.ext <<EOF
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=DNS:localhost,IP:127.0.0.1,IP:::1${EXTRA_SANS}
EOF
openssl x509 -req -in nginx-edge.csr -CA local-ca.crt -CAkey local-ca.key \
    -CAcreateserial -out nginx-edge.crt -days 365 -sha384 -extfile nginx-edge.ext

# 1C. Backend server cert (Leg 2: Nginx <-> thesvcs & theadminsvcs)
openssl ecparam -name secp384r1 -genkey -noout -out backend.key
openssl req -new -key backend.key -subj "/CN=thesvcs" -out backend.csr
cat > backend.ext <<EOF
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=DNS:thesvcs,DNS:theadminsvcs,DNS:theselfsvcs,DNS:localhost,IP:127.0.0.1,IP:::1${EXTRA_SANS}
EOF
openssl x509 -req -in backend.csr -CA local-ca.crt -CAkey local-ca.key \
    -CAcreateserial -out backend.crt -days 365 -sha384 -extfile backend.ext

# 1D. Nginx mTLS client cert (Leg 2: Nginx / healthcheck / vappu -> Go backend)
openssl ecparam -name secp384r1 -genkey -noout -out nginx-client.key
openssl req -new -key nginx-client.key -subj "/CN=nginx-proxy" -out nginx-client.csr
cat > nginx-client.ext <<'EOF'
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
EOF
openssl x509 -req -in nginx-client.csr -CA local-ca.crt -CAkey local-ca.key \
    -CAcreateserial -out nginx-client.crt -days 365 -sha384 -extfile nginx-client.ext

rm -f ./*.csr ./*.ext ./*.srl

chmod 600 ./*.key 2>/dev/null || true
chmod 644 ./*.crt 2>/dev/null || true

echo "Generated certificates:"
ls -1 "${CERTS_DIR}"/*.crt "${CERTS_DIR}"/*.key
