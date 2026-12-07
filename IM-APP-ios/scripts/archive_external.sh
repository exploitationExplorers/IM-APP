#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# Keep all identity, signing, version and release-confirmation gates in the owner script.
export NATIVE_DISTRIBUTION_CHANNEL=external
exec bash "$SCRIPT_DIR/archive_appstore.sh" "$@"
