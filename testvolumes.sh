#!/bin/sh

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
. "${SCRIPT_DIR}/common.sh"

load_test_env 
cd "${SCRIPT_DIR}/vapp_test" || exit 1
# start_loadolap_bg

# go test -count=1 -timeout=30m -v -run "^TestVolumeData_HCProvider" .
# go test -count=1 -timeout=30m -v -run "^TestVolumeData_HCPayer_India" .
# go test -count=1 -timeout=30m -v -run "^TestVolumeData_FINRBank_India" .

go test -count=1 -timeout=30m -v -run "^TestVolumes_HCProvider" .
go test -count=1 -timeout=30m -v -run "^TestVolumes_HCPayer" .
go test -count=1 -timeout=30m -v -run "^TestVolumes_FINRBank" .
