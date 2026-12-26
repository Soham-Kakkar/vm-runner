#!/usr/bin/env bash
# Builds the guest flag helper into guest-share/, ready for provisioning.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o guest-share/vmrunner ./cmd/vmrunner
echo "Guest provisioning files ready in $root/guest-share"
