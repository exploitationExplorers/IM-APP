#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
IOS_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$IOS_ROOT"

if [[ "${CONFIRM_RELEASE_ARCHIVE:-NO}" != "YES" ]]; then
  echo "error: set CONFIRM_RELEASE_ARCHIVE=YES only after front-end, back-end and device regression are frozen" >&2
  exit 2
fi
if [[ "${NATIVE_RELEASE_READY:-}" != "YES" ]]; then
  echo "error: set NATIVE_RELEASE_READY=YES to pass the production archive gate" >&2
  exit 2
fi

TEAM_ID="${APPLE_TEAM_ID:-8A6G2VSXD4}"
SIGNING_IDENTITY="${APPLE_DISTRIBUTION_IDENTITY:-iPhone Distribution: WEN BO ZHENG (8A6G2VSXD4)}"
PROVISIONING_PROFILE="${APPLE_PROVISIONING_PROFILE:-MI-APP_AppStore_1.0.166-NewCert}"
if [[ "$TEAM_ID" != "8A6G2VSXD4" ]]; then
  echo "error: APPLE_TEAM_ID does not match the configured production team" >&2
  exit 2
fi

VERSION="${APP_MARKETING_VERSION:-}"
BUILD="${APP_BUILD_NUMBER:-}"
if [[ -z "$VERSION" || -z "$BUILD" ]]; then
  echo "error: set APP_MARKETING_VERSION and APP_BUILD_NUMBER for the final App Store build" >&2
  exit 2
fi
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "error: APP_MARKETING_VERSION must use MAJOR.MINOR.PATCH" >&2
  exit 2
fi
if [[ ! "$BUILD" =~ ^[1-9][0-9]*$ ]]; then
  echo "error: APP_BUILD_NUMBER must be a positive integer" >&2
  exit 2
fi

export NATIVE_RELEASE_READY=YES
export NATIVE_RELEASE_VERSION="$VERSION"
export NATIVE_RELEASE_BUILD="$BUILD"
export NATIVE_DISTRIBUTION_CHANNEL="${NATIVE_DISTRIBUTION_CHANNEL:-appstore}"
if [[ "$NATIVE_DISTRIBUTION_CHANNEL" == "external" ]]; then
  # Public site defaults are shared by external archives; explicit overrides win.
  source "$IOS_ROOT/config/external-distribution.env"
  # Reuse the archive/signing pipeline without uploading to App Store Connect.
  : "${NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL:?external channel requires update.json URL}"
  : "${NATIVE_IOS_DOWNLOAD_PAGE_URL:?external channel requires download page URL}"
  export NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL NATIVE_IOS_DOWNLOAD_PAGE_URL
  export NATIVE_APPSTORE_URL=""
  python3 "$SCRIPT_DIR/validate_ios_update_config.py"
elif [[ "$NATIVE_DISTRIBUTION_CHANNEL" == "appstore" ]]; then
  export NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL=""
  export NATIVE_IOS_DOWNLOAD_PAGE_URL=""
  export NATIVE_APPSTORE_URL="${NATIVE_APPSTORE_URL:-}"
else
  echo "error: unsupported NATIVE_DISTRIBUTION_CHANNEL" >&2
  exit 2
fi
export NATIVE_UPDATE_MANIFEST_URL=""
export NATIVE_TESTFLIGHT_URL=""


ARCHIVE_ROOT="${NATIVE_ARCHIVE_ROOT:-$IOS_ROOT/../.native-cache/$NATIVE_DISTRIBUTION_CHANNEL}"
ARCHIVE_PATH="$ARCHIVE_ROOT/IMNative-$VERSION-$BUILD.xcarchive"
EXPORT_PATH="$ARCHIVE_ROOT/export-$VERSION-$BUILD"
EXPORT_OPTIONS="$ARCHIVE_ROOT/ExportOptions-AppStore.plist"
mkdir -p "$ARCHIVE_ROOT"
rm -rf "$ARCHIVE_PATH" "$EXPORT_PATH"

cat > "$EXPORT_OPTIONS" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>destination</key>
  <string>export</string>
  <key>method</key>
  <string>app-store</string>
  <key>signingStyle</key>
  <string>manual</string>
  <key>signingCertificate</key>
  <string>$SIGNING_IDENTITY</string>
  <key>provisioningProfiles</key>
  <dict>
    <key>com.ykl.yklapp</key>
    <string>$PROVISIONING_PROFILE</string>
  </dict>
  <key>teamID</key>
  <string>$TEAM_ID</string>
  <key>uploadSymbols</key>
  <true/>
</dict>
</plist>
PLIST

XCODEBUILD_ARGS=""
if [[ "${ALLOW_PROVISIONING_UPDATES:-NO}" == "YES" ]]; then
  XCODEBUILD_ARGS="-allowProvisioningUpdates"
fi

xcodebuild \
  -workspace "$IOS_ROOT/IMNative.xcworkspace" \
  -scheme IMNative \
  -configuration Release \
  -sdk iphoneos \
  -destination 'generic/platform=iOS' \
  -archivePath "$ARCHIVE_PATH" \
  MARKETING_VERSION="$VERSION" \
  CURRENT_PROJECT_VERSION="$BUILD" \
  DEVELOPMENT_TEAM="$TEAM_ID" \
  PRODUCT_BUNDLE_IDENTIFIER=com.ykl.yklapp \
  NATIVE_DISPLAY_NAME="易可聊" \
  NATIVE_DISTRIBUTION_CHANNEL="$NATIVE_DISTRIBUTION_CHANNEL" \
  NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL="$NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL" \
  NATIVE_IOS_DOWNLOAD_PAGE_URL="$NATIVE_IOS_DOWNLOAD_PAGE_URL" \
  CODE_SIGNING_ALLOWED=YES \
  archive $XCODEBUILD_ARGS

xcodebuild \
  -exportArchive \
  -archivePath "$ARCHIVE_PATH" \
  -exportPath "$EXPORT_PATH" \
  -exportOptionsPlist "$EXPORT_OPTIONS" \
  $XCODEBUILD_ARGS

IPA_PATH="$(find "$EXPORT_PATH" -maxdepth 1 -type f -name '*.ipa' -print -quit)"
if [[ -z "$IPA_PATH" ]]; then
  echo "error: export completed without an IPA" >&2
  exit 1
fi

printf '\nArchive: %s\nIPA: %s\n' "$ARCHIVE_PATH" "$IPA_PATH"
if [[ "$NATIVE_DISTRIBUTION_CHANNEL" == "external" ]]; then
  printf 'Next: use the documented external signing workflow, then publish the IPA before update.json.\n'
else
  printf 'Next: validate and upload this IPA with Xcode Organizer or Transporter, then select the build in App Store Connect.\n'
fi
