#!/usr/bin/env python3
"""本地离线原型预检脚本（零第三方依赖）：
校验 HTML / PNG / JPEG / PDF 原型文件存在性、UTF-8 编码、5 MiB 上限、基本结构与标题提取，
并检测易在单文件沙箱预览中失效的本地相对静态资源引用（非阻断提示）。
"""
from __future__ import annotations
import argparse
import html.parser
import json
import pathlib
import re
import sys

MAX_BYTES = 5 * 1024 * 1024  # 与 MCP submit_prototype 5 MiB 上限对齐
SOFT_WARN_BYTES = 2 * 1024 * 1024
SUPPORTED_EXTS = {
    ".html": "text/html",
    ".htm": "text/html",
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
    ".pdf": "application/pdf",
}

EXTERNAL_PREFIXES = ("http://", "https://", "//", "data:", "blob:", "#", "mailto:", "javascript:", "tel:")


def is_relative_asset_ref(ref: str) -> bool:
    s = (ref or "").strip()
    if not s:
        return False
    low = s.lower()
    if any(low.startswith(p) for p in EXTERNAL_PREFIXES):
        return False
    return True


class ProtoHTMLInspector(html.parser.HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.in_title = False
        self.in_h1 = False
        self.in_h2 = False
        self.title_parts = []
        self.h1_parts = []
        self.h2_parts = []
        self.has_doctype_html = False
        self.tag_count = 0
        self.first_tag = ""
        self.stats = {
            "tables": 0,
            "headers": 0,
            "buttons": 0,
            "inputs": 0,
            "selects": 0,
            "navs": 0,
        }
        self.relative_assets = []

    def handle_decl(self, decl: str) -> None:
        if decl.strip().lower().startswith("doctype html"):
            self.has_doctype_html = True

    def handle_starttag(self, tag: str, attrs) -> None:
        t = tag.lower()
        self.tag_count += 1
        if not self.first_tag:
            self.first_tag = t
        attr_map = {k.lower(): (v or "") for k, v in attrs}
        if t == "title":
            self.in_title = True
        elif t == "h1" and not self.h1_parts:
            self.in_h1 = True
        elif t == "h2" and not self.h2_parts:
            self.in_h2 = True
        elif t == "table":
            self.stats["tables"] += 1
        elif t == "th":
            self.stats["headers"] += 1
        elif t == "button":
            self.stats["buttons"] += 1
        elif t in ("input", "textarea"):
            self.stats["inputs"] += 1
        elif t == "select":
            self.stats["selects"] += 1
        elif t in ("nav", "aside"):
            self.stats["navs"] += 1

        if t == "img" and "src" in attr_map and is_relative_asset_ref(attr_map["src"]):
            self.relative_assets.append({"tag": "img", "attr": "src", "ref": attr_map["src"].strip()})
        elif t == "script" and "src" in attr_map and is_relative_asset_ref(attr_map["src"]):
            self.relative_assets.append({"tag": "script", "attr": "src", "ref": attr_map["src"].strip()})
        elif t == "link" and "href" in attr_map:
            rel = attr_map.get("rel", "").lower()
            if (not rel or "stylesheet" in rel or "icon" in rel or "preload" in rel) and is_relative_asset_ref(attr_map["href"]):
                self.relative_assets.append({"tag": "link", "attr": "href", "ref": attr_map["href"].strip()})

    def handle_endtag(self, tag: str) -> None:
        t = tag.lower()
        if t == "title":
            self.in_title = False
        elif t == "h1":
            self.in_h1 = False
        elif t == "h2":
            self.in_h2 = False

    def handle_data(self, data: str) -> None:
        if self.in_title:
            self.title_parts.append(data)
        if self.in_h1:
            self.h1_parts.append(data)
        if self.in_h2:
            self.h2_parts.append(data)

    def extracted_title(self) -> str:
        for parts in (self.title_parts, self.h1_parts, self.h2_parts):
            text = re.sub(r"\s+", " ", "".join(parts)).strip()
            if text:
                return text
        return ""


def check_file(path: pathlib.Path) -> dict:
    errors = []
    warnings = []
    relative_assets = []
    html_stats = None
    title = path.stem

    if not path.exists():
        return {
            "ready": False,
            "fileName": path.name,
            "errors": [{"code": "PROTO_NOT_FOUND", "message": f"找不到原型文件：{path}"}],
            "warnings": [],
            "summary": "文件不存在",
        }
    if not path.is_file():
        return {
            "ready": False,
            "fileName": path.name,
            "errors": [{"code": "PROTO_NOT_FILE", "message": f"目标路径不是普通文件：{path}"}],
            "warnings": [],
            "summary": "目标不是普通文件",
        }

    file_name = path.name
    if ".." in file_name or file_name.startswith(".") or any(ord(ch) < 32 for ch in file_name):
        errors.append({"code": "PROTO_INVALID_FILENAME", "message": f"文件名「{file_name}」不合法（不能以点号开头、包含 .. 或控制字符）"})

    ext = path.suffix.lower()
    media_type = SUPPORTED_EXTS.get(ext, "")
    if not media_type:
        errors.append({
            "code": "PROTO_UNSUPPORTED_EXT",
            "message": f"文件扩展名「{ext or '(无)'}」不受支持，仅支持 .html / .htm / .png / .jpg / .jpeg / .pdf",
        })

    raw = path.read_bytes()
    size_bytes = len(raw)
    if size_bytes == 0:
        errors.append({"code": "PROTO_EMPTY", "message": "原型文件为空（0 字节）"})
    elif size_bytes > MAX_BYTES:
        errors.append({
            "code": "PROTO_TOO_LARGE",
            "message": f"原型文件大小 {size_bytes} 字节超过 5 MiB（{MAX_BYTES} 字节）上限，请压缩或拆分为单页原型",
        })
    elif size_bytes > SOFT_WARN_BYTES:
        warnings.append({
            "code": "PROTO_LARGE_FILE",
            "message": f"原型文件体积较大（{size_bytes / (1024 * 1024):.2f} MiB），上传耗时可能略长",
        })

    if media_type == "text/html" and size_bytes > 0:
        if b"\x00" in raw:
            errors.append({"code": "PROTO_NUL_BYTE", "message": "HTML 原型包含 NUL 空字节，不是合法 UTF-8 文本"})
        else:
            try:
                text = raw.decode("utf-8")
            except UnicodeDecodeError as exc:
                errors.append({"code": "PROTO_INVALID_UTF8", "message": f"HTML 原型不是合法 UTF-8 编码：{exc}"})
                text = ""
            if text:
                inspector = ProtoHTMLInspector()
                try:
                    inspector.feed(text)
                    inspector.close()
                except Exception as exc:
                    errors.append({"code": "PROTO_HTML_PARSE_ERR", "message": f"HTML 解析失败：{exc}"})

                if inspector.first_tag in ("svg", "math"):
                    errors.append({"code": "PROTO_STANDALONE_SVG", "message": "独立的 SVG/MathML 文档不属于 HTML 原型，请嵌入 HTML 页面中"})
                elif not inspector.has_doctype_html and inspector.tag_count == 0:
                    errors.append({"code": "PROTO_NOT_HTML", "message": "未检测到有效 HTML 标签结构（不能是纯文本）"})

                extracted = inspector.extracted_title()
                if extracted:
                    title = extracted
                html_stats = inspector.stats
                parent = path.parent
                for item in inspector.relative_assets:
                    clean_ref = item["ref"].split("?", 1)[0].split("#", 1)[0]
                    exists_local = (parent / clean_ref).exists() if clean_ref else False
                    relative_assets.append({
                        "tag": item["tag"],
                        "attr": item["attr"],
                        "ref": item["ref"],
                        "existsLocally": exists_local,
                    })
                if relative_assets:
                    refs_preview = "、".join(dict.fromkeys(a["ref"] for a in relative_assets[:5]))
                    warnings.append({
                        "code": "PROTO_RELATIVE_ASSET",
                        "message": f"检测到 {len(relative_assets)} 处本地相对静态资源引用（{refs_preview}）；单文件沙箱预览不会加载外部本地文件，但不影响 HTML 结构预览与详细 AD 原型语义提取。",
                    })
    elif media_type == "image/png" and size_bytes > 0:
        if not raw.startswith(b"\x89PNG\r\n\x1a\n"):
            errors.append({"code": "PROTO_INVALID_PNG", "message": "PNG 文件头校验失败，请确认文件未损坏"})
    elif media_type == "image/jpeg" and size_bytes > 0:
        if not raw.startswith(b"\xff\xd8\xff"):
            errors.append({"code": "PROTO_INVALID_JPEG", "message": "JPEG 文件头校验失败，请确认文件未损坏"})
    elif media_type == "application/pdf" and size_bytes > 0:
        if not raw.startswith(b"%PDF-"):
            errors.append({"code": "PROTO_INVALID_PDF", "message": "PDF 文件头校验失败，请确认文件未损坏"})

    ready = len(errors) == 0
    if ready:
        if warnings:
            summary = f"预检通过（含 {len(warnings)} 条非阻断提示）：{file_name}（{media_type}，{size_bytes} 字节）"
        else:
            summary = f"预检通过：{file_name}（{media_type}，{size_bytes} 字节）"
    else:
        summary = f"预检未通过（{len(errors)} 项阻断）：" + "；".join(e["message"] for e in errors)

    result = {
        "ready": ready,
        "fileName": file_name,
        "path": str(path),
        "title": title,
        "mediaType": media_type,
        "sizeBytes": size_bytes,
        "relativeAssets": relative_assets,
        "warnings": warnings,
        "errors": errors,
        "summary": summary,
    }
    if html_stats is not None:
        result["htmlStats"] = html_stats
    return result


def inline_local_assets(src_path: pathlib.Path, html_text: str) -> tuple[str, list[str], list[str]]:
    """只读内联同目录（及子目录）下的相对 CSS / JS 资源，生成沙箱 iframe 可完整渲染的单文件 HTML。
    严禁修改源文件，严禁越过源文件所在目录读取上级路径（防路径穿越）。
    返回 (bundled_html, inlined_refs, skipped_refs)。
    """
    base_dir = src_path.parent.resolve()
    inlined: list[str] = []
    skipped: list[str] = []

    def safe_read_sibling(ref: str) -> str | None:
        clean = ref.split("?", 1)[0].split("#", 1)[0].strip()
        if not clean or clean.startswith("/") or ".." in pathlib.PurePosixPath(clean).parts:
            return None
        target = (base_dir / clean).resolve()
        try:
            target.relative_to(base_dir)
        except ValueError:
            return None
        if not target.is_file():
            return None
        try:
            raw = target.read_bytes()
            if b"\x00" in raw or len(raw) > 2 * 1024 * 1024:
                return None
            return raw.decode("utf-8").lstrip("\ufeff")
        except (OSError, UnicodeDecodeError):
            return None

    link_re = re.compile(
        r"""<link\b(?=[^>]*\brel\s*=\s*["']?stylesheet["']?)[^>]*\bhref\s*=\s*["']([^"']+)["'][^>]*>""",
        re.IGNORECASE,
    )

    def repl_css(m: re.Match) -> str:
        ref = m.group(1).strip()
        if not is_relative_asset_ref(ref):
            return m.group(0)
        css = safe_read_sibling(ref)
        if css is None:
            skipped.append(ref)
            return m.group(0)
        inlined.append(ref)
        safe_css = css.replace("</style>", "<\\/style>")
        return f"<style data-inlined-from=\"{ref}\">\n{safe_css}\n</style>"

    out = link_re.sub(repl_css, html_text)

    script_re = re.compile(
        r"""<script\b[^>]*\bsrc\s*=\s*["']([^"']+)["'][^>]*>\s*</script>""",
        re.IGNORECASE,
    )

    def repl_js(m: re.Match) -> str:
        ref = m.group(1).strip()
        if not is_relative_asset_ref(ref):
            return m.group(0)
        js = safe_read_sibling(ref)
        if js is None:
            skipped.append(ref)
            return m.group(0)
        inlined.append(ref)
        safe_js = js.replace("</script>", "<\\/script>")
        return f"<script data-inlined-from=\"{ref}\">\n{safe_js}\n</script>"

    out = script_re.sub(repl_js, out)
    return out, inlined, skipped


def main() -> int:
    parser = argparse.ArgumentParser(description="离线校验本地原型文件是否满足 Ginloop MCP 导入规范")
    parser.add_argument("--file", required=True, help="待检查的本地原型文件路径")
    parser.add_argument("--inline-out", help="可选：将同目录相对 CSS/JS 只读内联后写入指定临时单文件 HTML（不改源文件）")
    parser.add_argument("--json", action="store_true", help="输出紧凑 JSON")
    args = parser.parse_args()

    path = pathlib.Path(args.file)
    rep = check_file(path)

    if args.inline_out and rep.get("ready") and rep.get("mediaType") == "text/html":
        src_text = path.read_bytes().decode("utf-8")
        bundled, inlined, skipped = inline_local_assets(path, src_text)
        bundled_bytes = bundled.encode("utf-8")
        if len(bundled_bytes) > MAX_BYTES:
            rep["ready"] = False
            rep["errors"].append({
                "code": "PROTO_BUNDLED_TOO_LARGE",
                "message": f"内联静态资源后体积 {len(bundled_bytes)} 字节超过 5 MiB 上限，请直接上传原 HTML 或精简静态资源",
            })
        else:
            out_path = pathlib.Path(args.inline_out)
            if out_path.resolve() == path.resolve():
                rep["ready"] = False
                rep["errors"].append({
                    "code": "PROTO_INLINE_OVERWRITE_BLOCKED",
                    "message": "禁止 --inline-out 覆盖本地源原型文件，请指定独立的临时输出路径",
                })
            else:
                out_path.parent.mkdir(parents=True, exist_ok=True)
                out_path.write_bytes(bundled_bytes)
                rep["bundledPath"] = str(out_path)
                rep["bundledSizeBytes"] = len(bundled_bytes)
                rep["inlinedAssets"] = inlined
                rep["skippedAssets"] = skipped

    print(json.dumps(rep, ensure_ascii=False, indent=None if args.json else 2))
    return 0 if rep.get("ready") else 2


if __name__ == "__main__":
    sys.exit(main())
