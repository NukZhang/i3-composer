#!/usr/bin/env python3
"""按哈希链核对导出出来的会话账本，只留下真正落链的事实。

为什么要这一步：并发写账本时，输家的那条事实已经写进 Redis（另一个哈希键），
但 head 的 CAS 没推进，它就成了「孤儿事实」——同一 seq 会出现两条，其中只有
一条接在链上。按 key 扫描导出（export-session-ledger.sh）会把孤儿也带出来，
报告里拿它当证据就会把一次失败的写入说成发生过。

这里从最后一条事实往回按 prev 串链，孤儿单独计数并丢弃；输出仍是 JSON 数组，
顺序为链上顺序。用法：./verify-session-chain.py in.json > out.json
"""
import json
import sys

facts = json.load(open(sys.argv[1]))
by_hash = {}
for f in facts:
    by_hash.setdefault(f["hash"], f)

# 链头 = 没有别的链上事实以它为 prev 的那一条里 seq 最大的；更稳的做法是从最大
# seq 的候选出发，逐个比对 prev，遇到断链就报错而不是猜。
tail = max(facts, key=lambda f: f["seq"])
chain = [tail]
seen = {tail["hash"]}
while chain[-1]["prev"]:
    prev = by_hash.get(chain[-1]["prev"])
    if prev is None:
        raise SystemExit("链在 seq %d 断了：找不到 prev=%s" % (chain[-1]["seq"], chain[-1]["prev"]))
    if prev["hash"] in seen:
        raise SystemExit("链出现回环：seq %d" % prev["seq"])
    chain.append(prev)
    seen.add(prev["hash"])
chain.reverse()

orphans = [f for f in facts if f["hash"] not in seen]
print(
    "链上 %d 条，孤儿 %d 条（seq %s）；孤儿是并发写入输掉 CAS 的那一次，未接在链上。"
    % (len(chain), len(orphans), sorted({f["seq"] for f in orphans}) or "无"),
    file=sys.stderr,
)
json.dump(chain, sys.stdout, ensure_ascii=False, indent=2)
print(file=sys.stdout)
