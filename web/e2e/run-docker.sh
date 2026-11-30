#!/bin/sh
set -eu

work=$(mktemp -d /tmp/regression/i3-e2e.XXXXXX)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/web/e2e"
# 保留仓库布局，供脚本相对读取助手和演示种子。
ln -s /workspace/internal "$work/internal"
cp /workspace/web/e2e/*.cjs "$work/web/e2e/"
cd "$work"

for suite in "$@"; do
    case "$suite" in
        */*) printf '用例名不能带路径：%s\n' "$suite" >&2; exit 2 ;;
        acceptance_*.cjs|shots_v26.cjs) ;;
        *) printf '未知验收用例：%s\n' "$suite" >&2; exit 2 ;;
    esac
    # 历史用例写死了 Mac Chromium 路径，容器里沿用镜像的浏览器配置。
    sed 's/executablePath: CHROME\([^[:alnum:]_]\)/executablePath: process.env.CHROMIUM_PATH\1/' \
        "/workspace/web/e2e/$suite" > "$work/web/e2e/$suite"
    node "$work/web/e2e/$suite"
done
