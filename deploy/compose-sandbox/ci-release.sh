#!/usr/bin/bash
set -euo pipefail
umask 022
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin
root=/srv/i3-composer
verify=false
if [[ $# == 1 && $1 == --verify ]]; then
    verify=true
elif (( $# != 0 )); then
    exit 2
fi
IFS= read -r sha
[[ $sha =~ ^[0-9a-f]{40}$ ]] || exit 2

exec 9>"$root/.ci-deploy.lock"
flock -w 900 9
stage=$(mktemp -d "$root/releases/.ci.XXXXXXXX")
link="$root/.current-ci-$$"
build_project="i3-composer-ci-${sha:0:12}"
build_image="i3-composer:ci-$sha"
go_test_image="i3-composer-go-test:ci-$sha"
if $verify; then
    build_project+="-verify"
    build_image="i3-composer:ci-verify-$sha"
    go_test_image="i3-composer-go-test:ci-verify-$sha"
fi
cleanup() {
    docker image rm "$go_test_image" "$build_image" >/dev/null 2>&1 || true
    rm -rf -- "$stage"
    rm -f -- "$link"
}
trap cleanup EXIT
archive="$stage/source.tar"
(ulimit -f 524288; cat > "$archive")
test "$(git get-tar-commit-id < "$archive")" = "$sha"

install -d -m 0755 "$stage/i3-composer" "$stage/docker-local"
python3 - "$archive" "$stage/i3-composer" <<'PY'
import os
import shutil
import sys
import tarfile

archive, root = sys.argv[1:]
with tarfile.open(archive, 'r:') as source:
    for entry in source:
        name = entry.name.rstrip('/')
        if not name or any(part in ('', '.', '..') for part in name.split('/')):
            raise ValueError('Unsafe path in source archive')
        path = os.path.join(root, name)
        if entry.isdir():
            os.makedirs(path, exist_ok=True)
        elif entry.isreg():
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with source.extractfile(entry) as original, open(path, 'xb') as output:
                shutil.copyfileobj(original, output)
            os.chmod(path, 0o644 | (entry.mode & 0o111))
        else:
            raise ValueError('Unsupported file type in source archive')
PY
rm -f -- "$archive"

compose() (
    local path=$1 image=$2
    shift 2
    local files=(-f "$path/docker-local/compose.yml" -f "$path/docker-local/provision.yml") app_config
    if [[ -f $path/sandbox.env ]]; then
        app_config="$path/docker-local/sandbox-app.yml"
        # 旧发布目录没有可信的副本，回滚时用管理员安装的兼容配置。
        [[ -f $app_config ]] || app_config="$root/ci/sandbox/app.yml"
        files+=(--env-file "$path/sandbox.env" -f "$app_config")
    fi
    # Compose 优先使用进程变量。应用固定引用来自该发布目录的清单。
    unset I3_SANDBOX_TEST_IMAGE I3_SANDBOX_SOCKET_VOLUME
    I3_APP_IMAGE="$image" docker compose -p i3-composer --project-directory "$path/docker-local" \
        --env-file "$root/runtime.env" "${files[@]}" "$@"
)

healthy() {
    local tries=0
    while (( tries < 15 )); do
        if curl --noproxy '*' -fsS --max-time 5 http://127.0.0.1:8080/api/health \
            | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["ok"] and d["pubsub"]["checked"] and d["pubsub"]["ok"]' 2>/dev/null \
            && curl --noproxy '*' -fsS --max-time 5 -o /dev/null http://127.0.0.1:8080/; then
            return 0
        fi
        (( tries += 1 ))
        sleep 2
    done
    return 1
}

printf 'Building and testing %s on %s\n' "$sha" "$(hostname -s)"
# 构建只读取构建变量和归档源码，不加载运行环境或 Redis、制品卷的定义。
cat > "$stage/docker-local/build.yml" <<'YAML'
services:
  app:
    image: ${I3_APP_IMAGE:?}
    build:
      args:
        VITE_DOCMOST_URL: ${VITE_DOCMOST_URL:-http://127.0.0.1:3080/}
  go-test:
    image: ${I3_GO_TEST_IMAGE:?}
YAML
(
    export I3_APP_IMAGE="$build_image" I3_GO_TEST_IMAGE="$go_test_image"
    export I3_COMPOSER_BUILD_CONTEXT="$stage/i3-composer" DOCKER_BUILDKIT=1
    # 目标机没有配置 daemon mirror。显式使用已验证的镜像地址，普通本地构建仍用 Dockerfile 默认值。
    export I3_COMPOSER_BASE_PREFIX="${I3_COMPOSER_BASE_PREFIX-mirror.ccs.tencentyun.com/library/}"
    build=(docker compose --progress plain -p "$build_project" --project-directory "$stage/docker-local"
        -f "$stage/docker-local/build.yml")
    if [[ -f $root/runtime.env ]]; then
        # 保留现有前端公开 URL，只把这一项带到仓库构建配置的插值环境。
        VITE_DOCMOST_URL=$("${build[@]}" --env-file "$root/runtime.env" config --environment \
            | sed -n 's/^VITE_DOCMOST_URL=//p')
        export VITE_DOCMOST_URL
    fi
    "${build[@]}" --env-file /dev/null -f "$stage/i3-composer/docker-compose.local-build.yml" build app go-test
)
rm -f -- "$stage/docker-local/build.yml"
# Git 在测试中需要解析自身主机名。断网容器里用 /etc/hosts 已有的 localhost，避免等 DNS 超时。
docker run --rm --pull never --network none --hostname localhost --entrypoint /bin/sh "$go_test_image" -ec '
    command -v git
    test -x "$(git --exec-path)/git-http-backend"
    command -v python3
    go test -count=1 ./...
    go vet ./...
'
if $verify; then
    printf 'Pre-merge verification passed for %s\n' "$sha"
    exit 0
fi

previous=$(readlink -f -- "$root/current")
previous_sha=$(basename -- "$previous")
[[ $previous_sha =~ ^[0-9a-f]{40}$ && $previous == "$root/releases/$previous_sha" ]]
release="$root/releases/$sha"
image="i3-composer:${sha:0:12}"
previous_image="i3-composer:${previous_sha:0:12}"
if [[ $release == "$previous" ]]; then
    healthy
    printf 'Release %s is already deployed and healthy\n' "$sha"
    exit 0
fi

# 发布应用前先核对专用引擎及镜像，并将本次镜像 ID 保存在发布目录。
for name in compose.yml provision.yml app-channel.conf; do
    install -m 0644 "$root/ci/$name" "$stage/docker-local/$name"
done
install -m 0644 "$root/ci/sandbox/app.yml" "$stage/docker-local/sandbox-app.yml"
IFS= read -r I3_SANDBOX_ENGINE_IMAGE < "$root/ci/sandbox-engine-image"
export I3_SANDBOX_ENGINE_IMAGE
env -u I3_SANDBOX_PROJECT bash "$root/ci/sandbox/prepare.sh" "$build_image" > "$stage/sandbox.env"
compose "$stage" "$build_image" config -q

if [[ -e $release ]]; then
    diff -qr "$stage/i3-composer" "$release/i3-composer"
    for name in compose.yml provision.yml app-channel.conf; do
        cmp -s "$stage/docker-local/$name" "$release/docker-local/$name"
    done
    if [[ -f $release/docker-local/sandbox-app.yml ]]; then
        cmp -s "$stage/docker-local/sandbox-app.yml" "$release/docker-local/sandbox-app.yml"
    fi
    cmp -s "$stage/sandbox.env" "$release/sandbox.env"
else
    chmod 0755 "$stage"
    mv -T -- "$stage" "$release"
fi
docker tag "$build_image" "$image"
test_image=$(sed -n 's/^I3_SANDBOX_TEST_IMAGE=//p' "$release/sandbox.env")
[[ $test_image =~ ^sha256:[a-f0-9]{64}$ ]]
if compose "$release" "$image" up -d --no-build --wait --wait-timeout 120 && healthy \
    && compose "$release" "$image" exec -T app /bin/sh -ec '
        test "$(id -u):$(id -g)" = 65532:65532
        test -S "$BACKLOG_TEST_DOCKER_SOCKET"
        test -w "$BACKLOG_TEST_DOCKER_SOCKET"
        test "$BACKLOG_TEST_GO_IMAGE" = "$1"
        test "$DELIVERY_TEST_NODE_IMAGE" = "$1"
    ' -- "$test_image" \
    && ln -s -- "$release" "$link" && mv -Tf -- "$link" "$root/current"; then
    printf 'Release %s deployed and healthy\n' "$sha"
else
    printf 'Release failed health validation; restoring release %s\n' "$previous_sha" >&2
    compose "$previous" "$previous_image" up -d --no-build --wait --wait-timeout 120
    healthy
    exit 1
fi
