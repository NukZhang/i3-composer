#!/usr/bin/env bash
set -euo pipefail
umask 077

# 通用直连 SSH SIT 接收器（支持 Spring Boot 3 可执行 JAR 与 Go 静态二进制）。
# 支持两种模式：
#   - ROUTING_MODE=single：单容器直接绑定 PUBLISH_PORT（适合单应用独享端口）
#   - ROUTING_MODE=path：多应用自动并存模式——每个交付单元独立容器 + 独立数据目录，
#     统一由 Nginx 网关容器监听 PUBLISH_PORT，按 /app/<unit>/ 自动路由并在首页提供 SIT 应用导航。
#
# 通过 authorized_keys 强制命令调用，不信任任何 SSH 命令行参数，仅从 stdin 读取：
#   第 1 行：JSON 请求头（deploy / rollback / stop）
#   后续字节（仅 deploy）：锁定 digest 的原始产物字节流
# stdout 最后一行输出 JSON 回执：{"ok":true,"imageDigest":"sha256:...","url":"...","container":"..."}

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

[[ $# -eq 1 ]] || fail 'expected one host-side configuration file'
# shellcheck source=/dev/null
source "$1"

ROUTING_MODE=${ROUTING_MODE:-single}
NAME=${NAME:-i3-sit-app}
GATEWAY_NAME=${GATEWAY_NAME:-i3-sit-gateway}
GATEWAY_IMAGE=${GATEWAY_IMAGE:-mirror.ccs.tencentyun.com/library/nginx:alpine}
DOCKER_NETWORK=${DOCKER_NETWORK:-i3-sit-apps}
PUBLISH_PORT=${PUBLISH_PORT:?missing PUBLISH_PORT in config}
BIND_IP=${BIND_IP:-0.0.0.0}
PUBLIC_URL=${PUBLIC_URL:?missing PUBLIC_URL in config}
PUBLIC_URL=${PUBLIC_URL%/}
STATE_DIR=${STATE_DIR:?missing STATE_DIR in config}
JRE_IMAGE=${JRE_IMAGE:-i3-sit-jre21:local}
ALLOWED_UNITS=${ALLOWED_UNITS:-*}
CONTAINER_PORT=${CONTAINER_PORT:-8080}
HEALTH_TIMEOUT=${HEALTH_TIMEOUT:-45}
JAVA_XMX=${JAVA_XMX:-384m}

[[ $ROUTING_MODE == single || $ROUTING_MODE == path ]] || fail 'invalid ROUTING_MODE (expected single or path)'
[[ $NAME =~ ^[a-z0-9][a-z0-9-]{0,47}$ ]] || fail 'invalid container NAME'
[[ $GATEWAY_NAME =~ ^[a-z0-9][a-z0-9-]{0,47}$ ]] || fail 'invalid GATEWAY_NAME'
[[ $PUBLISH_PORT =~ ^[1-9][0-9]{0,4}$ ]] && (( PUBLISH_PORT >= 1024 && PUBLISH_PORT <= 65535 )) || fail 'invalid PUBLISH_PORT'
[[ $BIND_IP == 0.0.0.0 || $BIND_IP == 127.0.0.1 ]] || fail 'invalid BIND_IP'
[[ $PUBLIC_URL =~ ^https?://[a-zA-Z0-9.-]+(:[1-9][0-9]{0,4})?$ ]] || fail 'invalid PUBLIC_URL'
[[ $STATE_DIR =~ ^/[a-zA-Z0-9/_.-]+$ && -d $STATE_DIR ]] || fail 'invalid STATE_DIR'

managed_label=com.i3.sit.managed
unit_label=com.i3.sit.unit
commit_label=com.i3.sit.commit
digest_label=com.i3.sit.digest
kind_label=com.i3.sit.kind

exec 9>"$STATE_DIR/lock"
flock -w 120 9 || fail 'timed out waiting for SIT deployment lock'

work=$(mktemp -d "$STATE_DIR/receive.XXXXXXXX")
cleanup() {
    rm -rf -- "$work"
}
trap cleanup EXIT

IFS= read -r header_line || fail 'missing JSON request header on stdin'
printf '%s\n' "$header_line" > "$work/header.json"
jq -e 'type == "object"' "$work/header.json" >/dev/null 2>&1 || fail 'invalid JSON header'

action=$(jq -r '.action // ""' "$work/header.json")
unit=$(jq -r '.unit // ""' "$work/header.json")
unit_name=$(jq -r '.name // ""' "$work/header.json")
commit=$(jq -r '.commit // ""' "$work/header.json")
digest=$(jq -r '.digest // ""' "$work/header.json")
kind=$(jq -r '.kind // ""' "$work/header.json")
env_name=$(jq -r '.env // "SIT"' "$work/header.json")
rollback_image=$(jq -r '.imageDigest // ""' "$work/header.json")

[[ $unit =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$ ]] || fail 'invalid unit id'
if [[ -z $unit_name ]]; then
    unit_name=$unit
fi
if [[ $ALLOWED_UNITS != "*" ]]; then
    allowed=0
    IFS=',' read -r -a allow_list <<< "$ALLOWED_UNITS"
    for item in "${allow_list[@]}"; do
        if [[ $item == "$unit" ]]; then
            allowed=1
            break
        fi
    done
    (( allowed == 1 )) || fail "unit $unit is not allowed on this SIT target"
fi

# 按路由模式确定容器名、数据目录与业务访问地址。
sanitize_slug() {
    local raw=$1 clean hash
    clean=$(printf '%s' "$raw" | tr '[:upper:]' '[:lower:]' | sed -E 's/[^a-z0-9-]+/-/g; s/^-+//; s/-+$//')
    if [[ -z $clean ]]; then
        clean="unit"
    fi
    if (( ${#clean} > 36 )); then
        hash=$(printf '%s' "$raw" | sha256sum | awk '{print substr($1,1,8)}')
        clean="${clean:0:27}-${hash}"
    fi
    printf '%s' "$clean"
}

unit_slug=$(sanitize_slug "$unit")
if [[ $ROUTING_MODE == path ]]; then
    target_container="i3-sit-${unit_slug}"
    unit_root="$STATE_DIR/units/${unit_slug}"
    data_dir="$unit_root/data"
    previous_data="$unit_root/previous-data"
    meta_file="$unit_root/meta.json"
    gw_dir="$STATE_DIR/gateway"
    gw_conf_dir="$gw_dir/conf.d"
    gw_html_dir="$gw_dir/html"
    route_file="$gw_conf_dir/${unit_slug}.conf"
    target_public_url="${PUBLIC_URL}/app/${unit}/"
    target_local_url="http://127.0.0.1:${PUBLISH_PORT}/app/${unit}"
else
    target_container="$NAME"
    unit_root="$STATE_DIR"
    data_dir="$STATE_DIR/data"
    previous_data="$STATE_DIR/previous-data"
    meta_file="$STATE_DIR/meta.json"
    target_public_url="$PUBLIC_URL"
    target_local_url="http://127.0.0.1:${PUBLISH_PORT}"
fi

candidate="${target_container}-candidate"
previous="${target_container}-previous"
install -d -m 0755 "$data_dir"

container_exists() {
    [[ -n $(docker container ls --all --filter "name=^/$1$" --format '{{.Names}}') ]]
}

container_running() {
    [[ -n $(docker container ls --filter "name=^/$1$" --filter "status=running" --format '{{.Names}}') ]]
}

container_label() {
    docker container inspect --format "{{index .Config.Labels \"$2\"}}" "$1" 2>/dev/null || true
}

remove_managed_container() {
    local cname=$1
    if ! container_exists "$cname"; then
        return 0
    fi
    if [[ $(container_label "$cname" "$managed_label") != "true" ]]; then
        fail "refusing to remove unmanaged container $cname"
    fi
    docker container rm --force "$cname" >/dev/null
}

probe_health() {
    local url=$1 expected_unit=$2 expected_commit=$3 code i
    for ((i = 0; i < HEALTH_TIMEOUT; i++)); do
        if code=$(curl -q --silent --noproxy '*' --max-time 2 --max-filesize 16384 \
            --output "$work/health.json" --write-out '%{http_code}' -- "${url%/}/healthz") && [[ $code == 200 ]] &&
            jq -e --arg unit "$expected_unit" --arg commit "$expected_commit" \
                '(.ok == true) and (.unit == $unit) and (((.commit // "") == "") or (.commit == $commit))' \
                "$work/health.json" >/dev/null 2>&1; then
            return 0
        fi
        sleep 1
    done
    return 1
}

html_escape() {
    printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&quot;/g'
}

render_portal() {
    [[ $ROUTING_MODE == path ]] || return 0
    install -d -m 0755 "$gw_html_dir"
    local tmp_html="$work/portal.html"
    cat > "$tmp_html" <<'HTML_HEAD'
<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>i3 Composer · SIT 已发布应用导航</title>
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; margin: 0; background: #f6f8fb; color: #1f2937; }
  main { max-width: 960px; margin: 32px auto; padding: 0 20px; }
  h1 { font-size: 22px; margin: 0 0 8px; }
  .sub { color: #6b7280; font-size: 13px; margin-bottom: 20px; }
  .grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 14px; }
  .card { background: #fff; border: 1px solid #e5e7eb; border-radius: 10px; padding: 16px; box-shadow: 0 1px 2px rgba(0,0,0,0.03); }
  .title { font-size: 16px; font-weight: 600; margin-bottom: 6px; }
  .meta { font-size: 12px; color: #6b7280; line-height: 1.6; font-family: ui-monospace, SFMono-Regular, monospace; word-break: break-all; }
  .btn { display: inline-block; margin-top: 12px; padding: 6px 12px; background: #e85d2a; color: #fff; text-decoration: none; border-radius: 6px; font-size: 13px; }
  .btn:hover { background: #d04e1e; }
  .empty { background: #fff; border: 1px dashed #d1d5db; border-radius: 10px; padding: 28px; text-align: center; color: #6b7280; }
</style>
</head>
<body>
<main>
  <h1>i3 Composer · SIT 环境应用导航</h1>
  <div class="sub">每个交付单元运行在独立容器与隔离数据目录中，支持独立发布与整批回滚。</div>
  <div class="grid">
HTML_HEAD
    local count=0 mf u_id u_name u_commit u_url u_at u_img
    for mf in "$STATE_DIR"/units/*/meta.json; do
        [[ -f $mf ]] || continue
        u_id=$(jq -r '.unit // ""' "$mf")
        u_name=$(jq -r '.name // .unit // ""' "$mf")
        u_commit=$(jq -r '.commit // ""' "$mf")
        u_url=$(jq -r '.url // ""' "$mf")
        u_at=$(jq -r '.updatedAt // ""' "$mf")
        u_img=$(jq -r '.imageDigest // ""' "$mf")
        [[ -n $u_id && -n $u_url ]] || continue
        cat >> "$tmp_html" <<CARD
    <div class="card">
      <div class="title">$(html_escape "$u_name")</div>
      <div class="meta">单元：$(html_escape "$u_id")<br/>提交：$(html_escape "$u_commit")<br/>镜像：$(html_escape "${u_img:0:22}")…<br/>上线：$(html_escape "$u_at")</div>
      <a class="btn" href="$(html_escape "$u_url")">打开 SIT 业务页面</a>
    </div>
CARD
        count=$((count + 1))
    done
    if (( count == 0 )); then
        cat >> "$tmp_html" <<'EMPTY'
  </div>
  <div class="empty">当前 SIT 网关尚未部署应用，请在 i3 Composer「发布编排」选择 SIT 发起发布。</div>
</main></body></html>
EMPTY
    else
        cat >> "$tmp_html" <<'TAIL'
  </div>
</main></body></html>
TAIL
    fi
    chmod 0644 "$tmp_html"
    mv -f -- "$tmp_html" "$gw_html_dir/index.html"
}

ensure_gateway() {
    [[ $ROUTING_MODE == path ]] || return 0
    install -d -m 0755 "$gw_dir" "$gw_conf_dir" "$gw_html_dir"
    if ! docker network inspect "$DOCKER_NETWORK" >/dev/null 2>&1; then
        docker network create "$DOCKER_NETWORK" >/dev/null
    fi
    cat > "$gw_dir/nginx.conf" <<'NGINX'
worker_processes auto;
error_log /var/log/nginx/error.log warn;
pid /tmp/nginx.pid;
events { worker_connections 1024; }
http {
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    sendfile on;
    client_max_body_size 50m;
    server {
        listen 80 default_server;
        location = /_gateway/healthz {
            default_type application/json;
            return 200 '{"ok":true,"gateway":"i3-sit"}';
        }
        location = / {
            root /usr/share/nginx/html;
            try_files /index.html =404;
        }
        include /etc/nginx/sit.d/*.conf;
    }
}
NGINX
    chmod 0644 "$gw_dir/nginx.conf"
    [[ -f "$gw_html_dir/index.html" ]] || render_portal

    if container_exists "$GATEWAY_NAME"; then
        if [[ $(container_label "$GATEWAY_NAME" "$managed_label") != "true" ]]; then
            fail "refusing to use unmanaged gateway container $GATEWAY_NAME"
        fi
        if ! container_running "$GATEWAY_NAME"; then
            docker container start "$GATEWAY_NAME" >/dev/null
        fi
    else
        docker run -d \
            --name "$GATEWAY_NAME" \
            --restart unless-stopped \
            --network "$DOCKER_NETWORK" \
            --label "$managed_label=true" \
            --label "com.i3.sit.role=gateway" \
            -p "${BIND_IP}:${PUBLISH_PORT}:80" \
            -v "${gw_dir}/nginx.conf:/etc/nginx/nginx.conf:ro" \
            -v "${gw_conf_dir}:/etc/nginx/sit.d:ro" \
            -v "${gw_html_dir}:/usr/share/nginx/html:ro" \
            "$GATEWAY_IMAGE" >/dev/null
    fi
}

write_unit_route() {
    [[ $ROUTING_MODE == path ]] || return 0
    local tmp_route="$work/${unit_slug}.conf"
    cat > "$tmp_route" <<ROUTE
location = /app/${unit} {
    return 301 /app/${unit}/;
}
location ^~ /app/${unit}/ {
    resolver 127.0.0.11 valid=5s ipv6=off;
    set \$sit_upstream_${unit_slug//-/_} ${target_container}:${CONTAINER_PORT};
    rewrite ^/app/${unit}/(.*)$ /\$1 break;
    proxy_pass http://\$sit_upstream_${unit_slug//-/_};
    proxy_http_version 1.1;
    proxy_set_header Host \$http_host;
    proxy_set_header X-Real-IP \$remote_addr;
    proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto \$scheme;
    proxy_set_header X-Forwarded-Prefix /app/${unit};
}
ROUTE
    chmod 0644 "$tmp_route"
    mv -f -- "$tmp_route" "$route_file"
}

reload_gateway() {
    [[ $ROUTING_MODE == path ]] || return 0
    docker exec "$GATEWAY_NAME" nginx -t >/dev/null 2>&1 || fail 'gateway nginx config check failed'
    docker exec "$GATEWAY_NAME" nginx -s reload >/dev/null
}

write_unit_meta() {
    local img=$1 target_unit=$2 target_name=$3 target_commit=$4 target_digest=$5
    local now
    now=$(date '+%Y-%m-%d %H:%M:%S')
    jq -cn \
        --arg unit "$target_unit" \
        --arg name "$target_name" \
        --arg commit "$target_commit" \
        --arg digest "$target_digest" \
        --arg img "$img" \
        --arg url "$target_public_url" \
        --arg at "$now" \
        '{unit:$unit, name:$name, commit:$commit, digest:$digest, imageDigest:$img, url:$url, updatedAt:$at}' > "$work/meta.json"
    chmod 0644 "$work/meta.json"
    mv -f -- "$work/meta.json" "$meta_file"
}

restore_previous() {
    local had_old=$1 had_route=$2 had_meta=$3
    if (( had_old == 1 )); then
        if [[ -d $previous_data ]]; then
            rm -rf -- "$data_dir"
            mv -- "$previous_data" "$data_dir"
        fi
        if container_exists "$previous"; then
            docker container rename "$previous" "$target_container" >/dev/null || true
            docker container start "$target_container" >/dev/null || true
        fi
    fi
    if [[ $ROUTING_MODE == path ]]; then
        if (( had_route == 1 )) && [[ -f "$work/prev-route.conf" ]]; then
            cp -f -- "$work/prev-route.conf" "$route_file"
        else
            rm -f -- "$route_file"
        fi
        if (( had_meta == 1 )) && [[ -f "$work/prev-meta.json" ]]; then
            cp -f -- "$work/prev-meta.json" "$meta_file"
        else
            rm -f -- "$meta_file"
        fi
        render_portal || true
        reload_gateway || true
    fi
}

run_candidate_and_switch() {
    local image_id=$1 target_unit=$2 target_commit=$3 target_digest=$4 target_kind=$5

    if [[ $ROUTING_MODE == path ]]; then
        ensure_gateway
    fi

    remove_managed_container "$candidate"
    local cand_data="$work/candidate-data"
    install -d -m 0755 "$cand_data"
    cp -a "$data_dir/." "$cand_data/" 2>/dev/null || true

    docker run -d \
        --name "$candidate" \
        --label "$managed_label=true" \
        --label "$unit_label=$target_unit" \
        --label "$commit_label=$target_commit" \
        --label "$digest_label=$target_digest" \
        --label "$kind_label=$target_kind" \
        -e "ADDR=0.0.0.0:$CONTAINER_PORT" \
        -e "ENV=$env_name" \
        -e "COMMIT=$target_commit" \
        -e "I3_SPEC_DATA_DIR=/data" \
        -v "$cand_data:/data" \
        -p "127.0.0.1:0:$CONTAINER_PORT" \
        "$image_id" >/dev/null

    local cand_port
    cand_port=$(docker port "$candidate" "$CONTAINER_PORT/tcp" | head -n1 | awk -F: '{print $NF}')
    if [[ -z $cand_port ]] || ! probe_health "http://127.0.0.1:$cand_port" "$target_unit" "$target_commit"; then
        local logs
        logs=$(docker logs --tail 40 "$candidate" 2>&1 || true)
        remove_managed_container "$candidate"
        fail "candidate container failed /healthz probe: $logs"
    fi
    remove_managed_container "$candidate"

    # 原子切换：备份旧容器与路由配置，启动新容器并更新路由；失败自动完整回滚。
    remove_managed_container "$previous"
    rm -rf -- "$previous_data"
    local had_old=0 had_route=0 had_meta=0
    if [[ $ROUTING_MODE == path && -f $route_file ]]; then
        cp -f -- "$route_file" "$work/prev-route.conf"
        had_route=1
    fi
    if [[ -f $meta_file ]]; then
        cp -f -- "$meta_file" "$work/prev-meta.json"
        had_meta=1
    fi
    if container_exists "$target_container"; then
        if [[ $(container_label "$target_container" "$managed_label") != "true" ]]; then
            fail "refusing to replace unmanaged container $target_container"
        fi
        docker container stop --time 10 "$target_container" >/dev/null || true
        docker container rename "$target_container" "$previous" >/dev/null
        cp -a "$data_dir" "$previous_data"
        had_old=1
    fi

    local run_args=(
        -d
        --name "$target_container"
        --restart unless-stopped
        --label "$managed_label=true"
        --label "$unit_label=$target_unit"
        --label "$commit_label=$target_commit"
        --label "$digest_label=$target_digest"
        --label "$kind_label=$target_kind"
        -e "ADDR=0.0.0.0:$CONTAINER_PORT"
        -e "ENV=$env_name"
        -e "COMMIT=$target_commit"
        -e "I3_SPEC_DATA_DIR=/data"
        -v "$data_dir:/data"
    )
    if [[ $ROUTING_MODE == path ]]; then
        run_args+=(--network "$DOCKER_NETWORK")
    else
        run_args+=(-p "$BIND_IP:$PUBLISH_PORT:$CONTAINER_PORT")
    fi

    if ! docker run "${run_args[@]}" "$image_id" >/dev/null; then
        restore_previous "$had_old" "$had_route" "$had_meta"
        fail "failed to start SIT container $target_container"
    fi

    if [[ $ROUTING_MODE == path ]]; then
        write_unit_route
        write_unit_meta "$image_id" "$target_unit" "$unit_name" "$target_commit" "$target_digest"
        render_portal
        if ! reload_gateway; then
            remove_managed_container "$target_container"
            restore_previous "$had_old" "$had_route" "$had_meta"
            fail "failed to reload SIT gateway for $target_unit"
        fi
    else
        write_unit_meta "$image_id" "$target_unit" "$unit_name" "$target_commit" "$target_digest"
    fi

    if ! probe_health "$target_local_url" "$target_unit" "$target_commit"; then
        local logs
        logs=$(docker logs --tail 40 "$target_container" 2>&1 || true)
        remove_managed_container "$target_container"
        restore_previous "$had_old" "$had_route" "$had_meta"
        fail "new container failed /healthz after switch (previous restored): $logs"
    fi

    remove_managed_container "$previous"
    rm -rf -- "$previous_data"
}

case "$action" in
    deploy)
        [[ $commit =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]] || fail 'invalid commit'
        [[ $digest =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'invalid digest'
        [[ $kind == jar || $kind == go ]] || fail "unsupported artifact kind: $kind"

        expected_hex=${digest#sha256:}
        artifact_file="$work/artifact.bin"
        cat > "$artifact_file"
        actual_hex=$(sha256sum "$artifact_file" | awk '{print $1}')
        [[ $actual_hex == "$expected_hex" ]] || fail "artifact sha256 mismatch: expected $expected_hex got $actual_hex"

        ctx_dir="$work/ctx"
        install -d -m 0755 "$ctx_dir"
        if [[ $kind == jar ]]; then
            docker image inspect "$JRE_IMAGE" >/dev/null 2>&1 || fail "missing JRE 21 base image: $JRE_IMAGE"
            mv -- "$artifact_file" "$ctx_dir/app.jar"
            cat > "$ctx_dir/Dockerfile" <<EOF
FROM ${JRE_IMAGE}
WORKDIR /app
COPY app.jar /app/app.jar
EXPOSE ${CONTAINER_PORT}
ENTRYPOINT ["java", "-Xmx${JAVA_XMX}", "-Djava.security.egd=file:/dev/./urandom", "-jar", "/app/app.jar"]
EOF
        else
            mv -- "$artifact_file" "$ctx_dir/app.bin"
            chmod 0755 "$ctx_dir/app.bin"
            cat > "$ctx_dir/Dockerfile" <<EOF
FROM scratch
COPY app.bin /app.bin
EXPOSE ${CONTAINER_PORT}
ENTRYPOINT ["/app.bin"]
EOF
        fi

        # 每次发布打唯一 tag，避免同 digest 重复发布覆盖旧标签导致旧镜像 ID 被回收、影响回滚。
        image_tag="i3-sit/${target_container}:${expected_hex:0:12}-$(date +%Y%m%d%H%M%S)-$$"
        docker build --quiet \
            --label "$managed_label=true" \
            --label "$unit_label=$unit" \
            --label "$commit_label=$commit" \
            --label "$digest_label=$digest" \
            --label "$kind_label=$kind" \
            -t "$image_tag" "$ctx_dir" >/dev/null
        image_id=$(docker image inspect --format '{{.Id}}' "$image_tag")
        [[ $image_id =~ ^sha256:[a-f0-9]{64}$ ]] || fail "unexpected docker image id: $image_id"

        run_candidate_and_switch "$image_id" "$unit" "$commit" "$digest" "$kind"
        jq -cn --arg img "$image_id" --arg url "$target_public_url" --arg cname "$target_container" \
            '{ok:true, imageDigest:$img, url:$url, container:$cname}'
        ;;

    rollback)
        [[ $commit =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]] || fail 'invalid commit'
        [[ $rollback_image =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'invalid rollback imageDigest'
        docker image inspect "$rollback_image" >/dev/null 2>&1 || fail "rollback image not found on SIT host: $rollback_image"
        img_managed=$(docker image inspect --format "{{index .Config.Labels \"$managed_label\"}}" "$rollback_image" 2>/dev/null || true)
        img_unit=$(docker image inspect --format "{{index .Config.Labels \"$unit_label\"}}" "$rollback_image" 2>/dev/null || true)
        [[ $img_managed == "true" && $img_unit == "$unit" ]] || fail "rollback image does not belong to unit $unit"

        img_digest=$(docker image inspect --format "{{index .Config.Labels \"$digest_label\"}}" "$rollback_image" 2>/dev/null || true)
        img_kind=$(docker image inspect --format "{{index .Config.Labels \"$kind_label\"}}" "$rollback_image" 2>/dev/null || true)
        if [[ -f $meta_file ]]; then
            prev_name=$(jq -r '.name // ""' "$meta_file")
            [[ -n $prev_name ]] && unit_name=$prev_name
        fi
        run_candidate_and_switch "$rollback_image" "$unit" "$commit" "$img_digest" "$img_kind"
        jq -cn --arg img "$rollback_image" --arg url "$target_public_url" --arg cname "$target_container" \
            '{ok:true, imageDigest:$img, url:$url, container:$cname}'
        ;;

    stop)
        remove_managed_container "$candidate"
        remove_managed_container "$target_container"
        remove_managed_container "$previous"
        rm -f -- "$meta_file"
        if [[ $ROUTING_MODE == path ]]; then
            rm -f -- "$route_file"
            if container_exists "$GATEWAY_NAME"; then
                render_portal
                reload_gateway || true
            fi
        fi
        jq -cn --arg cname "$target_container" '{ok:true, container:$cname}'
        ;;

    *)
        fail "unsupported action: $action"
        ;;
esac
