#!/usr/bin/env python3
"""本地离线兜底 PRD 体检脚本：镜像 Ginloop domain.AnalyzePRDTemplate 规则（零第三方依赖）。"""
import argparse
import json
import pathlib
import re
import sys

SCAFFOLD_NOTICE = "模板占位，非本单元口径"
MIN_HEADINGS = 3
MIN_BODY_RUNES = 300
MAX_BYTES = 1024 * 1024

PLACEHOLDER_MARKERS = [
    "此处省略",
    "以下省略",
    "（略）",
    "(略)",
    "待补充",
    SCAFFOLD_NOTICE,
]

SECTION_SPECS = [
    (
        "goalScope",
        "业务目标与范围",
        "## 1. 业务目标与范围",
        True,
        ["目标", "范围", "背景", "概述", "定位", "scope", "goal", "overview"],
    ),
    (
        "actorsFlows",
        "角色与主要流程",
        "## 2. 角色与主要流程",
        True,
        ["角色", "流程", "场景", "功能", "交互", "用例", "页面", "flow", "feature", "actor", "user"],
    ),
    (
        "rulesBoundary",
        "业务规则与边界",
        "## 3. 业务规则与边界",
        True,
        ["规则", "边界", "约束", "逻辑", "状态", "异常", "校验", "rule", "constraint", "state"],
    ),
    (
        "dataPermission",
        "数据口径与权限",
        "## 4. 数据口径与权限",
        False,
        ["数据", "权限", "字段", "模型", "实体", "隔离", "安全", "data", "permission", "auth", "schema"],
    ),
    (
        "acceptance",
        "验收要点",
        "## 5. 验收要点",
        False,
        ["验收", "测试", "标准", "口径", "指标", "acceptance", "criteria", "gwt"],
    ),
]


def strip_fenced_code(md: str) -> str:
    out = []
    fence = ""
    for raw in md.split("\n"):
        line = raw.strip()
        if fence:
            if line.startswith(fence):
                fence = ""
            continue
        if line.startswith("```") or line.startswith("~~~"):
            fence = line[:3]
            continue
        out.append(line)
    return "\n".join(out)


def extract_h2_headings(md: str):
    out = []
    fence = ""
    for raw in md.split("\n"):
        line = raw.strip()
        if fence:
            if line.startswith(fence):
                fence = ""
            continue
        if line.startswith("```") or line.startswith("~~~"):
            fence = line[:3]
            continue
        if line.startswith("## "):
            title = line[3:].strip()
            if title:
                out.append(title)
    return out


def count_body_runes(md: str) -> int:
    total = 0
    fence = ""
    for raw in md.split("\n"):
        line = raw.strip()
        if fence:
            if line.startswith(fence):
                fence = ""
                continue
        elif line.startswith("```") or line.startswith("~~~"):
            fence = line[:3]
            continue
        if line.startswith("#"):
            continue
        total += len("".join(line.split()))
    return total


def find_placeholder(md: str):
    body = strip_fenced_code(md)
    low = body.lower()
    for marker in PLACEHOLDER_MARKERS:
        if marker.lower() in low:
            return marker
    for word in ("todo", "tbd"):
        if re.search(rf"\b{word}\b", low):
            return word.upper()
    return ""


def has_assertable_gwt(md: str) -> bool:
    low = md.lower()
    if re.search(r"\bgiven\b.*\bwhen\b.*\bthen\b", low, re.DOTALL):
        return True
    for raw in md.split("\n"):
        line = raw.strip()
        if ("当" in line and ("则" in line or "时，" in line or "返回" in line or "拒绝" in line)) or (
            "前置" in line and ("预期" in line or "结果" in line)
        ):
            return True
    return False


def analyze(md: str, file_name: str = "") -> dict:
    text = md.lstrip("\ufeff").replace("\r\n", "\n")
    h2_headings = extract_h2_headings(text)
    h2_count = len(h2_headings)
    body_runes = count_body_runes(text)
    has_scaffold = bool(re.search(r"(?m)^[ \t]*>[ \t]*" + re.escape(SCAFFOLD_NOTICE), text))
    has_gwt = (not has_scaffold) and has_assertable_gwt(text)

    issues = []

    def add(sev: str, code: str, path: str, msg: str, hint: str):
        issues.append({"severity": sev, "code": code, "path": path, "text": msg, "hint": hint})

    if has_scaffold:
        add(
            "block",
            "PRD_SCAFFOLD_PLACEHOLDER",
            "text",
            f"PRD 包含脚手架占位标识「{SCAFFOLD_NOTICE}」，不能作为正式产品需求",
            "删除占位标识并替换为本单元真实业务需求",
        )
    marker = find_placeholder(text)
    if marker and marker != SCAFFOLD_NOTICE:
        add(
            "warn",
            "PRD_PLACEHOLDER_FOUND",
            "text",
            f"PRD 含有占位词「{marker}」，可能存在未补全内容",
            "将占位词补齐为明确业务口径，或将未拍板项集中写入待确认说明",
        )
    if h2_count < MIN_HEADINGS:
        add(
            "warn",
            "PRD_FEW_SECTIONS",
            "sections",
            f"PRD 仅有 {h2_count} 个二级标题（## ），建议至少 {MIN_HEADINGS} 个清晰业务章节",
            "参考标准模板拆分目标范围、角色流程、业务规则、数据权限与验收要点",
        )
    if body_runes < MIN_BODY_RUNES:
        add(
            "warn",
            "PRD_TOO_SHORT",
            "text",
            f"PRD 有效正文仅 {body_runes} 字（建议至少 {MIN_BODY_RUNES} 字）",
            "补充具体流程、规则口径与异常边界，避免停留在提纲级别",
        )

    sections = []
    missing_required = []
    missing_recommended = []
    matched_count = 0
    for key, title, heading, required, keywords in SECTION_SPECS:
        matched = [h for h in h2_headings if any(kw in h.lower() for kw in keywords)]
        if matched:
            status = "ok"
            matched_count += 1
        elif required:
            status = "missing"
            missing_required.append(title)
            add(
                "warn",
                "PRD_MISSING_REQUIRED_SECTION",
                f"sections.{key}",
                f"未识别到推荐核心章节「{title}」",
                f"建议补充「{heading}」",
            )
        else:
            status = "optional_missing"
            missing_recommended.append(title)
        sections.append({"key": key, "title": title, "status": status, "matchedSections": matched})

    if not has_gwt and not has_scaffold:
        add(
            "warn",
            "PRD_NO_ASSERTABLE_ACCEPTANCE",
            "sections.acceptance",
            "PRD 中未检测到可断言的验收要点（Given/When/Then 或「当……则……」），若单元暂无独立 AT，工作项准入回落核验将无法通过",
            "在验收要点章节补充可验证的「当……则……」或 Given/When/Then 条目",
        )

    ready = (not has_scaffold) and body_runes > 0
    complete = (
        ready
        and h2_count >= MIN_HEADINGS
        and body_runes >= MIN_BODY_RUNES
        and len(missing_required) == 0
        and len(issues) == 0
    )

    return {
        "artifact": "prd",
        "templateVersion": "prd-template-v1",
        "file": file_name,
        "ready": ready,
        "complete": complete,
        "counts": {
            "h2Sections": h2_count,
            "bodyRunes": body_runes,
            "matchedSections": matched_count,
        },
        "sections": sections,
        "missingRequired": missing_required,
        "missingRecommended": missing_recommended,
        "hasAssertableGwt": has_gwt,
        "issues": issues,
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="离线校验 PRD Markdown 是否满足 Ginloop 标准模板规范")
    parser.add_argument("--file", required=True, help="待检查的 PRD Markdown 文件路径")
    parser.add_argument("--json", action="store_true", help="输出紧凑 JSON")
    args = parser.parse_args()

    path = pathlib.Path(args.file)
    if not path.is_file():
        print(f"[ERROR] 找不到文件：{args.file}", file=sys.stderr)
        return 1
    raw = path.read_bytes()
    if b"\x00" in raw:
        print("[ERROR] 文件包含 NUL 字节，不是合法 UTF-8 Markdown", file=sys.stderr)
        return 1
    if len(raw) > MAX_BYTES:
        print(f"[ERROR] 文件体积 {len(raw)} 字节超过 1 MiB 上限", file=sys.stderr)
        return 1
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        print(f"[ERROR] 文件不是合法 UTF-8：{exc}", file=sys.stderr)
        return 1

    rep = analyze(text, path.name)
    print(json.dumps(rep, ensure_ascii=False, indent=None if args.json else 2))
    has_blocking = any(i.get("severity") == "block" for i in rep.get("issues") or [])
    return 0 if (rep.get("ready") and not has_blocking) else 2


if __name__ == "__main__":
    sys.exit(main())
