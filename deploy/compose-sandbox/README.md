# Composer 自动测试沙箱发布

适用于应用服务器现有的 `i3-composer` Compose 项目。Composer 通过 `BACKLOG_TEST_DOCKER_SOCKET` 运行 Go 和 TypeScript 自动测试，独立引擎使用自己的数据卷和 cgroup 路径。应用容器以 UID/GID `65532:65532` 访问 socket。预览引擎仍由 `BACKLOG_RUN_DOCKER_SOCKET` 配置。应用继续使用当前 Redis 和制品卷。

## 准备镜像与验证提交

1. 将审核过的原生架构 `docker:dind` 镜像导入服务器。在 `/srv/i3-composer/ci/sandbox-engine-image` 单行记录完整镜像 ID 或仓库摘要。专用引擎只连接 Unix socket，运行期间通过本地导入取得测试镜像。引擎容器需要宿主机信任并以特权模式运行。
2. 从 Gitee 拉取待验证提交。发布入口从标准输入读取 40 位提交 SHA 和对应的 `git archive`，复用服务器现有的 `/srv/i3-composer/ci` 配置与 `runtime.env`。
3. 使用 `ci-release.sh --verify` 执行发布前构建、Go 单测和静态检查。确认本地浏览器验收、独立评审和当前提交的发布前检查后再合并。

应用镜像默认用仓库根目录的 `Dockerfile` 构建。服务器无法访问基础镜像仓库时，可在可信构建机从待发布提交构建原生 `app` 镜像，加上 `org.opencontainers.image.revision`，并按镜像 ID 导入服务器。调用发布脚本时设置 `I3_RELEASE_APP_IMAGE_ID`，脚本会核对镜像上的提交 SHA。

服务器的默认 Docker 网桥不可用时，可用 `I3_RELEASE_GO_TEST_IMAGE_ID` 指定预装的 Go 测试镜像 ID。镜像应包含项目所需的 Go、Python 与模块缓存。发布脚本在断网容器中只读挂载当前提交的源码，再执行 Go 单测和静态检查。

## 切换和回滚

从合并后的 `main` 取提交，使用下面的输入运行同一提交的 `ci-release.sh`，发布模式省略 `--verify`。

```bash
sha=$(git rev-parse origin/main)
{ printf '%s\n' "$sha"; git archive "$sha"; } |
    ssh "$release_host" '/usr/bin/bash /path/to/reviewed/ci-release.sh'
```

发布脚本先用 `prepare.sh` 把应用镜像导入专用引擎，在非 root、断网和资源受限的容器中核验 Go、Node 与 TypeScript。随后在本次发布目录的 `sandbox.env` 记录测试镜像 ID 和 socket 卷。两种测试通过同一份固定镜像取得各自工具链。引擎镜像或 Compose 配置改变时会创建新的引擎项目，旧发布继续使用原引擎。

切换通过 `up --wait`、首页及 `/api/health` 核对。第一次启用时，上一版目录只有原有 Compose 配置。健康检查失败时，脚本按上一版目录和镜像恢复应用。有 `sandbox.env` 的历史版本同时恢复当时的沙箱镜像和 socket 配置。保留历史镜像、专用引擎数据卷及应用卷，供回滚使用。

发布验收应以独立账本复查 Go 和 TypeScript 的真实测试、制品摘要和回滚。将步骤、账本事实和截图写回对应 Issue。
