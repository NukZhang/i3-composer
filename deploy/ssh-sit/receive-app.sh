#!/usr/bin/env bash
set -euo pipefail
umask 077

# 通用直连 SSH SIT 接收器（支持 Spring Boot 3 可执行 JAR、Go 静态二进制与 Node/TypeScript ZIP 产物）。
# 支持两种模式：
#   - ROUTING_MODE=single：单容器直接绑定 PUBLISH_PORT（适合单应用独享端口）
#   - ROUTING_MODE=path：多应用自动并存模式——每个交付单元独立容器 + 独立数据目录，
#     统一由 Nginx 网关监听 PUBLISH_PORT，按 /app/<unit>/ 自动路由并在首页提供 SIT 应用导航。
#
# 运行时与存储：
#   - 优先使用统一运行时镜像 RUNTIME_DAPR_IMAGE（内置 JRE 21 / Node / MariaDB / PostgreSQL / Redis / SQLite + daprd），
#     业务容器通过 I3_DATA_STORE=mysql|postgres|redis|sqlite|none 秒切存储并经 http://127.0.0.1:3500/v1.0/state/statestore 访问；
#   - 当显式指定 dataStore=none 且 dapr=false，或宿主机尚未安装 RUNTIME_DAPR_IMAGE 且未显式声明 dataStore/node 时，
#     向后兼容回落至旧版 JRE_IMAGE（jar）与 scratch（go）。
#
# 通过 authorized_keys 强制命令调用，不信任任何 SSH 命令行参数，仅从 stdin 读取：
#   第 1 行：JSON 请求头（deploy / rollback / stop）
#   后续字节（仅 deploy）：锁定 digest 的原始产物字节流
# stdout 最后一行输出 JSON 回执：{"ok":true,"imageDigest":"sha256:...","url":"...","container":"..."}

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

[[ $# -ge 1 ]] || fail 'expected one host-side configuration file'
config_file=$1
shift
cli_restore_snapshot=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        --restore-snapshot)
            [[ $# -ge 2 ]] || fail 'missing value for --restore-snapshot'
            cli_restore_snapshot=$2
            shift 2
            ;;
        --restore-snapshot=*)
            cli_restore_snapshot=${1#--restore-snapshot=}
            shift
            ;;
        *)
            fail "unknown argument: $1"
            ;;
    esac
done
# shellcheck source=/dev/null
source "$config_file"

ROUTING_MODE=${ROUTING_MODE:-single}
NAME=${NAME:-i3-sit-app}
GATEWAY_NAME=${GATEWAY_NAME:-i3-sit-gateway}
GATEWAY_IMAGE=${GATEWAY_IMAGE:-mirror.ccs.tencentyun.com/library/nginx:alpine}
DOCKER_NETWORK=${DOCKER_NETWORK:-i3-sit-apps}
DOCKER_MESH_NETWORK=${DOCKER_MESH_NETWORK:-ginloop-mesh}
PUBLISH_PORT=${PUBLISH_PORT:?missing PUBLISH_PORT in config}
BIND_IP=${BIND_IP:-0.0.0.0}
PUBLIC_URL=${PUBLIC_URL:?missing PUBLIC_URL in config}
PUBLIC_URL=${PUBLIC_URL%/}
STATE_DIR=${STATE_DIR:?missing STATE_DIR in config}
JRE_IMAGE=${JRE_IMAGE:-i3-sit-jre21:local}
RUNTIME_DAPR_IMAGE=${RUNTIME_DAPR_IMAGE:-i3-sit-runtime-dapr:local}
DEFAULT_DATA_STORE=${DEFAULT_DATA_STORE:-mysql}
ENABLE_DAPR=${ENABLE_DAPR:-true}
ALLOWED_UNITS=${ALLOWED_UNITS:-*}
CONTAINER_PORT=${CONTAINER_PORT:-8080}
HEALTH_TIMEOUT=${HEALTH_TIMEOUT:-60}
STOP_TIMEOUT=${STOP_TIMEOUT:-35}
BACKUP_KEEP=${BACKUP_KEEP:-5}
CANDIDATE_DUMP_TIMEOUT=${CANDIDATE_DUMP_TIMEOUT:-15}
I3_DB_NAME=${I3_DB_NAME:-i3_app}
JAVA_XMX=${JAVA_XMX:-384m}

DEFAULT_DATA_STORE=$(printf '%s' "$DEFAULT_DATA_STORE" | tr '[:upper:]' '[:lower:]')
ENABLE_DAPR=$(printf '%s' "$ENABLE_DAPR" | tr '[:upper:]' '[:lower:]')

[[ $ROUTING_MODE == single || $ROUTING_MODE == path ]] || fail 'invalid ROUTING_MODE (expected single or path)'
[[ $NAME =~ ^[a-z0-9][a-z0-9-]{0,47}$ ]] || fail 'invalid container NAME'
[[ $GATEWAY_NAME =~ ^[a-z0-9][a-z0-9-]{0,47}$ ]] || fail 'invalid GATEWAY_NAME'
[[ $PUBLISH_PORT =~ ^[1-9][0-9]{0,4}$ ]] && (( PUBLISH_PORT >= 1024 && PUBLISH_PORT <= 65535 )) || fail 'invalid PUBLISH_PORT'
[[ $BIND_IP == 0.0.0.0 || $BIND_IP == 127.0.0.1 ]] || fail 'invalid BIND_IP'
[[ $PUBLIC_URL =~ ^https?://[a-zA-Z0-9.-]+(:[1-9][0-9]{0,4})?$ ]] || fail 'invalid PUBLIC_URL'
[[ $STATE_DIR =~ ^/[a-zA-Z0-9/_.-]+$ && -d $STATE_DIR ]] || fail 'invalid STATE_DIR'
[[ $STOP_TIMEOUT =~ ^[1-9][0-9]{0,3}$ ]] || fail "invalid STOP_TIMEOUT: $STOP_TIMEOUT"
[[ $BACKUP_KEEP =~ ^[1-9][0-9]{0,2}$ ]] || fail "invalid BACKUP_KEEP: $BACKUP_KEEP"
[[ $CANDIDATE_DUMP_TIMEOUT =~ ^[1-9][0-9]{0,3}$ ]] || fail "invalid CANDIDATE_DUMP_TIMEOUT: $CANDIDATE_DUMP_TIMEOUT"
case "$DEFAULT_DATA_STORE" in
    mysql|postgres|redis|sqlite|none) ;;
    *) fail "invalid DEFAULT_DATA_STORE: $DEFAULT_DATA_STORE" ;;
esac
[[ $ENABLE_DAPR == true || $ENABLE_DAPR == false ]] || fail "invalid ENABLE_DAPR: $ENABLE_DAPR"

managed_label=com.i3.sit.managed
unit_label=com.i3.sit.unit
commit_label=com.i3.sit.commit
digest_label=com.i3.sit.digest
kind_label=com.i3.sit.kind
datastore_label=com.i3.sit.datastore
dapr_label=com.i3.sit.dapr

exec 9>"$STATE_DIR/lock"
flock -w 120 9 || fail 'timed out waiting for SIT deployment lock'

work=$(mktemp -d "$STATE_DIR/receive.XXXXXXXX")
cleanup() {
    rm -rf -- "$work"
}
trap cleanup EXIT

IFS= read -r header_line || fail 'missing JSON request header on stdin'
printf '%s\n' "$header_line" > "$work/header.json"
jq -se 'length == 1 and (.[0] | type == "object")' "$work/header.json" >/dev/null 2>&1 || fail 'invalid JSON header'

# 每行一个变量，拒绝换行注入。文件随私有工作目录清理，不把值暴露在进程参数里。
jq -r '
    if has("extraEnv") then .extraEnv else {} end
    | if type != "object" then error("invalid") else to_entries[] end
    | if (.key | test("\\A[A-Z][A-Z0-9_]{1,63}\\z") and test("\\A(EMQX|TSDB|MINIO|PG|REDIS|DAPR|GINLOOP)_"))
         and (.value | type == "string" and (test("[\\x00\\r\\n]") | not))
      then "\(.key)=\(.value)" else error("invalid") end
' "$work/header.json" >"$work/extra.env" 2>/dev/null || fail 'invalid extraEnv key or value'

action=$(jq -r '.action // ""' "$work/header.json")
unit=$(jq -r '.unit // ""' "$work/header.json")
unit_name=$(jq -r '.name // ""' "$work/header.json")
commit=$(jq -r '.commit // ""' "$work/header.json")
digest=$(jq -r '.digest // ""' "$work/header.json")
kind=$(jq -r '.kind // ""' "$work/header.json")
env_name=$(jq -r '.env // "SIT"' "$work/header.json")
rollback_image=$(jq -r '.imageDigest // ""' "$work/header.json")
req_data_store=$(jq -r '.dataStore // ""' "$work/header.json" | tr '[:upper:]' '[:lower:]')
req_dapr=$(jq -r 'if has("dapr") and (.dapr != null) then (.dapr | tostring) else "" end' "$work/header.json" | tr '[:upper:]' '[:lower:]')
req_allow_data_store_switch=$(jq -r 'if has("allowDataStoreSwitch") and (.allowDataStoreSwitch != null) then (.allowDataStoreSwitch | tostring) else "" end' "$work/header.json" | tr '[:upper:]' '[:lower:]')
mesh_mode=$(jq -r '.meshMode // "standalone"' "$work/header.json")
placement=$(jq -r '.daprPlacementHost // ""' "$work/header.json")
shared=false
[[ $mesh_mode == standalone || $mesh_mode == shared ]] || fail 'invalid mesh mode'
if [[ $mesh_mode == shared && -n $placement ]]; then
    shared=true
    app_id=$(jq -r '.daprAppId // ""' "$work/header.json")
    pubsub_host=$(jq -r '.daprPubsubRedisHost // ""' "$work/header.json")
    MESH_NETWORK=$(jq -r '.meshNetwork // ""' "$work/header.json")
    MESH_NETWORK=${MESH_NETWORK:-$DOCKER_MESH_NETWORK}
    [[ $MESH_NETWORK == "$DOCKER_MESH_NETWORK" && $MESH_NETWORK != "$DOCKER_NETWORK" ]] || fail 'unauthorized mesh network'
    [[ -z $app_id || $app_id =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$ ]] || fail 'invalid dapr app id'
    for addr in "$placement" "${pubsub_host:-$placement}"; do
        [[ $addr =~ ^[a-zA-Z0-9.-]+:[1-9][0-9]{0,4}$ ]] || fail 'invalid mesh host'
    done
    [[ $(docker network inspect "$MESH_NETWORK" --format '{{.Internal}}') == true ]] || fail 'mesh network must be internal'
fi
req_restore_snapshot=$(jq -r '.restoreSnapshot // ""' "$work/header.json")
req_restore_data=$(jq -r 'if has("restoreData") and (.restoreData != null) then (.restoreData | tostring) else "" end' "$work/header.json" | tr '[:upper:]' '[:lower:]')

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
    backups_dir="$unit_root/backups"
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
    backups_dir="$STATE_DIR/backups"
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

stop_and_remove_managed_container() {
    local cname=$1
    if ! container_exists "$cname"; then
        return 0
    fi
    if [[ $(container_label "$cname" "$managed_label") != "true" ]]; then
        fail "refusing to stop unmanaged container $cname"
    fi
    # 先以 STOP_TIMEOUT（默认 35s，覆盖 APP 10s + daprd 5s + DB 15s）优雅停机后再删除容器，
    # 仅在 stop 超时或常规删除失败时回退 --force 清理。
    if container_running "$cname"; then
        docker container stop --time "$STOP_TIMEOUT" "$cname" >/dev/null || true
    fi
    if ! docker container rm "$cname" >/dev/null 2>&1; then
        docker container rm --force "$cname" >/dev/null
    fi
}

run_with_timeout() {
    local secs=$1
    shift
    if command -v timeout >/dev/null 2>&1; then
        timeout "${secs}s" "$@"
    else
        "$@"
    fi
}

prune_data_snapshots() {
    [[ -d $backups_dir ]] || return 0
    local files=() f
    while IFS= read -r f; do
        [[ -n $f ]] && files+=("$f")
    done < <(find "$backups_dir" -maxdepth 1 -type f -name '*.tar.gz' -print | LC_ALL=C sort)
    local total=${#files[@]}
    if (( total > BACKUP_KEEP )); then
        local drop=$((total - BACKUP_KEEP)) i
        for ((i = 0; i < drop; i++)); do
            rm -f -- "${files[i]}"
        done
    fi
}

create_data_snapshot() {
    local tag_commit=${1:-unknown} tag_digest=${2:-none}
    install -d -m 0700 "$backups_dir"
    local safe_commit safe_digest ts base archive seq sfx
    safe_commit=$(printf '%s' "$tag_commit" | tr -c 'A-Za-z0-9._-' '_')
    safe_commit=${safe_commit%_}
    [[ -n $safe_commit ]] || safe_commit="unknown"
    safe_digest=${tag_digest#sha256:}
    safe_digest=$(printf '%s' "${safe_digest:0:12}" | tr -c 'A-Za-z0-9' '_')
    safe_digest=${safe_digest%_}
    [[ -n $safe_digest ]] || safe_digest="none"
    ts=$(date '+%Y%m%d%H%M%S')
    base="${ts}-${safe_commit}-${safe_digest}"
    archive="$backups_dir/${base}.tar.gz"
    # 同秒连续发版时取当前最大序号 + 1（ASCII 中 '-' < '.'，保证字典序与时间严格递增，即使旧档已被轮转清理也不复用）。
    if [[ -e $archive ]] || compgen -G "$backups_dir/${ts}-*.tar.gz" >/dev/null 2>&1 || compgen -G "$backups_dir/${ts}.*-*.tar.gz" >/dev/null 2>&1; then
        local max_seq=0 existing base_name existing_seq
        for existing in "$backups_dir/${ts}."*-*.tar.gz; do
            [[ -e $existing ]] || continue
            base_name=$(basename -- "$existing")
            existing_seq=${base_name#"${ts}."}
            existing_seq=${existing_seq%%-*}
            if [[ $existing_seq =~ ^[0-9]+$ ]] && (( 10#$existing_seq > max_seq )); then
                max_seq=$((10#$existing_seq))
            fi
        done
        seq=$((max_seq + 1))
        printf -v sfx '%03d' "$seq"
        archive="$backups_dir/${ts}.${sfx}-${safe_commit}-${safe_digest}.tar.gz"
    fi
    local tmp_archive="$work/snapshot.tar.gz"
    tar -czf "$tmp_archive" -C "$data_dir" .
    chmod 0600 "$tmp_archive"
    mv -f -- "$tmp_archive" "$archive"
    prune_data_snapshots
    printf '%s\n' "$archive"
}

resolve_snapshot_file() {
    local spec=$1 resolved=""
    [[ -d $backups_dir ]] || fail "no backup snapshots directory found: $backups_dir"
    if [[ $spec == "latest" ]]; then
        resolved=$(find "$backups_dir" -maxdepth 1 -type f -name '*.tar.gz' -print | LC_ALL=C sort | tail -n 1)
        [[ -n $resolved ]] || fail "no backup snapshot found in $backups_dir"
    elif [[ $spec != */* ]]; then
        [[ $spec != *..* && $spec == *.tar.gz ]] || fail "invalid snapshot filename: $spec"
        resolved="$backups_dir/$spec"
    else
        [[ $spec != *..* && $spec == *.tar.gz ]] || fail "invalid snapshot path: $spec"
        local canon_dir canon_parent
        canon_dir=$(cd -- "$backups_dir" && pwd -P)
        canon_parent=$(cd -- "$(dirname -- "$spec")" 2>/dev/null && pwd -P) || fail "snapshot directory not found: $spec"
        [[ $canon_parent == "$canon_dir" ]] || fail "refusing snapshot outside $backups_dir: $spec"
        resolved="$canon_parent/$(basename -- "$spec")"
    fi
    [[ -f $resolved && ! -L $resolved ]] || fail "backup snapshot not found: $spec"
    printf '%s\n' "$resolved"
}

extract_snapshot_safely() {
    local archive=$1 dest_dir=$2 entry
    while IFS= read -r entry; do
        case "$entry" in
            /*|..|../*|*/..|*/../*)
                fail "unsafe path in backup snapshot: $entry"
                ;;
        esac
    done < <(tar -tzf "$archive")
    install -d -m 0755 "$dest_dir"
    tar -xzf "$archive" -C "$dest_dir"
}

datastore_data_subdir() {
    case "$1" in
        mysql)    printf '%s/mysql' "$data_dir" ;;
        postgres) printf '%s/postgres' "$data_dir" ;;
        redis)    printf '%s/redis' "$data_dir" ;;
        sqlite)   printf '%s/sqlite' "$data_dir" ;;
        none)     printf '%s' "$data_dir" ;;
        *)        return 1 ;;
    esac
}

has_datastore_data() {
    local ds=$1 dir
    dir=$(datastore_data_subdir "$ds") || return 1
    if [[ $ds == none ]]; then
        [[ -d "$data_dir/h2" && -n $(ls -A "$data_dir/h2" 2>/dev/null || true) ]] && return 0
        [[ -n $(find "$data_dir" -maxdepth 2 -type f 2>/dev/null | head -n 1) ]] && return 0
        return 1
    fi
    [[ -d $dir && -n $(ls -A "$dir" 2>/dev/null || true) ]]
}

check_datastore_switch_guard() {
    local target_datastore=$1
    [[ -f $meta_file ]] || return 0
    local prev_datastore
    prev_datastore=$(jq -r '.dataStore // ""' "$meta_file" 2>/dev/null | tr '[:upper:]' '[:lower:]')
    [[ -n $prev_datastore && $prev_datastore != "$target_datastore" ]] || return 0
    if ! has_datastore_data "$prev_datastore"; then
        return 0
    fi
    local allow_switch
    allow_switch=$(printf '%s' "${I3_ALLOW_DATA_STORE_SWITCH:-${req_allow_data_store_switch:-false}}" | tr '[:upper:]' '[:lower:]')
    if [[ $allow_switch == true || $allow_switch == 1 ]]; then
        printf '[i3-sit] WARN: allowing dataStore switch %s -> %s with existing data in %s (explicitly confirmed)\n' \
            "$prev_datastore" "$target_datastore" "$(datastore_data_subdir "$prev_datastore")" >&2
        return 0
    fi
    fail "refusing silent dataStore switch ($prev_datastore -> $target_datastore): existing data detected under $(datastore_data_subdir "$prev_datastore"); migrate data first or confirm explicitly with I3_ALLOW_DATA_STORE_SWITCH=true (or allowDataStoreSwitch=true in request header)"
}

cand_init_sql=""

prepare_candidate_logical_snapshot() {
    local ds=$1 cand_data=$2
    local dump_dir="$cand_data/.i3-preflight-init"
    local dump_file=""
    if ! container_running "$target_container"; then
        printf '[i3-sit] candidate preflight mode=clean-init (%s: no running container for logical snapshot)\n' "$ds" >&2
        return 0
    fi
    local running_ds
    running_ds=$(container_label "$target_container" "$datastore_label")
    if [[ -n $running_ds && $running_ds != "$ds" ]]; then
        printf '[i3-sit] candidate preflight mode=clean-init (%s: running container uses %s)\n' "$ds" "$running_ds" >&2
        return 0
    fi
    case "$ds" in
        mysql)
            dump_file="$work/preflight-mysql.sql"
            if run_with_timeout "$CANDIDATE_DUMP_TIMEOUT" docker exec "$target_container" \
                mariadb-dump --socket=/run/mysqld/mysqld.sock -u root --single-transaction --routines --triggers "$I3_DB_NAME" \
                >"$dump_file" 2>"$work/preflight-dump.err" && [[ -s $dump_file ]]; then
                install -d -m 0755 "$dump_dir"
                mv -f -- "$dump_file" "$dump_dir/init.sql"
                chmod 0644 "$dump_dir/init.sql"
                cand_init_sql="/data/.i3-preflight-init/init.sql"
                printf '[i3-sit] candidate preflight mode=logical-snapshot (mysql: exported %s bytes via mariadb-dump)\n' "$(wc -c < "$dump_dir/init.sql" | tr -d ' ')" >&2
            else
                rm -f -- "$dump_file"
                printf '[i3-sit] WARN: candidate logical snapshot via mariadb-dump failed or empty (degrading to clean-init preflight): %s\n' \
                    "$(head -n 3 "$work/preflight-dump.err" 2>/dev/null | tr '\n' ' ')" >&2
            fi
            ;;
        postgres)
            dump_file="$work/preflight-postgres.sql"
            if run_with_timeout "$CANDIDATE_DUMP_TIMEOUT" docker exec "$target_container" \
                su-exec postgres pg_dump -h /run/postgresql -U postgres --no-owner --no-acl "$I3_DB_NAME" \
                >"$dump_file" 2>"$work/preflight-dump.err" && [[ -s $dump_file ]]; then
                install -d -m 0755 "$dump_dir"
                mv -f -- "$dump_file" "$dump_dir/init.sql"
                chmod 0644 "$dump_dir/init.sql"
                cand_init_sql="/data/.i3-preflight-init/init.sql"
                printf '[i3-sit] candidate preflight mode=logical-snapshot (postgres: exported %s bytes via pg_dump)\n' "$(wc -c < "$dump_dir/init.sql" | tr -d ' ')" >&2
            else
                rm -f -- "$dump_file"
                printf '[i3-sit] WARN: candidate logical snapshot via pg_dump failed or empty (degrading to clean-init preflight): %s\n' \
                    "$(head -n 3 "$work/preflight-dump.err" 2>/dev/null | tr '\n' ' ')" >&2
            fi
            ;;
    esac
}

prepare_candidate_data() {
    local ds=$1 cand_data=$2 source_data=$3 is_restore=$4
    cand_init_sql=""
    case "$ds" in
        sqlite)
            if [[ -d "$source_data/sqlite" && -n $(ls -A "$source_data/sqlite" 2>/dev/null || true) ]]; then
                install -d -m 0755 "$cand_data/sqlite"
                cp -a "$source_data/sqlite/." "$cand_data/sqlite/" 2>/dev/null || true
                printf '[i3-sit] candidate preflight mode=sqlite-copy (copied %s/sqlite -> %s/sqlite)\n' "$source_data" "$cand_data" >&2
            else
                printf '[i3-sit] candidate preflight mode=clean-init (sqlite: no existing database files)\n' >&2
            fi
            ;;
        mysql|postgres)
            if (( is_restore == 1 )); then
                printf '[i3-sit] candidate preflight mode=clean-init (%s: rollback snapshot restore)\n' "$ds" >&2
            else
                prepare_candidate_logical_snapshot "$ds" "$cand_data"
            fi
            ;;
        redis)
            printf '[i3-sit] candidate preflight mode=clean-init (redis: isolated candidate directory)\n' >&2
            ;;
        none)
            install -d -m 0755 "$cand_data/h2"
            cp -a "$source_data/." "$cand_data/" 2>/dev/null || true
            printf '[i3-sit] candidate preflight mode=file-copy (none)\n' >&2
            ;;
    esac
}

append_datasource_env_args() {
    local target_datastore=$1
    if [[ -n ${DM_JDBC_URL:-} ]]; then
        common_env_args+=(-e "DM_JDBC_URL=$DM_JDBC_URL")
        common_env_args+=(-e "SPRING_DATASOURCE_URL=${SPRING_DATASOURCE_URL:-$DM_JDBC_URL}")
        [[ -n ${DM_DRIVER_CLASS_NAME:-} ]] && common_env_args+=(-e "DM_DRIVER_CLASS_NAME=$DM_DRIVER_CLASS_NAME" -e "SPRING_DATASOURCE_DRIVER_CLASS_NAME=${SPRING_DATASOURCE_DRIVER_CLASS_NAME:-$DM_DRIVER_CLASS_NAME}")
        [[ -n ${DM_USERNAME:-} ]] && common_env_args+=(-e "DM_USERNAME=$DM_USERNAME" -e "SPRING_DATASOURCE_USERNAME=${SPRING_DATASOURCE_USERNAME:-$DM_USERNAME}")
        [[ -n ${DM_PASSWORD+x} ]] && common_env_args+=(-e "DM_PASSWORD=$DM_PASSWORD" -e "SPRING_DATASOURCE_PASSWORD=${SPRING_DATASOURCE_PASSWORD:-$DM_PASSWORD}")
    elif [[ $target_datastore == "none" ]]; then
        # 兼容无内置 DB（含旧版纯 JRE 镜像）场景，显式指向挂载卷 /data/h2/app 持久化。
        local h2_url="jdbc:h2:file:/data/h2/app;MODE=Oracle;DATABASE_TO_UPPER=false;AUTO_SERVER=FALSE"
        common_env_args+=(
            -e "DM_JDBC_URL=$h2_url"
            -e "SPRING_DATASOURCE_URL=$h2_url"
            -e "DM_DRIVER_CLASS_NAME=org.h2.Driver"
            -e "SPRING_DATASOURCE_DRIVER_CLASS_NAME=org.h2.Driver"
            -e "DM_USERNAME=sa"
            -e "SPRING_DATASOURCE_USERNAME=sa"
            -e "DM_PASSWORD="
            -e "SPRING_DATASOURCE_PASSWORD="
        )
    fi
}

unpack_node_bundle() {
    local zip_path=$1 dest_dir=$2
    install -d -m 0755 "$dest_dir"
    # 与 internal/pipeline/node.go 的 unpackNodeBundle 口径保持一致：
    # 拒绝路径穿越、符号链接和非约定扩展名，强制要求 package.json 与 src/main.js。
    python3 - "$zip_path" "$dest_dir" <<'PY'
import os
import posixpath
import stat
import sys
import zipfile

zip_path, dest_dir = sys.argv[1:]
limit = 32 * 1024 * 1024
allowed_ext = (".js", ".mjs", ".cjs")
seen = set()
total = 0

try:
    zf = zipfile.ZipFile(zip_path, "r")
except zipfile.BadZipFile as exc:
    sys.stderr.write(f"invalid node-zip-v1 archive: {exc}\n")
    sys.exit(1)

with zf:
    for info in zf.infolist():
        name = info.filename
        if info.is_dir():
            sys.stderr.write(f"node bundle contains directory entry: {name}\n")
            sys.exit(1)
        if not name or name.startswith("/") or "\\" in name:
            sys.stderr.write(f"node bundle contains invalid path: {name}\n")
            sys.exit(1)
        parts = name.split("/")
        if any(p in ("", ".", "..") for p in parts):
            sys.stderr.write(f"node bundle contains unsafe path: {name}\n")
            sys.exit(1)
        # 检查 Unix 文件模式，拒绝符号链接等非常规文件。
        mode = (info.external_attr >> 16) & 0o170000
        if mode != 0 and not stat.S_ISREG(mode):
            sys.stderr.write(f"node bundle contains non-regular entry: {name}\n")
            sys.exit(1)
        if name in seen:
            sys.stderr.write(f"node bundle contains duplicate entry: {name}\n")
            sys.exit(1)
        if name != "package.json" and not name.endswith(allowed_ext):
            sys.stderr.write(f"node bundle contains disallowed file: {name}\n")
            sys.exit(1)
        if info.file_size > limit - total:
            sys.stderr.write("node bundle exceeds 32 MiB limit\n")
            sys.exit(1)
        total += info.file_size
        seen.add(name)
        data = zf.read(info)
        if len(data) != info.file_size:
            sys.stderr.write(f"node bundle entry size mismatch: {name}\n")
            sys.exit(1)
        out_path = os.path.join(dest_dir, *parts)
        os.makedirs(os.path.dirname(out_path), mode=0o755, exist_ok=True)
        with open(out_path, "wb") as fh:
            fh.write(data)
        os.chmod(out_path, 0o644)

if "package.json" not in seen or "src/main.js" not in seen:
    sys.stderr.write("node bundle missing package.json or src/main.js\n")
    sys.exit(1)
PY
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
    local img=$1 target_unit=$2 target_name=$3 target_commit=$4 target_digest=$5 target_datastore=$6 target_dapr=$7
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
        --arg ds "$target_datastore" \
        --arg dapr "$target_dapr" \
        '{unit:$unit, name:$name, commit:$commit, digest:$digest, imageDigest:$img, url:$url, updatedAt:$at, dataStore:$ds, dapr:($dapr == "true")}' > "$work/meta.json"
    chmod 0644 "$work/meta.json"
    mv -f -- "$work/meta.json" "$meta_file"
}

restore_previous() {
    local had_old=$1 had_route=$2 had_meta=$3
    if [[ -d $previous_data ]]; then
        rm -rf -- "$data_dir"
        mv -- "$previous_data" "$data_dir"
    fi
    if (( had_old == 1 )); then
        if container_exists "$previous"; then
            docker container rename "$previous" "$target_container" >/dev/null || true
            docker container start "$target_container" >/dev/null || true
        fi
    fi
    if (( had_meta == 1 )) && [[ -f "$work/prev-meta.json" ]]; then
        cp -f -- "$work/prev-meta.json" "$meta_file"
    elif [[ $ROUTING_MODE == path ]]; then
        rm -f -- "$meta_file"
    fi
    if [[ $ROUTING_MODE == path ]]; then
        if (( had_route == 1 )) && [[ -f "$work/prev-route.conf" ]]; then
            cp -f -- "$work/prev-route.conf" "$route_file"
        else
            rm -f -- "$route_file"
        fi
        render_portal || true
        reload_gateway || true
    fi
}

run_candidate_and_switch() {
    local image_id=$1 target_unit=$2 target_commit=$3 target_digest=$4 target_kind=$5 target_datastore=$6 target_dapr=$7
    local restore_data_dir=${8:-}
    local is_restore=0
    [[ -n $restore_data_dir ]] && is_restore=1

    check_datastore_switch_guard "$target_datastore"

    if [[ $ROUTING_MODE == path ]]; then
        ensure_gateway
    fi

    remove_managed_container "$candidate"
    local cand_data="$work/candidate-data"
    install -d -m 0755 "$cand_data"
    local preflight_source="$data_dir"
    if (( is_restore == 1 )); then
        preflight_source="$restore_data_dir"
    fi
    prepare_candidate_data "$target_datastore" "$cand_data" "$preflight_source" "$is_restore"

    local common_env_args=(
        -e "ADDR=0.0.0.0:$CONTAINER_PORT"
        -e "CONTAINER_PORT=$CONTAINER_PORT"
        -e "ENV=$env_name"
        -e "COMMIT=$target_commit"
        -e "I3_DATA_DIR=/data"
        -e "I3_SPEC_DATA_DIR=/data"
        -e "I3_UNIT_ID=$target_unit"
        -e "I3_DATA_STORE=$target_datastore"
        -e "I3_DAPR_ENABLED=$target_dapr"
        -e "DAPR_HTTP_PORT=3500"
        -e "DAPR_HTTP_ENDPOINT=http://127.0.0.1:3500"
        -e "DAPR_STATE_STORE=statestore"
    )
    if [[ -s "$work/extra.env" ]]; then
        common_env_args+=(--env-file "$work/extra.env")
    fi
    append_datasource_env_args "$target_datastore"

    local cand_run_args=(
        -d
        --name "$candidate"
        --label "$managed_label=true"
        --label "$unit_label=$target_unit"
        --label "$commit_label=$target_commit"
        --label "$digest_label=$target_digest"
        --label "$kind_label=$target_kind"
        --label "$datastore_label=$target_datastore"
        --label "$dapr_label=$target_dapr"
        "${common_env_args[@]}"
        -v "$cand_data:/data"
        -p "127.0.0.1:0:$CONTAINER_PORT"
    )
    if [[ -n $cand_init_sql ]]; then
        cand_run_args+=(-e "I3_INIT_SQL_FILE=$cand_init_sql")
    fi

    docker run "${cand_run_args[@]}" "$image_id" >/dev/null

    local cand_port
    cand_port=$(docker port "$candidate" "$CONTAINER_PORT/tcp" | head -n1 | awk -F: '{print $NF}')
    if [[ -z $cand_port ]] || ! probe_health "http://127.0.0.1:$cand_port" "$target_unit" "$target_commit"; then
        local logs
        logs=""
        [[ -s "$work/extra.env" ]] || logs=$(docker logs --tail 60 "$candidate" 2>&1 || true)
        remove_managed_container "$candidate"
        fail "candidate container failed /healthz probe: $logs"
    fi
    remove_managed_container "$candidate"

    # 原子切换：先以 STOP_TIMEOUT（默认 35s，覆盖 APP 10s + daprd 5s + DB 15s）优雅停止旧容器，
    # 落盘后归档至滚动 5 代历史快照（$unit_root/backups/*.tar.gz），再启动新容器。
    remove_managed_container "$previous"
    rm -rf -- "$previous_data"
    local had_old=0 had_route=0 had_meta=0 old_commit="" old_digest=""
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
        old_commit=$(container_label "$target_container" "$commit_label")
        old_digest=$(container_label "$target_container" "$digest_label")
        docker container stop --time "$STOP_TIMEOUT" "$target_container" >/dev/null || true
        docker container rename "$target_container" "$previous" >/dev/null
        cp -a "$data_dir" "$previous_data"
        if (( is_restore == 1 )); then
            create_data_snapshot "pre-restore-${old_commit:-current}" "${old_digest:-none}" >/dev/null
        else
            create_data_snapshot "${old_commit:-unknown}" "${old_digest:-none}" >/dev/null
        fi
        had_old=1
    elif (( is_restore == 1 )); then
        # 即使当前无运行容器，恢复快照前仍保留当前目录的临时副本与归档快照以防误操作。
        cp -a "$data_dir" "$previous_data"
        create_data_snapshot "pre-restore-current" "none" >/dev/null
    fi

    if (( is_restore == 1 )); then
        rm -rf -- "$data_dir"
        mv -- "$restore_data_dir" "$data_dir"
        chmod 0755 "$data_dir"
    fi
    if [[ $target_datastore == "none" ]]; then
        install -d -m 0755 "$data_dir/h2"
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
        --label "$datastore_label=$target_datastore"
        --label "$dapr_label=$target_dapr"
        "${common_env_args[@]}"
        -v "$data_dir:/data"
    )
    if [[ $ROUTING_MODE == path ]]; then
        run_args+=(--network "$DOCKER_NETWORK")
    else
        run_args+=(-p "$BIND_IP:$PUBLISH_PORT:$CONTAINER_PORT")
    fi

    # 候选容器使用临时数据目录，不能抢占线上消费组。
    if [[ $shared == true ]]; then
        run_args+=(-e I3_DAPR_MESH_MODE=shared -e "DAPR_APP_ID=${app_id:-$target_unit}"
            -e "I3_DAPR_PLACEMENT_HOST=$placement" -e "I3_DAPR_PUBSUB_REDIS_HOST=$pubsub_host"
            -e "I3_DAPR_SCHEDULER_HOST=${I3_DAPR_SCHEDULER_HOST:-}")
        if [[ -n ${I3_DAPR_EXTRA_COMPONENTS_DIR:-} ]]; then
            run_args+=(-v "$I3_DAPR_EXTRA_COMPONENTS_DIR:/etc/ginloop/dapr-components:ro")
        fi
    fi
    if ! docker run "${run_args[@]}" "$image_id" >/dev/null; then
        restore_previous "$had_old" "$had_route" "$had_meta"
        fail "failed to start SIT container $target_container"
    fi
    if [[ $shared == true ]] && ! docker network connect --alias "${app_id:-$target_unit}" "$MESH_NETWORK" "$target_container"; then
        stop_and_remove_managed_container "$target_container"
        restore_previous "$had_old" "$had_route" "$had_meta"
        fail "failed to join mesh network"
    fi

    if [[ $ROUTING_MODE == path ]]; then
        write_unit_route
        write_unit_meta "$image_id" "$target_unit" "$unit_name" "$target_commit" "$target_digest" "$target_datastore" "$target_dapr"
        render_portal
        if ! reload_gateway; then
            stop_and_remove_managed_container "$target_container"
            restore_previous "$had_old" "$had_route" "$had_meta"
            fail "failed to reload SIT gateway for $target_unit"
        fi
    else
        write_unit_meta "$image_id" "$target_unit" "$unit_name" "$target_commit" "$target_digest" "$target_datastore" "$target_dapr"
    fi

    if ! probe_health "$target_local_url" "$target_unit" "$target_commit"; then
        local logs
        logs=""
        [[ -s "$work/extra.env" ]] || logs=$(docker logs --tail 60 "$target_container" 2>&1 || true)
        stop_and_remove_managed_container "$target_container"
        restore_previous "$had_old" "$had_route" "$had_meta"
        fail "new container failed /healthz after switch (previous restored): $logs"
    fi

    remove_managed_container "$previous"
    # 清理本次切换的临时工作副本；压缩归档的历史快照仍保留在 $backups_dir（滚动留存 BACKUP_KEEP 份）。
    rm -rf -- "$previous_data"
}

case "$action" in
    deploy)
        [[ $commit =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]] || fail 'invalid commit'
        [[ $digest =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'invalid digest'
        [[ $kind == jar || $kind == go || $kind == node ]] || fail "unsupported artifact kind: $kind"

        data_store=${req_data_store:-$DEFAULT_DATA_STORE}
        case "$data_store" in
            mysql|postgres|redis|sqlite|none) ;;
            *) fail "unsupported dataStore: $data_store" ;;
        esac
        dapr_enabled=${req_dapr:-$ENABLE_DAPR}
        [[ $dapr_enabled == true || $dapr_enabled == false ]] || fail "invalid dapr flag: $dapr_enabled"

        if [[ $shared == true && $dapr_enabled != true ]]; then
            fail 'shared mesh requires dapr'
        fi
        expected_hex=${digest#sha256:}
        artifact_file="$work/artifact.bin"
        cat > "$artifact_file"
        actual_hex=$(sha256sum "$artifact_file" | awk '{print $1}')
        [[ $actual_hex == "$expected_hex" ]] || fail "artifact sha256 mismatch: expected $expected_hex got $actual_hex"

        # 决定是否采用内置 Dapr + 存储的统一运行时镜像：
        # 1) node 产物或启用 dapr / 非 none 存储时优先走 RUNTIME_DAPR_IMAGE；
        # 2) 若宿主机尚未导入 RUNTIME_DAPR_IMAGE：显式声明 dataStore/dapr=true 或 kind=node 时明确报错，
        #    否则（旧主机平滑兼容路径）自动回落至原 JRE_IMAGE / scratch，不阻断既有发布。
        has_runtime_dapr=0
        if docker image inspect "$RUNTIME_DAPR_IMAGE" >/dev/null 2>&1; then
            has_runtime_dapr=1
        fi

        use_runtime_dapr=0
        if [[ $kind == node ]]; then
            (( has_runtime_dapr == 1 )) || fail "missing Dapr runtime base image for node artifact: $RUNTIME_DAPR_IMAGE"
            use_runtime_dapr=1
        elif [[ $dapr_enabled == true || $data_store != none ]]; then
            if (( has_runtime_dapr == 1 )); then
                use_runtime_dapr=1
            elif [[ -n $req_data_store || $req_dapr == true || $shared == true ]]; then
                fail "missing Dapr runtime base image: $RUNTIME_DAPR_IMAGE"
            else
                # 未预装统一运行时镜像且调用方未显式要求时，兼容旧环境行为。
                data_store="none"
                dapr_enabled="false"
            fi
        fi

        ctx_dir="$work/ctx"
        install -d -m 0755 "$ctx_dir"
        if (( use_runtime_dapr == 1 )); then
            if [[ $kind == jar ]]; then
                mv -- "$artifact_file" "$ctx_dir/app.jar"
                cat > "$ctx_dir/Dockerfile" <<EOF
FROM ${RUNTIME_DAPR_IMAGE}
WORKDIR /app
COPY app.jar /app/app.jar
EXPOSE ${CONTAINER_PORT}
ENTRYPOINT ["/usr/local/bin/i3-entrypoint-dapr", "java", "-Xmx${JAVA_XMX}", "-Djava.security.egd=file:/dev/./urandom", "-jar", "/app/app.jar"]
EOF
            elif [[ $kind == node ]]; then
                unpack_node_bundle "$artifact_file" "$ctx_dir/app"
                rm -f -- "$artifact_file"
                cat > "$ctx_dir/Dockerfile" <<EOF
FROM ${RUNTIME_DAPR_IMAGE}
WORKDIR /app
COPY app/ /app/
EXPOSE ${CONTAINER_PORT}
ENTRYPOINT ["/usr/local/bin/i3-entrypoint-dapr", "node", "/app/src/main.js"]
EOF
            else
                mv -- "$artifact_file" "$ctx_dir/app.bin"
                chmod 0755 "$ctx_dir/app.bin"
                cat > "$ctx_dir/Dockerfile" <<EOF
FROM ${RUNTIME_DAPR_IMAGE}
WORKDIR /app
COPY app.bin /app/app.bin
EXPOSE ${CONTAINER_PORT}
ENTRYPOINT ["/usr/local/bin/i3-entrypoint-dapr", "/app/app.bin"]
EOF
            fi
        else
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
        fi

        # 每次发布打唯一 tag，避免同 digest 重复发布覆盖旧标签导致旧镜像 ID 被回收、影响回滚。
        image_tag="i3-sit/${target_container}:${expected_hex:0:12}-$(date +%Y%m%d%H%M%S)-$$"
        docker build --quiet \
            --label "$managed_label=true" \
            --label "$unit_label=$unit" \
            --label "$commit_label=$commit" \
            --label "$digest_label=$digest" \
            --label "$kind_label=$kind" \
            --label "$datastore_label=$data_store" \
            --label "$dapr_label=$dapr_enabled" \
            -t "$image_tag" "$ctx_dir" >/dev/null
        image_id=$(docker image inspect --format '{{.Id}}' "$image_tag")
        [[ $image_id =~ ^sha256:[a-f0-9]{64}$ ]] || fail "unexpected docker image id: $image_id"

        run_candidate_and_switch "$image_id" "$unit" "$commit" "$digest" "$kind" "$data_store" "$dapr_enabled"
        jq -cn --arg img "$image_id" --arg url "$target_public_url" --arg cname "$target_container" \
            --arg ds "$data_store" --arg dapr "$dapr_enabled" \
            '{ok:true, imageDigest:$img, url:$url, container:$cname, dataStore:$ds, dapr:($dapr == "true")}'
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
        img_datastore=$(docker image inspect --format "{{index .Config.Labels \"$datastore_label\"}}" "$rollback_image" 2>/dev/null || true)
        img_dapr=$(docker image inspect --format "{{index .Config.Labels \"$dapr_label\"}}" "$rollback_image" 2>/dev/null || true)
        [[ -n $img_datastore ]] || img_datastore="none"
        [[ -n $img_dapr ]] || img_dapr="false"
        if [[ -f $meta_file ]]; then
            prev_name=$(jq -r '.name // ""' "$meta_file")
            [[ -n $prev_name ]] && unit_name=$prev_name
        fi

        # 回滚默认保留当前数据前滚；显式传入 --restore-snapshot / restoreSnapshot / I3_ROLLBACK_RESTORE_DATA=true 时，
        # 先解析并安全解压目标快照到临时目录，切容器时先备份当前数据再原子替换，避免误操作丢数。
        rollback_restore_spec=""
        env_restore_flag=$(printf '%s' "${I3_ROLLBACK_RESTORE_DATA:-false}" | tr '[:upper:]' '[:lower:]')
        if [[ -n $cli_restore_snapshot ]]; then
            rollback_restore_spec=$cli_restore_snapshot
        elif [[ -n $req_restore_snapshot ]]; then
            rollback_restore_spec=$req_restore_snapshot
        elif [[ -n ${I3_ROLLBACK_SNAPSHOT:-} ]]; then
            rollback_restore_spec=$I3_ROLLBACK_SNAPSHOT
        elif [[ $req_restore_data == true || $req_restore_data == 1 || $env_restore_flag == true || $env_restore_flag == 1 ]]; then
            rollback_restore_spec="latest"
        fi

        restored_snapshot_name=""
        restore_stage_dir=""
        if [[ -n $rollback_restore_spec ]]; then
            resolved_snapshot=$(resolve_snapshot_file "$rollback_restore_spec")
            restore_stage_dir="$work/restored-data"
            extract_snapshot_safely "$resolved_snapshot" "$restore_stage_dir"
            restored_snapshot_name=$(basename -- "$resolved_snapshot")
        fi

        run_candidate_and_switch "$rollback_image" "$unit" "$commit" "$img_digest" "$img_kind" "$img_datastore" "$img_dapr" "$restore_stage_dir"
        if [[ -n $restored_snapshot_name ]]; then
            jq -cn --arg img "$rollback_image" --arg url "$target_public_url" --arg cname "$target_container" \
                --arg ds "$img_datastore" --arg dapr "$img_dapr" --arg snap "$restored_snapshot_name" \
                '{ok:true, imageDigest:$img, url:$url, container:$cname, dataStore:$ds, dapr:($dapr == "true"), restoredSnapshot:$snap}'
        else
            jq -cn --arg img "$rollback_image" --arg url "$target_public_url" --arg cname "$target_container" \
                --arg ds "$img_datastore" --arg dapr "$img_dapr" \
                '{ok:true, imageDigest:$img, url:$url, container:$cname, dataStore:$ds, dapr:($dapr == "true")}'
        fi
        ;;

    stop)
        remove_managed_container "$candidate"
        stop_and_remove_managed_container "$target_container"
        stop_and_remove_managed_container "$previous"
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
