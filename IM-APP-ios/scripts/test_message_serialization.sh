#!/bin/bash
# Runs the real ObjC bridge and locked SDK, without logging in or sending messages.
set -euo pipefail
task_root="$(cd "$(dirname "$0")/../.." && pwd)"
task_products="${1:-$task_root/.native-cache/DerivedData/Build/Products/Debug-iphonesimulator}"
task_device="${2:-booted}"
task_output="$(mktemp -d /private/tmp/im-message-serialization.XXXXXX)"
task_sdk="$(xcrun --sdk iphonesimulator --show-sdk-path)"
xcrun --sdk iphonesimulator clang -fobjc-arc -fmodules -ObjC \
  -target arm64-apple-ios15.0-simulator -isysroot "$task_sdk" \
  -I "$task_root/IM-APP-ios/IMNative" \
  -F "$task_products/OpenIMSDK" -F "$task_products/MJExtension" \
  -F "$task_products/XCFrameworkIntermediates/OpenIMSDKCore" \
  "$task_root/IM-APP-ios/Tests/MessageSerializationRegression.m" \
  "$task_root/IM-APP-ios/IMNative/NativeOpenIMBridge.m" \
  -framework Foundation -framework OpenIMSDK -framework MJExtension \
  -framework OpenIMCore -framework SystemConfiguration -lresolv \
  -o "$task_output/MessageSerializationRegression"
xcrun simctl spawn "$task_device" "$task_output/MessageSerializationRegression"
