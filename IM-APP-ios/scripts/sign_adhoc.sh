#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<'USAGE'
Usage:
  sign_adhoc.sh <input-ipa> <adhoc-mobileprovision> [output-ipa]

Environment:
  APPLE_DISTRIBUTION_IDENTITY  codesign identity, defaults to the project's Apple Distribution identity
USAGE
}

if [[ $# -lt 2 || $# -gt 3 ]]; then
  usage
  exit 2
fi

INPUT_IPA="$1"
PROFILE="$2"
OUTPUT_IPA="${3:-${INPUT_IPA%.ipa}-AdHoc.ipa}"
SIGNING_IDENTITY="${APPLE_DISTRIBUTION_IDENTITY:-Apple Distribution: WEN BO ZHENG (8A6G2VSXD4)}"

if [[ ! -f "$INPUT_IPA" ]]; then
  echo "error: input IPA not found: $INPUT_IPA" >&2
  exit 2
fi
if [[ ! -f "$PROFILE" ]]; then
  echo "error: Ad Hoc profile not found: $PROFILE" >&2
  exit 2
fi
if [[ -e "$OUTPUT_IPA" ]]; then
  echo "error: output already exists: $OUTPUT_IPA" >&2
  echo "choose a new output path or remove the old output intentionally" >&2
  exit 2
fi

for command in /usr/bin/codesign /usr/bin/ditto /usr/bin/openssl /usr/bin/plutil /usr/libexec/PlistBuddy; do
  if [[ ! -x "$command" ]]; then
    echo "error: required macOS tool not found: $command" >&2
    exit 2
  fi
done

WORK_DIR="$(mktemp -d /private/tmp/imnative-adhoc.XXXXXX)"
cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

PROFILE_PLIST="$WORK_DIR/profile.plist"
/usr/bin/openssl cms -verify -inform DER -in "$PROFILE" -noverify -out "$PROFILE_PLIST" >/dev/null
/usr/bin/plutil -extract Entitlements xml1 -o "$WORK_DIR/entitlements.plist" "$PROFILE_PLIST"
/usr/bin/ditto -x -k "$INPUT_IPA" "$WORK_DIR/unpacked"

APP_PATH="$(find "$WORK_DIR/unpacked/Payload" -maxdepth 1 -type d -name '*.app' -print -quit)"
if [[ -z "$APP_PATH" ]]; then
  echo "error: IPA does not contain an app under Payload" >&2
  exit 1
fi

BUNDLE_ID="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$APP_PATH/Info.plist")"
APP_VERSION="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$APP_PATH/Info.plist")"
APP_BUILD="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleVersion' "$APP_PATH/Info.plist")"
PROFILE_APP_ID="$(/usr/libexec/PlistBuddy -c 'Print :Entitlements:application-identifier' "$PROFILE_PLIST")"
PROFILE_BUNDLE_ID="${PROFILE_APP_ID#*.}"

if [[ "$BUNDLE_ID" != "$PROFILE_BUNDLE_ID" ]]; then
  echo "error: Bundle ID mismatch" >&2
  echo "  IPA:     $BUNDLE_ID" >&2
  echo "  profile: $PROFILE_BUNDLE_ID" >&2
  exit 1
fi

cp "$PROFILE" "$APP_PATH/embedded.mobileprovision"
/usr/bin/codesign --force \
  --sign "$SIGNING_IDENTITY" \
  --entitlements "$WORK_DIR/entitlements.plist" \
  --generate-entitlement-der \
  --timestamp=none \
  "$APP_PATH"
/usr/bin/codesign --verify --deep --strict --verbose=2 "$APP_PATH"
/usr/bin/ditto -c -k --norsrc --keepParent "$WORK_DIR/unpacked/Payload" "$OUTPUT_IPA"

printf 'IPA: %s\n' "$OUTPUT_IPA"
printf 'Bundle ID: %s\n' "$BUNDLE_ID"
printf 'Version / Build: %s (%s)\n' "$APP_VERSION" "$APP_BUILD"
printf 'Profile: %s\n' "$(/usr/libexec/PlistBuddy -c 'Print :Name' "$PROFILE_PLIST")"

# Derive version data from the final signed app, never from a guessed next Build.
DISTRIBUTION_CHANNEL="$(/usr/libexec/PlistBuddy -c 'Print :NativeDistributionChannel' "$APP_PATH/Info.plist" 2>/dev/null || true)"
if [[ "$DISTRIBUTION_CHANNEL" == "external" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  python3 "$SCRIPT_DIR/prepare_ios_update.py" "$OUTPUT_IPA" \
    --output "$(dirname "$OUTPUT_IPA")/ios/update.json" \
    --notes "${NATIVE_IOS_RELEASE_NOTES:-修复问题，优化使用体验}"
fi
