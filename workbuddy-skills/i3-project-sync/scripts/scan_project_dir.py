#!/usr/bin/env python3
"""本地整项目设计目录只读扫描脚本（零第三方依赖）：
递归扫描指定目录（排除隐藏目录与构建产物目录），自动识别 BRD、各 PBC 的 PRD / AT / HTML 原型，
推断所属 PBC 交付单元并执行轻量预检，输出结构化 JSON 供 WorkBuddy 生成映射确认表。
严禁修改、创建或删除目标目录下的任何文件。
"""
from __future__ import annotations
import argparse
import json
import os
import pathlib
import re
import sys

IGNORED_DIRS = {
    ".git",
    ".svn",
    ".hg",
    ".idea",
    ".vscode",
    "node_modules",
    "__pycache__",
    ".next",
    "dist",
    "build",
    "target",
    "vendor",
}

IGNORED_FILES = {".ds_store", "thumbs.db", "desktop.ini"}

PROTO_EXTS = {".html", ".htm", ".png", ".jpg", ".jpeg", ".pdf"}
MAX_MD_BYTES = 1024 * 1024
MAX_PROTO_BYTES = 5 * 1024 * 1024

PBC_PATTERNS = [
    # 优先匹配带子编号的 PBC01-02 或 PBC-01-02，再匹配常规 PBC-01 / PBC01
    re.compile(r"\b(PBC[-_ ]?\d{1,2}[-_]\d{1,2})\b", re.IGNORECASE),
    re.compile(r"(PBC[-_ ]?\d{1,2})", re.IGNORECASE),
]

REVIEW_OR_AUX_KEYWORDS = (
    "评审",
    "复审",
    "审查",
    "整改台账",
    "追溯矩阵",
    "开发规格",
    "开发清单",
    "需求清单",
    "就绪复核",
    "差距与改造",
    "团队宗旨",
    "能力分层",
    "行业包",
    "数据模型",
    "物模型",
    "交付说明",
    "增强记录",
    "附录",
)

REFERENCE_DIR_KEYWORDS = ("参考", "reference", "ref-", "sample", "benchmark")


def canonical_pbc_code(raw: str) -> str:
    s = raw.strip().upper().replace("_", "-").replace(" ", "")
    m_sub = re.match(r"^PBC-?(\d{1,2})-(\d{1,2})$", s)
    if m_sub:
        return f"PBC-{int(m_sub.group(1)):02d}-{int(m_sub.group(2)):02d}"
    m = re.match(r"^PBC-?(\d{1,2})$", s)
    if m:
        return f"PBC-{int(m.group(1)):02d}"
    return s


def read_text_head(path: pathlib.Path, max_bytes: int = 8192) -> str:
    try:
        with path.open("rb") as f:
            raw = f.read(max_bytes)
        if b"\x00" in raw:
            return ""
        return raw.decode("utf-8", errors="ignore").lstrip("\ufeff")
    except OSError:
        return ""


def extract_md_h1(text: str) -> str:
    for line in text.splitlines()[:40]:
        s = line.strip()
        if s.startswith("# "):
            return s[2:].strip()
    return ""


def extract_html_title(text: str) -> str:
    m = re.search(r"<title[^>]*>(.*?)</title>", text, re.IGNORECASE | re.DOTALL)
    if m:
        return re.sub(r"\s+", " ", m.group(1)).strip()
    m = re.search(r"<h1[^>]*>(.*?)</h1>", text, re.IGNORECASE | re.DOTALL)
    if m:
        return re.sub(r"<[^>]+>", "", re.sub(r"\s+", " ", m.group(1))).strip()
    return ""


def infer_pbc_hint(rel_path: str, file_name: str, head_text: str) -> tuple[str, str]:
    """返回 (inferredUnitCode, inferredUnitHint)。无法确定时返回 ("", "待确认")。"""
    # 1. 先检查目录名和文件名中的 PBC 编号
    for source in (file_name, rel_path):
        for pat in PBC_PATTERNS:
            m = pat.search(source)
            if m:
                code = canonical_pbc_code(m.group(1))
                # 若文件名包含子模块提示（如 PBC01-02_物联接入-PRD.md），保留子名称便于用户识别
                sub_match = re.search(r"PBC[-_ ]?\d{1,2}(?:[-_]\d{1,2})?[-_ ]([^-_.]+)", file_name, re.IGNORECASE)
                if sub_match and sub_match.group(1).upper() not in ("PRD", "AT", "AD", "BRD") and not sub_match.group(1).isdigit():
                    hint = f"{code}（{sub_match.group(1)}）"
                else:
                    hint = code
                return code, hint

    # 2. 再检查正文头部元数据表（例如 `| 所属 PBC | PBC-01 设备管理 |`）或 H1/title
    if head_text:
        m_meta = re.search(r"所属\s*PBC\s*\|?\s*[:：|]?\s*([^\n|]+)", head_text, re.IGNORECASE)
        if m_meta:
            val = m_meta.group(1).strip()
            for pat in PBC_PATTERNS:
                m = pat.search(val)
                if m:
                    return canonical_pbc_code(m.group(1)), val
        for pat in PBC_PATTERNS:
            m = pat.search(head_text[:800])
            if m:
                code = canonical_pbc_code(m.group(1))
                return code, code

    return "", "待确认"


def is_in_reference_dir(rel_parts: tuple[str, ...]) -> bool:
    for part in rel_parts[:-1]:
        low = part.lower()
        if any(kw in low for kw in REFERENCE_DIR_KEYWORDS):
            return True
    return False


def is_proto_dir(rel_parts: tuple[str, ...]) -> bool:
    for part in rel_parts[:-1]:
        low = part.lower()
        if any(kw in low for kw in ("原型", "proto", "prototype", "wireframe", "mockup", "ui")):
            return True
    return False


def classify_file(rel_path: pathlib.Path, full_path: pathlib.Path) -> tuple[str, str]:
    """返回 (artifactType, skipReason)。artifactType in {'brd','prd','at','proto','skip'}."""
    name = rel_path.name
    low_name = name.lower()
    ext = rel_path.suffix.lower()
    rel_str = rel_path.as_posix()
    rel_parts = rel_path.parts

    # 跳过非正文资源目录（如原型目录里的 assets/）
    if any(p.lower() in ("assets", "static", "fonts", "icons", "images") for p in rel_parts[:-1]):
        return "skip", "静态资源目录文件"

    # HTML / 原型图片 / 原型 PDF
    if ext in (".html", ".htm"):
        return "proto", ""
    if ext in (".png", ".jpg", ".jpeg", ".pdf"):
        if is_proto_dir(rel_parts):
            return "proto", ""
        return "skip", "非原型目录下的图片/PDF"

    # Markdown 文档分类
    if ext != ".md":
        return "skip", f"非导入目标格式（{ext or '无扩展名'}）"

    # 先排除评审报告、追溯矩阵、架构 AD、数据模型、开发规格等非 MCP 导入目标
    if any(kw in name for kw in REVIEW_OR_AUX_KEYWORDS) or any(
        kw in rel_str for kw in ("/评审/", "/产品基线/", "/04-架构/", "/02-数据模型/", "/开发规格/")
    ):
        return "skip", "辅助/评审/架构/数据模型文档（非 BRD/PRD/AT/原型）"

    # 排除明确的 AD 文档
    if re.search(r"(^|[-_ /])AD([-_. /]|$)", name, re.IGNORECASE):
        return "skip", "架构设计文档（AD 应在 Ginloop 工作台生成）"

    head = read_text_head(full_path, 4096)
    h1 = extract_md_h1(head)
    combined = f"{name} {h1}"

    if re.search(r"(^|[-_ /])BRD([-_. /]|$)", name, re.IGNORECASE) or "业务需求说明书" in combined or "商业需求" in combined:
        return "brd", ""
    if re.search(r"(^|[-_ /])PRD([-_. /]|$)", name, re.IGNORECASE) or "产品需求文档" in combined or "产品需求说明书" in combined:
        return "prd", ""
    if (
        re.search(r"(^|[-_ /])AT([-_. /]|$)", name, re.IGNORECASE)
        or "验收标准" in combined
        or "验收用例" in combined
        or "测试用例" in combined
        or "测试要点" in combined
    ):
        return "at", ""

    return "skip", "未匹配 BRD/PRD/AT 命名或标题特征"


def preflight_markdown(kind: str, full_path: pathlib.Path) -> tuple[str, list[str], dict]:
    raw = full_path.read_bytes()
    size = len(raw)
    notes = []
    if size == 0:
        return "需修复（空文件）", ["文件为空"], {"sizeBytes": 0}
    if size > MAX_MD_BYTES:
        return "需修复（超 1 MiB）", [f"体积 {size} 字节超过 1 MiB 上限"], {"sizeBytes": size}
    if b"\x00" in raw:
        return "需修复（含 NUL 字节）", ["文件包含空字节"], {"sizeBytes": size}
    try:
        text = raw.decode("utf-8").lstrip("\ufeff")
    except UnicodeDecodeError:
        return "需修复（非 UTF-8）", ["文件不是合法 UTF-8"], {"sizeBytes": size}

    h2_count = len(re.findall(r"(?m)^##\s+\S+", text))
    body_runes = len(re.sub(r"\s+", "", text))
    metrics = {"sizeBytes": size, "h2Sections": h2_count, "bodyRunes": body_runes}

    if kind == "brd":
        if h2_count >= 5 and body_runes >= 500:
            return "可直推（推送前走服务端体检）", notes, metrics
        notes.append(f"当前仅 {h2_count} 个二级章节 / {body_runes} 字，建议推送前对齐标准 BRD 模板")
        return "需补结构", notes, metrics

    if kind == "prd":
        if h2_count >= 3 and body_runes >= 300:
            return "可直推（推送前走服务端体检）", notes, metrics
        notes.append(f"当前仅 {h2_count} 个二级章节 / {body_runes} 字，建议补全核心章节")
        return "需补结构", notes, metrics

    if kind == "at":
        has_gwt_heading = bool(re.search(r"(?m)^#{2,4}\s+(?:AT|AC|TC)-\d+", text, re.IGNORECASE))
        has_gwt_words = all(w in text.lower() for w in ("given", "when", "then"))
        has_at_table = bool(re.search(r"(?m)^\|\s*(?:AT|AC|TC)-\d+\s*\|", text, re.IGNORECASE))
        has_raw_test_rows = len(re.findall(r"(?m)^\|\s*T\d{1,3}\s*\|", text))
        metrics["detectedRawTestRows"] = has_raw_test_rows
        if (has_gwt_heading and has_gwt_words) or has_at_table:
            return "可直推（推送前走服务端 AT 体检）", notes, metrics
        if has_raw_test_rows > 0:
            notes.append(f"识别到 {has_raw_test_rows} 条测试要点行（T01…），导入前需由 i3-at-composer 转换为标准 AT-xx 验收格式")
            return "需按 AT 规范转换", notes, metrics
        notes.append("未检测到标准 Given/When/Then 或 AT-xx 验收表格，导入前需整理为标准 AT 格式")
        return "需按 AT 规范转换", notes, metrics

    return "待确认", notes, metrics


def preflight_proto(full_path: pathlib.Path, is_ref: bool, is_nav_index: bool, unit_code: str) -> tuple[str, list[str], dict]:
    raw = full_path.read_bytes()
    size = len(raw)
    ext = full_path.suffix.lower()
    notes = []
    metrics = {"sizeBytes": size}

    if size == 0:
        return "需修复（空文件）", ["原型文件为空"], metrics
    if size > MAX_PROTO_BYTES:
        return "需修复（超 5 MiB）", [f"体积 {size} 字节超过 5 MiB 上限"], metrics

    if ext in (".html", ".htm"):
        try:
            text = raw.decode("utf-8")
        except UnicodeDecodeError:
            return "需修复（非 UTF-8）", ["HTML 不是合法 UTF-8"], metrics
        if b"\x00" in raw or ("<html" not in text.lower() and "<!doctype" not in text.lower() and "<body" not in text.lower() and "<div" not in text.lower()):
            return "需修复（非有效 HTML）", ["未检测到有效 HTML 标签"], metrics
        rel_assets = re.findall(r"""(?:src|href)=["'](?!https?://|//|data:|blob:|#|mailto:|javascript:)([^"']+\.(?:css|js|png|jpg|jpeg|svg|webp|woff2?))["']""", text, re.IGNORECASE)
        metrics["relativeAssetCount"] = len(rel_assets)
        if rel_assets:
            notes.append(f"含 {len(rel_assets)} 处本地相对静态资源引用（非阻断）")

    if is_ref:
        notes.append("位于外部参考原型目录，默认不导入业务 PBC")
        return "参考原型（默认跳过）", notes, metrics
    if not unit_code:
        notes.append("未能从路径/标题唯一推断所属 PBC 交付单元")
        return "需确认归属", notes, metrics
    if is_nav_index:
        notes.append("原型导航入口页（可选导入，优先导入具体业务页面）")
        return "可直推（导航页）", notes, metrics
    if notes:
        return "可直推（含本地相对资源提示）", notes, metrics
    return "可直推", notes, metrics


def scan_directory(root: pathlib.Path) -> dict:
    if not root.exists() or not root.is_dir():
        return {
            "ok": False,
            "error": f"扫描目录不存在或不是文件夹：{root}",
            "rootDir": str(root),
            "candidates": [],
        }

    candidates = []
    skipped = []

    for dirpath, dirnames, filenames in os.walk(root):
        # 原地剪枝，跳过隐藏目录与构建/依赖目录
        dirnames[:] = sorted(
            d for d in dirnames
            if not d.startswith(".") and d.lower() not in IGNORED_DIRS
        )
        for fname in sorted(filenames):
            if fname.startswith(".") or fname.lower() in IGNORED_FILES:
                continue
            full_path = pathlib.Path(dirpath) / fname
            if not full_path.is_file():
                continue
            rel_path = full_path.relative_to(root)
            kind, skip_reason = classify_file(rel_path, full_path)
            if kind == "skip":
                skipped.append({"path": rel_path.as_posix(), "reason": skip_reason})
                continue

            head = read_text_head(full_path, 4096)
            title = extract_html_title(head) if kind == "proto" else extract_md_h1(head)
            if not title:
                title = full_path.stem

            is_ref = is_in_reference_dir(rel_path.parts)
            is_nav_index = kind == "proto" and fname.lower() in ("index.html", "index.htm")

            if kind == "brd":
                unit_code, unit_hint = "PROJECT", "项目级"
                status, notes, metrics = preflight_markdown("brd", full_path)
            elif kind in ("prd", "at"):
                unit_code, unit_hint = infer_pbc_hint(rel_path.as_posix(), fname, head)
                status, notes, metrics = preflight_markdown(kind, full_path)
                if not unit_code:
                    status = "需确认归属"
            else:
                unit_code, unit_hint = infer_pbc_hint(rel_path.as_posix(), fname, head)
                status, notes, metrics = preflight_proto(full_path, is_ref, is_nav_index, unit_code)
                if is_ref:
                    unit_code, unit_hint = "", "参考素材（非业务 PBC）"

            candidates.append({
                "artifactType": kind,
                "path": rel_path.as_posix(),
                "absPath": str(full_path),
                "fileName": fname,
                "title": title,
                "inferredUnitCode": unit_code,
                "inferredUnitHint": unit_hint,
                "isReference": is_ref,
                "isNavIndex": is_nav_index,
                "preflightStatus": status,
                "notes": notes,
                "metrics": metrics,
            })

    # 按导入阶段顺序（BRD → PRD → AT → 非参考原型 → 参考原型）与单元编码稳定排序
    order_map = {"brd": 0, "prd": 1, "at": 2, "proto": 3}
    candidates.sort(key=lambda c: (order_map.get(c["artifactType"], 9), c["isReference"], c["inferredUnitCode"] or "ZZZ", c["isNavIndex"], c["path"]))

    counts = {"brd": 0, "prd": 0, "at": 0, "proto": 0, "protoReference": 0}
    by_unit: dict[str, dict[str, list[str]]] = {}
    for c in candidates:
        t = c["artifactType"]
        if t == "proto" and c["isReference"]:
            counts["protoReference"] += 1
        else:
            counts[t] = counts.get(t, 0) + 1
        if t != "brd" and not c["isReference"]:
            key = c["inferredUnitCode"] or "待确认"
            bucket = by_unit.setdefault(key, {"prd": [], "at": [], "proto": []})
            bucket[t].append(c["path"])

    return {
        "ok": True,
        "rootDir": str(root),
        "summary": {
            "totalCandidates": len(candidates),
            "counts": counts,
            "detectedUnits": sorted(k for k in by_unit.keys() if k != "待确认"),
            "hasUnassigned": "待确认" in by_unit,
            "skippedCount": len(skipped),
        },
        "byUnit": by_unit,
        "candidates": candidates,
        "skippedSamples": skipped[:30],
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="只读扫描整项目设计目录并分类识别 BRD / PRD / AT / 原型")
    parser.add_argument("--dir", required=True, help="待扫描的项目设计根目录路径")
    parser.add_argument("--json", action="store_true", help="输出紧凑 JSON")
    args = parser.parse_args()

    result = scan_directory(pathlib.Path(args.dir).expanduser().resolve())
    print(json.dumps(result, ensure_ascii=False, indent=None if args.json else 2))
    return 0 if result.get("ok") else 1


if __name__ == "__main__":
    sys.exit(main())
