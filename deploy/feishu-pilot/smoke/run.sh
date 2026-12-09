#!/usr/bin/env bash
set -euo pipefail
umask 077

[[ $# == 3 && -r $1 ]] || {
  printf '用法：%s <六个本机镜像 ID 的 env 文件> <Go 镜像> <带 Chromium 和 Playwright 的 e2e 镜像>\n' "$0" >&2
  exit 2
}

repo=$(cd -- "$(dirname -- "$0")/../../.." && pwd -P)
source_env=$1
go_image=$(docker image inspect --format '{{.Id}}' "$2")
e2e_image=$(docker image inspect --format '{{.Id}}' "$3")
arch=$(docker image inspect --format '{{.Architecture}}' "$go_image")
run_dir=$(mktemp -d "${TMPDIR:-/tmp}/i3-il1byt-smoke.XXXXXXXX")
suffix=$(basename "$run_dir" | cut -d. -f2 | tr '[:upper:]' '[:lower:]')
project=i3-il1byt-smoke-$suffix
fixture=$run_dir/fixture
evidence=$run_dir/evidence
mkdir "$fixture" "$evidence"
echo "$evidence"

# 只复制镜像 ID，临时目录内生成专用试点身份和秘密。
for key in APP BRIDGE DAPRD PLACEMENT SCHEDULER REDIS; do
  value=$(sed -nE "s/^PILOT_${key}_IMAGE=(sha256:[a-f0-9]{64})$/\1/p" "$source_env")
  [[ $value =~ ^sha256:[a-f0-9]{64}$ ]]
  printf 'PILOT_%s_IMAGE=%s\n' "$key" "$value"
done > "$run_dir/smoke.env"
cat >> "$run_dir/smoke.env" <<EOF
PILOT_I3_SECRETS_DIR=$fixture
PILOT_BRIDGE_SECRETS_DIR=$run_dir/bridge
PILOT_PROXY_SECRETS_DIR=$run_dir/proxy
PILOT_DRAFT_REVISION=smoke-fixture
PILOT_MODEL_URL=http://127.0.0.1:8081/v1
PILOT_MODEL=smoke-fixture
EOF
for key in session-key ingress-key model-key app-secret; do openssl rand -hex 24 > "$fixture/$key"; done
tr -d '\n' < "$fixture/ingress-key" | openssl dgst -sha256 -r | cut -d' ' -f1 > "$fixture/ingress-sha256"
printf '%s\n' '{"projectId":"fixture-project","authors":["fixture-subject"],"auditors":[]}' > "$fixture/project.json"
printf '%s\n' '{"app_id":"cli_fixture","tenant_key":"fixture-tenant","open_id":"ou_fixture","chat_id":"oc_fixture","project_id":"fixture-project","principal":"fixture-subject","role":"PA"}' > "$fixture/scope.json"

compose=(docker compose -p "$project" --env-file "$run_dir/smoke.env"
  -f "$repo/deploy/feishu-pilot/compose.yml" -f "$repo/deploy/feishu-pilot/smoke/compose.yml" --profile feishu)
cleanup() {
  code=$?
  trap - EXIT
  set +e
  if [[ -n ${browser_pid:-} ]]; then docker rm -f "$project-browser" >/dev/null 2>&1; wait "$browser_pid"; fi
  "${compose[@]}" down --volumes --remove-orphans > "$evidence/cleanup.log" 2>&1
  cleanup_status=$?
  {
    docker ps -aq --filter "label=com.docker.compose.project=$project"
    docker network ls -q --filter "label=com.docker.compose.project=$project"
    docker volume ls -q --filter "label=com.docker.compose.project=$project"
  } > "$evidence/remaining-resources.txt"
  rm -f "$fixture/"{session-key,ingress-key,model-key,app-secret,ingress-sha256,project.json,scope.json}
  rmdir "$fixture"
  if [[ $cleanup_status != 0 || -s $evidence/remaining-resources.txt ]]; then exit 1; fi
  exit "$code"
}
trap cleanup EXIT

check_mount_paths() {
  local fixture_root=$run_dir/path-check test_config=$run_dir/path-check.env socket path proxy_path
  socket=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
  mkdir -p "$fixture_root"/{app,bridge/sub,proxy}
  ln -s / "$fixture_root/symlink-root"
  ln -s "$fixture_root/bridge" "$fixture_root/symlink-bridge"
  for path in proxy / symlink-root symlink-bridge bridge/sub; do
    case "$path" in
      /*) proxy_path=$path ;;
      *) proxy_path=$fixture_root/$path ;;
    esac
    sed -e "s|^PILOT_I3_SECRETS_DIR=.*|PILOT_I3_SECRETS_DIR=$fixture_root/app|" \
      -e "s|^PILOT_BRIDGE_SECRETS_DIR=.*|PILOT_BRIDGE_SECRETS_DIR=$fixture_root/bridge|" \
      -e "s|^PILOT_PROXY_SECRETS_DIR=.*|PILOT_PROXY_SECRETS_DIR=$proxy_path|" "$run_dir/smoke.env" > "$test_config"
    if PILOT_DOCKER_SOCKET=${socket#unix://} "$repo/deploy/feishu-pilot/pilot.sh" "$test_config" check; then
      [[ $path == proxy ]]
    else
      [[ $path != proxy ]]
      printf '已拒绝隔离夹具路径 %s\n' "$path"
    fi
  done
}

check_mount_paths > "$evidence/mount-boundary.log" 2>&1
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go -C "$repo/deploy/feishu-pilot/bridge" test -c -o "$run_dir/bridge.test"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go -C "$repo" build -o "$run_dir/facts" ./deploy/feishu-pilot/smoke
"${compose[@]}" create app model-fixture proxy bridge > "$evidence/create.log" 2>&1

for target in i3 bridge proxy; do
  case "$target" in
    i3) files=(session-key ingress-sha256 project.json model-key) ;;
    bridge) files=(scope.json app-secret) ;;
    proxy) files=(scope.json ingress-key) ;;
  esac
  docker run --rm --network none --mount "type=bind,src=$fixture,dst=/fixture,readonly" \
    --mount "type=volume,src=${project}_smoke-${target}-secrets,dst=/secrets" "$go_image" \
    sh -ec 'for key; do cp "/fixture/$key" /secrets/; done; chmod 0600 /secrets/*; chown -R 65532:65532 /secrets' -- \
    "${files[@]}"
done

wait_app() {
  "${compose[@]}" up -d --wait --wait-timeout 90 app model-fixture > "$evidence/up-$1.log" 2>&1
  "${compose[@]}" exec -T app wget -q -O - http://127.0.0.1:8080/api/health > "$evidence/health-$1.json"
  jq -e '.ok and .dapr.ok and .pubsub.checked and .pubsub.ok' "$evidence/health-$1.json" >/dev/null
}
driver() {
  docker run --rm --network "${project}_bridge-private" -e "PILOT_SMOKE_PHASE=$1" \
    --mount "type=bind,src=$run_dir/bridge.test,dst=/smoke,readonly" \
    --mount "type=bind,src=$evidence,dst=/evidence" \
    --entrypoint /smoke "$go_image" -test.run '^TestDockerPilot$' -test.v > "$evidence/driver-$1.log" 2>&1
}
authority() {
  docker run --rm --network "${project}_application" -e "PILOT_AUTHORITY_PHASE=$1" \
    --mount "type=bind,src=$run_dir/bridge.test,dst=/smoke,readonly" \
    --mount "type=bind,src=$fixture,dst=/run/fixture,readonly" \
    --mount "type=volume,src=${project}_smoke-proxy-secrets,dst=/run/proxy-fixture" \
    --entrypoint /smoke "$go_image" -test.run '^TestDockerAuthority$' -test.v > "$evidence/authority-$1.log" 2>&1
}
facts() {
  docker run --rm --network "${project}_private" -e PILOT_SMOKE=1 \
    --mount "type=bind,src=$run_dir/facts,dst=/facts,readonly" \
    --mount "type=bind,src=$evidence,dst=/evidence" --entrypoint /facts "$go_image" "$@"
}

wait_app first
"${compose[@]}" up -d --wait --wait-timeout 40 proxy > "$evidence/proxy-up.log" 2>&1
{
  for service in app bridge proxy daprd redis placement scheduler; do
    container=$("${compose[@]}" ps -aq "$service")
    networks=$(docker inspect --format '{{json .NetworkSettings.Networks}}' "$container" | jq -rc 'keys | join(",")')
    case "$service" in
      app) [[ $networks == "${project}_application,${project}_private" ]] ;;
      bridge) [[ $networks == "${project}_bridge-private,${project}_egress" ]] ;;
      proxy) [[ $networks == "${project}_application,${project}_bridge-private" ]] ;;
      *) [[ $networks == "${project}_private" ]] ;;
    esac
    printf '%s %s\n' "$service" "$networks"
  done
  for net in application bridge-private private; do
    [[ $(docker network inspect --format '{{.Internal}}' "${project}_$net") == true ]]
  done
} > "$evidence/network-membership.log"
facts
authority preflight
authority issue
"${compose[@]}" run --rm --no-deps bridge check > "$evidence/bridge-preflight.json"
jq -e '.proxyReady and .leaseActive and .bffAuthorized and (has("connected") | not)' "$evidence/bridge-preflight.json" >/dev/null
driver prepare
authority decisions
driver offer
browser_font=()
if [[ -n ${PILOT_SMOKE_CJK_FONT:-} ]]; then
  [[ $PILOT_SMOKE_CJK_FONT == /* && -f $PILOT_SMOKE_CJK_FONT ]]
  browser_font+=(--mount "type=bind,src=$PILOT_SMOKE_CJK_FONT,dst=/usr/share/fonts/il1byt-evidence.ttc,readonly")
fi
docker run --rm --init --name "$project-browser" --network "${project}_application" --shm-size 512m \
  -e NODE_PATH=/tmp/regression/node_modules -e CHROMIUM_PATH=/usr/bin/chromium \
  "${browser_font[@]}" \
  --mount "type=bind,src=$repo/deploy/feishu-pilot/smoke/browser.cjs,dst=/smoke.cjs,readonly" \
  --mount "type=bind,src=$fixture,dst=/fixture,readonly" --mount "type=bind,src=$evidence,dst=/evidence" \
  --entrypoint node "$e2e_image" /smoke.cjs > "$evidence/browser.log" 2>&1 &
browser_pid=$!
for attempt in {1..32}; do
  [[ -f $evidence/browser-ready ]] && break
  sleep 1
done
[[ -f $evidence/browser-ready ]]
driver resolve
wait "$browser_pid"
unset browser_pid
facts assert > "$evidence/facts-before-restart.json"
authority revoke
driver revoked
"${compose[@]}" run --rm --no-deps bridge check > "$evidence/bridge-offline-check.json"
jq -e '.proxyReady and (.leaseActive | not) and (.bffAuthorized | not) and (has("connected") | not) and .delivery == {}' "$evidence/bridge-offline-check.json" >/dev/null
"${compose[@]}" restart app proxy > "$evidence/restart.log" 2>&1
wait_app restart
authority issue
driver restart
facts assert > "$evidence/facts-after-restart.json"
cmp "$evidence/facts-before-restart.json" "$evidence/facts-after-restart.json"
