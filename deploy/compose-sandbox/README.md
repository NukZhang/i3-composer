# Composer 自动测试沙箱发布

适用于应用服务器现有的 `i3-composer` Compose 项目。Composer 通过 `BACKLOG_TEST_DOCKER_SOCKET` 运行 Go 和 TypeScript 自动测试，独立引擎使用自己的数据卷和 cgroup 路径。应用容器以 UID/GID `65532:65532` 访问 socket。预览引擎仍由 `BACKLOG_RUN_DOCKER_SOCKET` 配置。应用继续使用当前 Redis 和制品卷。

## Runner 和构建条件

GitLab 项目使用外置配置 `.gitlab-ci.yml@i3-group/i3-composer:gitlab-deploy-config`。其中 `build-test-deploy` 只接收受保护 `main` 的 push/API，使用 `i3-composer-target` Runner 和同名 `resource_group`。任务核对 `HEAD`、`CI_COMMIT_SHA` 与远端 `main` 后，把一行完整 SHA 和 `git archive --format=tar HEAD` 传给 `sudo -n /usr/local/sbin/i3-composer-ci-release`。安装更新后沿用这个入口、sudo 权限和输入格式。

入口把同一归档中的根 `docker-compose.local-build.yml` 叠加到只含构建服务的 Compose 模型，显式固定项目目录和构建上下文。`app` 和 `go-test` 都用归档根的 `Dockerfile`。`go-test` 使用本次新建镜像，在无外网、无宿主机挂载的容器内检查 Git、`git-http-backend` 和 Python，再执行 `go test -count=1 ./...` 和 `go vet ./...`。

目标机使用 Docker Compose v5.8.0 和 BuildKit。固定入口默认把 `alpine:3.22` 和带原摘要的 `node:24.22.3-alpine` 解析到 `mirror.ccs.tencentyun.com/library/`，并沿用 Dockerfile 的 APK、Go 下载源。镜像前缀直接传给构建，现有 Docker daemon 和 `runtime.env` 无需改动。管理员从可直接访问 Docker Hub 的机器复核时可显式传入空的 `I3_COMPOSER_BASE_PREFIX`。工作区的普通 Compose 构建默认继续使用 Docker Hub。构建阶段还需访问项目的 Go、npm 和 Maven 依赖源。应用构建读取 `runtime.env` 中已有的公开 `VITE_DOCMOST_URL`。

`--verify` 使用带 `-verify` 的独立 Compose 项目与镜像标签，只构建镜像、运行 Go 检查并清理本次创建的临时目录和标签，不会清理生产历史镜像。正式发布使用现有 `i3-composer` 项目，加载宿主机的 `compose.yml`、`provision.yml` 和 `app-channel.conf`。保留 `i3-composer_redis-data`、`i3-composer_artifacts` 和服务端口 8080。

## 磁盘水位预检与自动滚动回收

`ci-release.sh` 在构建前与正式发布成功后自动执行磁盘治理，避免连续构建写满宿主机磁盘：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `I3_CI_MIN_FREE_GB` | `10` | 构建前检查 Docker `DockerRootDir`（失败回退 `/`）可用空间下限（GiB，采用 POSIX `df -Pk` 计算）。低于阈值时先执行安全预清理，仍不足则打印 `df -h` 与 `docker system df` 并 Fail-Fast 退出；设为 `0` 时跳过阈值拦截但仍输出空间快照。 |
| `I3_CI_AUTO_PRUNE` | `1` | 正式发布健康门禁全部通过且 `current` 指针更新后，自动执行宿主机 + 生产 DinD 沙箱双端安全滚动回收；设为 `0` 可显式关闭发布后滚动清理。 |
| `I3_CI_KEEP_RELEASES` | `2` | 至少保留的近期 `i3-composer:*` 正式发行版本数（代码强制下限不少于 `2`，确保 `current` 与切换前上一版回滚镜像始终保留）。 |
| `I3_CI_BUILDKIT_KEEP_STORAGE` | `4GB` | `docker builder prune -f --keep-storage` 的 BuildKit 缓存保留上限；旧版 Docker 不支持 `--keep-storage` 时自动降级为 `--filter until=24h`（再降级为 `docker builder prune -f`）。 |

安全保护红线：
- **不依赖 `previous` 软链**：宿主机线上仅维护 `current` 软链时，入口在 `.ci-deploy.lock` 锁内、切换 `current` 之前记录上一版发布目录、标签与完整 Image ID 并纳入保护集。
- **临时与失败镜像自动回收**：单测结束后立即回收本次 `i3-composer-go-test:ci-*`（未被容器引用时）；单测失败、健康门禁失败回滚或 `--verify` 模式退出时自动回收本次未晋升的候选镜像（含已导入生产 DinD 的临时标签），且逐一核对 Image ID 不在受保护集合内。
- **宿主机与 DinD 双端保护**：保护宿主机全部容器（含运行中与已停止的 `8080` 生产、`18089`/`18090` 隔离演示、Redis、Dapr、沙箱引擎）引用的完整 `.Image` ID、`current` 与切换前上一版镜像、最近 `I3_CI_KEEP_RELEASES` 版、所有第三方/基础镜像以及 `sandbox.env` 中全部 `*_IMAGE`（含无 tag 的工具链 `sha256:...` ID）。DinD 清理仅精准连接当前生产 Compose 项目的沙箱引擎（绝不触碰 `18089` 等独立演示 DinD），且绝不在 DinD 内执行全局 `docker image prune -f`。
- **严禁触碰数据卷与非致命隔离**：全程禁止任何 `docker volume prune` 或删除数据卷操作；正式发布健康通过后的回收步骤若出现非预期报错，仅打印告警日志，绝不导致发布失败或触发误回滚。

## 安装已审核的固定入口

1. 管理员审阅包含修复的完整提交 SHA。下面的准备步骤在可信工作区执行。通过管理员通道将目录内四个文件和校验清单传到目标机的 root 私有目录，并用独立可信渠道记录清单的 SHA-256。

   ```bash
   reviewed_sha='<已审核的完整提交 SHA>'
   bundle=$(mktemp -d)
   for file in ci-release.sh prepare.sh engine.yml app.yml; do
       git show "$reviewed_sha:deploy/compose-sandbox/$file" > "$bundle/$file"
   done
   (cd "$bundle" && shasum -a 256 ci-release.sh prepare.sh engine.yml app.yml > SHA256SUMS)
   shasum -a 256 "$bundle/SHA256SUMS"
   ```

2. 等目标 Runner 的发布任务结束，由管理员在目标机 root shell 更新。将 `bundle` 指为收到的 root 私有目录，先用独立记录核对清单摘要。`/srv/i3-composer/ci/sandbox-engine-image` 应继续记录已核验、已导入的原生架构 `docker:dind` 镜像 ID 或仓库摘要。

   ```bash
   set -euo pipefail
   umask 077
   root=/srv/i3-composer
   entry=/usr/local/sbin/i3-composer-ci-release
   bundle=/root/i3-composer-reviewed-bundle
   expected_manifest_sha='<从独立渠道记录的清单 SHA-256>'
   [[ $(sha256sum < "$bundle/SHA256SUMS" | cut -d' ' -f1) = "$expected_manifest_sha" ]]
   (cd "$bundle" && sha256sum -c SHA256SUMS)
   bash -n "$bundle/ci-release.sh"
   bash -n "$bundle/prepare.sh"
   exec 9>"$root/.ci-deploy.lock"
   flock -w 900 9
   backup=$(mktemp -d "$root/ci/entry-backup.XXXXXXXX")
   cp -a -- "$entry" "$backup/ci-release.sh"
   if [[ -d $root/ci/sandbox ]]; then cp -a -- "$root/ci/sandbox" "$backup/sandbox"; fi
   install -d -m 0755 -o root -g root "$root/ci/sandbox"
   install -m 0644 -o root -g root "$bundle"/{prepare.sh,engine.yml,app.yml} "$root/ci/sandbox/"
   install -m 0755 -o root -g root "$bundle/ci-release.sh" "$entry.new"
   mv -Tf -- "$entry.new" "$entry"
   flock -u 9
   printf '入口备份目录 %s\n' "$backup"
   ```

   Runner 继续调用安装在 `/usr/local/sbin` 的文件。管理员安装的 `prepare.sh`、`engine.yml` 和 `app.yml` 位于 `/srv/i3-composer/ci/sandbox`，均由 root 持有。归档提交中的安装脚本不参与宿主机执行。来包 SHA 仅核对 Git tar 头，发布授权来自受保护的 Runner，人工验证只接收已审阅的提交及对应归档。

3. 从可信工作区向目标机管理员提交候选归档，先运行下面的验证模式。`release_host` 是已有管理员 SSH 通道。验证前记录 `readlink -f /srv/i3-composer/current`。验证成功后核对指针仍指向原发布、现有应用健康、Redis 与制品卷仍在，再由负责人合并，观察 protected main 任务的构建和发布日志。

   ```bash
   { printf '%s\n' "$reviewed_sha"; git archive --format=tar "$reviewed_sha"; } |
       ssh -T "$release_host" 'sudo -n /usr/local/sbin/i3-composer-ci-release --verify'
   ```

## 切换和回滚

正常切换由 GitLab 执行。需要人工重跑时，先确认检出的 `origin/main` 仍是合并后的目标提交，再向同一固定入口传入归档。

```bash
sha=$(git rev-parse origin/main)
{ printf '%s\n' "$sha"; git archive --format=tar "$sha"; } |
    ssh -T "$release_host" 'sudo -n /usr/local/sbin/i3-composer-ci-release'
```

发布脚本先用 `prepare.sh` 把应用镜像导入专用引擎，在非 root、断网和资源受限的容器中核验 Go、Node 与 TypeScript。随后在本次发布目录的 `sandbox.env` 记录测试镜像 ID 和 socket 卷。两种测试通过同一份固定镜像取得各自工具链。引擎镜像或 Compose 配置改变时会创建新的引擎项目，旧发布继续使用原引擎。

切换通过 `up --wait`、首页及 `/api/health` 核对。健康检查失败时，入口用 `current` 指向的上一版目录和镜像恢复应用。有 `sandbox.env` 的版本同时恢复对应的沙箱镜像和 socket 配置，旧目录用管理员安装的兼容 `app.yml`。保留历史镜像、专用引擎数据卷及应用卷，供回滚使用。

入口本身出错时，等 Runner 任务结束。管理员在同一个 `.ci-deploy.lock` 锁下，把记录的备份安装回固定入口。该操作不改 `current`，也不重建在线容器。旧入口会恢复原有构建行为，需暂缓重跑失败的发布任务。

```bash
root=/srv/i3-composer
entry=/usr/local/sbin/i3-composer-ci-release
backup='<安装时记录的绝对备份目录>'
exec 9>"$root/.ci-deploy.lock"
flock -w 900 9
install -m 0755 -o root -g root "$backup/ci-release.sh" "$entry.rollback"
if [[ -d $backup/sandbox ]]; then
    install -m 0644 -o root -g root "$backup/sandbox"/{prepare.sh,engine.yml,app.yml} "$root/ci/sandbox/"
fi
mv -Tf -- "$entry.rollback" "$entry"
flock -u 9
```

需要把已发布的应用退回上一版时，先暂停目标 Runner 的新部署，确认任务已结束，再由管理员锁定并使用切换前记录的 SHA。上一版镜像和发布目录必须仍在。Redis 与制品卷保留当前数据。

```bash
set -euo pipefail
root=/srv/i3-composer
previous_sha='<切换前记录的完整 SHA>'
[[ $previous_sha =~ ^[0-9a-f]{40}$ ]]
previous="$root/releases/$previous_sha"
exec 9>"$root/.ci-deploy.lock"
flock -w 900 9
files=(-f "$previous/docker-local/compose.yml" -f "$previous/docker-local/provision.yml")
unset I3_SANDBOX_TEST_IMAGE I3_SANDBOX_SOCKET_VOLUME
if [[ -f $previous/sandbox.env ]]; then
    app_config="$previous/docker-local/sandbox-app.yml"
    [[ -f $app_config ]] || app_config="$root/ci/sandbox/app.yml"
    files+=(--env-file "$previous/sandbox.env" -f "$app_config")
fi
I3_APP_IMAGE="i3-composer:${previous_sha:0:12}" docker compose -p i3-composer \
    --project-directory "$previous/docker-local" --env-file "$root/runtime.env" \
    "${files[@]}" up -d --no-build --wait --wait-timeout 120
curl --noproxy '*' -fsS --max-time 5 http://127.0.0.1:8080/api/health |
    python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["ok"] and d["pubsub"]["checked"] and d["pubsub"]["ok"]'
curl --noproxy '*' -fsS --max-time 5 -o /dev/null http://127.0.0.1:8080/
ln -s -- "$previous" "$root/.current-rollback-$$"
mv -Tf -- "$root/.current-rollback-$$" "$root/current"
flock -u 9
```

发布验收应以独立账本复查 Go 和 TypeScript 的真实测试、制品摘要和回滚。将步骤、账本事实和截图写回对应 Issue。
