#!/usr/bin/env python3
"""pbc-ddd-architect 技能摘要：对一个技能目录算内容哈希。

算法（与 SKILL.md 第 2 节一致）：
  1. 收集目录下全部普通文件（跳过 __pycache__ 与 .DS_Store），路径写成相对目录的
     正斜杠形式；
  2. 按相对路径的字节序排序；
  3. 依次写入：相对路径、NUL、文件字节、NUL；
  4. 取 sha256 的前 16 位十六进制，前面加 "sha256:"。

Go 侧（internal/domain/architect_skill.go）用同一算法。两边不一致时以本脚本的输出
为准核对——它是没有任何依赖的参考实现。

用法：
  python3 -I scripts/skill_digest.py <技能目录>
"""

import hashlib
import os
import sys

SKIP_DIRS = {"__pycache__"}
SKIP_FILES = {".DS_Store"}


def digest(root: str) -> str:
    root = os.path.abspath(root)
    paths = []
    for base, dirs, files in os.walk(root):
        dirs[:] = sorted(d for d in dirs if d not in SKIP_DIRS)
        for name in files:
            if name in SKIP_FILES:
                continue
            full = os.path.join(base, name)
            rel = os.path.relpath(full, root).replace(os.sep, "/")
            paths.append((rel, full))
    paths.sort(key=lambda p: p[0].encode("utf-8"))
    h = hashlib.sha256()
    for rel, full in paths:
        h.update(rel.encode("utf-8"))
        h.update(b"\x00")
        with open(full, "rb") as f:
            h.update(f.read())
        h.update(b"\x00")
    return "sha256:" + h.hexdigest()[:16]


def main(argv):
    if len(argv) != 2:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    print(digest(argv[1]))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
