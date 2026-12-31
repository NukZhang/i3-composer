#!/usr/bin/env bash
# 幂等安装/更新 Ginloop WorkBuddy Skill 套件到 ~/.workbuddy/skills/
# 仅覆盖 Ginloop 官方 5 个 Skill 目录，不触碰其他已有 Skill。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TARGET_DIR="${WORKBUDDY_SKILLS_DIR:-$HOME/.workbuddy/skills}"
SKILLS=(
  "i3-brd-composer"
  "i3-prd-composer"
  "i3-at-composer"
  "i3-proto-composer"
  "i3-project-sync"
)

mkdir -p "$TARGET_DIR"

for skill in "${SKILLS[@]}"; do
  src="$SCRIPT_DIR/$skill"
  dst="$TARGET_DIR/$skill"
  if [[ ! -d "$src" ]]; then
    echo "[ERROR] 缺少 Skill 目录: $src" >&2
    exit 1
  fi
  rm -rf "$dst"
  cp -R "$src" "$dst"
  if [[ -d "$dst/scripts" ]]; then
    chmod +x "$dst/scripts/"*.py 2>/dev/null || true
  fi
  ver="$(grep -E '^version:' "$dst/SKILL.md" | head -n 1 | sed -E 's/^version:[[:space:]]*"?([^"]*)"?/\1/' || true)"
  echo "[OK] 已安装 $skill (${ver:-unknown}) -> $dst"
done

echo ""
echo "全部 ${#SKILLS[@]} 个 Ginloop WorkBuddy Skill 安装完成（目标目录：${TARGET_DIR}）。"
echo "如尚未配置 MCP 连接器，请打开 Ginloop「配置 → MCP 接入」复制配置到 ~/.workbuddy/mcp.json。"
