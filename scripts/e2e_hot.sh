#!/usr/bin/env bash
# 端到端验收：热榜读 miss 回源、空榜单就绪标记、构建锁竞争降级与公开接口参数校验。
# 前置：Docker 中间件（MySQL/Redis）与后端已启动，数据库已执行迁移。
# 用法：./scripts/e2e_hot.sh
set -euo pipefail

API=${API:-http://127.0.0.1:8080/api/v1}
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

redis_cmd() {
  docker exec gopulse-redis redis-cli "$@"
}

cleanup() {
  redis_cmd DEL hot:post:rank:lock >/dev/null 2>&1 || true
}
trap cleanup EXIT

read -r ALICE_ID ALICE_TOKEN <<<"$(new_user hot_alice)"
read -r BOB_ID BOB_TOKEN <<<"$(new_user hot_bob)"
echo "alice=$ALICE_ID bob=$BOB_ID"

echo '--- 造数据并触发读 miss 回源物化 ---'
P1=$(create_post "$ALICE_TOKEN" "热榜验收帖子一")
P2=$(create_post "$ALICE_TOKEN" "热榜验收帖子二")
curl -s -X PUT "$API/posts/$P1/like" -H "Authorization: Bearer $BOB_TOKEN" >/dev/null
curl -s -X POST "$API/posts/$P1/comments" -H "Authorization: Bearer $BOB_TOKEN" \
  -H 'Content-Type: application/json' -d '{"content":"热榜评论"}' >/dev/null
# 将测试帖计数设为高值，保证在已有数据的开发库中也稳定进入 Top100/前 50。
docker exec gopulse-mysql mysql -uroot -proot123456 -e \
  "UPDATE gopulse.posts SET like_count = 100000, comment_count = 10000 WHERE id = '$P1';" >/dev/null 2>&1

redis_cmd DEL hot:post:rank hot:post:rank:ready >/dev/null
BODY=$(curl -fsS "$API/hot?limit=50")
expect '公开读取热榜成功' 0 "$(jqget '["code"]' <<<"$BODY")"
if python3 -c '
import json, sys
items = json.load(sys.stdin)["data"]["items"]
print(1 if any(item["id"] == sys.argv[1] for item in items) else 0)
' "$P1" <<<"$BODY" | grep -qx 1; then
  echo "ok   回源结果包含测试帖子 ($P1)"
else
  echo "FAIL 回源结果未包含测试帖子 $P1" >&2
  FAILED=$((FAILED + 1))
fi
expect '榜单 Key 已生成' 1 "$(redis_cmd EXISTS hot:post:rank | tr -d '[:space:]')"
expect '就绪标记已生成' 1 "$(redis_cmd EXISTS hot:post:rank:ready | tr -d '[:space:]')"
expect '榜单已写入测试帖子' 1 "$(python3 -c "
import subprocess,sys
out=subprocess.check_output(['docker','exec','gopulse-redis','redis-cli','ZSCORE','hot:post:rank','%020d' % int(sys.argv[1])],text=True).strip()
print(1 if out and out != 'nil' else 0)
" "$P1")"
TTL=$(redis_cmd TTL hot:post:rank | tr -d '[:space:]')
if [[ "$TTL" =~ ^[0-9]+$ ]] && ((TTL > 0 && TTL <= 1800)); then
  echo "ok   榜单 TTL 在 (0,1800] 内 ($TTL)"
else
  echo "FAIL 榜单 TTL 异常: [$TTL]" >&2
  FAILED=$((FAILED + 1))
fi

echo '--- 读取不续期 TTL ---'
BEFORE=$(redis_cmd TTL hot:post:rank | tr -d '[:space:]')
sleep 1
curl -fsS "$API/hot" >/dev/null
AFTER=$(redis_cmd TTL hot:post:rank | tr -d '[:space:]')
if ((AFTER <= BEFORE)); then
  echo "ok   读取不续期 TTL ($BEFORE -> $AFTER)"
else
  echo "FAIL 读取后续期了 TTL ($BEFORE -> $AFTER)" >&2
  FAILED=$((FAILED + 1))
fi

echo '--- 空榜单就绪标记 ---'
redis_cmd DEL hot:post:rank >/dev/null
redis_cmd SET hot:post:rank:ready 1 EX 1800 >/dev/null
BODY=$(curl -fsS "$API/hot")
expect '就绪标记存在且榜单缺失返回空数组' 0 "$(jqget '["data"]["items"].__len__()' <<<"$BODY")"
expect '空榜单读取不创建正式榜单' 0 "$(redis_cmd EXISTS hot:post:rank | tr -d '[:space:]')"

echo '--- 锁占用时直接回源且不写缓存 ---'
redis_cmd DEL hot:post:rank hot:post:rank:ready >/dev/null
redis_cmd SET hot:post:rank:lock held-by-script EX 10 >/dev/null
BODY=$(curl -fsS "$API/hot")
expect '锁占用时热榜仍可读取' 0 "$(jqget '["code"]' <<<"$BODY")"
expect '锁占用时不写正式榜单' 0 "$(redis_cmd EXISTS hot:post:rank | tr -d '[:space:]')"
expect '锁占用时不写就绪标记' 0 "$(redis_cmd EXISTS hot:post:rank:ready | tr -d '[:space:]')"
redis_cmd DEL hot:post:rank:lock >/dev/null
BODY=$(curl -fsS "$API/hot")
expect '释放锁后读取回源成功' 0 "$(jqget '["code"]' <<<"$BODY")"
expect '释放锁后重新生成榜单' 1 "$(redis_cmd EXISTS hot:post:rank | tr -d '[:space:]')"

echo '--- 参数校验（公开接口无需 Token） ---'
expect_status 'limit 越界' 400 "$API/hot?limit=51"
expect_status 'limit 前导零' 400 "$API/hot?limit=01"
expect_status 'limit 非数字' 400 "$API/hot?limit=abc"

echo
if ((FAILED > 0)); then
  echo "验收失败：$FAILED 项不符合预期" >&2
  exit 1
fi
echo '验收通过：热榜读 miss 回源、空榜单、锁占用降级与参数校验均符合预期'
