#!/usr/bin/env bash
set -euo pipefail

# 将多语言 + 内置存储 + Dapr Sidecar 的 SIT 统一运行时镜像（linux/amd64）
# 与最新版 receive-app.sh 同步安装到远端 SIT 宿主机（需管理员 SSH 权限）。
#
# 用法示例：
#   SIT_ADMIN_HOST=58.87.67.254 SIT_ADMIN_USER=root bash deploy/ssh-sit/sync-sit-runtime.sh
#   SIT_ADMIN_HOST=58.87.67.254 SIT_ADMIN_USER=ubuntu SIT_ADMIN_KEY=~/.ssh/sit_admin bash deploy/ssh-sit/sync-sit-runtime.sh
#   bash deploy/ssh-sit/sync-sit-runtime.sh --dry-run

SCRIPT_DIR=$(cd -- "$(dirname -- "$0")" && pwd)

DRY_RUN=0
for arg in "$@"; do
    case "$arg" in
        --dry-run) DRY_RUN=1 ;;
        -h|--help)
            sed -n '3,12p' "$0"
            exit 0
            ;;
        *)
            printf 'unknown argument: %s\n' "$arg" >&2
            exit 2
            ;;
    esac
done

SIT_ADMIN_HOST=${SIT_ADMIN_HOST:-58.87.67.254}
SIT_ADMIN_USER=${SIT_ADMIN_USER:-root}
SIT_ADMIN_PORT=${SIT_ADMIN_PORT:-22}
SIT_ADMIN_KEY=${SIT_ADMIN_KEY:-}
IMAGE_TAG=${IMAGE_TAG:-i3-sit-runtime-dapr:local}
TARGET_PLATFORM=${TARGET_PLATFORM:-linux/amd64}
BASE_IMAGE=${BASE_IMAGE:-}
CONF_PATH=${CONF_PATH:-/etc/i3-sit/apps.conf}
RECEIVER_DEST=${RECEIVER_DEST:-/usr/local/sbin/i3-sit-receive-app}
SKIP_BUILD=${SKIP_BUILD:-0}
SKIP_IMAGE_SYNC=${SKIP_IMAGE_SYNC:-0}

ssh_args=(
    -p "$SIT_ADMIN_PORT"
    -o StrictHostKeyChecking=accept-new
    -o ServerAliveInterval=15
)
if [[ -n $SIT_ADMIN_KEY ]]; then
    ssh_args+=(-i "$SIT_ADMIN_KEY")
fi
remote="${SIT_ADMIN_USER}@${SIT_ADMIN_HOST}"

run_or_echo() {
    if (( DRY_RUN == 1 )); then
        printf '[dry-run] %s\n' "$*"
        return 0
    fi
    eval "$@"
}

printf '==> Target SIT host: %s (%s)\n' "$remote" "$TARGET_PLATFORM"
printf '==> Runtime image:   %s\n' "$IMAGE_TAG"

if [[ $SKIP_BUILD != "1" ]]; then
    printf '==> [1/4] Building %s for %s...\n' "$IMAGE_TAG" "$TARGET_PLATFORM"
    build_extra=""
    if [[ -n $BASE_IMAGE ]]; then
        build_extra="--build-arg BASE_IMAGE=$(printf '%q' "$BASE_IMAGE") "
    fi
    if docker buildx version >/dev/null 2>&1; then
        run_or_echo "docker buildx build --platform $(printf '%q' "$TARGET_PLATFORM") --load ${build_extra}-f $(printf '%q' "$SCRIPT_DIR/Dockerfile.runtime-dapr") -t $(printf '%q' "$IMAGE_TAG") $(printf '%q' "$SCRIPT_DIR")"
    else
        run_or_echo "docker build ${build_extra}-f $(printf '%q' "$SCRIPT_DIR/Dockerfile.runtime-dapr") -t $(printf '%q' "$IMAGE_TAG") $(printf '%q' "$SCRIPT_DIR")"
    fi
fi

if [[ $SKIP_IMAGE_SYNC != "1" ]]; then
    printf '==> [2/4] Streaming %s to %s...\n' "$IMAGE_TAG" "$remote"
    if (( DRY_RUN == 1 )); then
        printf '[dry-run] docker save %q | gzip -c | ssh %s %q "gunzip -c | sudo docker load"\n' \
            "$IMAGE_TAG" "${ssh_args[*]}" "$remote"
    else
        docker save "$IMAGE_TAG" | gzip -c | ssh "${ssh_args[@]}" "$remote" 'gunzip -c | sudo docker load'
    fi
fi

printf '==> [3/4] Installing receive-app.sh -> %s and ensuring runtime config in %s...\n' "$RECEIVER_DEST" "$CONF_PATH"
if (( DRY_RUN == 1 )); then
    printf '[dry-run] ssh %s %q "sudo tee %s.tmp && sudo install -o root -g root -m 0755 %s.tmp %s && update %s"\n' \
        "${ssh_args[*]}" "$remote" "$RECEIVER_DEST" "$RECEIVER_DEST" "$RECEIVER_DEST" "$CONF_PATH"
else
    # 通过独立标准输入流传输 receive-app.sh，先做 bash -n 语法检查再原子替换目标文件。
    ssh "${ssh_args[@]}" "$remote" \
        "sudo install -d -o root -g root -m 0755 /etc/i3-sit /usr/local/sbin && sudo tee ${RECEIVER_DEST}.tmp >/dev/null && sudo bash -n ${RECEIVER_DEST}.tmp && sudo install -o root -g root -m 0755 ${RECEIVER_DEST}.tmp ${RECEIVER_DEST} && sudo rm -f ${RECEIVER_DEST}.tmp" \
        < "$SCRIPT_DIR/receive-app.sh"

    ssh "${ssh_args[@]}" "$remote" "sudo bash -se" -- "$CONF_PATH" "$IMAGE_TAG" <<'ENSURE_CONF'
set -euo pipefail
conf_path=$1
image_tag=$2
if [[ ! -f $conf_path ]]; then
    printf 'WARN: %s does not exist yet; copy deploy/ssh-sit/sit-app.conf.example first.\n' "$conf_path" >&2
    exit 0
fi
ensure_kv() {
    local k=$1 v=$2
    if ! grep -q "^${k}=" "$conf_path"; then
        printf '%s=%s\n' "$k" "$v" >> "$conf_path"
    fi
}
ensure_kv RUNTIME_DAPR_IMAGE "$image_tag"
ensure_kv DEFAULT_DATA_STORE "mysql"
ensure_kv ENABLE_DAPR "true"
ensure_kv HEALTH_TIMEOUT "60"
chmod 0600 "$conf_path"
ENSURE_CONF
fi

printf '==> [4/4] Verifying remote image and receiver script...\n'
if (( DRY_RUN == 1 )); then
    printf '[dry-run] ssh %s %q "sudo docker image inspect %s && sudo bash -n %s"\n' \
        "${ssh_args[*]}" "$remote" "$IMAGE_TAG" "$RECEIVER_DEST"
else
    ssh "${ssh_args[@]}" "$remote" \
        "sudo docker image inspect --format 'image={{.Id}} arch={{.Architecture}}' $(printf '%q' "$IMAGE_TAG") && sudo bash -n $(printf '%q' "$RECEIVER_DEST")"
fi

printf '==> SIT runtime sync completed.\n'
