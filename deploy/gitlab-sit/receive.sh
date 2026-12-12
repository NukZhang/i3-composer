#!/bin/bash
set -euo pipefail
umask 077

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

[[ $# == 1 || ( $# == 2 && $2 == --recover ) ]] || fail 'expected one host-side configuration file'
recovery_only=${2:-}
source "$1"

sha_pattern='^[a-f0-9]{40}$'
hash_pattern='^[a-f0-9]{64}$'
image_pattern='^sha256:[a-f0-9]{64}$'
version_pattern='^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'
[[ $UNIT =~ ^[a-z0-9][a-z0-9-]{0,47}$ && $NAME =~ ^[a-z0-9][a-z0-9-]{0,47}$ ]] || fail 'invalid target name'
[[ $PUBLISH_PORT =~ ^[1-9][0-9]{0,4}$ ]] && (( PUBLISH_PORT >= 1024 && PUBLISH_PORT <= 65535 )) || fail 'invalid SIT port'
[[ $BIND_IP == 0.0.0.0 || $BIND_IP == 127.0.0.1 ]] || fail 'invalid bind address'
[[ $PUBLIC_URL =~ ^https?://[a-zA-Z0-9.-]+(:[1-9][0-9]{0,4})?$ ]] || fail 'invalid SIT public URL'
[[ $STATE_DIR =~ ^/[a-zA-Z0-9/_.-]+$ && -d $STATE_DIR ]] || fail 'invalid SIT state directory'

data="$STATE_DIR/data"
previous_data="$STATE_DIR/previous-data"
backups_dir="$STATE_DIR/backups"
pending="$STATE_DIR/switch-pending"
accepted="$STATE_DIR/switch-accepted"
released="$STATE_DIR/accepted-releases"
previous="$NAME-previous"
candidate="$NAME-candidate"
local_url="http://127.0.0.1:$PUBLISH_PORT"
STOP_TIMEOUT=${STOP_TIMEOUT:-30}
BACKUP_KEEP=${BACKUP_KEEP:-5}
[[ $STOP_TIMEOUT =~ ^[1-9][0-9]{0,3}$ ]] || fail "invalid STOP_TIMEOUT: $STOP_TIMEOUT"
[[ $BACKUP_KEEP =~ ^[1-9][0-9]{0,2}$ ]] || fail "invalid BACKUP_KEEP: $BACKUP_KEEP"
unit_label=com.i3.sit.unit
release_label=com.i3.sit.release
version_label=com.i3.sit.version
source_label=org.opencontainers.image.revision
payload_label=com.i3.sit.payload
attempt_label=com.i3.sit.attempt

# 所有切换和中断恢复都使用同一把宿主机锁。
exec 9>"$STATE_DIR/lock"
flock -w 120 9 || fail 'timed out waiting for the SIT deployment lock'
install -d -m 0700 "$released"
work=$(mktemp -d "$STATE_DIR/receive.XXXXXXXX")
attempt=${work##*/}
proof_sha=''

container_name() {
    docker container ls --all --filter "name=^/$1$" --format '{{.Names}}'
}

container_label() {
    docker container inspect --format "{{index .Config.Labels \"$2\"}}" "$1"
}

image_label() {
    docker image inspect --format "{{index .Config.Labels \"$2\"}}" "$1"
}

owned_container() {
    [[ $(container_label "$1" "$unit_label") == "$UNIT" ]]
}

remove_owned_container() {
    local name
    name=$(container_name "$1") || return 1
    [[ -n $name ]] || return 0
    owned_container "$name" || return 1
    docker container rm --force "$name" >/dev/null
}

health() {
    local url=$1 expected=$2 code i
    for ((i = 0; i < 15; i++)); do
        if code=$(curl -q --silent --noproxy '*' --max-time 2 --max-filesize 16384 \
            --output "$work/health.json" --write-out '%{http_code}' -- "$url/healthz") && [[ $code == 200 ]] &&
            jq -e --arg unit "$UNIT" --arg commit "$expected" \
                '(.ok == true) and (.unit == $unit) and (.commit == $commit)' "$work/health.json" >/dev/null; then
            return 0
        fi
        sleep 1
    done
    return 1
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
    local tag_version=${1:-unknown} tag_sha=${2:-none}
    install -d -m 0700 "$backups_dir"
    local safe_ver safe_sha ts base archive seq sfx
    safe_ver=$(printf '%s' "$tag_version" | tr -c 'A-Za-z0-9._-' '_')
    safe_ver=${safe_ver%_}
    [[ -n $safe_ver ]] || safe_ver="unknown"
    safe_sha=$(printf '%s' "${tag_sha:0:12}" | tr -c 'A-Za-z0-9' '_')
    safe_sha=${safe_sha%_}
    [[ -n $safe_sha ]] || safe_sha="none"
    ts=$(date '+%Y%m%d%H%M%S')
    base="${ts}-${safe_ver}-${safe_sha}"
    archive="$backups_dir/${base}.tar.gz"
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
        archive="$backups_dir/${ts}.${sfx}-${safe_ver}-${safe_sha}.tar.gz"
    fi
    local tmp_archive="$work/snapshot.tar.gz"
    tar -czf "$tmp_archive" -C "$data" .
    chmod 0600 "$tmp_archive"
    mv -f -- "$tmp_archive" "$archive"
    prune_data_snapshots
}

finish_switch() {
    [[ -f $accepted ]] || return 0
    local finished_sha
    finished_sha=$(container_label "$NAME" "$release_label") || return 1
    [[ $finished_sha =~ $sha_pattern ]] || return 1
    touch -- "$released/$finished_sha" || return 1
    remove_owned_container "$previous" || return 1
    # 清理本次切换的临时回退副本；压缩归档的历史快照仍滚动留存在 $backups_dir（默认最新 5 份）。
    rm -rf -- "$previous_data" || return 1
    rm -- "$accepted"
}

restore_switch() {
    [[ -f $pending ]] || return 0
    local old new failed_attempt old_version
    read -r failed_attempt < "$pending" || return 1
    new=$(container_name "$NAME") || return 1
    old=$(container_name "$previous") || return 1
    if [[ -n $new && $(container_label "$new" "$attempt_label") == "$failed_attempt" ]]; then
        remove_owned_container "$new" || return 1
        new=''
    fi
    if [[ -d $previous_data ]]; then
        [[ -z $new ]] || return 1
        if [[ -e $data ]]; then
            mv -- "$data" "$work/failed-data" || return 1
        fi
        mv -- "$previous_data" "$data" || return 1
    fi
    if [[ -n $old ]]; then
        [[ -z $new ]] && owned_container "$old" || return 1
        old_version=$(container_label "$old" "$version_label") || return 1
        docker container start "$old" >/dev/null || return 1
        docker container rename "$old" "$NAME" >/dev/null || return 1
        health "$local_url" "$old_version" || return 1
    fi
    rm -- "$pending"
}

cleanup() {
    local status=$?
    local restored=true current
    trap - EXIT
    if ! remove_owned_container "$candidate"; then
        printf 'could not remove the SIT preflight container\n' >&2
        status=1
    fi
    if ! restore_switch; then
        printf 'could not restore the previous SIT deployment\n' >&2
        status=1
        restored=false
    fi
    # 只有明确保住了原状态才返回拒绝回执。SSH 中断或已切换但回执未传回时留给控制端核对。
    if [[ $status != 0 && $restored == true && -n $proof_sha && ! -e $released/$proof_sha ]] &&
        current=$(container_name "$NAME") &&
        { [[ -z $current ]] || [[ $(container_label "$current" "$release_label") != "$proof_sha" ]]; }; then
        jq -cn --arg sha "$proof_sha" --arg url "$PUBLIC_URL" '{commitSha: $sha, url: $url, status: "rejected"}'
    fi
    rm -rf -- "$work"
    exit "$status"
}

trap cleanup EXIT
trap 'exit 1' HUP INT TERM
finish_switch || fail 'could not finalize an interrupted SIT deployment'
restore_switch || fail 'could not restore an interrupted SIT deployment'
remove_owned_container "$candidate" || fail 'could not remove an interrupted SIT preflight container'
[[ $recovery_only != --recover ]] || exit 0

# 限制头部长度、二进制大小和接收时间。SSH 输入只提供元数据和静态二进制。
for field in release_sha version requested_url rollback_sha rollback_image expected_hash; do
    IFS= read -r -n 256 -t 10 "$field" || fail 'incomplete SIT deployment request'
done
[[ $release_sha =~ $sha_pattern && $version =~ $version_pattern ]] || fail 'invalid release commit SHA or i3 version'
[[ $requested_url == "$PUBLIC_URL" ]] || fail 'requested URL does not match the configured SIT address'
proof_sha=$release_sha
limit=$((64 * 1024 * 1024))
context="$work/context"
mkdir -- "$context"
timeout 90s head -c "$((limit + 1))" > "$context/pbc" || fail 'could not read SIT deployment payload'
read -r payload_size < <(wc -c < "$context/pbc")
if [[ $rollback_sha == - && $rollback_image == - ]]; then
    [[ $expected_hash =~ $hash_pattern && $payload_size -gt 0 && $payload_size -le $limit ]] || fail 'invalid binary size or SHA-256'
    hash=$(sha256sum "$context/pbc")
    [[ ${hash%% *} == "$expected_hash" ]] || fail 'deployment payload SHA-256 mismatch'
else
    [[ $rollback_sha =~ $sha_pattern && $rollback_image =~ $image_pattern && $expected_hash == - && $payload_size == 0 ]] || fail 'invalid rollback request'
    [[ $(docker image inspect --format '{{.Id}}' "$rollback_image") == "$rollback_image" &&
        $(image_label "$rollback_image" "$source_label") == "$rollback_sha" &&
        $(image_label "$rollback_image" "$version_label") == "$version" &&
        $(image_label "$rollback_image" "$unit_label") == "$UNIT" ]] || fail 'rollback image source, i3 version or unit does not match the locked release'
fi

emit_result() {
    local running_image
    running_image=$(docker container inspect --format '{{.Image}}' "$NAME")
    [[ $running_image =~ $image_pattern && $running_image == "$1" &&
        $(docker container inspect --format '{{.State.Running}}' "$NAME") == true ]] || fail 'running container image does not match the selected image'
    jq -cn --arg sha "$release_sha" --arg digest "$running_image" --arg url "$PUBLIC_URL" \
        '{commitSha: $sha, imageDigest: $digest, url: $url}'
}

active=$(container_name "$NAME")
if [[ -n $active ]]; then
    owned_container "$active" || fail 'the fixed container name is owned by another service'
    active_image=$(docker container inspect --format '{{.Image}}' "$active")
    active_sha=$(container_label "$active" "$release_label")
    [[ $active_sha =~ $sha_pattern ]] || fail 'active container has an invalid release identity'
    touch -- "$released/$active_sha"
    # SSH 或流水线在接收回执前中断时，同一版本的重试先确认实际运行状态。
    if [[ $active_sha == "$release_sha" &&
        $(container_label "$active" "$version_label") == "$version" ]] &&
        { [[ $active_image == "$rollback_image" ]] ||
            [[ $rollback_image == - && $(image_label "$active_image" "$payload_label") == "$expected_hash" ]]; } &&
        health "$local_url" "$version"; then
        emit_result "$active_image"
        exit 0
    fi
fi
[[ ! -e "$released/$release_sha" ]] || fail 'accepted SIT release has been superseded or its runtime no longer matches'

if [[ $rollback_image == - ]]; then
    chmod 0555 "$context/pbc"
    cat > "$context/Dockerfile" <<'DOCKERFILE'
FROM scratch
COPY pbc /pbc
USER 65532:65532
ENTRYPOINT ["/pbc"]
DOCKERFILE
    # 构建上下文只包含宿主机生成的 Dockerfile 和已验摘要的二进制。
    image_tag="i3-sit/$NAME:$release_sha"
    docker image build --network none --platform linux/amd64 \
        --label "$unit_label=$UNIT" --label "$source_label=$release_sha" \
        --label "$version_label=$version" --label "$payload_label=$expected_hash" \
        --tag "$image_tag" "$context" >&2
    image=$(docker image inspect --format '{{.Id}}' "$image_tag")
    [[ $image =~ $image_pattern ]] || fail 'Docker did not report a valid image ID'
else
    image=$rollback_image
fi

run_container() {
    docker container run --detach --name "$1" --publish "$2:8080/tcp" --restart "$3" \
        --platform linux/amd64 --pull never --user 65532:65532 --read-only --cap-drop ALL \
        --security-opt no-new-privileges --pids-limit 128 \
        --mount "type=bind,src=$4,dst=/data" --env ADDR=0.0.0.0:8080 --env I3_DATA_DIR=/data --env I3_SPEC_DATA_DIR=/data \
        --env "COMMIT=$version" --label "$unit_label=$UNIT" --label "$version_label=$version" \
        --label "$release_label=$release_sha" --label "$attempt_label=$attempt" "$image" >/dev/null
}

install -d -m 0700 -o 65532 -g 65532 "$work/candidate-data"
# 已验收的物资主数据用原子替换保存 JSON。候选可读取当前数据副本，写入隔离目录。
if [[ -d $data ]]; then
    cp -a -- "$data/." "$work/candidate-data"
fi
run_container "$candidate" '127.0.0.1:' no "$work/candidate-data"
candidate_address=$(docker container port "$candidate" 8080/tcp)
[[ $candidate_address =~ ^127\.0\.0\.1:[1-9][0-9]{0,4}$ ]] || fail 'could not resolve the preflight port'
health "http://$candidate_address" "$version" || fail 'candidate health check failed'
remove_owned_container "$candidate" || fail 'could not remove the SIT preflight container'

printf '%s\n' "$attempt" > "$work/switch-pending"
mv -- "$work/switch-pending" "$pending"
old_version=''
old_sha=''
if [[ -n $active ]]; then
    old_version=$(container_label "$active" "$version_label" || true)
    old_sha=$(container_label "$active" "$release_label" || true)
    docker container rename "$active" "$previous" >/dev/null
    docker container stop --time "$STOP_TIMEOUT" "$previous" >/dev/null
fi
install -d -m 0700 -o 65532 -g 65532 "$data"
# 固定端口切换前在无写进程时保存数据：既保留本次失败恢复的临时副本，又归档至滚动 5 代历史快照。
cp -a -- "$data" "$work/data-backup"
mv -- "$work/data-backup" "$previous_data"
if [[ -n $active ]]; then
    create_data_snapshot "$old_version" "$old_sha"
fi
run_container "$NAME" "$BIND_IP:$PUBLISH_PORT" unless-stopped "$data"
health "$local_url" "$version" || fail 'fixed-port health check failed'
result=$(emit_result "$image")
mv -- "$pending" "$accepted"
finish_switch || fail 'could not finalize the SIT deployment'
printf '%s\n' "$result"
