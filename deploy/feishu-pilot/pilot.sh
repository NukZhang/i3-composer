#!/usr/bin/env bash
set -euo pipefail

usage() {
  printf '用法：%s /srv/i3-il1byt-pilot/pilot.env check|up|status|bridge-check|bridge-on|bridge-off|restart\n' "$0" >&2
  exit 2
}

[[ $# == 2 && $1 == /* && -r $1 ]] || usage
config=$1
action=$2
here=$(cd -- "$(dirname -- "$0")" && pwd -P)
socket=${PILOT_DOCKER_SOCKET:-/var/run/docker.sock}
[[ $socket == /* && -S $socket ]] || { printf '%s\n' '必须使用本机 Docker Unix socket' >&2; exit 2; }

# 清除调用者的 Compose 覆盖项及环境变量，始终使用专用项目和给定清单。
compose=(env -i "PATH=$PATH" docker --host "unix://$socket" compose
  --project-name i3-il1byt-pilot --env-file "$config" --file "$here/compose.yml" --profile feishu)

validate() {
  local manifest bridge_dir proxy_dir app_dir
  manifest=$("${compose[@]}" config --format json)
  jq -e '
    .name == "i3-il1byt-pilot" and
    (.networks | keys == ["application","bridge-private","egress","private"]) and
    (all(.networks | to_entries[] | select(.key != "egress"); .value.internal == true)) and
    (.services | keys == ["app","bridge","daprd","placement","proxy","redis","scheduler","volumes"]) and
    (all(.services[]; .image | test("^sha256:[a-f0-9]{64}$"))) and
    (all(.services[]; .pull_policy == "never" and ((.ports // []) | length == 0))) and
    (.services.volumes.network_mode == "none") and
    (all(.services | to_entries[] | select(.key != "volumes" and .key != "bridge" and .key != "app" and .key != "proxy");
      (.value.networks | keys) == ["private"])) and
    (.services.app.networks | keys == ["application","private"]) and
    (.services.bridge.networks | keys == ["bridge-private","egress"]) and
    (.services.proxy.networks | keys == ["application","bridge-private"]) and
    (.services.proxy.profiles == ["feishu"] and .services.proxy.command == ["proxy"]) and
    ([.services.bridge.volumes[].target] | sort == ["/run/pilot-secrets","/var/lib/feishu-pilot"]) and
    ([.services.proxy.volumes[].target] == ["/run/proxy-secrets"]) and
    (all(.services.proxy.volumes[]; .type == "bind" and .read_only == true)) and
    (all(.services.bridge.volumes[] | select(.target == "/run/pilot-secrets"); .type == "bind" and .read_only == true)) and
    ([.services.bridge.volumes[] | select(.target == "/run/pilot-secrets") | .source] as $bridge |
     [.services.proxy.volumes[].source] != $bridge) and
    (.services.bridge.profiles == ["feishu"])
  ' <<< "$manifest" >/dev/null
  bridge_dir=$(jq -r '.services.bridge.volumes[] | select(.target == "/run/pilot-secrets") | .source' <<< "$manifest")
  proxy_dir=$(jq -r '.services.proxy.volumes[0].source' <<< "$manifest")
  app_dir=$(jq -r '.services.app.volumes[] | select(.target == "/run/i3-secrets") | .source' <<< "$manifest")
  bridge_dir=$(realpath "$bridge_dir")
  proxy_dir=$(realpath "$proxy_dir")
  app_dir=$(realpath "$app_dir")
  # 凭据挂载不能因目录嵌套或符号链接重叠而向其他容器公开。
  if [[ $bridge_dir == / || $proxy_dir == / || $app_dir == / ]] ||
    ! separate "$proxy_dir" "$bridge_dir" || ! separate "$proxy_dir" "$app_dir" || ! separate "$bridge_dir" "$app_dir"; then
    printf '%s\n' '三个机密目录必须隔离，且都不能是根目录' >&2
    return 1
  fi
}

separate() {
  [[ $1 != "$2" && $1 != "$2/"* && $2 != "$1/"* ]]
}

authorization_check() {
  "${compose[@]}" run --rm --no-deps bridge check
}

bridge_check() {
  local report running connected=false
  report=$(authorization_check)
  running=$("${compose[@]}" ps --status running --quiet bridge)
  if [[ -n $running ]]; then
    connected=$("${compose[@]}" exec -T bridge /bridge connection) || connected=null
  fi
  jq --arg running "$running" --argjson connected "$connected" \
    '. + {bridgeRunning: ($running != ""), connected: $connected}' <<< "$report"
}

case "$action" in
  check)
    validate
    printf '%s\n' 'Compose 项目、网络、镜像引用和端口检查通过'
    ;;
  up)
    validate
    "${compose[@]}" up -d --wait --wait-timeout 90 app
    ;;
  status)
    "${compose[@]}" ps -a
    "${compose[@]}" exec -T app wget -q -O - http://127.0.0.1:8080/api/health
    ;;
  bridge-check)
    validate
    bridge_check
    ;;
  bridge-on)
    validate
    "${compose[@]}" up -d --wait --wait-timeout 90 proxy
    authorization_check | jq -e '.proxyReady and .leaseActive and .bffAuthorized' >/dev/null
    "${compose[@]}" up -d --wait --wait-timeout 90 bridge
    ;;
  bridge-off)
    "${compose[@]}" stop bridge proxy
    ;;
  restart)
    "${compose[@]}" restart app
    "${compose[@]}" up -d --wait --wait-timeout 90 app
    ;;
  *) usage ;;
esac
