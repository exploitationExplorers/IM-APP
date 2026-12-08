#!/usr/bin/env bash
set -euo pipefail
core_root="$(cd "$(dirname "$0")/.." && pwd)"
ndk="${ANDROID_NDK_HOME:?Set ANDROID_NDK_HOME to the installed Android NDK}"
output="${1:?Pass the destination jniLibs directory}"
case "$(uname -s)" in
  Darwin) host=darwin-x86_64 ;;
  Linux) host=linux-x86_64 ;;
  *) echo 'Build on macOS or Linux with the Android NDK.' >&2; exit 1 ;;
esac
# Android's current pilot build packages the ARM64 artifact only.
arch=aarch64-linux-android
clang="$ndk/toolchains/llvm/prebuilt/$host/bin/${arch}26-clang"
[[ -x "$clang" ]]
export CARGO_TARGET_AARCH64_LINUX_ANDROID_LINKER="$clang"
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$core_root/target}"
cargo build --locked --release --target "$arch" --manifest-path "$core_root/Cargo.toml"
mkdir -p "$output/arm64-v8a"
"$clang" -shared -Wl,--no-undefined -I"$core_root/include" \
  "$core_root/android/IME2EEJNI.c" "$CARGO_TARGET_DIR/$arch/release/libim_e2ee_core.a" \
  -ldl -lm -llog -o "$output/arm64-v8a/libim_e2ee_jni.so"
