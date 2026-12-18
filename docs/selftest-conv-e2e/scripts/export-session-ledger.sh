#!/usr/bin/env zsh
# 把隔离实例（账本前缀 conve2e/）的会话账本导出成可复核的 JSON。
#
# 为什么直接读 Redis：会话账本是私有账本，BFF 的通用 /api/facts 明确拒绝
# （store.IsPrivateAgentLedger），公开接口只暴露投影后的事件。会话账本里
# 「有没有 session.system.posted」正是 IL41ZH 的判据，所以这里只读地按 key
# 把每条事实的 seq/type/actor/opId/payload 取出来，不改任何状态。
#
# 用法：SESSION=<会话 ID> ./export-session-ledger.sh > session-ledger.json
set -euo pipefail
: "${SESSION:?需要 SESSION=<会话 ID>}"
PREFIX=${PREFIX:-conve2e}
CONTAINER=${CONTAINER:-i3-redis}

keys=(${(f)"$(docker exec "$CONTAINER" redis-cli --scan --pattern "${PREFIX}||${PREFIX}/log:@session/${SESSION}:*" | sort)"})
print -r -- '['
first=1
for k in $keys; do
  # 账本另有 .../log:@session/<id>:head 这种「当前位置」键，只记 seq 与 hash，
  # 不是事实；按 key 后缀排掉，导出的每条都必须是带 type 的事实。
  [[ "$k" == *:head ]] && continue
  raw=$(docker exec "$CONTAINER" redis-cli HGET "$k" data)
  [[ -z "$raw" ]] && continue
  if (( first )); then first=0; else print -r -- ','; fi
  print -r -- "$raw"
done
print -r -- ']'
