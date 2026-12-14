#!/usr/bin/env bash
# 端到端验收：Feed 扇出、懒重建、双键游标分页、关注失效与 post_created mandatory。
# 前置：Docker 中间件（MySQL/Redis/RabbitMQ）与后端已启动，数据库已执行迁移。
# 用法：./scripts/e2e_feed.sh
# FEED_WAIT_TIMEOUT 设置异步扇出与重建后可见的等待期限，单位为秒，默认 30。
set -euo pipefail

API=${API:-http://127.0.0.1:8080/api/v1}
MGR=${MGR:-http://127.0.0.1:15672/api}
CRED=${CRED:-gopulse:gopulse123456}
VH=${VH:-gopulse}
FEED_BIND="$MGR/bindings/$VH/e/gopulse.events/q/gopulse.feed"
FEED_WAIT_TIMEOUT=${FEED_WAIT_TIMEOUT:-30}
if [[ ! "$FEED_WAIT_TIMEOUT" =~ ^[1-9][0-9]*$ ]]; then
  echo 'FEED_WAIT_TIMEOUT 必须为正整数秒数' >&2
  exit 1
fi
FAILED=0
SUF=$RANDOM

jqget() { python3 -c "import sys,json;print(json.load(sys.stdin)$1)"; }

expect() {
  if [[ "$2" == "$3" ]]; then
    echo "ok   $1 ($3)"
  else
    echo "FAIL $1: want [$2] got [$3]" >&2
    FAILED=$((FAILED + 1))
  fi
}

expect_status() {
  local name=$1 want=$2
  shift 2
  local got
  got=$(curl -s -o /dev/null -w '%{http_code}' "$@")
  expect "$name" "$want" "$got"
}

new_user() { # <prefix>，stdout: "<userId> <token>"
  local name="${1}_$SUF"
  curl -s -X POST "$API/auth/register" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$name\",\"password\":\"password123\"}" >/dev/null
  local token id
  token=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$name\",\"password\":\"password123\"}" | jqget '["data"]["access_token"]')
  id=$(curl -s "$API/users/me" -H "Authorization: Bearer $token" | jqget '["data"]["id"]')
  echo "$id $token"
}

create_post() { # <token> <content>，stdout: postId
  curl -s -X POST "$API/posts" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"content\":\"$2\"}" | jqget '["data"]["id"]'
}

wait_feed_contains() { # <token> <postId>...
  local token=$1
  shift
  local ids=("$@")
  local deadline=$((SECONDS + FEED_WAIT_TIMEOUT))
  while true; do
    local body
    body=$(curl -fsS "$API/feed?limit=50" -H "Authorization: Bearer $token")
    if python3 -c '
import json, sys
data = json.load(sys.stdin)["data"]
got = {item["id"] for item in data["items"]}
sys.exit(0 if all(i in got for i in sys.argv[1:]) else 1)
' "${ids[@]}" <<<"$body"; then
      return 0
    fi
    if ((SECONDS >= deadline)); then
      echo "等待 Feed 出现帖子超时: ${ids[*]}" >&2
      return 1
    fi
    sleep 0.5
  done
}

feed_has() { # <token> <postId>，stdout: True/False
  local token=$1 post=$2
  curl -fsS "$API/feed?limit=50" -H "Authorization: Bearer $token" | python3 -c '
import json, sys
items = json.load(sys.stdin)["data"]["items"]
print(any(item["id"] == sys.argv[1] for item in items))
' "$post"
}

outbox_status() { # <postId>，stdout: 状态
  docker exec gopulse-mysql mysql -uroot -proot123456 -N -e \
    "SELECT status FROM gopulse.outbox_events WHERE type='post_created' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'\$.post_id'))='$1' ORDER BY id DESC LIMIT 1;" \
    2>/dev/null | tr -d '[:space:]'
}

restore_feed_binding() {
  local code
  code=$(curl -sS --connect-timeout 5 --max-time 10 -o /dev/null -w '%{http_code}' \
    -u "$CRED" -X POST "$FEED_BIND" -H 'Content-Type: application/json' \
    -d '{"routing_key":"post_created","arguments":{}}') || return 1
  [[ "$code" == 201 || "$code" == 204 ]]
}

cleanup_feed_binding() {
  local status=$?
  trap - EXIT
  trap '' INT TERM
  if ! restore_feed_binding; then
    echo '退出清理未能恢复 post_created 绑定，请手动恢复' >&2
    if ((status == 0)); then
      status=1
    fi
  fi
  exit "$status"
}

read -r ALICE_ID ALICE_TOKEN <<<"$(new_user feed_alice)"
read -r BOB_ID BOB_TOKEN <<<"$(new_user feed_bob)"
read -r CAROL_ID CAROL_TOKEN <<<"$(new_user feed_carol)"
read -r DAVE_ID DAVE_TOKEN <<<"$(new_user feed_dave)"
echo "alice=$ALICE_ID bob=$BOB_ID carol=$CAROL_ID dave=$DAVE_ID"

echo '--- 空 Feed 建立就绪标记 ---'
BODY=$(curl -s "$API/feed" -H "Authorization: Bearer $BOB_TOKEN")
expect '初始 Feed 为空数组' 0 "$(jqget '["data"]["items"].__len__()' <<<"$BODY")"
expect '初始 Feed next_cursor 为 null' None "$(jqget '["data"]["next_cursor"]' <<<"$BODY")"

echo '--- alice 发帖，bob 关注后可见 ---'
P1=$(create_post "$ALICE_TOKEN" "Feed 第一帖")
P2=$(create_post "$ALICE_TOKEN" "Feed 第二帖")
curl -s -X PUT "$API/users/$ALICE_ID/follow" -H "Authorization: Bearer $BOB_TOKEN" >/dev/null
if wait_feed_contains "$BOB_TOKEN" "$P1" "$P2"; then
  expect 'bob Feed 同时包含两帖' 1 1
else
  expect 'bob Feed 同时包含两帖' 1 0
fi

echo '--- carol 未关注不出现 ---'
curl -s -X PUT "$API/users/$DAVE_ID/follow" -H "Authorization: Bearer $CAROL_TOKEN" >/dev/null
CAROL_BODY=$(curl -s "$API/feed" -H "Authorization: Bearer $CAROL_TOKEN")
expect 'carol Feed 不含 alice 帖子' 0 "$(python3 -c '
import json, sys
items = json.load(sys.stdin)["data"]["items"]
print(sum(1 for i in items if i["id"] in sys.argv[1:]))
' "$P1" "$P2" <<<"$CAROL_BODY")"

echo '--- 双键游标逐页读取 ---'
PAGE=$(curl -s "$API/feed?limit=1" -H "Authorization: Bearer $BOB_TOKEN")
NEXT=$(jqget '["data"]["next_cursor"]' <<<"$PAGE")
FIRST_ID=$(jqget '["data"]["items"][0]["id"]' <<<"$PAGE")
expect 'limit=1 返回一条' 1 "$(jqget '["data"]["items"].__len__()' <<<"$PAGE")"
if [[ "$NEXT" == *:* ]]; then
  echo "ok   next_cursor 为双键格式 ($NEXT)"
else
  echo "FAIL next_cursor 应为 published_at_ms:post_id，实际 [$NEXT]" >&2
  FAILED=$((FAILED + 1))
fi
PAGE2=$(curl -s --get "$API/feed" --data-urlencode "limit=1" --data-urlencode "cursor=$NEXT" \
  -H "Authorization: Bearer $BOB_TOKEN")
SECOND_ID=$(jqget '["data"]["items"][0]["id"]' <<<"$PAGE2")
if [[ "$FIRST_ID" != "$SECOND_ID" ]]; then
  echo "ok   两页不重复 ($FIRST_ID -> $SECOND_ID)"
else
  echo "FAIL 两页出现重复帖子 $FIRST_ID" >&2
  FAILED=$((FAILED + 1))
fi

echo '--- 删除 Redis 缓存后懒重建 ---'
docker exec gopulse-redis redis-cli DEL "feed:$BOB_ID" "feed:ready:$BOB_ID" "feed:lock:$BOB_ID" >/dev/null
if wait_feed_contains "$BOB_TOKEN" "$P1" "$P2"; then
  expect '删除缓存后重建出历史帖子' 1 1
else
  expect '删除缓存后重建出历史帖子' 1 0
fi

echo '--- 新关注作者的历史帖子触发重建 ---'
DPOST=$(create_post "$DAVE_TOKEN" "Dave 的历史帖子")
curl -s -X PUT "$API/users/$DAVE_ID/follow" -H "Authorization: Bearer $BOB_TOKEN" >/dev/null
if wait_feed_contains "$BOB_TOKEN" "$DPOST"; then
  expect '关注 dave 后可见其历史帖子' 1 1
else
  expect '关注 dave 后可见其历史帖子' 1 0
fi

echo '--- 取关后不返回 dave 帖子 ---'
curl -s -X DELETE "$API/users/$DAVE_ID/follow" -H "Authorization: Bearer $BOB_TOKEN" >/dev/null
expect '取关后 dave 帖子消失' False "$(feed_has "$BOB_TOKEN" "$DPOST")"

echo '--- 删除 post_created 绑定后事件保持待发送，恢复后补投 ---'
docker exec gopulse-redis redis-cli DEL "feed:$BOB_ID" "feed:ready:$BOB_ID" >/dev/null
wait_feed_contains "$BOB_TOKEN" "$P1" "$P2" >/dev/null
trap cleanup_feed_binding EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
code=$(curl -s -o /dev/null -w '%{http_code}' -u "$CRED" -X DELETE "$FEED_BIND/post_created")
expect '删除 Feed 绑定成功' 204 "$code"
P3=$(create_post "$ALICE_TOKEN" "绑定恢复前发布的帖子")
sleep 3
expect 'post_created 无绑定保持待发送' 0 "$(outbox_status "$P3")"
expect '无扇出时缓存 Feed 不包含新帖' False "$(feed_has "$BOB_TOKEN" "$P3")"

if restore_feed_binding; then
  trap - EXIT INT TERM
  expect '恢复 Feed 绑定成功' 1 1
else
  expect '恢复 Feed 绑定成功' 1 0
  exit 1
fi
deadline=$((SECONDS + FEED_WAIT_TIMEOUT))
while true; do
  if [[ "$(outbox_status "$P3")" == "1" ]]; then
    break
  fi
  if ((SECONDS >= deadline)); then
    echo '恢复绑定后 post_created 未在期限内投递' >&2
    FAILED=$((FAILED + 1))
    break
  fi
  sleep 0.5
done
if wait_feed_contains "$BOB_TOKEN" "$P3"; then
  expect '恢复绑定后新帖扇出可见' 1 1
else
  expect '恢复绑定后新帖扇出可见' 1 0
fi

echo '--- 鉴权与参数错误 ---'
expect_status '未登录读取 Feed' 401 "$API/feed"
expect_status 'limit 越界' 400 "$API/feed?limit=51" -H "Authorization: Bearer $BOB_TOKEN"
expect_status '非法 cursor' 400 "$API/feed?cursor=bad" -H "Authorization: Bearer $BOB_TOKEN"
expect_status 'cursor 前导零' 400 "$API/feed?cursor=01:2" -H "Authorization: Bearer $BOB_TOKEN"

echo
if ((FAILED > 0)); then
  echo "验收失败：$FAILED 项不符合预期" >&2
  exit 1
fi
echo '验收通过：Feed 扇出、懒重建、双键分页、关注失效与 mandatory 均符合预期'
