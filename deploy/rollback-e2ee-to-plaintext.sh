#!/usr/bin/env bash
# 把业务 API 切回「加密发布之前」的明文镜像，并去掉试点 Compose 覆盖层。
# 只重建 im-app-api。不恢复数据库快照，不删 076–078 表，不改 OpenIM。
#
# 使用前先钉死旧镜像（只需一次）：
#   head -1 /var/lib/im-app/redeploy/im-app-api.rollback > /root/im-app-pre-e2ee.image
#
# 今晚若加密还没测完：
#   1. 后台把「允许名单内的账号试点」关掉并保存
#   2. bash /www/wwwroot/deploy/rollback-e2ee-to-plaintext.sh
#
# 已经写出加密会话策略时脚本会拒绝执行：那时只能关后台开关，不能退回旧镜像。

if LC_ALL=C grep -q "$(printf '\r')" "$0"; then
  printf 'FATAL: %s has CRLF line endings. Convert it to LF.\n' "$0" >&2
  exit 1
fi

set -euo pipefail

[[ "$(id -u)" == 0 ]] || { echo '[ABORT] run as root' >&2; exit 1; }

PIN="${E2EE_PLAINTEXT_IMAGE_FILE:-/root/im-app-pre-e2ee.image}"
STATE="${REDEPLOY_STATE_DIR:-/var/lib/im-app/redeploy}/im-app-api.rollback"
CONTAINER="${REDEPLOY_CONTAINER:-im-app-api}"
HEALTH_URL="${REDEPLOY_HEALTH:-http://127.0.0.1:8080/health}"
COMPOSE_DIR="${REDEPLOY_COMPOSE_DIR:-/www/wwwroot/deploy}"
OVERLAY="${REDEPLOY_OVERLAY:-/root/im-app-oss-production/oss-production-bundle/private/api.compose.json}"

fail() { printf '[ABORT] %s\n' "$*" >&2; exit 1; }

if [[ -f "$PIN" ]]; then
  PREV="$(tr -d '[:space:]' < "$PIN")"
elif [[ -f "$STATE" ]]; then
  PREV="$(head -1 "$STATE" | tr -d '[:space:]')"
else
  fail "找不到加密前镜像记录：$PIN 或 $STATE"
fi
[[ "$PREV" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "加密前镜像 ID 无效: $PREV"
docker image inspect --format '{{.Id}}' "$PREV" >/dev/null || fail "本机没有加密前镜像 $PREV，不要删 rollback 镜像"

policies="$(docker exec -i im-app-postgres psql -U im -d imapp -tAc \
  "SELECT COALESCE((SELECT COUNT(*) FROM e2ee_conversation_policies),0) + COALESCE((SELECT COUNT(*) FROM e2ee_conversation_proposals WHERE status IN ('pending','active')),0);" \
  2>/dev/null || echo 0)"
policies="$(printf '%s' "$policies" | tr -d '[:space:]')"
if [[ "$policies" != 0 && "$policies" != "" ]]; then
  fail "已经有加密会话或未完成握手（$policies 条）。只能关掉后台试点开关，不能退回旧镜像"
fi

REF="$(docker inspect --format '{{.Config.Image}}' "$CONTAINER")"
[[ -n "$REF" ]] || fail "读不到正在运行的 API 镜像名"

docker tag "$PREV" "$REF"
printf '[OK] 将 %s 指回加密前镜像 %s\n' "$REF" "$PREV"

docker compose --project-directory "$COMPOSE_DIR" --env-file "$COMPOSE_DIR/.env" \
  --project-name im-app \
  -f "$COMPOSE_DIR/docker-compose.yml" \
  -f "$OVERLAY" \
  up -d --no-deps --no-build --pull never --force-recreate api

for _ in {1..20}; do
  status="$(docker inspect -f '{{.State.Health.Status}}' "$CONTAINER" 2>/dev/null || echo missing)"
  [[ "$status" == healthy ]] && break
  sleep 3
done
code="$(curl -fsS -o /dev/null --max-time 5 -w '%{http_code}' "$HEALTH_URL" || echo 000)"
live="$(docker inspect --format '{{.Image}}' "$CONTAINER")"
[[ "$status" == healthy && "$code" == 200 && "$live" == "$PREV" ]] \
  || fail "回滚后不健康 status=$status health=$code image=$live；检查 docker logs $CONTAINER"

docker exec "$CONTAINER" sh -c 'printf "E2EE_PILOT_ENABLED=%s\n" "${E2EE_PILOT_ENABLED-}"'
printf '[OK] 已回到加密前明文 API %s\n' "$PREV"
printf '076–078 表仍保留，不影响旧版。不要用 /root/imapp-before-e2ee.dump 覆盖白天的新数据。\n'
