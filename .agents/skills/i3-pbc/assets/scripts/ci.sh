#!/bin/sh
# 从可信集成提交核对历史，不能只相信当前分支内的 lock 文件。
set -eu
cd "$(dirname "$0")/.."
python3 scripts/migrations.py check --base "${1:?请传入合并目标的提交或 ref}"
python3 tests/integration/check_guards.py
python3 tests/integration/check_catalog.py
sh scripts/build.sh
