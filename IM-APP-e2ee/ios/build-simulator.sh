#!/usr/bin/env bash
set -euo pipefail
core_root="$(cd "$(dirname "$0")/.." && pwd)"
output="${1:?Pass an absolute destination directory for local build artifacts}"
[[ "$output" == /* ]]
mkdir -p "$output"
export CARGO_TARGET_DIR="$output/cargo"
export IPHONEOS_DEPLOYMENT_TARGET=15.0
cargo build --locked --target aarch64-apple-ios-sim --manifest-path "$core_root/Cargo.toml"
archive="$CARGO_TARGET_DIR/aarch64-apple-ios-sim/debug/libim_e2ee_core.a"
cat > "$output/NativeMLSSimulator.xcconfig" <<CONFIG
SWIFT_ACTIVE_COMPILATION_CONDITIONS = \$(inherited) DEBUG NATIVE_MLS_ENGINE
GCC_PREPROCESSOR_DEFINITIONS = \$(inherited) NATIVE_MLS_ENGINE=1
OTHER_LDFLAGS = \$(inherited) -ObjC "$archive"
CONFIG
xcrun --sdk iphonesimulator swiftc \
  -target arm64-apple-ios15.0-simulator -sdk "$(xcrun --sdk iphonesimulator --show-sdk-path)" \
  -module-cache-path "$output/swift-module-cache" \
  -import-objc-header "$core_root/include/IME2EECore.h" \
  "$core_root/../verification/e2ee/swift/main.swift" "$archive" -o "$output/NativeMLSSmoke"

fixture="$output/NativeMLSVaultFixture.app"
entitlements="$output/NativeMLSVaultFixture.entitlements"
bundle_id=com.im.nativebootstrap.mlssimulatorfixture
mkdir -p "$fixture"
cat > "$fixture/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>NativeMLSVaultFixture</string>
<key>CFBundleIdentifier</key><string>$bundle_id</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>1.0</string>
<key>CFBundleSupportedPlatforms</key><array><string>iPhoneSimulator</string></array>
<key>CFBundleVersion</key><string>1</string>
<key>MinimumOSVersion</key><string>15.0</string>
<key>UIApplicationSceneManifest</key><dict><key>UIApplicationSupportsMultipleScenes</key><false/></dict>
<key>UILaunchScreen</key><dict/>
</dict></plist>
PLIST
cat > "$entitlements" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>application-identifier</key><string>$bundle_id</string>
<key>com.apple.developer.team-identifier</key><string>LOCALDEBUG</string>
<key>keychain-access-groups</key><array><string>$bundle_id</string></array>
</dict></plist>
PLIST
xcrun --sdk iphonesimulator swiftc \
  -target arm64-apple-ios15.0-simulator -sdk "$(xcrun --sdk iphonesimulator --show-sdk-path)" \
  -module-cache-path "$output/swift-module-cache" \
  -D NATIVE_MLS_ENGINE -import-objc-header "$core_root/include/IME2EECore.h" \
  "$core_root/../IM-APP-ios/IMNative/NativeMLS.swift" "$core_root/../verification/e2ee/swift/vault.swift" \
  "$archive" -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __entitlements -Xlinker "$entitlements" \
  -o "$fixture/NativeMLSVaultFixture"
codesign --force --sign - "$fixture"
