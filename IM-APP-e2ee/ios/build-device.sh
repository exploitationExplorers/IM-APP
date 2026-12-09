#!/usr/bin/env bash
set -euo pipefail
core_root="$(cd "$(dirname "$0")/.." && pwd)"
output="${1:?Pass an absolute destination directory for device MLS artifacts}"
[[ "$output" == /* ]]
mkdir -p "$output"
export CARGO_TARGET_DIR="$output/cargo"
export IPHONEOS_DEPLOYMENT_TARGET=15.0
rustup target add aarch64-apple-ios >/dev/null
cargo build --locked --release --target aarch64-apple-ios --manifest-path "$core_root/Cargo.toml"
archive="$CARGO_TARGET_DIR/aarch64-apple-ios/release/libim_e2ee_core.a"
[[ -f "$archive" ]]
cat > "$output/NativeMLSDevice.xcconfig" <<CONFIG
SWIFT_ACTIVE_COMPILATION_CONDITIONS = \$(inherited) NATIVE_MLS_ENGINE
GCC_PREPROCESSOR_DEFINITIONS = \$(inherited) NATIVE_MLS_ENGINE=1
OTHER_LDFLAGS = \$(inherited) -ObjC "$archive"
CONFIG
printf 'MLS device library: %s\nXcode overlay: %s\n' "$archive" "$output/NativeMLSDevice.xcconfig"
