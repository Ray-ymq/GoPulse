#!/usr/bin/env bash
# 端到端验收：通知链路的三个韧性场景。
#   1. 运行中删除 follow_created 绑定 → 消息被退回，事件保持 status = 0；恢复绑定后补投。
#   2. 停止 RabbitMQ 后关注 → 事件保持待发送；恢复后自动投递，无需重启服务。
#   3. 运行中删除 like_created 绑定后点赞 → 同样被退回并保持待发送；恢复绑定后补投。
# 前置：中间件与后端已启动，数据库已执行迁移；会短暂停止 gopulse-rabbitmq 容器。
# 用法：./scripts/e2e_resilience.sh
set -euo pipefail

API=http://127.0.0.1:8080/api/v1
MGR=http://127.0.0.1:15672/api
CRED=gopulse:gopulse123456
VH=gopulse
BIND="$MGR/bindings/$VH/e/gopulse.events/q/gopulse.notifications"

jqget() { python3 -c "import sys,json;print(json.load(sys.stdin)$1)"; }

newuser() {
  local u="u_${1}_$RANDOM"
  curl -s -X POST "$API/auth/register" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$u\",\"password\":\"password123\"}" >/dev/null
  local t
  t=$(curl -s -X POST "$API/auth/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$u\",\"password\":\"password123\"}" | jqget '["data"]["access_token"]')
  local id
  id=$(curl -s "$API/users/me" -H "Authorization: Bearer $t" | jqget '["data"]["id"]')
  echo "$id $t"
}

outbox_status() {
  docker exec gopulse-mysql mysql -uroot -proot123456 -N \
    -e "SELECT status FROM gopulse.outbox_events WHERE JSON_EXTRACT(payload,'\$.actor_id')='$1';" 2>/dev/null | tr -d '[:space:]'
}

read -r BID TB <<<"$(newuser bob)"
read -r AID TA <<<"$(newuser alice)"
echo "bob=$BID alice=$AID"

echo '=== 场景 1：运行中删除绑定后关注 ==='
code=$(curl -s -o /dev/null -w '%{http_code}' -u $CRED -X DELETE "$BIND/follow_created")
echo "delete binding -> HTTP $code"
curl -s -X PUT "$API/users/$BID/follow" -H "Authorization: Bearer $TA" >/dev/null
sleep 4
echo "outbox status (期望 0): $(outbox_status "$AID")"
echo "bob unread (期望 0): $(curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB" | jqget '["data"]["unread_count"]')"

echo '=== 恢复绑定 ==='
code=$(curl -s -o /dev/null -w '%{http_code}' -u $CRED -X POST "$BIND" \
  -H 'Content-Type: application/json' -d '{"routing_key":"follow_created","arguments":{}}')
echo "restore binding -> HTTP $code"
for i in $(seq 1 40); do
  sleep 1
  if [ "$(outbox_status "$AID")" = "1" ]; then echo "outbox 标记已发送，用时 ${i}s"; break; fi
done
sleep 3
echo "outbox status (期望 1): $(outbox_status "$AID")"
echo "bob unread (期望 1): $(curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB" | jqget '["data"]["unread_count"]')"

echo '=== 场景 2：停止 RabbitMQ 后关注，恢复后自动投递 ==='
read -r CID TC <<<"$(newuser carol)"
docker stop gopulse-rabbitmq >/dev/null
sleep 1
curl -s -X PUT "$API/users/$BID/follow" -H "Authorization: Bearer $TC" >/dev/null
sleep 3
echo "outbox status (期望 0): $(outbox_status "$CID")"
docker start gopulse-rabbitmq >/dev/null
for i in $(seq 1 40); do
  sleep 1
  if [ "$(outbox_status "$CID")" = "1" ]; then echo "恢复后 outbox 标记已发送，用时 ${i}s"; break; fi
done
for i in $(seq 1 20); do
  sleep 1
  n=$(curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB" | jqget '["data"]["unread_count"]')
  if [ "$n" = "2" ]; then echo "通知已入库，恢复后 ${i}s"; break; fi
done
echo "bob unread (期望 2): $(curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB" | jqget '["data"]["unread_count"]')"

echo '=== 场景 3：运行中删除 like_created 绑定后点赞 ==='
read -r DID TD <<<"$(newuser dave)"
POST_ID=$(curl -s -X POST "$API/posts" -H "Authorization: Bearer $TB" \
  -H 'Content-Type: application/json' -d '{"content":"韧性测试帖子"}' | jqget '["data"]["id"]')
echo "post=$POST_ID"
code=$(curl -s -o /dev/null -w '%{http_code}' -u $CRED -X DELETE "$BIND/like_created")
echo "delete binding -> HTTP $code"
curl -s -X PUT "$API/posts/$POST_ID/like" -H "Authorization: Bearer $TD" >/dev/null
sleep 4
echo "outbox status (期望 0): $(outbox_status "$DID")"
echo "bob unread (期望 2): $(curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB" | jqget '["data"]["unread_count"]')"

echo '=== 恢复 like_created 绑定 ==='
code=$(curl -s -o /dev/null -w '%{http_code}' -u $CRED -X POST "$BIND" \
  -H 'Content-Type: application/json' -d '{"routing_key":"like_created","arguments":{}}')
echo "restore binding -> HTTP $code"
for i in $(seq 1 40); do
  sleep 1
  if [ "$(outbox_status "$DID")" = "1" ]; then echo "outbox 标记已发送，用时 ${i}s"; break; fi
done
sleep 3
echo "outbox status (期望 1): $(outbox_status "$DID")"
echo "bob unread (期望 3): $(curl -s "$API/notifications/unread-count" -H "Authorization: Bearer $TB" | jqget '["data"]["unread_count"]')"
curl -s "$API/notifications?limit=5" -H "Authorization: Bearer $TB" | python3 -m json.tool
