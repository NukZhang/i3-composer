#!/usr/bin/env bash
set -euo pipefail

here=$(cd -- "$(dirname -- "$0")" && pwd -P)
project=i3-il1o7n-conversation-demo
app_image=$project-app:local
tool_image=$project-tool:local

if [[ $# != 1 ]]; then
  printf '用法：%s build|up|status|stop|clean\n' "$0" >&2
  exit 2
fi

# 不读调用者的 Compose、Docker 主机或 i3 配置。桌面客户端的本机上下文也必须是 Unix socket。
local_cli=(env -i "PATH=$PATH" "HOME=$HOME" docker)
endpoint=$("${local_cli[@]}" context inspect --format '{{.Endpoints.docker.Host}}')
if [[ "$endpoint" != unix:///* || ! -S "${endpoint#unix://}" ]]; then
  printf '%s\n' '请在本机 Unix socket 上运行 Docker。' >&2
  exit 2
fi
docker_cli=("${local_cli[@]}" --host "$endpoint")
compose=("${docker_cli[@]}" compose --project-name "$project" --env-file "$here/compose.env" --file "$here/compose.yml")

case "$1" in
  build)
    for image in redis:7-alpine daprio/{placement,scheduler,daprd}:1.19.0; do
      "${docker_cli[@]}" image inspect "$image" >/dev/null 2>&1 || "${docker_cli[@]}" pull "$image"
    done
    case $("${docker_cli[@]}" info --format '{{.Architecture}}') in
      aarch64|arm64) arch=arm64 ;;
      x86_64|amd64) arch=amd64 ;;
      *) printf '%s\n' '需要 arm64 或 amd64 Docker 引擎。' >&2; exit 2 ;;
    esac
    scratch=$(mktemp -d "${TMPDIR:-/tmp}/i3-il1o7n-build.XXXXXXXX")
    trap 'if [[ -f "$scratch/tool" ]]; then unlink "$scratch/tool"; fi; rmdir "$scratch"' EXIT
    GOOS=linux GOARCH=$arch CGO_ENABLED=0 go -C "$here" build -trimpath -o "$scratch/tool" .
    # 保证网关非 root 可执行，避免宿主机的私有 umask 被保留到镜像中。
    printf 'FROM scratch\nCOPY --chmod=0755 tool /tool\nENTRYPOINT ["/tool"]\n' |
      "${docker_cli[@]}" build -t "$tool_image" -f - "$scratch"
    "${docker_cli[@]}" build --target app -t "$app_image" "$here/../.."
    ;;
  up)
    engine=$("${docker_cli[@]}" version --format '{{.Server.Version}}')
    if [[ ! $engine =~ ^([0-9]+)\. ]] || (( BASH_REMATCH[1] < 28 )); then
      printf '%s\n' '回环端口隔离需要 Docker Engine 28 或更新版本。' >&2
      exit 2
    fi
    "${compose[@]}" up -d --wait --wait-timeout 120 --pull never
    # scratch 网关启动后，Docker 发布的宿主端口可能稍晚才接收连接。
    for ((attempt=1; attempt<=15; attempt++)); do
      http_status=$(curl -q --noproxy '*' --connect-timeout 1 --max-time 2 --silent \
        --output /dev/null --write-out '%{http_code}' http://127.0.0.1:18797/) || http_status=000
      if [[ $http_status == 401 ]]; then break; fi
      if (( attempt < 15 )); then sleep 1; fi
    done
    if [[ $http_status != 401 ]]; then
      printf '本机入口未收到口令挑战，最后 HTTP 状态为 %s。\n' "$http_status" >&2
      "${compose[@]}" ps -a >&2 || true
      "${compose[@]}" logs --tail 30 gateway >&2 || true
      exit 1
    fi
    printf '\n打开 http://127.0.0.1:18797/\n浏览器用户名 demo，口令为\n'
    "${compose[@]}" exec -T gateway /tool password
    ;;
  status) "${compose[@]}" ps -a ;;
  stop) "${compose[@]}" down ;;
  clean) "${compose[@]}" down --volumes ;;
  *) printf '用法：%s build|up|status|stop|clean\n' "$0" >&2; exit 2 ;;
esac
