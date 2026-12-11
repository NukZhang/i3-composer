#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 1 ]]; then
    printf '用法: bash prepare.sh <本地工具链镜像引用>\n' >&2
    exit 2
fi

: "${I3_SANDBOX_ENGINE_IMAGE:?指定已核验的 Docker Engine 镜像 ID 或摘要}"
if [[ ! $I3_SANDBOX_ENGINE_IMAGE =~ (^|@)sha256:[a-f0-9]{64}$ ]]; then
    printf 'I3_SANDBOX_ENGINE_IMAGE 必须是固定摘要\n' >&2
    exit 2
fi

directory=$(cd -- "$(dirname -- "$0")" && pwd)
config_digest=$(sha256sum < "$directory/engine.yml")
config_digest=${config_digest%% *}
engine_digest=${I3_SANDBOX_ENGINE_IMAGE##*sha256:}
# 更新引擎版本或配置时使用新项目，准备失败也保留正在使用的旧 socket。
project=${I3_SANDBOX_PROJECT:-i3-composer-test-${engine_digest:0:12}-${config_digest:0:12}}
compose=(docker compose -p "$project" -f "$directory/engine.yml")

image=$1
# 用本地镜像导入，专用引擎没有网络，也不会解析浮动标签。
source_layers=$(docker image inspect --format '{{json .RootFS.Layers}}' "$image")
"${compose[@]}" up --detach --no-recreate --no-build --pull never --wait >&2
engine=("${compose[@]}" exec -T engine docker --host unix:///sandbox/docker.sock)
docker image save "$image" | "${engine[@]}" image load >&2

image_id=$("${engine[@]}" image inspect --format '{{.Id}}' "$image" </dev/null)
[[ $image_id =~ ^sha256:[a-f0-9]{64}$ ]]
[[ $("${engine[@]}" image inspect --format '{{json .RootFS.Layers}}' "$image_id" </dev/null) = "$source_layers" ]]
"${engine[@]}" run --rm --pull never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --user 65532:65532 --cpus 2 --memory 768m --memory-swap 768m \
    --pids-limit 128 --entrypoint /bin/sh "$image_id" -ec '
        go version
        test -d /app/toolchains/gomod/cache/download/github.com/go-sql-driver/mysql/@v
        test -r /app/toolchains/gomod/cache/download/github.com/go-sql-driver/mysql/@v
        test -d /app/toolchains/gomod/cache/download/github.com/jackc/pgx/v5/@v
        test -r /app/toolchains/gomod/cache/download/github.com/jackc/pgx/v5/@v
        test -d /app/toolchains/gomod/cache/download/github.com/redis/go-redis/v9/@v
        test -r /app/toolchains/gomod/cache/download/github.com/redis/go-redis/v9/@v
        test -d /app/toolchains/gomod/cache/download/modernc.org/sqlite/@v
        test -r /app/toolchains/gomod/cache/download/modernc.org/sqlite/@v
        test "$(node --version)" = v24.22.3
        test "$(node /app/toolchains/node24/node_modules/typescript/bin/tsc --version)" = "Version 5.9.3"
        test -r /app/toolchains/node24/package-lock.json
        test -r /app/toolchains/node-db/package-lock.json
        test -r /app/toolchains/node-db/node_modules/mysql2/package.json
        test -r /app/toolchains/node-db/node_modules/pg/package.json
        test -r /app/toolchains/node-db/node_modules/ioredis/package.json
        test -r /app/toolchains/vue3/node_modules/vite/package.json
        java -version
        mvn --version
        test -d /app/toolchains/m2/org/springframework/boot
        test -d /app/toolchains/m2/com/h2database/h2
        test -d /app/toolchains/m2/com/mysql/mysql-connector-j
        test -d /app/toolchains/m2/org/postgresql/postgresql
        test -d /app/toolchains/m2/org/xerial/sqlite-jdbc
        test -d /app/toolchains/m2/org/springframework/boot/spring-boot-starter-data-redis
        command -v tar
        command -v timeout
    ' </dev/null >&2

# 这一份输出用于本次发布。保留上一版配置与镜像 ID 供回滚使用。
printf 'I3_SANDBOX_TEST_IMAGE=%s\nI3_SANDBOX_SOCKET_VOLUME=%s_socket\n' "$image_id" "$project"
