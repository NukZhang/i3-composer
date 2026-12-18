#!/usr/bin/env python3
"""对话工作台端到端重跑驱动（隔离实例 convr2）。

只通过对话接口推进：发消息、等卡片、逐张批准。每次批准之后不再发消息，
只观察「有没有 session.system.posted + 新一轮 turn.started + 后续工具调用」。
脚本把每一步的观察写成 JSON（trace.json），并把人工输入计数（消息条数 / 点击次数）
单独记下来，供报告引用。

用法：
  BASE=http://127.0.0.1:18150 SID=<会话> COOKIE='i3_sess=…' python3 drive.py <步骤...>
步骤：project brd decide lock backlog5 run checks tag release
"""
import json
import os
import sys
import time
import urllib.error
import urllib.request

BASE = os.environ.get("BASE", "http://127.0.0.1:18150")
SID = os.environ["SID"]
COOKIE = os.environ.get("COOKIE", "")
OUT = os.environ.get("OUT", "/tmp/convr2/evid")
os.makedirs(OUT, exist_ok=True)
TRACE = []

messages_sent = 0
clicks = 0


def call(method, path, body=None, timeout=30):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if COOKIE:
        req.add_header("Cookie", COOKIE)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            raw = r.read()
            return r.status, json.loads(raw) if raw else None
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {"raw": raw.decode("utf-8", "replace")}


def all_events():
    out, cursor = [], ""
    while True:
        q = "?limit=100" + ("&after=" + cursor if cursor else "")
        code, page = call("GET", f"/api/sessions/{SID}/events{q}")
        if code != 200:
            return out
        out.extend(page.get("events") or [])
        if not page.get("hasMore"):
            return out
        cursor = page.get("nextCursor") or ""


def session():
    return call("GET", f"/api/sessions/{SID}")[1]


def decisions():
    code, body = call("GET", f"/api/sessions/{SID}/decisions")
    return body["decisions"] if code == 200 else []


def waiting():
    return [d for d in decisions() if d.get("state") == "waiting"]


def wait_card(action, timeout=120):
    """等一张指定 actionKind 的待拍板卡出现（续跑轮挂卡有延迟，不能点完就立刻找）。"""
    end = time.time() + timeout
    while time.time() < end:
        cards = [c for c in waiting() if c.get("actionKind") == action]
        if cards:
            return cards[-1]
        time.sleep(0.8)
    return None


def event_count():
    return len(all_events())


def wait_idle(timeout=180):
    end = time.time() + timeout
    while time.time() < end:
        s = session()
        if not s.get("activeTurnId"):
            return True
        time.sleep(0.5)
    return False


def say(text, wait=True, timeout=180):
    """发一条消息（计数 +1），并等这一轮跑完。"""
    global messages_sent
    before = session().get("turnCount", 0)
    code, body = call("POST", f"/api/sessions/{SID}/messages", {"text": text})
    if code not in (200, 201, 202):
        raise SystemExit(f"发消息失败：{code} {body}")
    messages_sent += 1
    if not wait:
        return
    end = time.time() + timeout
    while time.time() < end:
        s = session()
        if s.get("turnCount", 0) > before and not s.get("activeTurnId"):
            return s
        time.sleep(0.5)
    raise SystemExit("发送后轮次未在超时内完成：" + text)


def resolve(card, option=None, reason=None, resolution="approved"):
    """在卡片上点一下（计数 +1）。"""
    global clicks
    body = {"resolution": resolution, "reason": reason or "端到端重跑：按卡片结论执行"}
    if option:
        body["optionKey"] = option
    code, resp = call("POST", f"/api/sessions/{SID}/decisions/{card['id']}/resolve", body)
    if code != 200:
        raise SystemExit(f"拍板失败：{code} {resp}")
    clicks += 1
    return resp


def counts():
    """把事件按类型数一遍：system 文本 / claimed 轮次 / 工具证据 / superagent 文本。"""
    evs = all_events()
    return {
        "events": len(evs),
        "system": sum(1 for e in evs if e.get("type") == "text" and (e.get("data") or {}).get("speaker") == "system"),
        "claimed": sum(1 for e in evs if e.get("type") == "progress" and (e.get("data") or {}).get("state") == "claimed"),
        "tools": sum(1 for e in evs if e.get("type") == "tool"),
        "superagent": sum(1 for e in evs if e.get("type") == "text" and (e.get("data") or {}).get("speaker") == "superagent"),
    }


def turn_finished_after_system():
    """判「续跑那一轮真的跑完了」：最后一条 claimed 之后已经出现 superagent 文本，且会话空闲。

    只看 activeTurnId 不够：轮次从「已认领」到「写回正文」之间有一段 activeTurnId 还没置上的
    空窗，脚本会在那一刻误判「跑完了」，随即去点卡，结果卡还没挂出来（本轮实测踩到过一次）。
    """
    evs = all_events()
    last_claimed = -1
    for i, e in enumerate(evs):
        if e.get("type") == "progress" and (e.get("data") or {}).get("state") == "claimed":
            last_claimed = i
    if last_claimed < 0:
        return False
    replied = any(
        e.get("type") == "text" and (e.get("data") or {}).get("speaker") == "superagent"
        for e in evs[last_claimed + 1:]
    )
    return replied and not session().get("activeTurnId")


def wait_continue(before, timeout=240):
    """批准后不发消息，等「系统消息 + 新一轮 turn + 后续工具调用」出现并跑完。

    before 是批准前 counts() 的快照。判据三条同时成立才算续上：
    系统消息数 +1、claimed 轮次数 +1、并且那一轮已经写了正文且会话空闲。
    工具证据数也带上：续跑轮里有没有真的继续调工具，是「链路接上」和「只是回一句话」的分界。
    """
    end = time.time() + timeout
    while time.time() < end:
        now = counts()
        if now["system"] > before["system"] and now["claimed"] > before["claimed"] and turn_finished_after_system():
            now = counts()
            return {"continued": True, "systemMessages": now["system"] - before["system"],
                    "turns": now["claimed"] - before["claimed"],
                    "tools": now["tools"] - before["tools"],
                    "superagent": now["superagent"] - before["superagent"]}
        time.sleep(0.8)
    now = counts()
    return {"continued": False, "systemMessages": now["system"] - before["system"],
            "turns": now["claimed"] - before["claimed"], "tools": now["tools"] - before["tools"]}


def record(name, payload):
    TRACE.append({"step": name, **payload})
    with open(os.path.join(OUT, "trace.json"), "w") as f:
        json.dump({"messages": messages_sent, "clicks": clicks, "trace": TRACE}, f, ensure_ascii=False, indent=2)
    print(json.dumps({"step": name, **payload}, ensure_ascii=False)[:600])


def approve_next(name, expect_action=None, option=None, wait=True):
    """点掉当前最新的一张待拍板卡，并观察是否自动续跑。"""
    cards = waiting()
    if not cards:
        record(name, {"ok": False, "detail": "没有待拍板卡"})
        raise SystemExit(f"{name}：没有待拍板的卡")
    card = cards[-1]
    if expect_action and card.get("actionKind") != expect_action:
        record(name, {"ok": False, "detail": f"期望 {expect_action}，实际 {card.get('actionKind')}",
                      "question": card.get("question")})
        raise SystemExit(f"{name}：期望 {expect_action} 卡，实际 {card.get('actionKind')}")
    before = counts()
    resp = resolve(card, option=option)
    cont = wait_continue(before) if wait else {"continued": None}
    record(name, {
        "ok": bool((resp.get("executionResult") or {}).get("ok")) and cont.get("continued") is not False,
        "detail": {
            "decisionId": card["id"], "actionKind": card.get("actionKind"),
            "question": (card.get("question") or "")[:160],
            "options": [o.get("key") for o in (card.get("options") or [])],
            "optionKey": (resp.get("decision") or {}).get("optionKey"),
            "execution": ((resp.get("executionResult") or {}).get("summary") or "")[:200],
            "continued": cont,
        },
    })
    return card, resp, cont


def step(name):
    if name == "project":
        say("帮我建个项目")
        s = session()
        record("project", {"ok": bool(s.get("binding")), "detail": {
            "binding": (s.get("binding") or {}).get("projectId"), "turnCount": s.get("turnCount")}})
    elif name == "brd":
        say("把正式需求写进 BRD")
        cards = waiting()
        record("brd-card", {"ok": bool(cards), "detail": [{"id": c["id"], "action": c.get("actionKind"),
                                                         "q": c.get("question")} for c in cards]})
        approve_next("brd-approve", expect_action="confirm_brd")
    elif name == "decide":
        # 连续三张接受卡：PRD → AD → AT，每张都只点一下，不发消息。
        for i in range(6):
            cards = [c for c in waiting() if c.get("actionKind") == "accept_artifact"]
            if not cards:
                record("accept-none", {"ok": True, "detail": "没有更多接受卡", "round": i})
                break
            card = cards[-1]
            before = counts()
            resp = resolve(card)
            cont = wait_continue(before)
            payload = json.loads(card.get("actionPayload") or "{}") if isinstance(card.get("actionPayload"), str) else (card.get("actionPayload") or {})
            record(f"accept-{i+1}", {
                "ok": bool((resp.get("executionResult") or {}).get("ok")) and cont.get("continued") is not False,
                "detail": {"artifact": payload.get("artifact"), "version": payload.get("version"),
                           "continued": cont, "execution": ((resp.get("executionResult") or {}).get("summary") or "")[:160]},
            })
        # 三件都接受之后，续跑应该自己提出锁定输入卡。
        cards = waiting()
        record("after-accept-cards", {"ok": True, "detail": [{"action": c.get("actionKind"), "q": (c.get("question") or "")[:80]} for c in cards]})
    elif name == "lock":
        approve_next("lock-inputs", expect_action="lock_backlog_inputs")
    elif name == "backlog5":
        # 锁定批准后的续跑应自己走完 生成 → 确认 → materialize → 提交启动卡。
        cards = waiting()
        record("after-lock-cards", {"ok": True, "detail": [{"action": c.get("actionKind"), "q": (c.get("question") or "")[:100]} for c in cards]})
    elif name == "run":
        approve_next("start-run", expect_action="start_item_run")
    elif name == "checks":
        for i in range(6):
            card = wait_card("decide_check", timeout=30)
            if not card:
                record("checks-none", {"ok": True, "detail": "没有更多验收卡", "round": i})
                break
            before = counts()
            resp = resolve(card)
            cont = wait_continue(before)
            record(f"check-{i+1}", {
                "ok": cont.get("continued") is not False,
                "detail": {"q": (card.get("question") or "")[:120], "continued": cont,
                           "execution": ((resp.get("executionResult") or {}).get("summary") or "")[:160]},
            })
    elif name == "tag":
        card = wait_card("tag_unit", timeout=90)
        record("tag-card", {"ok": bool(card), "detail": card and {"id": card["id"], "q": (card.get("question") or "")[:120]}})
        if card:
            before = counts()
            resp = resolve(card)
            cont = wait_continue(before)
            record("tag-unit", {"ok": bool((resp.get("executionResult") or {}).get("ok")) and cont.get("continued") is not False,
                                "detail": {"execution": ((resp.get("executionResult") or {}).get("summary") or "")[:160], "continued": cont}})
    elif name == "release":
        first = wait_card("create_release", timeout=90)
        cards = [c for c in waiting() if c.get("actionKind") == "create_release"] or ([first] if first else [])
        record("release-cards", {"ok": bool(cards), "detail": [
            {"id": c["id"], "options": [o.get("key") for o in (c.get("options") or [])],
             "q": (c.get("question") or "")[:120]} for c in cards]})
        if cards:
            card = cards[-1]
            before = counts()
            resp = resolve(card, option="uat")
            cont = wait_continue(before)
            record("release-uat", {
                "ok": bool((resp.get("executionResult") or {}).get("ok")),
                "detail": {"optionKey": (resp.get("decision") or {}).get("optionKey"),
                           "execution": ((resp.get("executionResult") or {}).get("summary") or "")[:200],
                           "continued": cont},
            })
    else:
        raise SystemExit("未知步骤 " + name)


if __name__ == "__main__":
    for name in sys.argv[1:]:
        step(name)
    record("summary", {"ok": True, "detail": {"messages": messages_sent, "clicks": clicks}})
