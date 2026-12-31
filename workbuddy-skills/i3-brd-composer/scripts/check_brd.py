#!/usr/bin/env python3
"""
i3-composer BRD 确定性模板与 1.1.1 规模门禁体检脚本（零第三方依赖）。

功能：
  调用 i3-composer 无状态只读接口 POST /api/brd/check，按 brd-template-v1 标准模板
  校验本地 Markdown BRD 文件，并叠加 GinCode 1.1.1 业务域规模门禁检查
  （推荐 1～4 个、第 5 个提示人工复核、≥6 个直接阻断）。

用法：
  python3 check_brd.py --file path/to/brd.md [--url http://127.0.0.1:8080/api/brd/check] [--require-pbc-lock] [--json]

退出码：
  0  体检通过（ready=True, complete=True, issues=0，且锁定业务域数 ≤ 5；指定 --require-pbc-lock 时同时要求已锁定业务域）
  2  体检未通过（存在缺失章节、告警、阻断项，或业务域数 ≥ 6 触发 1.1.1 规模红线）
  1  运行错误（文件不存在、无法连接服务端或返回非 JSON）
"""

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request


DEFAULT_CHECK_URL = "http://127.0.0.1:8080/api/brd/check"


def derive_check_url_from_mcp_config() -> str:
    """尝试从 ~/.workbuddy/mcp.json（回退 ~/.workbuddy/.mcp.json）推导 i3-composer 的 /api/brd/check 地址（绝不读取或输出任何鉴权头）。"""
    candidates = [
        os.path.expanduser("~/.workbuddy/mcp.json"),
        os.path.expanduser("~/.workbuddy/.mcp.json"),
    ]
    for path in candidates:
        if not os.path.isfile(path):
            continue
        try:
            with open(path, "r", encoding="utf-8") as fh:
                cfg = json.load(fh)
        except Exception:
            continue
        servers = cfg.get("mcpServers")
        if not isinstance(servers, dict):
            continue
        ordered = []
        for preferred in ("ginloop", "jincheng", "i3-composer", "i3"):
            if preferred in servers:
                ordered.append(servers[preferred])
        for name, entry in servers.items():
            if name not in ("ginloop", "jincheng", "i3-composer", "i3"):
                ordered.append(entry)
        for entry in ordered:
            if not isinstance(entry, dict):
                continue
            raw_url = entry.get("url")
            if not isinstance(raw_url, str) or not raw_url.strip():
                continue
            parsed = urllib.parse.urlparse(raw_url.strip())
            if parsed.scheme in ("http", "https") and parsed.netloc:
                return f"{parsed.scheme}://{parsed.netloc}/api/brd/check"
    return DEFAULT_CHECK_URL


def run_check(file_path: str, url: str, timeout: int) -> dict:
    with open(file_path, "rb") as fh:
        raw = fh.read()
    if b"\x00" in raw:
        raise ValueError("文件包含 NUL 字节，不是合法 UTF-8 Markdown")
    if len(raw) > 1024 * 1024:
        raise ValueError(f"文件体积 {len(raw)} 字节超过 1 MiB 上限")
    text = raw.decode("utf-8")
    payload = json.dumps(
        {"text": text, "file": os.path.basename(file_path)},
        ensure_ascii=False,
    ).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=payload,
        headers={"Content-Type": "application/json; charset=utf-8"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        body = resp.read().decode("utf-8")
    return json.loads(body)


def main() -> int:
    parser = argparse.ArgumentParser(description="校验 BRD Markdown 是否满足 Ginloop 标准模板与 1.1.1 规模红线")
    parser.add_argument("--file", required=True, help="待检查的 BRD Markdown 文件路径")
    parser.add_argument("--url", default="", help="Ginloop /api/brd/check 地址（默认自动从 ~/.workbuddy/mcp.json 推导）")
    parser.add_argument("--require-pbc-lock", action="store_true", help="要求已锁定业务域边界且 0 告警")
    parser.add_argument("--timeout", type=int, default=15, help="HTTP 超时秒数（默认 15）")
    parser.add_argument("--json", action="store_true", help="以原始 JSON 输出检查报告")
    args = parser.parse_args()

    if not os.path.isfile(args.file):
        print(f"[ERROR] 找不到文件：{args.file}", file=sys.stderr)
        return 1

    url = args.url.strip() or derive_check_url_from_mcp_config()
    try:
        report = run_check(args.file, url, args.timeout)
    except urllib.error.HTTPError as exc:
        detail = exc.read().decode("utf-8", errors="replace")
        print(f"[ERROR] 接口返回 HTTP {exc.code}（{url}）：{detail}", file=sys.stderr)
        return 1
    except Exception as exc:
        print(f"[ERROR] 体检调用失败（{url}）：{exc}", file=sys.stderr)
        return 1

    counts = report.get("counts") or {}
    pbc_count = int(counts.get("pbcBoundaries", 0) or 0)
    scale_verdict = "pass"
    scale_note = ""
    if pbc_count >= 6:
        scale_verdict = "block"
        scale_note = f"当前锁定了 {pbc_count} 个业务域，超出 1.1.1 规模红线（推荐 1～4 个、第 5 个复核、≥6 个在架构设计阶段阻断），请合并或拆分为独立产品项目。"
    elif pbc_count == 5:
        scale_verdict = "review"
        scale_note = "当前锁定了 5 个业务域，进入架构设计阶段时将触发人工边界复核。"

    if args.json:
        out = dict(report)
        out["gincodeScaleGate"] = {"pbcCount": pbc_count, "verdict": scale_verdict, "note": scale_note}
        print(json.dumps(out, ensure_ascii=False, indent=2))
    else:
        issues = report.get("issues") or []
        print(f"检查地址: {url}")
        print(f"模板版本: {report.get('templateVersion', '')}")
        print(
            f"状态判定: ready={report.get('ready')} | complete={report.get('complete')} "
            f"| pbcLocked={report.get('pbcLocked')} | issues={len(issues)} | scaleGate={scale_verdict}"
        )
        print(f"结论摘要: {report.get('summary', '')}")
        if scale_note:
            print(f"1.1.1 规模门禁提示: {scale_note}")
        print(
            "识别统计: "
            f"角色={counts.get('actors', 0)}, "
            f"外部系统/端={counts.get('externalSystems', 0)}, "
            f"锁定业务域={pbc_count}, "
            f"业务需求={counts.get('requirements', 0)}, "
            f"业务场景={counts.get('scenarios', 0)}, "
            f"业务规则={counts.get('businessRules', 0)}, "
            f"待确认={counts.get('openQuestions', 0)}"
        )
        print("\n章节明细:")
        for sec in report.get("sections") or []:
            matched = "、".join(sec.get("matchedSections") or []) or "-"
            print(
                f"  - [{sec.get('status')}] {sec.get('title')} ({sec.get('level')}) "
                f"count={sec.get('count')} matched=[{matched}] :: {sec.get('message')}"
            )
            if sec.get("guidance"):
                print(f"      修复建议: {sec.get('guidance')}")
        if issues:
            print(f"\n诊断问题 ({len(issues)} 条):")
            for idx, iss in enumerate(issues, 1):
                print(
                    f"  {idx}. [{iss.get('severity')}] {iss.get('code')} @ {iss.get('path', '-')}: "
                    f"{iss.get('text', '')}"
                )
                if iss.get("hint"):
                    print(f"     建议: {iss.get('hint')}")

    issues = report.get("issues") or []
    non_optional = [i for i in issues if i.get("code") != "BRD_NO_PBC_BOUNDARIES"]
    passed = bool(report.get("ready")) and bool(report.get("complete")) and len(non_optional) == 0 and scale_verdict != "block"
    if args.require_pbc_lock:
        passed = passed and bool(report.get("pbcLocked")) and len(issues) == 0

    if not args.json:
        print("\n结果:", "PASS（符合标准模板与 1.1.1 规范）" if passed else "FAIL（请按上述提示修复后重试）")
    return 0 if passed else 2


if __name__ == "__main__":
    sys.exit(main())
