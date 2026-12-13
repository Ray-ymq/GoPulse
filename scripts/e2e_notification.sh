#!/usr/bin/env bash
# 端到端验收：关注 → outbox → relay → 通知接口的完整链路。
# 前置：中间件（MySQL/RabbitMQ）与后端已启动，数据库已执行迁移。
# 用法：./scripts/e2e_notification.sh
# NOTIFICATION_WAIT_TIMEOUT 设置通知入库的等待期限，单位为秒，默认 60。
set -euo pipefail

API=http://127.0.0.1:8080/api/v1
NOTIFICATION_WAIT_TIMEOUT=${NOTIFICATION_WAIT_TIMEOUT:-60}
if [[ ! "$NOTIFICATION_WAIT_TIMEOUT" =~ ^[1-9][0-9]*$ ]]; then
  echo 'NOTIFICATION_WAIT_TIMEOUT 必须为正整数秒数' >&2
  exit 1
fi
SUF=$RANDOM
A="alice_$SUF"
BNAME="bob_$SUF"

jqget() { python3 -c "import sys,json;print(json.load(sys.stdin)$1)"; }

curl -s -X POST "$API/auth/register" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$A\",\"password\":\"password123\"}" >/dev/null
curl -s -X POST "$API/auth/register" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$BNAME\",\"password\":\"password123\"}" >/dev/null

TA=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$A\",\"password\":\"password123\"}" | jqget '["data"]["access_token"]')
TB=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$BNAME\",\"password\":\"password123\"}" | jqget '["data"]["access_token"]')

AID=$(curl -s "$API/users/me" -H "Authorization: Bearer $TA" | jqget '["data"]["id"]')
BID=$(curl -s "$API/users/me" -H "Authorization: Bearer $TB" | jqget '["data"]["id"]')
echo "alice=$AID bob=$BID"

echo '--- follow ---'
curl -s -X PUT "$API/users/$BID/follow" -H "Authorization: Bearer $TA"; echo

echo "--- wait for bob notification (${NOTIFICATION_WAIT_TIMEOUT}s timeout) ---"
NOTIFICATION_DEADLINE=$((SECONDS + NOTIFICATION_WAIT_TIMEOUT))
while true; do
  NOTIFICATION_REMAINING=$((NOTIFICATION_DEADLINE - SECONDS))
  if ((NOTIFICATION_REMAINING <= 0)); then
    echo "等待关注通知超时：${NOTIFICATION_WAIT_TIMEOUT} 秒内未找到 actor.id=$AID、type=3 的通知" >&2
    exit 1
  fi
  NOTIFICATIONS=$(curl -fsS --max-time "$NOTIFICATION_REMAINING" "$API/notifications" -H "Authorization: Bearer $TB")
  NID=$(python3 -c '
import json, sys
items = json.load(sys.stdin)["data"]["items"]
print(next((item["id"] for item in items
            if item["type"] == 3 and item["actor"]["id"] == sys.argv[1]), ""))
' "$AID" <<<"$NOTIFICATIONS")
  if [[ -n "$NID" ]]; then
    break
  fi
  sleep 0.5
done
echo "$NOTIFICATIONS"

echo '--- unread-count ---'
curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB"; echo

echo "--- mark one read: $NID ---"
curl -s -X POST "$API/notifications/$NID/read" -H "Authorization: Bearer $TB"; echo
curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB"; echo

echo '--- mark one read again (idempotent) ---'
curl -s -o /dev/null -w '%{http_code}\n' -X POST "$API/notifications/$NID/read" -H "Authorization: Bearer $TB"

echo '--- read-all ---'
curl -s -X POST "$API/notifications/read-all" -H "Authorization: Bearer $TB"; echo

echo '--- invalid params ---'
curl -s -o /dev/null -w 'bad id: %{http_code}\n' -X POST "$API/notifications/abc/read" -H "Authorization: Bearer $TB"
curl -s -o /dev/null -w 'bad limit: %{http_code}\n' "$API/notifications?limit=0" -H "Authorization: Bearer $TB"
curl -s -o /dev/null -w 'no auth: %{http_code}\n' "$API/notifications"

echo '--- other user cannot read bob notification ---'
curl -s -o /dev/null -w 'other user: %{http_code}\n' -X POST "$API/notifications/$NID/read" -H "Authorization: Bearer $TA"

echo "$BID" >/tmp/bob_id
echo "$TB" >/tmp/bob_token
