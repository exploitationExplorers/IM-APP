#!/usr/bin/env bash
# Rebuild and replace only the im-app api service. Production uses verify mode.
# Keep the previous running image by ID, then restore it if the new API fails.
#
# Usage:
#   bash deploy/redeploy.sh [--force] [--offline]
#   bash deploy/redeploy.sh --rollback
#   bash deploy/redeploy.sh --check
# Repeat --env-file PATH and --compose-override PATH to supply the same
# additional private inputs as the currently running api, in the same order.
# Use --require-e2ee-off for a compatibility release with the pilot closed.
# The original Compose project, .env and OSS override are loaded first.
#
# Overrides: REDEPLOY_OVERLAY, REDEPLOY_CONTAINER, REDEPLOY_HEALTH,
# REDEPLOY_COMPOSE_DIR, REDEPLOY_SOURCE and REDEPLOY_STATE_DIR.

if LC_ALL=C grep -q "$(printf '\r')" "$0"; then #
  printf 'FATAL: %s has CRLF line endings. Convert it to LF.\n' "$0" >&2 #
  exit 1 #
fi #

set -euo pipefail

SELF="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
OVERLAY="${REDEPLOY_OVERLAY:-/root/im-app-oss-production/oss-production-bundle/private/api.compose.json}"
CONTAINER="${REDEPLOY_CONTAINER:-im-app-api}"
HEALTH_URL="${REDEPLOY_HEALTH:-http://127.0.0.1:8080/health}"
COMPOSE_DIR="${REDEPLOY_COMPOSE_DIR:-$SELF}"
SOURCE_DIR="${REDEPLOY_SOURCE:-$SELF/../IM-APP-server}"
STATE_DIR="${REDEPLOY_STATE_DIR:-/var/lib/im-app/redeploy}"
STATE="$STATE_DIR/$CONTAINER.rollback"
STAMP="$(date -u +%Y%m%d-%H%M%S)-$$"

ACTION=deploy
FORCE=0
REQUIRE_E2EE_OFF=0
NET_ARGS=()
ENV_ARGS=(--env-file "$COMPOSE_DIR/.env")
FILE_ARGS=(-f "$COMPOSE_DIR/docker-compose.yml" -f "$OVERLAY")

fail() { printf '[ABORT] %s\n' "$*" >&2; exit 1; }

while (($#)); do
  case "$1" in
    --help|-h) sed -n '2,14p' "${BASH_SOURCE[0]}"; exit 0 ;;
    --force) FORCE=1 ;;
    --require-e2ee-off) REQUIRE_E2EE_OFF=1 ;;
    --offline) NET_ARGS=(--network none) ;;
    --rollback|--check) ACTION="${1#--}" ;;
    --env-file|--compose-override)
      [[ $# -ge 2 && -f "$2" ]] || fail "missing file for $1"
      if [[ "$1" == --env-file ]]; then ENV_ARGS+=(--env-file "$2"); else FILE_ARGS+=(-f "$2"); fi
      shift
      ;;
    all) ;;
    *) fail "unknown option: $1" ;;
  esac
  shift
done

[[ "$(id -u)" == 0 ]] || fail 'run as root'
command -v docker >/dev/null || fail 'docker not found'
[[ "$CONTAINER" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || fail 'invalid container name'

compose() {
  docker compose --project-directory "$COMPOSE_DIR" "${ENV_ARGS[@]}" \
    --project-name im-app "${FILE_ARGS[@]}" "$@"
}

# Read the resolved configuration without printing secrets. A release may replace
# only the image, so the config hash must also match the live Compose container.
REFERENCE="$(compose config --format json | python3 -c '
import json, sys
api = json.load(sys.stdin)["services"]["api"]
env = api.get("environment", {})
required = ("OSS_BUCKET", "OSS_ACCESS_KEY_ID", "OSS_ACCESS_KEY_SECRET", "OSS_PUBLIC_BASE_URL",
            "OSS_MEDIA_SIGNING_KEY", "GROUP_RETENTION_ADAPTER_URL", "GROUP_RETENTION_ADAPTER_KEY")
missing = [k for k in required if not str(env.get(k) or "").strip()]
if missing:
    sys.exit("Missing API configuration: " + ", ".join(missing))
if env.get("MIGRATIONS_MODE") != "verify":
    sys.exit("API release requires MIGRATIONS_MODE=verify")
if sys.argv[2] == "1" and str(env.get("E2EE_PILOT_ENABLED", "")).strip().lower() not in ("", "0", "f", "false"):
    sys.exit("Compatibility release requires E2EE_PILOT_ENABLED=false or unset")
if api.get("container_name") != sys.argv[1] or not api.get("image"):
    sys.exit("Resolved API container or image is invalid")
print(api["image"])
' "$CONTAINER" "$REQUIRE_E2EE_OFF")" || fail 'cannot validate effective API configuration'
[[ "$REFERENCE" != *@* ]] || fail 'digest-only image references cannot be retagged'
[[ "${REFERENCE##*/}" == *:* ]] || REFERENCE="$REFERENCE:latest"
REPOSITORY="${REFERENCE%:*}"
compose_hash() { compose config --hash api | awk '$1 == "api" {print $2}'; }

CONFIG_HASH="$(compose_hash)" || fail 'cannot read API configuration hash'
[[ "$CONFIG_HASH" =~ ^[a-f0-9]{64}$ ]] || fail 'invalid API configuration hash'

container_image() { docker inspect --format '{{.Image}}' "$CONTAINER"; }
container_config() { docker inspect --format '{{index .Config.Labels "com.docker.compose.config-hash"}}' "$CONTAINER"; }
image_id() { docker image inspect --format '{{.Id}}' "$1"; }
valid_image_id() { [[ "$1" =~ ^sha256:[a-f0-9]{64}$ ]]; }

healthy() {
  local expected="$1"
  [[ "$(container_image 2>/dev/null)" == "$expected" ]] &&
    [[ "$(container_config 2>/dev/null)" == "$CONFIG_HASH" ]] &&
    [[ "$(docker inspect --format '{{.State.Health.Status}}' "$CONTAINER" 2>/dev/null)" == healthy ]] &&
    [[ "$(curl -fsS -o /dev/null --max-time 3 -w '%{http_code}' "$HEALTH_URL")" == 200 ]]
}

switch_api() {
  local expected="$1"
  [[ "$(compose_hash)" == "$CONFIG_HASH" ]] || return 1
  docker tag "$expected" "$REFERENCE" || return 1
  compose up -d --no-deps --no-build --pull never --force-recreate api || return 1
  for _ in {1..20}; do
    if healthy "$expected"; then return 0; fi
    sleep 3
  done
  return 1
}

check_previous() {
  PREVIOUS="$(container_image)" || fail "cannot read running container $CONTAINER"
  valid_image_id "$PREVIOUS" || fail 'invalid running image ID'
  [[ "$(container_config)" == "$CONFIG_HASH" ]] || fail 'Compose inputs differ from the running API; supply its original env files and overrides'
  [[ "$(image_id "$PREVIOUS")" == "$PREVIOUS" ]] || fail 'running image is unavailable locally'
  healthy "$PREVIOUS" || fail 'the running API must be healthy before replacing it'
  printf '[OK] verified running API %s and unchanged Compose configuration\n' "$PREVIOUS"
}

if [[ "$ACTION" == check ]]; then
  check_previous
  exit 0
fi

command -v flock >/dev/null || fail 'flock not found'
umask 077
mkdir -p "$STATE_DIR"
exec 9>"$STATE.lock"
flock -n 9 || fail 'another API release or rollback is running'

if [[ "$ACTION" == rollback ]]; then
  [[ -f "$STATE" ]] || fail 'no saved snapshot from this redeploy script'
  {
    read -r previous
    read -r candidate
    read -r saved_reference
    read -r saved_hash
  } < "$STATE" || fail 'incomplete rollback snapshot'
  valid_image_id "$previous" && valid_image_id "$candidate" || fail 'invalid image ID in rollback snapshot'
  [[ "$saved_reference" == "$REFERENCE" && "$saved_hash" == "$CONFIG_HASH" ]] || fail 'Compose configuration differs from the snapshot'
  live_image="$(container_image 2>/dev/null || true)"
  if [[ -n "$live_image" ]]; then
    [[ "$live_image" == "$candidate" || "$live_image" == "$previous" ]] || fail 'a different release is running'
    [[ "$(container_config)" == "$CONFIG_HASH" ]] || fail 'running API configuration differs from the snapshot'
  fi
  [[ "$(image_id "$previous")" == "$previous" ]] || fail 'saved previous image is unavailable'
  if healthy "$previous" && [[ "$(image_id "$REFERENCE")" == "$previous" ]]; then
    printf '[OK] Previous API is already running and healthy: %s\n' "$previous"
  else
    switch_api "$previous" || fail 'previous API failed to recover; inspect the API container'
    printf '[OK] Restored previous API: %s\n' "$previous"
  fi
  exit 0
fi

check_previous
[[ -f "$SOURCE_DIR/Dockerfile" ]] || fail "API Dockerfile missing: $SOURCE_DIR/Dockerfile"

if (( FORCE == 0 )); then
  SOURCE_TIME="$(find "$SOURCE_DIR" -type f \( -name '*.go' -o -name 'go.mod' -o -name 'go.sum' \
    -o -name 'Dockerfile' -o -name '*.sql' \) -printf '%T@\n' | sort -n | tail -1)"
  [[ -n "$SOURCE_TIME" ]] || fail 'no API sources found'
  IMAGE_CREATED="$(docker image inspect --format '{{.Created}}' "$PREVIOUS")"
  IMAGE_TIME="$(date -d "$IMAGE_CREATED" +%s)"
  if (( ${SOURCE_TIME%.*} <= IMAGE_TIME )); then
    printf 'Source is not newer than the running image; use --force to rebuild intentionally.\n' >&2
    exit 3
  fi
fi

BUILD_TAG="$REPOSITORY:$STAMP"
docker build "${NET_ARGS[@]+"${NET_ARGS[@]}"}" -f "$SOURCE_DIR/Dockerfile" -t "$BUILD_TAG" "$SOURCE_DIR"
CANDIDATE="$(image_id "$BUILD_TAG")"
valid_image_id "$CANDIDATE" || fail 'invalid candidate image ID'
if [[ "$CANDIDATE" == "$PREVIOUS" ]]; then
  printf '[OK] Build matches the running image; no restart needed.\n'
  exit 0
fi

[[ "$(compose_hash)" == "$CONFIG_HASH" ]] || fail 'Compose inputs changed during build'
[[ "$(container_image)" == "$PREVIOUS" && "$(container_config)" == "$CONFIG_HASH" ]] || fail 'running API changed during build'

docker tag "$PREVIOUS" "$REPOSITORY:rollback-$STAMP"
SNAPSHOT="$(mktemp "$STATE.XXXXXXXX")"
printf '%s\n' "$PREVIOUS" "$CANDIDATE" "$REFERENCE" "$CONFIG_HASH" > "$SNAPSHOT"
mv -f -- "$SNAPSHOT" "$STATE"
printf '[OK] Saved previous API: %s\n' "$PREVIOUS"

if switch_api "$CANDIDATE"; then
  printf '[OK] Candidate API is healthy: %s\n' "$CANDIDATE"
  exit 0
fi

printf '[WARN] Candidate failed; restoring previous API %s\n' "$PREVIOUS" >&2
switch_api "$PREVIOUS" || fail 'automatic rollback also failed; inspect the API container and saved snapshot'
printf '[OK] Previous API restored and healthy: %s\n' "$PREVIOUS" >&2
exit 4
