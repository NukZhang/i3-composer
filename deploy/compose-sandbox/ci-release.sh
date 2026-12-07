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
build_image="i3-composer:ci-$sha"

exec 9>"$root/.ci-deploy.lock"
flock -w 900 9
stage=$(mktemp -d "$root/releases/.ci.XXXXXXXX")
link="$root/.current-ci-$$"
project=i3-composer
if $verify; then
    project="i3-composer-ci-${sha:0:12}"
fi
cleanup() {
    if $verify && declare -F compose >/dev/null && [[ -f $stage/docker-local/provision.yml ]]; then
        compose "$stage" "$build_image" --profile test down --volumes >&2 \
            || printf 'Failed to clean verification project %s\n' "$project" >&2
    fi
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
for name in Dockerfile compose.yml provision.yml app-channel.conf; do
    install -m 0644 "$root/ci/$name" "$stage/docker-local/$name"
done

compose() (
    local path=$1 image=$2
    shift 2
    local files=(-f "$path/docker-local/compose.yml" -f "$path/docker-local/provision.yml")
    if [[ -f $path/sandbox.env ]]; then
        files+=(--env-file "$path/sandbox.env" -f "$path/i3-composer/deploy/compose-sandbox/app.yml")
    fi
    # Compose 优先使用进程变量。应用固定引用来自该发布目录的清单。
    unset I3_SANDBOX_TEST_IMAGE I3_SANDBOX_SOCKET_VOLUME
    I3_APP_IMAGE="$image" docker compose -p "$project" --env-file "$root/runtime.env" "${files[@]}" "$@"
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

previous=$(readlink -f -- "$root/current")
previous_sha=$(basename -- "$previous")
[[ $previous_sha =~ ^[0-9a-f]{40}$ && $previous == "$root/releases/$previous_sha" ]]
release="$root/releases/$sha"
image="i3-composer:${sha:0:12}"
previous_image="i3-composer:${previous_sha:0:12}"
printf 'Building and testing %s on %s\n' "$sha" "$(hostname -s)"
compose "$stage" "$build_image" config -q
# 发布与本地共用仓库内的 app 打包，以便随提交交付固定的 Node 工具链。
# 现有 Runner 的 go-test 镜像还提供回滚单测所需的 Python。
if [[ -n ${I3_RELEASE_APP_IMAGE_ID:-} ]]; then
    # 镜像也可由可访问上游镜像仓库的构建机预先制作。
    [[ $I3_RELEASE_APP_IMAGE_ID =~ ^sha256:[a-f0-9]{64}$ ]]
    revision=$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$I3_RELEASE_APP_IMAGE_ID")
    [[ $revision == "$sha" ]]
    docker tag "$I3_RELEASE_APP_IMAGE_ID" "$build_image"
else
    compose "$stage" "$build_image" -f "$stage/i3-composer/docker-compose.local-build.yml" --progress plain build app
fi
if [[ -n ${I3_RELEASE_GO_TEST_IMAGE_ID:-} ]]; then
    # 服务器默认网桥不可用时，预装镜像提供运行时与模块缓存，测试读取本次提交的源码。
    [[ $I3_RELEASE_GO_TEST_IMAGE_ID =~ ^sha256:[a-f0-9]{64}$ ]]
    docker run --rm --pull never --network none --workdir /src \
        --mount "type=bind,src=$stage/i3-composer,dst=/src,readonly" \
        --env GOPROXY=off --env GOSUMDB=off --entrypoint /bin/sh "$I3_RELEASE_GO_TEST_IMAGE_ID" \
        -ec 'go test -count=1 ./... && go vet ./...'
else
    compose "$stage" "$build_image" --progress plain --profile test build go-test
    compose "$stage" "$build_image" --profile test run --rm -T --no-deps go-test \
        sh -ec 'go test -count=1 ./... && go vet ./...'
fi
if $verify; then
    printf 'Pre-merge verification passed for %s\n' "$sha"
    exit 0
fi
if [[ $release == "$previous" ]]; then
    healthy
    docker image rm "$build_image" >/dev/null
    printf 'Release %s is already deployed and healthy\n' "$sha"
    exit 0
fi

# 发布应用前先核对专用引擎及镜像，并将本次镜像 ID 保存在发布目录。
IFS= read -r I3_SANDBOX_ENGINE_IMAGE < "$root/ci/sandbox-engine-image"
export I3_SANDBOX_ENGINE_IMAGE
env -u I3_SANDBOX_PROJECT bash "$stage/i3-composer/deploy/compose-sandbox/prepare.sh" "$build_image" > "$stage/sandbox.env"
compose "$stage" "$build_image" config -q

if [[ -e $release ]]; then
    diff -qr "$stage/i3-composer" "$release/i3-composer"
    for name in Dockerfile compose.yml provision.yml app-channel.conf; do
        cmp -s "$stage/docker-local/$name" "$release/docker-local/$name"
    done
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
    docker image rm "$build_image" >/dev/null
    printf 'Release %s deployed and healthy\n' "$sha"
else
    printf 'Release failed health validation; restoring release %s\n' "$previous_sha" >&2
    compose "$previous" "$previous_image" up -d --no-build --wait --wait-timeout 120
    healthy
    exit 1
fi
