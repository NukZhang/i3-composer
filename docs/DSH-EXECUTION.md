# DSH Story 执行

启用 DSH 后，Go PBC 的自动实现从已批准的 Story 规格开始。运行器收到批准的五份设计、可执行场景和选中的源码基线。源码页可以回查批准轮次，制品事实有 DSH 会话或容器执行身份。手工草稿、缺陷补丁和已有 TypeScript 执行方案沿用对应流程。

## 本地 Docker

使用独立的 Compose 项目和 HTTP 端口验收。叠加工作区基础 Compose、仓库的 `docker-compose.local-build.yml`、本地 Dapr 启动配置和 `docker-compose.dsh.yml`。设置以下环境：

| 配置 | 用途 |
| --- | --- |
| `I3_DSH_RUNNER_TOKEN` | 工作台与 Runner 的私有随机令牌，至少 24 字节 |
| `I3_DSH_ARK_KEY_FILE` | 方舟 Agent Plan 密钥文件的绝对路径。仅给中转用户 65532 读取权限，挂载保持只读 |
| `I3_DSH_WORKER_IMAGE` | Debian 工作镜像，默认 `i3-dsh-worker:0.2.2-rc.5` |
| `I3_DSH_DEBIAN_IMAGE` | 工作镜像的 Debian Node 基础镜像，可指定已验收的本地依赖镜像 |

先用同一组 Compose 文件执行 `build dsh-worker`，再启动应用及 Dapr 服务。工作镜像默认在 Debian 安装固定版本的 DSH。运行前用 `/api/health` 检查 `pubsub.ok`，然后在独立账本用页面创建 Go PBC 并批准 Story。

## 执行边界

- Runner 是信任组件。只有 Runner 挂载 Docker socket，限制此服务与其令牌在私有环境内使用。
- DSH 每次运行使用只读根文件系统、非特权用户、临时工作区和私有内部网络。独立转发容器持有密钥，只转发方舟 Agent Plan 的 DeepSeek V4.1 Flash 请求。开发路由关闭深度思考，单轮输出额度为 16384 token。
- DSH 工作进程必须完成并给出读取批准材料的工具证据。退出后批准材料必须一致，输出需通过 Go 分层检查。
- 测试和构建用两个新的断网容器执行。在通过的测试名和构建字节落账前，i3 不给出通过状态。
- 该制品需要独立应用运行环境。此版交付到隔离构建，旧的进程内试用及现有发布路径不启动该制品。
