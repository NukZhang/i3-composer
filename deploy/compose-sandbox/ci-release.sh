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

# 磁盘水位与滚动清理参数：均支持环境变量覆盖，并强制保护下限。
min_free_gb=${I3_CI_MIN_FREE_GB:-10}
auto_prune=${I3_CI_AUTO_PRUNE:-1}
keep_releases=${I3_CI_KEEP_RELEASES:-2}
buildkit_keep_storage=${I3_CI_BUILDKIT_KEEP_STORAGE:-4GB}

if [[ ! $min_free_gb =~ ^[0-9]+$ ]]; then
    printf '[disk] ERROR: Invalid I3_CI_MIN_FREE_GB=%s (expected non-negative integer)\n' "$min_free_gb" >&2
    exit 2
fi
if [[ $auto_prune != 0 && $auto_prune != 1 ]]; then
    printf '[disk] ERROR: Invalid I3_CI_AUTO_PRUNE=%s (expected 0 or 1)\n' "$auto_prune" >&2
    exit 2
fi
if [[ ! $keep_releases =~ ^[0-9]+$ ]]; then
    printf '[disk] ERROR: Invalid I3_CI_KEEP_RELEASES=%s (expected integer >= 2)\n' "$keep_releases" >&2
    exit 2
fi
if (( keep_releases < 2 )); then
    printf '[disk] WARNING: I3_CI_KEEP_RELEASES=%s is below minimum 2; clamping to 2 to protect current and previous releases\n' \
        "$keep_releases" >&2
    keep_releases=2
fi
if [[ ! $buildkit_keep_storage =~ ^[0-9]+([.][0-9]+)?[A-Za-z]*$ ]]; then
    printf '[disk] ERROR: Invalid I3_CI_BUILDKIT_KEEP_STORAGE=%s\n' "$buildkit_keep_storage" >&2
    exit 2
fi

exec 9>"$root/.ci-deploy.lock"
flock -w 900 9

stage=""
link="$root/.current-ci-$$"
build_project="i3-composer-ci-${sha:0:12}"
build_image="i3-composer:ci-$sha"
go_test_image="i3-composer-go-test:ci-$sha"
if $verify; then
    build_project+="-verify"
    build_image="i3-composer:ci-verify-$sha"
    go_test_image="i3-composer-go-test:ci-verify-$sha"
fi

promoted=false
release=""
image=""
image_id=""
previous=""
previous_sha=""
previous_image=""
previous_image_id=""
tagged_release_image=""
dind_loaded_tag=""
dind_loaded_project=""
dind_engine_mode=""
dind_engine_target=""

# 使用纯 Bash 字面量匹配检查换行分隔集合，兼容 Bash 3.2 且避免管道 SIGPIPE。
id_in_set() {
    local needle=${1:-} haystack=${2:-}
    [[ -n $needle && -n $haystack ]] || return 1
    case $'\n'"$haystack"$'\n' in
        *$'\n'"$needle"$'\n'*) return 0 ;;
        *) return 1 ;;
    esac
}

append_unique_line() {
    local set_val=${1:-} item=${2:-}
    item=${item//$'\r'/}
    [[ -n $item ]] || { printf '%s' "$set_val"; return 0; }
    if id_in_set "$item" "$set_val"; then
        printf '%s' "$set_val"
    elif [[ -z $set_val ]]; then
        printf '%s' "$item"
    else
        printf '%s\n%s' "$set_val" "$item"
    fi
}

count_lines() {
    local set_val=${1:-} count=0 line=""
    [[ -n $set_val ]] || { printf '0\n'; return 0; }
    while IFS= read -r line; do
        [[ -n $line ]] && count=$((count + 1))
    done <<< "$set_val"
    printf '%d\n' "$count"
}

detect_disk_target() {
    local docker_root=""
    docker_root=$(docker info --format '{{.DockerRootDir}}' 2>/dev/null | head -n 1 || true)
    docker_root=${docker_root//$'\r'/}
    if [[ $docker_root == /* ]]; then
        if [[ -d $docker_root ]] || df -Pk "$docker_root" >/dev/null 2>&1; then
            printf '%s\n' "$docker_root"
            return 0
        fi
    fi
    printf '/\n'
}

# 使用 POSIX 可移植的 df -Pk 读取可用空间（KiB），避免 BusyBox/macOS 缺少 -BG。
disk_avail_kb() {
    local target=$1 avail=""
    avail=$(df -Pk "$target" 2>/dev/null | awk 'NR==2 {print $4}')
    avail=${avail//$'\r'/}
    [[ $avail =~ ^[0-9]+$ ]] || return 1
    printf '%s\n' "$avail"
}

kb_to_gb() {
    awk -v kb="$1" 'BEGIN { printf "%.2f", kb / 1048576 }'
}

log_disk_snapshot() {
    local label=$1 target=$2 avail_kb="" avail_gb="unknown" df_line=""
    if avail_kb=$(disk_avail_kb "$target"); then
        avail_gb=$(kb_to_gb "$avail_kb")
    fi
    df_line=$(df -h "$target" 2>/dev/null | awk 'NR==2 {print}' || true)
    df_line=${df_line//$'\r'/}
    printf '[disk] %s target=%s avail=%sGiB | %s\n' "$label" "$target" "$avail_gb" "${df_line:-df -h unavailable}"
}

resolve_host_image_id() {
    local ref=$1 resolved=""
    [[ -n $ref ]] || return 0
    resolved=$(docker image inspect --format '{{.Id}}' "$ref" </dev/null 2>/dev/null | head -n 1 || true)
    resolved=${resolved//$'\r'/}
    printf '%s' "$resolved"
}

collect_host_container_image_ids() {
    local cids="" raw="" line=""
    if ! cids=$(docker ps -aq 2>/dev/null); then
        return 1
    fi
    [[ -n $cids ]] || return 0
    # 收集全部容器（运行中 + 已停止，包括 8080/18089/18090/Redis/Dapr/沙箱引擎等）的完整镜像 ID。
    local cid_arr=()
    while IFS= read -r line; do
        line=${line//$'\r'/}
        [[ -n $line ]] && cid_arr+=("$line")
    done <<< "$cids"
    (( ${#cid_arr[@]} > 0 )) || return 0
    if ! raw=$(docker inspect --format '{{.Image}}' "${cid_arr[@]}" 2>/dev/null); then
        return 1
    fi
    while IFS= read -r line; do
        line=${line//$'\r'/}
        [[ -n $line ]] && printf '%s\n' "$line"
    done <<< "$raw"
}

# 读取发布目录 sandbox.env 中的全部 *_IMAGE 配置（如 I3_SANDBOX_TEST_IMAGE、BACKLOG_TEST_GO_IMAGE、DELIVERY_TEST_NODE_IMAGE）。
read_all_sandbox_images_from_dir() {
    local dir=${1:-}
    [[ -n $dir && -f $dir/sandbox.env ]] || return 0
    awk -F= '/^[A-Za-z_][A-Za-z0-9_]*_IMAGE=/ {
        v = substr($0, index($0, "=") + 1)
        gsub(/^["'\'' \t]+|["'\'' \t\r]+$/, "", v)
        if (v != "") print v
    }' "$dir/sandbox.env" 2>/dev/null || true
}

# 读取发布指针（线上仅维护 current 软链，同时也兼容可选的 previous 软链或文本指针文件）。
read_pointer_refs_and_dirs() {
    local pointer=$1 resolved="" base="" line=""
    [[ -e $pointer || -L $pointer ]] || return 0
    if [[ -L $pointer || -d $pointer ]]; then
        resolved=$(readlink -f -- "$pointer" 2>/dev/null || true)
        if [[ -n $resolved ]]; then
            base=$(basename -- "$resolved")
            if [[ $base =~ ^[0-9a-f]{40}$ ]]; then
                printf 'REF|i3-composer:%s\n' "${base:0:12}"
                printf 'SHA|%s\n' "$base"
            fi
            if [[ -d $resolved ]]; then
                printf 'DIR|%s\n' "$resolved"
            fi
        fi
    elif [[ -f $pointer ]]; then
        line=$(awk 'NF {print $1; exit}' "$pointer" 2>/dev/null || true)
        line=${line//$'\r'/}
        if [[ $line =~ ^[0-9a-f]{40}$ ]]; then
            printf 'REF|i3-composer:%s\n' "${line:0:12}"
            printf 'SHA|%s\n' "$line"
            [[ -d $root/releases/$line ]] && printf 'DIR|%s\n' "$root/releases/$line"
        elif [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
            printf 'ID|%s\n' "$line"
        elif [[ $line =~ ^[0-9a-f]{12}$ ]]; then
            printf 'REF|i3-composer:%s\n' "$line"
        elif [[ -n $line ]]; then
            printf 'REF|%s\n' "$line"
        fi
    fi
}

collect_runtime_test_image_refs() {
    local key="" val=""
    for key in BACKLOG_TEST_GO_IMAGE BACKLOG_TEST_NODE_IMAGE DELIVERY_TEST_NODE_IMAGE I3_SANDBOX_TEST_IMAGE I3_SANDBOX_ENGINE_IMAGE; do
        val=${!key:-}
        val=${val//$'\r'/}
        [[ -n $val ]] && printf '%s\n' "$val"
    done
    if [[ -f $root/runtime.env ]]; then
        awk -F= '/^(I3_SANDBOX_.*_IMAGE|BACKLOG_TEST_.*_IMAGE|DELIVERY_TEST_.*_IMAGE)=/ {
            v = substr($0, index($0, "=") + 1)
            gsub(/^["'\'' \t]+|["'\'' \t\r]+$/, "", v)
            if (v != "") print v
        }' "$root/runtime.env" 2>/dev/null || true
    fi
    if [[ -f $root/ci/sandbox-engine-image ]]; then
        IFS= read -r val < "$root/ci/sandbox-engine-image" || true
        val=${val//$'\r'/}
        [[ -n $val ]] && printf '%s\n' "$val"
    fi
}

# 回收 BuildKit 缓存：优先按配额保留，旧版 Docker 不支持 --keep-storage 时优雅降级。
prune_buildkit_cache() {
    local out="" rc=0
    if out=$(docker builder prune -f --keep-storage="$buildkit_keep_storage" 2>&1); then
        [[ -n $out ]] && printf '[disk] buildkit-prune: %s\n' "$(printf '%s' "$out" | tail -n 1)"
        return 0
    else
        rc=$?
    fi
    if printf '%s' "$out" | grep -Eiq 'unknown flag|flag provided but not defined|unrecognized|not supported|invalid.*keep-storage'; then
        printf '[disk] WARNING: docker builder prune does not support --keep-storage=%s; falling back to --filter until=24h\n' \
            "$buildkit_keep_storage" >&2
        if out=$(docker builder prune -f --filter 'until=24h' 2>&1); then
            [[ -n $out ]] && printf '[disk] buildkit-prune(fallback): %s\n' "$(printf '%s' "$out" | tail -n 1)"
            return 0
        fi
        printf '[disk] WARNING: docker builder prune --filter until=24h failed; falling back to docker builder prune -f\n' >&2
        if out=$(docker builder prune -f 2>&1); then
            [[ -n $out ]] && printf '[disk] buildkit-prune(fallback): %s\n' "$(printf '%s' "$out" | tail -n 1)"
            return 0
        fi
        printf '[disk] WARNING: docker builder prune fallback failed: %s\n' "$out" >&2
        return 1
    fi
    printf '[disk] WARNING: docker builder prune failed (exit %d): %s\n' "$rc" "$out" >&2
    return "$rc"
}

# 严格定位当前生产 compose 项目的沙箱引擎项目名，绝不扫描其他独立演示沙箱（如 18089 的 agent-demo）。
resolve_dind_project() {
    local candidate="" vol="" engine_img="" config_digest="" engine_digest=""
    for candidate in "$@"; do
        [[ -n $candidate ]] || continue
        if [[ -f $candidate ]]; then
            vol=$(sed -n 's/^I3_SANDBOX_SOCKET_VOLUME=//p' "$candidate" | head -n 1 || true)
            vol=${vol//$'\r'/}
            if [[ $vol == *_socket ]]; then
                printf '%s\n' "${vol%_socket}"
                return 0
            fi
        elif [[ $candidate != */* ]]; then
            printf '%s\n' "$candidate"
            return 0
        fi
    done
    if [[ -f $root/ci/sandbox-engine-image && -f $root/ci/sandbox/engine.yml ]]; then
        IFS= read -r engine_img < "$root/ci/sandbox-engine-image" || true
        engine_img=${engine_img//$'\r'/}
        if [[ $engine_img =~ (^|@)sha256:[a-f0-9]{64}$ ]]; then
            config_digest=$(sha256sum < "$root/ci/sandbox/engine.yml" 2>/dev/null || true)
            config_digest=${config_digest%% *}
            engine_digest=${engine_img##*sha256:}
            if [[ -n $config_digest && -n $engine_digest ]]; then
                printf 'i3-composer-test-%s-%s\n' "${engine_digest:0:12}" "${config_digest:0:12}"
                return 0
            fi
        fi
    fi
    return 1
}

run_dind_docker() {
    local mode=$1 target=$2
    shift 2
    if [[ $mode == container ]]; then
        docker exec "$target" docker --host unix:///sandbox/docker.sock "$@" </dev/null
    elif [[ $mode == compose ]]; then
        local engine_img=""
        if [[ -f $root/ci/sandbox-engine-image ]]; then
            IFS= read -r engine_img < "$root/ci/sandbox-engine-image" || true
            engine_img=${engine_img//$'\r'/}
        fi
        I3_SANDBOX_ENGINE_IMAGE="$engine_img" docker compose -p "$target" \
            -f "$root/ci/sandbox/engine.yml" exec -T engine \
            docker --host unix:///sandbox/docker.sock "$@" </dev/null
    else
        return 1
    fi
}

# 仅定位精确匹配生产沙箱项目名 $project 的 engine 容器，绝不触碰独立演示环境的 DinD 容器。
detect_dind_engine() {
    local project=${1:-} cid=""
    dind_engine_mode=""
    dind_engine_target=""

    [[ -n $project ]] || return 1

    cid=$(docker ps -q --filter "label=com.docker.compose.project=$project" \
        --filter "label=com.docker.compose.service=engine" 2>/dev/null | head -n 1 || true)
    cid=${cid//$'\r'/}
    if [[ -n $cid ]] && run_dind_docker container "$cid" info --format '{{.ServerVersion}}' >/dev/null 2>&1; then
        dind_engine_mode=container
        dind_engine_target=$cid
        return 0
    fi

    if [[ -f $root/ci/sandbox/engine.yml && -f $root/ci/sandbox-engine-image ]]; then
        if run_dind_docker compose "$project" info --format '{{.ServerVersion}}' >/dev/null 2>&1; then
            dind_engine_mode=compose
            dind_engine_target=$project
            return 0
        fi
    fi
    return 1
}

collect_dind_container_image_ids() {
    local mode=$1 target=$2 cids="" raw="" line=""
    if ! cids=$(run_dind_docker "$mode" "$target" ps -aq 2>/dev/null); then
        return 1
    fi
    [[ -n $cids ]] || return 0
    local cid_arr=()
    while IFS= read -r line; do
        line=${line//$'\r'/}
        [[ -n $line ]] && cid_arr+=("$line")
    done <<< "$cids"
    (( ${#cid_arr[@]} > 0 )) || return 0
    if ! raw=$(run_dind_docker "$mode" "$target" inspect --format '{{.Image}}' "${cid_arr[@]}" 2>/dev/null); then
        return 1
    fi
    while IFS= read -r line; do
        line=${line//$'\r'/}
        [[ -n $line ]] && printf '%s\n' "$line"
    done <<< "$raw"
}

# 宿主机镜像与缓存安全清理：严格保护全部容器引用镜像、current/切换前上一版、最近 keep_releases 版、工具链 ID 与第三方镜像。
prune_host_images() {
    local phase=$1 cur_dir=${2:-} cur_ref=${3:-} cur_id=${4:-} prev_dir=${5:-} prev_ref=${6:-} prev_id=${7:-}
    local protected_ids="" protected_refs="" kept_release_ids=""
    local host_c_ids="" images_raw="" dangling_raw="" line="" kind="" val="" resolved_id=""
    local repo="" tag="" ref="" kept_count=0 removed_count=0 removed_tags="" dangling_removed=0
    local had_err=0

    if ! host_c_ids=$(collect_host_container_image_ids); then
        printf '[disk] WARNING: %s-host failed to inspect host containers; skipping image removal to protect active services\n' \
            "$phase" >&2
        had_err=1
    else
        while IFS= read -r line; do
            [[ -n $line ]] && protected_ids=$(append_unique_line "$protected_ids" "$line")
        done <<< "$host_c_ids"

        # 保护 current 软链（及可选 previous 指针）与切换前在锁内记录的上一版发布镜像。
        local ptr=""
        for ptr in "$root/current" "$root/previous"; do
            while IFS='|' read -r kind val; do
                case "$kind" in
                    ID)
                        protected_ids=$(append_unique_line "$protected_ids" "$val")
                        ;;
                    REF)
                        protected_refs=$(append_unique_line "$protected_refs" "$val")
                        resolved_id=$(resolve_host_image_id "$val")
                        [[ -n $resolved_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
                        ;;
                    DIR)
                        while IFS= read -r line; do
                            [[ -n $line ]] || continue
                            if [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
                                protected_ids=$(append_unique_line "$protected_ids" "$line")
                            else
                                protected_refs=$(append_unique_line "$protected_refs" "$line")
                                resolved_id=$(resolve_host_image_id "$line")
                                [[ -n $resolved_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
                            fi
                        done < <(read_all_sandbox_images_from_dir "$val")
                        ;;
                esac
            done < <(read_pointer_refs_and_dirs "$ptr")
        done

        [[ -n $cur_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$cur_id")
        [[ -n $prev_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$prev_id")
        for ref in "$cur_ref" "$prev_ref"; do
            [[ -n $ref ]] || continue
            protected_refs=$(append_unique_line "$protected_refs" "$ref")
            resolved_id=$(resolve_host_image_id "$ref")
            [[ -n $resolved_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
        done
        for ptr in "$cur_dir" "$prev_dir"; do
            [[ -n $ptr ]] || continue
            while IFS= read -r line; do
                [[ -n $line ]] || continue
                if [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
                    protected_ids=$(append_unique_line "$protected_ids" "$line")
                else
                    protected_refs=$(append_unique_line "$protected_refs" "$line")
                    resolved_id=$(resolve_host_image_id "$line")
                    [[ -n $resolved_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
                fi
            done < <(read_all_sandbox_images_from_dir "$ptr")
        done

        while IFS= read -r val; do
            [[ -n $val ]] || continue
            if [[ $val =~ ^sha256:[a-f0-9]{64}$ ]]; then
                protected_ids=$(append_unique_line "$protected_ids" "$val")
            else
                protected_refs=$(append_unique_line "$protected_refs" "$val")
                resolved_id=$(resolve_host_image_id "$val")
                [[ -n $resolved_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
            fi
        done < <(collect_runtime_test_image_refs)

        if ! images_raw=$(docker images --no-trunc --format '{{.Repository}}|{{.Tag}}|{{.ID}}' 2>/dev/null); then
            printf '[disk] WARNING: %s-host failed to list docker images; skipping image removal\n' "$phase" >&2
            had_err=1
        else
            # 第一遍：将所有非 i3-composer / i3-composer-go-test 的第三方/基础镜像 ID 加入保护集。
            while IFS='|' read -r repo tag resolved_id; do
                repo=${repo//$'\r'/}
                tag=${tag//$'\r'/}
                resolved_id=${resolved_id//$'\r'/}
                [[ -n $repo && -n $resolved_id ]] || continue
                if [[ $repo != i3-composer && $repo != i3-composer-go-test && $repo != '<none>' ]]; then
                    protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
                fi
            done <<< "$images_raw"

            # 第二遍：按创建时间（docker images 默认新到旧）保留最近 keep_releases 个 i3-composer 正式发行镜像。
            while IFS='|' read -r repo tag resolved_id; do
                repo=${repo//$'\r'/}
                tag=${tag//$'\r'/}
                resolved_id=${resolved_id//$'\r'/}
                [[ $repo == i3-composer && -n $tag && $tag != '<none>' && $tag != ci-* && -n $resolved_id ]] || continue
                if ! id_in_set "$resolved_id" "$kept_release_ids"; then
                    if (( kept_count < keep_releases )); then
                        kept_release_ids=$(append_unique_line "$kept_release_ids" "$resolved_id")
                        protected_ids=$(append_unique_line "$protected_ids" "$resolved_id")
                        protected_refs=$(append_unique_line "$protected_refs" "$repo:$tag")
                        kept_count=$((kept_count + 1))
                        if [[ $tag =~ ^[0-9a-f]{12}$ && -d $root/releases ]]; then
                            local match_dir="" sb_val="" sb_id=""
                            for match_dir in "$root/releases/${tag}"*; do
                                [[ -d $match_dir ]] || continue
                                while IFS= read -r sb_val; do
                                    [[ -n $sb_val ]] || continue
                                    if [[ $sb_val =~ ^sha256:[a-f0-9]{64}$ ]]; then
                                        protected_ids=$(append_unique_line "$protected_ids" "$sb_val")
                                    else
                                        protected_refs=$(append_unique_line "$protected_refs" "$sb_val")
                                        sb_id=$(resolve_host_image_id "$sb_val")
                                        [[ -n $sb_id ]] && protected_ids=$(append_unique_line "$protected_ids" "$sb_id")
                                    fi
                                done < <(read_all_sandbox_images_from_dir "$match_dir")
                            done
                        fi
                    fi
                fi
            done <<< "$images_raw"

            # 第三遍：仅删除不在保护集内的旧 i3-composer:* 与 i3-composer-go-test:* 镜像；--verify 模式绝不删生产 i3-composer:*。
            while IFS='|' read -r repo tag resolved_id; do
                repo=${repo//$'\r'/}
                tag=${tag//$'\r'/}
                resolved_id=${resolved_id//$'\r'/}
                [[ ( $repo == i3-composer || $repo == i3-composer-go-test ) && -n $tag && $tag != '<none>' && -n $resolved_id ]] || continue
                if [[ $phase == preflight ]] && $verify && [[ $repo == i3-composer ]]; then
                    continue
                fi
                ref="$repo:$tag"
                if id_in_set "$resolved_id" "$protected_ids" || id_in_set "$ref" "$protected_refs"; then
                    continue
                fi
                if docker image rm "$ref" </dev/null >/dev/null 2>&1; then
                    removed_count=$((removed_count + 1))
                    removed_tags="${removed_tags:+$removed_tags,}$ref"
                else
                    printf '[disk] WARNING: %s-host failed to remove image %s\n' "$phase" "$ref" >&2
                    had_err=1
                fi
            done <<< "$images_raw"

            # 逐个核对悬空无标签镜像：仅删除完整 Image ID 不在受保护集合中的悬空镜像，防止误删无 tag 工具链 ID。
            if dangling_raw=$(docker images --no-trunc --filter dangling=true --format '{{.ID}}' </dev/null 2>/dev/null); then
                local seen_dangling="" d_id=""
                while IFS= read -r d_id; do
                    d_id=${d_id//$'\r'/}
                    [[ -n $d_id ]] || continue
                    if id_in_set "$d_id" "$seen_dangling" || id_in_set "$d_id" "$protected_ids"; then
                        continue
                    fi
                    seen_dangling=$(append_unique_line "$seen_dangling" "$d_id")
                    if docker image rm "$d_id" </dev/null >/dev/null 2>&1; then
                        dangling_removed=$((dangling_removed + 1))
                    else
                        printf '[disk] WARNING: %s-host failed to remove dangling image %s\n' "$phase" "$d_id" >&2
                        had_err=1
                    fi
                done <<< "$dangling_raw"
            else
                printf '[disk] WARNING: %s-host failed to list dangling images\n' "$phase" >&2
                had_err=1
            fi

            printf '[disk] %s-host protected_ids=%s removed=%d dangling_removed=%d tags=%s\n' \
                "$phase" "$(count_lines "$protected_ids")" "$removed_count" "$dangling_removed" "${removed_tags:-none}"
        fi
    fi

    if ! prune_buildkit_cache; then
        had_err=1
    fi
    return "$had_err"
}

# DinD 沙箱引擎内部安全清理：
# 1. 仅操作当前生产 compose 项目对应的沙箱引擎，严禁触碰独立演示沙箱（如 18089）。
# 2. 显式保护 current 与切换前上一版 sandbox.env 中的全部 *_IMAGE（含无 tag 的 sha256 工具链 ID）。
# 3. 严禁盲目执行全局 docker image prune -f；仅精准删除不在受保护 ID 集合内的旧 i3-composer:* 历史镜像。
prune_dind_images() {
    local phase=$1 cur_dir=${2:-} cur_id=${3:-} prev_dir=${4:-} prev_id=${5:-} cur_test_img=${6:-} extra_proj=${7:-}
    local project="" dind_c_ids="" dind_protected_ids="" dind_images_raw=""
    local line="" kind="" val="" resolved_id="" repo="" tag="" ref=""
    local kept_ids="" kept_count=0 removed_count=0 removed_tags="" had_err=0

    project=$(resolve_dind_project \
        "${cur_dir:+$cur_dir/sandbox.env}" \
        "$root/current/sandbox.env" \
        "${prev_dir:+$prev_dir/sandbox.env}" \
        "$root/previous/sandbox.env" \
        "$extra_proj" || true)

    if ! detect_dind_engine "$project"; then
        printf '[disk] %s-dind sandbox engine (project=%s) not reachable; skipping DinD prune\n' \
            "$phase" "${project:-unknown}"
        return 0
    fi

    if ! dind_c_ids=$(collect_dind_container_image_ids "$dind_engine_mode" "$dind_engine_target"); then
        printf '[disk] WARNING: %s-dind failed to inspect DinD containers; skipping DinD image removal\n' "$phase" >&2
        return 1
    fi
    while IFS= read -r line; do
        [[ -n $line ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$line")
    done <<< "$dind_c_ids"

    [[ -n $cur_test_img ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$cur_test_img")
    [[ -n $cur_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$cur_id")
    [[ -n $prev_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$prev_id")

    local ptr="" sha_ref="" dind_ref=""
    for ptr in "$cur_dir" "$prev_dir"; do
        [[ -n $ptr ]] || continue
        while IFS= read -r val; do
            [[ -n $val ]] || continue
            if [[ $val =~ ^sha256:[a-f0-9]{64}$ ]]; then
                dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$val")
            else
                resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                    image inspect --format '{{.Id}}' "$val" 2>/dev/null | head -n 1 || true)
                resolved_id=${resolved_id//$'\r'/}
                [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
            fi
        done < <(read_all_sandbox_images_from_dir "$ptr")
        sha_ref=$(basename -- "$ptr")
        if [[ $sha_ref =~ ^[0-9a-f]{40}$ ]]; then
            for dind_ref in "i3-composer:ci-$sha_ref" "i3-composer:${sha_ref:0:12}"; do
                resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                    image inspect --format '{{.Id}}' "$dind_ref" 2>/dev/null | head -n 1 || true)
                resolved_id=${resolved_id//$'\r'/}
                [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
            done
        fi
    done

    for ptr in "$root/current" "$root/previous"; do
        while IFS='|' read -r kind val; do
            case "$kind" in
                ID)
                    dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$val")
                    ;;
                DIR)
                    while IFS= read -r line; do
                        [[ -n $line ]] || continue
                        if [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
                            dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$line")
                        else
                            resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                                image inspect --format '{{.Id}}' "$line" 2>/dev/null | head -n 1 || true)
                            resolved_id=${resolved_id//$'\r'/}
                            [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
                        fi
                    done < <(read_all_sandbox_images_from_dir "$val")
                    ;;
                SHA)
                    sha_ref=$val
                    for dind_ref in "i3-composer:ci-$sha_ref" "i3-composer:${sha_ref:0:12}"; do
                        resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                            image inspect --format '{{.Id}}' "$dind_ref" 2>/dev/null | head -n 1 || true)
                        resolved_id=${resolved_id//$'\r'/}
                        [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
                    done
                    ;;
                REF)
                    resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                        image inspect --format '{{.Id}}' "$val" 2>/dev/null | head -n 1 || true)
                    resolved_id=${resolved_id//$'\r'/}
                    [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
                    ;;
            esac
        done < <(read_pointer_refs_and_dirs "$ptr")
    done

    # 严格保护运行时环境变量或 runtime.env 中的测试沙箱镜像。
    while IFS= read -r val; do
        [[ -n $val ]] || continue
        if [[ $val =~ ^sha256:[a-f0-9]{64}$ ]]; then
            dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$val")
        else
            resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                image inspect --format '{{.Id}}' "$val" 2>/dev/null | head -n 1 || true)
            resolved_id=${resolved_id//$'\r'/}
            [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
        fi
    done < <(collect_runtime_test_image_refs)

    # 保护宿主机保留窗口内最近 keep_releases 个发行目录对应的 sandbox.env 工具链镜像 ID（解决无 previous 软链时的预检与回滚窗口保护）。
    if [[ -d $root/releases ]]; then
        local host_releases="" r_repo="" r_tag="" r_id="" r_kept=0 r_seen="" match_dir=""
        host_releases=$(docker images --no-trunc --format '{{.Repository}}|{{.Tag}}|{{.ID}}' 2>/dev/null || true)
        while IFS='|' read -r r_repo r_tag r_id; do
            r_repo=${r_repo//$'\r'/}
            r_tag=${r_tag//$'\r'/}
            r_id=${r_id//$'\r'/}
            [[ $r_repo == i3-composer && $r_tag =~ ^[0-9a-f]{12}$ && -n $r_id ]] || continue
            if ! id_in_set "$r_id" "$r_seen" && (( r_kept < keep_releases )); then
                r_seen=$(append_unique_line "$r_seen" "$r_id")
                r_kept=$((r_kept + 1))
                for match_dir in "$root/releases/${r_tag}"*; do
                    [[ -d $match_dir ]] || continue
                    while IFS= read -r val; do
                        [[ -n $val ]] || continue
                        if [[ $val =~ ^sha256:[a-f0-9]{64}$ ]]; then
                            dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$val")
                        else
                            resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                                image inspect --format '{{.Id}}' "$val" 2>/dev/null | head -n 1 || true)
                            resolved_id=${resolved_id//$'\r'/}
                            [[ -n $resolved_id ]] && dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
                        fi
                    done < <(read_all_sandbox_images_from_dir "$match_dir")
                done
            fi
        done <<< "$host_releases"
    fi

    if ! dind_images_raw=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
        images --no-trunc --format '{{.Repository}}|{{.Tag}}|{{.ID}}' 2>/dev/null); then
        printf '[disk] WARNING: %s-dind failed to list DinD images; skipping DinD prune\n' "$phase" >&2
        return 1
    fi

    # 第一遍：保护所有非 i3-composer 仓库的镜像 ID（如 golang/node/alpine/测试沙箱基础镜像）。
    while IFS='|' read -r repo tag resolved_id; do
        repo=${repo//$'\r'/}
        tag=${tag//$'\r'/}
        resolved_id=${resolved_id//$'\r'/}
        [[ -n $repo && -n $resolved_id ]] || continue
        if [[ $repo != i3-composer && $repo != '<none>' ]]; then
            dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
        fi
    done <<< "$dind_images_raw"

    # 预检阶段在尚未发生切换且无 previous 软链时，额外保护 DinD 内最新的 keep_releases 个 i3-composer 镜像。
    if [[ $phase == preflight && -z $prev_dir ]]; then
        while IFS='|' read -r repo tag resolved_id; do
            repo=${repo//$'\r'/}
            tag=${tag//$'\r'/}
            resolved_id=${resolved_id//$'\r'/}
            [[ $repo == i3-composer && -n $tag && $tag != '<none>' && -n $resolved_id ]] || continue
            if ! id_in_set "$resolved_id" "$kept_ids" && (( kept_count < keep_releases )); then
                kept_ids=$(append_unique_line "$kept_ids" "$resolved_id")
                dind_protected_ids=$(append_unique_line "$dind_protected_ids" "$resolved_id")
                kept_count=$((kept_count + 1))
            fi
        done <<< "$dind_images_raw"
    fi

    # 第二遍：精准枚举，仅删除仓库名为 i3-composer 且完整 Image ID 不在受保护集合中的历史镜像。
    # 严禁在 DinD 中执行全局 docker image prune -f，避免误删无 tag 的工具链 sha256 镜像。
    while IFS='|' read -r repo tag resolved_id; do
        repo=${repo//$'\r'/}
        tag=${tag//$'\r'/}
        resolved_id=${resolved_id//$'\r'/}
        [[ $repo == i3-composer && -n $tag && $tag != '<none>' && -n $resolved_id ]] || continue
        if id_in_set "$resolved_id" "$dind_protected_ids"; then
            continue
        fi
        ref="$repo:$tag"
        if run_dind_docker "$dind_engine_mode" "$dind_engine_target" image rm "$ref" >/dev/null 2>&1; then
            removed_count=$((removed_count + 1))
            removed_tags="${removed_tags:+$removed_tags,}$ref"
        else
            printf '[disk] WARNING: %s-dind failed to remove DinD image %s\n' "$phase" "$ref" >&2
            had_err=1
        fi
    done <<< "$dind_images_raw"

    printf '[disk] %s-dind project=%s engine=%s protected_ids=%s removed=%d tags=%s\n' \
        "$phase" "$project" "$dind_engine_target" "$(count_lines "$dind_protected_ids")" "$removed_count" "${removed_tags:-none}"
    return "$had_err"
}

preflight_disk_check() {
    local target="" avail_kb="" avail_gb="" min_free_kb=0
    target=$(detect_disk_target)
    log_disk_snapshot "preflight-before" "$target"

    if (( min_free_gb == 0 )); then
        printf '[disk] I3_CI_MIN_FREE_GB=0; skipping disk threshold check and preflight prune\n'
        return 0
    fi

    if ! avail_kb=$(disk_avail_kb "$target"); then
        printf '[disk] WARNING: Failed to read available disk space for %s; falling back to /\n' "$target" >&2
        target=/
        avail_kb=$(disk_avail_kb "$target")
    fi
    min_free_kb=$((min_free_gb * 1024 * 1024))
    avail_gb=$(kb_to_gb "$avail_kb")

    if (( avail_kb >= min_free_kb )); then
        printf '[disk] Preflight disk check passed on %s (%sGiB >= %sGiB)\n' "$target" "$avail_gb" "$min_free_gb"
        return 0
    fi

    printf '[disk] WARNING: Available disk space on %s (%sGiB) is below I3_CI_MIN_FREE_GB=%sGiB; running safe preflight prune...\n' \
        "$target" "$avail_gb" "$min_free_gb" >&2
    prune_host_images "preflight" || true
    # --verify 模式绝不触碰生产历史镜像（包括 DinD 生产沙箱镜像）。
    if ! $verify; then
        prune_dind_images "preflight" || true
    fi

    log_disk_snapshot "preflight-after" "$target"
    avail_kb=$(disk_avail_kb "$target")
    avail_gb=$(kb_to_gb "$avail_kb")
    if (( avail_kb < min_free_kb )); then
        printf '[disk] ERROR: Available disk space on %s (%sGiB) is still below I3_CI_MIN_FREE_GB=%sGiB after safe preflight prune; failing fast before build\n' \
            "$target" "$avail_gb" "$min_free_gb" >&2
        printf '[disk] --- df -h ---\n' >&2
        df -h "$target" >&2 2>&1 || df -h >&2 2>&1 || true
        printf '[disk] --- docker system df ---\n' >&2
        docker system df >&2 2>&1 || true
        return 1
    fi

    printf '[disk] Disk space recovered on %s (%sGiB >= %sGiB); continuing build\n' "$target" "$avail_gb" "$min_free_gb"
    return 0
}

cleanup_go_test_image() {
    local test_id="" host_c_ids=""
    test_id=$(resolve_host_image_id "$go_test_image")
    [[ -n $test_id ]] || return 0
    if ! host_c_ids=$(collect_host_container_image_ids); then
        return 0
    fi
    if ! id_in_set "$test_id" "$host_c_ids"; then
        if docker image rm "$go_test_image" >/dev/null 2>&1; then
            printf '[disk] cleanup removed temp test image: %s\n' "$go_test_image"
        fi
    fi
}

cleanup_unpromoted_dind_candidate() {
    local cand_ref=${1:-} cand_proj=${2:-}
    [[ -n $cand_ref ]] || return 0
    local project="" dind_c_ids="" dind_prot="" cand_id="" line="" kind="" val="" ptr=""
    local sha_ref="" dind_ref="" dind_images_raw="" repo="" tag="" resolved_id=""
    project=$(resolve_dind_project \
        "$cand_proj" \
        "$root/current/sandbox.env" \
        "${previous:+$previous/sandbox.env}" \
        "$root/previous/sandbox.env" || true)
    detect_dind_engine "$project" || return 0

    cand_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
        image inspect --format '{{.Id}}' "$cand_ref" 2>/dev/null | head -n 1 || true)
    cand_id=${cand_id//$'\r'/}
    [[ -n $cand_id ]] || return 0

    if ! dind_c_ids=$(collect_dind_container_image_ids "$dind_engine_mode" "$dind_engine_target"); then
        return 0
    fi
    while IFS= read -r line; do
        [[ -n $line ]] && dind_prot=$(append_unique_line "$dind_prot" "$line")
    done <<< "$dind_c_ids"

    [[ -n $previous_image_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$previous_image_id")
    for ptr in "$root/current" "$root/previous"; do
        while IFS='|' read -r kind val; do
            case "$kind" in
                ID) dind_prot=$(append_unique_line "$dind_prot" "$val") ;;
                DIR)
                    while IFS= read -r line; do
                        [[ -n $line ]] || continue
                        if [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
                            dind_prot=$(append_unique_line "$dind_prot" "$line")
                        else
                            resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                                image inspect --format '{{.Id}}' "$line" 2>/dev/null | head -n 1 || true)
                            resolved_id=${resolved_id//$'\r'/}
                            [[ -n $resolved_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
                        fi
                    done < <(read_all_sandbox_images_from_dir "$val")
                    ;;
                SHA)
                    sha_ref=$val
                    for dind_ref in "i3-composer:ci-$sha_ref" "i3-composer:${sha_ref:0:12}"; do
                        resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                            image inspect --format '{{.Id}}' "$dind_ref" 2>/dev/null | head -n 1 || true)
                        resolved_id=${resolved_id//$'\r'/}
                        [[ -n $resolved_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
                    done
                    ;;
                REF)
                    resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                        image inspect --format '{{.Id}}' "$val" 2>/dev/null | head -n 1 || true)
                    resolved_id=${resolved_id//$'\r'/}
                    [[ -n $resolved_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
                    ;;
            esac
        done < <(read_pointer_refs_and_dirs "$ptr")
    done
    if [[ -n $previous ]]; then
        while IFS= read -r line; do
            [[ -n $line ]] || continue
            if [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
                dind_prot=$(append_unique_line "$dind_prot" "$line")
            else
                resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                    image inspect --format '{{.Id}}' "$line" 2>/dev/null | head -n 1 || true)
                resolved_id=${resolved_id//$'\r'/}
                [[ -n $resolved_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
            fi
        done < <(read_all_sandbox_images_from_dir "$previous")
        sha_ref=$(basename -- "$previous")
        if [[ $sha_ref =~ ^[0-9a-f]{40}$ ]]; then
            for dind_ref in "i3-composer:ci-$sha_ref" "i3-composer:${sha_ref:0:12}"; do
                resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                    image inspect --format '{{.Id}}' "$dind_ref" 2>/dev/null | head -n 1 || true)
                resolved_id=${resolved_id//$'\r'/}
                [[ -n $resolved_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
            done
        fi
    fi
    while IFS= read -r val; do
        [[ -n $val ]] || continue
        if [[ $val =~ ^sha256:[a-f0-9]{64}$ ]]; then
            dind_prot=$(append_unique_line "$dind_prot" "$val")
        else
            resolved_id=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
                image inspect --format '{{.Id}}' "$val" 2>/dev/null | head -n 1 || true)
            resolved_id=${resolved_id//$'\r'/}
            [[ -n $resolved_id ]] && dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
        fi
    done < <(collect_runtime_test_image_refs)

    dind_images_raw=$(run_dind_docker "$dind_engine_mode" "$dind_engine_target" \
        images --no-trunc --format '{{.Repository}}|{{.Tag}}|{{.ID}}' 2>/dev/null || true)
    while IFS='|' read -r repo tag resolved_id; do
        repo=${repo//$'\r'/}
        resolved_id=${resolved_id//$'\r'/}
        [[ -n $repo && -n $resolved_id ]] || continue
        if [[ $repo != i3-composer && $repo != '<none>' ]]; then
            dind_prot=$(append_unique_line "$dind_prot" "$resolved_id")
        fi
    done <<< "$dind_images_raw"

    if ! id_in_set "$cand_id" "$dind_prot"; then
        if run_dind_docker "$dind_engine_mode" "$dind_engine_target" image rm "$cand_ref" >/dev/null 2>&1; then
            printf '[disk] cleanup removed unpromoted DinD candidate image: %s\n' "$cand_ref"
        fi
    fi
}

cleanup() {
    # 始终清理本次创建的临时测试镜像（前提是不被任何容器引用）。
    cleanup_go_test_image || true

    if $promoted; then
        # 已晋升为线上 release 时，仅摘除临时构建标签 build_image，保留正式标签 i3-composer:<sha12>。
        if [[ -n $image ]] && [[ -n $(resolve_host_image_id "$image") ]] && [[ -n $(resolve_host_image_id "$build_image") ]]; then
            docker image rm "$build_image" >/dev/null 2>&1 || true
        fi
    else
        # 未晋升（单测失败、健康检查失败回滚、--verify 或同提交跳过）时，仅清理本次创建的候选镜像，且绝不触碰受保护镜像。
        local host_c_ids="" prot_ids="" line="" kind="" val="" resolved_id="" ptr=""
        if host_c_ids=$(collect_host_container_image_ids); then
            while IFS= read -r line; do
                [[ -n $line ]] && prot_ids=$(append_unique_line "$prot_ids" "$line")
            done <<< "$host_c_ids"
            for ptr in "$root/current" "$root/previous"; do
                while IFS='|' read -r kind val; do
                    case "$kind" in
                        ID) prot_ids=$(append_unique_line "$prot_ids" "$val") ;;
                        REF)
                            resolved_id=$(resolve_host_image_id "$val")
                            [[ -n $resolved_id ]] && prot_ids=$(append_unique_line "$prot_ids" "$resolved_id")
                            ;;
                        DIR)
                            while IFS= read -r line; do
                                [[ -n $line ]] || continue
                                if [[ $line =~ ^sha256:[a-f0-9]{64}$ ]]; then
                                    prot_ids=$(append_unique_line "$prot_ids" "$line")
                                else
                                    resolved_id=$(resolve_host_image_id "$line")
                                    [[ -n $resolved_id ]] && prot_ids=$(append_unique_line "$prot_ids" "$resolved_id")
                                fi
                            done < <(read_all_sandbox_images_from_dir "$val")
                            ;;
                    esac
                done < <(read_pointer_refs_and_dirs "$ptr")
            done
            [[ -n $previous_image_id ]] && prot_ids=$(append_unique_line "$prot_ids" "$previous_image_id")
            if [[ -n $previous_image ]]; then
                resolved_id=$(resolve_host_image_id "$previous_image")
                [[ -n $resolved_id ]] && prot_ids=$(append_unique_line "$prot_ids" "$resolved_id")
            fi

            if [[ -n $tagged_release_image ]]; then
                resolved_id=$(resolve_host_image_id "$tagged_release_image")
                if [[ -n $resolved_id ]] && ! id_in_set "$resolved_id" "$prot_ids"; then
                    if docker image rm "$tagged_release_image" >/dev/null 2>&1; then
                        printf '[disk] cleanup removed unpromoted host release tag: %s\n' "$tagged_release_image"
                    fi
                fi
            fi

            resolved_id=$(resolve_host_image_id "$build_image")
            if [[ -n $resolved_id ]] && ! id_in_set "$resolved_id" "$prot_ids"; then
                if docker image rm "$build_image" >/dev/null 2>&1; then
                    printf '[disk] cleanup removed unpromoted host candidate image: %s\n' "$build_image"
                fi
            fi
        fi

        if [[ -n $dind_loaded_tag ]]; then
            cleanup_unpromoted_dind_candidate "$dind_loaded_tag" "$dind_loaded_project" || true
        fi
    fi

    [[ -n $stage ]] && rm -rf -- "$stage" || true
    rm -f -- "$link" || true
}
trap 'cleanup </dev/null' EXIT

post_release_prune() {
    local cur_dir=$1 cur_ref=$2 cur_id=$3 prev_dir=$4 prev_ref=$5 prev_id=$6 cur_test_img=$7
    local target="" had_err=0
    if [[ $auto_prune == 0 ]]; then
        printf '[disk] I3_CI_AUTO_PRUNE=0; skipping post-release rolling prune\n'
        return 0
    fi

    target=$(detect_disk_target)
    log_disk_snapshot "post-release-before" "$target"

    # 先清理本次临时测试镜像并摘除临时构建标签（保留正式标签），使清理前后空间统计更准确。
    cleanup_go_test_image || true
    if [[ -n $cur_ref ]] && [[ -n $(resolve_host_image_id "$cur_ref") ]] && [[ -n $(resolve_host_image_id "$build_image") ]]; then
        docker image rm "$build_image" >/dev/null 2>&1 || true
    fi

    if ! prune_host_images "post-release" "$cur_dir" "$cur_ref" "$cur_id" "$prev_dir" "$prev_ref" "$prev_id"; then
        had_err=1
    fi
    if ! prune_dind_images "post-release" "$cur_dir" "$cur_id" "$prev_dir" "$prev_id" "$cur_test_img" "$dind_loaded_project"; then
        had_err=1
    fi

    log_disk_snapshot "post-release-after" "$target"
    if (( had_err != 0 )); then
        printf '[disk] WARNING: Post-release rolling prune completed with non-fatal warnings; release %s remains healthy\n' \
            "$sha" >&2
    fi
    return 0
}

# 构建前磁盘水位预检：隔离 stdin 避免子命令吞噬后续 git archive 二进制 tar 流；空间不足时先安全预清理，仍不足则 Fail-Fast。
preflight_disk_check </dev/null

stage=$(mktemp -d "$root/releases/.ci.XXXXXXXX")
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
# 单测结束后立即释放临时测试镜像，减少后续向 DinD 导入镜像时的磁盘峰值。
cleanup_go_test_image || true

if $verify; then
    printf 'Pre-merge verification passed for %s\n' "$sha"
    exit 0
fi

# 宿主机线上仅存在 current 软链（无 previous 软链）：必须在锁内、切换 current 前锁定上一版发布目录、标签与完整镜像 ID。
previous=$(readlink -f -- "$root/current")
previous_sha=$(basename -- "$previous")
[[ $previous_sha =~ ^[0-9a-f]{40}$ && $previous == "$root/releases/$previous_sha" ]]
release="$root/releases/$sha"
image="i3-composer:${sha:0:12}"
previous_image="i3-composer:${previous_sha:0:12}"
previous_image_id=$(resolve_host_image_id "$previous_image")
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
# 在向 DinD 导入候选镜像前记录标签，保证导入中途或后续健康门禁失败时能自动回收。
dind_loaded_tag="$build_image"
env -u I3_SANDBOX_PROJECT bash "$root/ci/sandbox/prepare.sh" "$build_image" > "$stage/sandbox.env"
dind_loaded_project=$(resolve_dind_project "$stage/sandbox.env" || true)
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
tagged_release_image="$image"
image_id=$(resolve_host_image_id "$image")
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
    promoted=true
    printf 'Release %s deployed and healthy\n' "$sha"
    post_release_prune "$release" "$image" "$image_id" "$previous" "$previous_image" "$previous_image_id" "$test_image" || \
        printf '[disk] WARNING: Post-release rolling prune failed; release %s remains healthy\n' "$sha" >&2
else
    printf 'Release failed health validation; restoring release %s\n' "$previous_sha" >&2
    compose "$previous" "$previous_image" up -d --no-build --wait --wait-timeout 120
    healthy
    exit 1
fi
