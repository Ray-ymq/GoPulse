#!/usr/bin/env bash
# 端到端验收：点赞、收藏、评论 → outbox → relay → 通知接口的完整链路。
# 前置：中间件（MySQL/RabbitMQ）与后端已启动，数据库已执行迁移。
# 用法：./scripts/e2e_interaction.sh
# NOTIFICATION_WAIT_TIMEOUT 设置通知入库的等待期限，单位为秒，默认 60。
set -euo pipefail

API=${API:-http://127.0.0.1:8080/api/v1}
NOTIFICATION_WAIT_TIMEOUT=${NOTIFICATION_WAIT_TIMEOUT:-60}
if [[ ! "$NOTIFICATION_WAIT_TIMEOUT" =~ ^[1-9][0-9]*$ ]]; then
  echo 'NOTIFICATION_WAIT_TIMEOUT 必须为正整数秒数' >&2
  exit 1
fi
SUF=$RANDOM
A="alice_$SUF"
BNAME="bob_$SUF"
FAILED=0

jqget() { python3 -c "import sys,json;print(json.load(sys.stdin)$1)"; }

# expect <名称> <期望值> <实际值>
expect() {
  if [[ "$2" == "$3" ]]; then
    echo "ok   $1 ($3)"
  else
    echo "FAIL $1: want [$2] got [$3]" >&2
    FAILED=$((FAILED + 1))
  fi
}

# expect_status <名称> <期望状态码> <curl 参数...>
expect_status() {
  local name=$1 want=$2
  shift 2
  local got
  got=$(curl -s -o /dev/null -w '%{http_code}' "$@")
  expect "$name" "$want" "$got"
}

curl -s -X POST "$API/auth/register" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$A\",\"password\":\"password123\"}" >/dev/null
curl -s -X POST "$API/auth/register" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$BNAME\",\"password\":\"password123\"}" >/dev/null

TA=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$A\",\"password\":\"password123\"}" | jqget '["data"]["access_token"]')
TB=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$BNAME\",\"password\":\"password123\"}" | jqget '["data"]["access_token"]')

echo '--- create post by alice ---'
POST=$(curl -s -X POST "$API/posts" -H "Authorization: Bearer $TA" \
  -H 'Content-Type: application/json' -d '{"content":"互动端到端验收"}')
PID=$(jqget '["data"]["id"]' <<<"$POST")
echo "post=$PID"

echo '--- like (first, duplicate) ---'
LIKE=$(curl -s -X PUT "$API/posts/$PID/like" -H "Authorization: Bearer $TB")
expect '首次点赞 liked' True "$(jqget '["data"]["liked"]' <<<"$LIKE")"
expect '首次点赞 like_count' 1 "$(jqget '["data"]["like_count"]' <<<"$LIKE")"
DUP=$(curl -s -X PUT "$API/posts/$PID/like" -H "Authorization: Bearer $TB")
expect '重复点赞 like_count 不变' 1 "$(jqget '["data"]["like_count"]' <<<"$DUP")"

echo '--- collect (first, duplicate) ---'
COL=$(curl -s -X PUT "$API/posts/$PID/collect" -H "Authorization: Bearer $TB")
expect '首次收藏 collected' True "$(jqget '["data"]["collected"]' <<<"$COL")"
expect '首次收藏 collect_count' 1 "$(jqget '["data"]["collect_count"]' <<<"$COL")"
COL2=$(curl -s -X PUT "$API/posts/$PID/collect" -H "Authorization: Bearer $TB")
expect '重复收藏 collect_count 不变' 1 "$(jqget '["data"]["collect_count"]' <<<"$COL2")"

echo '--- comment ---'
CMT=$(curl -s -X POST "$API/posts/$PID/comments" -H "Authorization: Bearer $TB" \
  -H 'Content-Type: application/json' -d '{"content":"  第一条评论  "}')
CID=$(jqget '["data"]["comment"]["id"]' <<<"$CMT")
expect '评论正文去除首尾空白' 第一条评论 "$(jqget '["data"]["comment"]["content"]' <<<"$CMT")"
expect '评论 comment_count' 1 "$(jqget '["data"]["comment_count"]' <<<"$CMT")"

echo '--- comments list (public, ascending) ---'
LIST=$(curl -s "$API/posts/$PID/comments?limit=1")
expect '评论列表条数' 1 "$(jqget '["data"]["items"].__len__()' <<<"$LIST")"
expect '评论列表首条 ID' "$CID" "$(jqget '["data"]["items"][0]["id"]' <<<"$LIST")"
expect '末页 next_cursor' None "$(jqget '["data"]["next_cursor"]' <<<"$LIST")"

echo '--- interaction state ---'
STATE=$(curl -s "$API/posts/$PID/interaction" -H "Authorization: Bearer $TB")
expect '互动状态 liked' True "$(jqget '["data"]["liked"]' <<<"$STATE")"
expect '互动状态 collected' True "$(jqget '["data"]["collected"]' <<<"$STATE")"

echo '--- my likes / my collects ---'
MYLIKES=$(curl -s "$API/users/me/likes" -H "Authorization: Bearer $TB")
expect '我赞过首条帖子 ID' "$PID" "$(jqget '["data"]["items"][0]["id"]' <<<"$MYLIKES")"
MYCOLLECTS=$(curl -s "$API/users/me/collects" -H "Authorization: Bearer $TB")
expect '我收藏首条帖子 ID' "$PID" "$(jqget '["data"]["items"][0]["id"]' <<<"$MYCOLLECTS")"

echo "--- wait for alice notifications (${NOTIFICATION_WAIT_TIMEOUT}s timeout) ---"
wait_notification() { # <type> <额外校验的 python 表达式，作用在 item 上>
  local want_type=$1 check=${2:-True} deadline=$((SECONDS + NOTIFICATION_WAIT_TIMEOUT))
  while true; do
    local remaining=$((deadline - SECONDS))
    if ((remaining <= 0)); then
      echo "等待 type=$want_type 的通知超时" >&2
      FAILED=$((FAILED + 1))
      return 1
    fi
    local body id
    body=$(curl -fsS --max-time "$remaining" "$API/notifications" -H "Authorization: Bearer $TA")
    id=$(python3 -c '
import json, sys
items = json.load(sys.stdin)["data"]["items"]
print(next((i["id"] for i in items if i["type"] == int(sys.argv[1]) and eval(sys.argv[2])), ""))
' "$want_type" "$check" <<<"$body")
    if [[ -n "$id" ]]; then
      echo "$id"
      return 0
    fi
    sleep 0.5
  done
}

LIKE_NOTIFICATION=$(wait_notification 1 "\"post_id\" in i and i[\"post_id\"] == \"$PID\"")
expect '点赞通知已生成' 1 1
COMMENT_NOTIFICATION=$(wait_notification 2 "i.get(\"comment_id\") == \"$CID\"")
expect '评论通知 comment_id 正确' 1 1

echo '--- unlike / uncollect (idempotent) ---'
UNLIKE=$(curl -s -X DELETE "$API/posts/$PID/like" -H "Authorization: Bearer $TB")
expect '取消点赞 liked' False "$(jqget '["data"]["liked"]' <<<"$UNLIKE")"
expect '取消点赞 like_count' 0 "$(jqget '["data"]["like_count"]' <<<"$UNLIKE")"
UNLIKE2=$(curl -s -X DELETE "$API/posts/$PID/like" -H "Authorization: Bearer $TB")
expect '重复取消点赞 like_count' 0 "$(jqget '["data"]["like_count"]' <<<"$UNLIKE2")"
UNCOL=$(curl -s -X DELETE "$API/posts/$PID/collect" -H "Authorization: Bearer $TB")
expect '取消收藏 collect_count' 0 "$(jqget '["data"]["collect_count"]' <<<"$UNCOL")"
MYLIKES=$(curl -s "$API/users/me/likes" -H "Authorization: Bearer $TB")
expect '取消后我赞过为空' 0 "$(jqget '["data"]["items"].__len__()' <<<"$MYLIKES")"

echo '--- self like writes no notification ---'
curl -s -X PUT "$API/posts/$PID/like" -H "Authorization: Bearer $TA" >/dev/null
sleep 1
NOTIFICATIONS=$(curl -s "$API/notifications" -H "Authorization: Bearer $TA")
expect '自己点赞不产生通知' 2 "$(python3 -c '
import json, sys
items = json.load(sys.stdin)["data"]["items"]
print(sum(1 for i in items if i["type"] in (1, 2)))
' <<<"$NOTIFICATIONS")"

echo '--- error mapping ---'
expect_status '点赞不存在的帖子' 404 -X PUT "$API/posts/999999999999/like" -H "Authorization: Bearer $TB"
expect_status '非法 postId' 400 -X PUT "$API/posts/abc/like" -H "Authorization: Bearer $TB"
expect_status '未登录点赞' 401 -X PUT "$API/posts/$PID/like"
expect_status '全空白评论' 400 -X POST "$API/posts/$PID/comments" -H "Authorization: Bearer $TB" \
  -H 'Content-Type: application/json' -d '{"content":"   "}'
expect_status 'null 评论' 400 -X POST "$API/posts/$PID/comments" -H "Authorization: Bearer $TB" \
  -H 'Content-Type: application/json' -d '{"content":null}'
expect_status 'limit 越界' 400 "$API/posts/$PID/comments?limit=51"
expect_status 'cursor 为 0' 400 "$API/posts/$PID/comments?cursor=0"
expect_status '未登录我赞过' 401 "$API/users/me/likes"
expect_status '取消点赞不存在的帖子' 404 -X DELETE "$API/posts/999999999999/like" -H "Authorization: Bearer $TB"

echo
if ((FAILED > 0)); then
  echo "验收失败：$FAILED 项不符合预期" >&2
  exit 1
fi
echo "验收通过：点赞、收藏、评论与通知链路均符合预期"
echo "$PID" >/tmp/gopulse_interaction_post
