#!/usr/bin/env python3
"""本地离线兜底 AT 体检脚本：镜像 Ginloop domain.ChecksFromAT / AnalyzeATTemplate 规则。"""
import argparse
import json
import pathlib
import re
import sys

SCAFFOLD_NOTICE = "模板占位，非本单元口径"
CHECK_HEADER = re.compile(r"^(?:(?:#{1,6}|[-*+])[ \t]+)?((?:AT|AC|TC)-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)(?:[ \t：:]+|$)(.*)$")
CHECK_PARTS = re.compile(r"^(.*?)\bGiven\b[ :：]*(.*?)\bWhen\b[ :：]*(.*?)\bThen\b[ :：]*(.*)$", re.IGNORECASE)
CHECK_ID_ONLY = re.compile(r"^((?:AT|AC|TC)-[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*)$")
TABLE_SEP = re.compile(r"^\|?(?:\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?$")
HTML_BR = re.compile(r"<br\s*/?>", re.IGNORECASE)


def parse_table_row(line: str):
    s = line.strip()
    if not (s.startswith("|") and s.endswith("|")):
        return None
    parts = s[1:-1].split("|")
    return [HTML_BR.sub("；", p).strip().strip("*`").strip() for p in parts]


def detect_cols(headers):
    c = {"id": -1, "name": -1, "given": -1, "when": -1, "then": -1}
    for i, h in enumerate(headers):
        lh = h.lower()
        if c["id"] < 0 and ("编号" in h or lh == "id" or "case id" in lh or "tc id" in lh or "tc-id" in lh or ("用例" in h and "id" in lh)):
            c["id"] = i
        elif c["name"] < 0 and ("场景" in h or "名称" in h or "标题" in h or "name" in lh or "title" in lh):
            c["name"] = i
        elif c["given"] < 0 and ("前置" in h or "前提" in h or "given" in lh):
            c["given"] = i
        elif c["when"] < 0 and ("步骤" in h or "操作" in h or "方法" in h or "when" in lh or "step" in lh):
            c["when"] = i
        elif c["then"] < 0 and ("预期" in h or "断言" in h or "结果" in h or "then" in lh or "expect" in lh):
            c["then"] = i
    return c if (c["id"] >= 0 and c["when"] >= 0 and c["then"] >= 0) else None


def parse_table_checks(lines):
    checks = []
    seen = {}
    issues = []
    fence = ""
    cur = None
    i = 0
    while i < len(lines):
        line = lines[i].strip()
        if fence:
            if line.startswith(fence):
                fence = ""
            i += 1
            continue
        if line.startswith("```") or line.startswith("~~~"):
            fence = line[:3]
            cur = None
            i += 1
            continue
        if not line.startswith("|"):
            cur = None
            i += 1
            continue
        if cur is None:
            if i + 1 < len(lines) and TABLE_SEP.match(lines[i + 1].strip()):
                headers = parse_table_row(line)
                if headers:
                    cur = detect_cols(headers)
                    if cur:
                        i += 2
                        continue
            i += 1
            continue
        cells = parse_table_row(line)
        if not cells:
            cur = None
            i += 1
            continue
        get = lambda idx: cells[idx] if 0 <= idx < len(cells) else ""
        m = CHECK_ID_ONLY.match(get(cur["id"]))
        if not m:
            i += 1
            continue
        cid = m.group(1)
        if cid in seen:
            issues.append({"code": "AT_DUPLICATE_ID", "line": i + 1, "text": f"第 {i+1} 行表格编号 {cid} 与第 {seen[cid]} 行重复"})
            return [], issues
        seen[cid] = i + 1
        w, t = get(cur["when"]), get(cur["then"])
        if not w or not t:
            issues.append({"code": "AT_TABLE_INVALID", "line": i + 1, "text": f"第 {i+1} 行表格用例 {cid} 缺少操作步骤或预期结果"})
            return [], issues
        checks.append(cid)
        i += 1
    return checks, issues


def analyze(md: str):
    text = md.lstrip("\ufeff").replace("\r\n", "\n")
    lines = text.split("\n")
    if re.search(r"(?m)^[ \t]*>[ \t]*" + re.escape(SCAFFOLD_NOTICE), text):
        return {"ready": False, "checks": 0, "issues": [{"code": "AT_SCAFFOLD_PLACEHOLDER", "text": "包含脚手架占位标识"}]}

    table_checks, table_issues = parse_table_checks(lines)
    checks = []
    issues = []
    seen = {}
    saw_header = False
    cur_id = ""
    cur_line = 0
    cur_lines = []
    fence = ""

    def finish():
        nonlocal cur_id, cur_line, cur_lines
        if not cur_id:
            return
        joined = " ".join(cur_lines)
        m = CHECK_PARTS.match(joined)
        if cur_id in seen:
            issues.append({"code": "AT_DUPLICATE_ID", "line": cur_line, "text": f"第 {cur_line} 行编号 {cur_id} 与第 {seen[cur_id]} 行重复"})
        elif not m or any(not m.group(k).strip(" \t，,；;。") for k in (2, 3, 4)):
            if table_checks:
                issues.append({"code": "AT_HEADER_TABLE_CONFLICT", "line": cur_line, "text": f"第 {cur_line} 行孤立 {cur_id} 阻断后续表格回落解析"})
            else:
                issues.append({"code": "AT_INCOMPLETE_GWT", "line": cur_line, "text": f"第 {cur_line} 行用例 {cur_id} 缺少完整 Given/When/Then"})
        else:
            seen[cur_id] = cur_line
            checks.append(cur_id)
        cur_id, cur_line, cur_lines = "", 0, []

    for idx, raw in enumerate(lines):
        line = raw.strip()
        if fence:
            if line.startswith(fence):
                fence = ""
            continue
        if line.startswith("```") or line.startswith("~~~"):
            finish()
            fence = line[:3]
            continue
        hm = CHECK_HEADER.match(line)
        if hm:
            finish()
            saw_header = True
            cur_id = hm.group(1)
            cur_line = idx + 1
            cur_lines = [hm.group(2)]
        elif cur_id:
            if line.startswith("#") or (line == "" and CHECK_PARTS.match(" ".join(cur_lines))):
                finish()
            elif line:
                cur_lines.append(line.lstrip("-+* \t"))
    finish()

    if saw_header:
        if issues:
            return {"ready": False, "checks": 0, "issues": issues}
        return {"ready": len(checks) > 0, "format": "gwt_paragraphs", "checks": len(checks), "checkIds": checks, "issues": []}
    if table_issues:
        return {"ready": False, "checks": 0, "issues": table_issues}
    if table_checks:
        return {"ready": True, "format": "markdown_table", "checks": len(table_checks), "checkIds": table_checks, "issues": []}
    return {"ready": False, "checks": 0, "issues": [{"code": "AT_NO_CHECKS", "text": "未识别出任何 AT-/AC-/TC- 验收用例"}]}


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--file", required=True)
    args = p.parse_args()
    rep = analyze(pathlib.Path(args.file).read_text(encoding="utf-8"))
    print(json.dumps(rep, ensure_ascii=False, indent=2))
    sys.exit(0 if rep.get("ready") else 1)


if __name__ == "__main__":
    main()
