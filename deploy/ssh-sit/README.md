# 直连 SSH 发布 PBC 到远端 SIT（支持 Go / Spring Boot 3 / Node + 内置存储与 Dapr Sidecar）

该方案让 `i3-composer` 直接通过受限 SSH 通道，将产物仓库中已锁定 `digest` 的真实构建产物推送到 SIT 应用服务器，以独立 Docker 容器完成候选探活、原子切换与原镜像一键回滚。

支持两种部署模式：
- **多应用网关模式（`ROUTING_MODE=path`，推荐）**：产品在 i3 页面新建的每个交付单元自动运行独立容器（`i3-sit-<unit>`）和隔离数据目录，由统一 Nginx 网关监听单个端口（如 `18082`）按 `/app/<unit>/` 自动路由，并在根路径 `/` 提供已部署应用的导航门户；无需为每个新系统开端口，也互不覆盖。
- **单应用模式（`ROUTING_MODE=single`）**：单个容器直接占用固定端口。

与 GitLab CI 自动部署 `i3-composer` 自身（`/srv/i3-composer`）完全隔离，互不冲突。

## 1. 统一多语言 + 内置存储 + Dapr 运行时镜像（`i3-sit-runtime-dapr:local`）

`deploy/ssh-sit/Dockerfile.runtime-dapr` 为 Go、Java 21（Spring Boot 3）和 TypeScript/Node 交付单元提供单容器自闭环运行环境：
- **运行时**：Go 二进制直跑 + `openjdk21-jre-headless` + `nodejs`；
- **内置可秒切存储**（通过环境变量 `I3_DATA_STORE` 选择，默认 `mysql`，数据持久化到挂载卷 `/data`）：
  - `mysql`：内置 MariaDB（MySQL 协议兼容，低内存参数 `innodb_buffer_pool_size=32M`），Dapr 组件 `state.mysql` v1（库 `i3_app`，表 `state`）；
  - `postgres`：内置 PostgreSQL 16，Dapr 组件 `state.postgresql` v2；
  - `redis`：内置 Redis（AOF 持久化），Dapr 组件 `state.redis` v1；
  - `sqlite`：本地文件 `/data/sqlite/state.db`，Dapr 组件 `state.sqlite` v1；
  - `none`：关闭内置存储与 Dapr（同时支持 `I3_DATA_EXTERNAL_DSN` 直切外部库）；
- **内置 Dapr Sidecar（`daprd` v1.19.0）**：单机模式运行，暴露 `http://127.0.0.1:3500/v1.0/state/statestore`，收到 `SIGTERM` 时按「业务进程 → `daprd` → 内置存储」顺序优雅落盘退出。

### 在 SIT 目标机本地构建或一键同步

方式 A — 在管理员构建机交叉构建 `linux/amd64` 并同步到 `58.87.67.254`（含更新 `receive-app.sh` 与配置）：

```sh
SIT_ADMIN_HOST=58.87.67.254 SIT_ADMIN_USER=root bash deploy/ssh-sit/sync-sit-runtime.sh
```

方式 B — 在 SIT 目标机本地直接构建并安装：

```sh
docker build -f deploy/ssh-sit/Dockerfile.runtime-dapr -t i3-sit-runtime-dapr:local deploy/ssh-sit
# 如需保留旧版纯 JRE 基础镜像供 dataStore=none 兼容：
docker build -f deploy/ssh-sit/Dockerfile.jre21 -t i3-sit-jre21:local deploy/ssh-sit

sudo install -d -o root -g root -m 0755 /etc/i3-sit
sudo install -d -o root -g root -m 0700 /var/lib/i3-sit/apps
sudo install -o root -g root -m 0755 deploy/ssh-sit/receive-app.sh /usr/local/sbin/i3-sit-receive-app
sudo install -o root -g root -m 0600 deploy/ssh-sit/sit-app.conf.example /etc/i3-sit/apps.conf
```

## 2. 创建低权限专用 SSH 账号（仅密钥 + 强制命令）

```sh
sudo useradd --system --create-home --shell /bin/bash i3-sit-app
sudo install -d -o root -g i3-sit-app -m 0750 /home/i3-sit-app/.ssh
```

在 `/home/i3-sit-app/.ssh/authorized_keys`（属主 `root:i3-sit-app`，权限 `0640`）写入：

```text
restrict,command="/usr/bin/sudo -n /usr/local/sbin/i3-sit-receive-app /etc/i3-sit/apps.conf" ssh-ed25519 <PUBLIC_KEY>
```

在 `/etc/sudoers.d/i3-sit-app`（权限 `0440`）写入：

```sudoers
Defaults:i3-sit-app env_reset
i3-sit-app ALL=(root) NOPASSWD: /usr/local/sbin/i3-sit-receive-app /etc/i3-sit/apps.conf
```

## 3. 在 `i3-composer` 启用直连 SSH SIT

为工作台容器只读挂载专用私钥与 `known_hosts`，并配置环境变量：

| 变量 | 示例值 | 说明 |
| --- | --- | --- |
| `I3_SSH_SIT_HOST` | `58.87.67.254:22`（同机容器用私网 `172.21.16.194:22`） | SIT 服务器 SSH 地址 |
| `I3_SSH_SIT_USER` | `i3-sit-app` | 受限 SSH 账号 |
| `I3_SSH_SIT_KEY_FILE` | `/run/i3-secrets/sit_ssh_key` | 只读挂载的 ED25519 私钥 |
| `I3_SSH_SIT_KNOWN_HOSTS_FILE` | `/run/i3-secrets/sit_known_hosts` | 核对过的目标主机公钥 |
| `I3_SSH_SIT_PUBLIC_URL` | `http://58.87.67.254:18082` | 浏览器访问的公网基础地址 |
| `I3_SSH_SIT_PROBE_URL` | `http://172.21.16.194:18082`（可选） | 控制端探活地址，同机容器无公网回环时配置私网地址 |
| `I3_SSH_SIT_ROUTING` | `path`（推荐）或 `single` | `path` 为多应用 `/app/<unit>/` 自动路由模式 |
| `I3_SSH_SIT_UNITS` | `*` 或逗号分隔单元 ID | 允许直连 SIT 发布的 PBC 单元 |
| `I3_SSH_SIT_GOARCH` | `amd64`（默认）或 `arm64` | 远端 SIT 主机 Go 目标架构；本地产物架构不一致时按锁定提交自动交叉编译 |

### 按环境配置多台远端目标（Gitee #IL2RJ0）

上面的 `I3_SSH_SIT_*` 是最初的写法，继续可用且行为不变。需要同时发到多个环境时，
把变量名的 `SIT` 换成环境名即可，一个进程可以挂多张目标：

| 变量 | 示例值 | 说明 |
| --- | --- | --- |
| `I3_SSH_UAT_HOST` / `I3_SSH_UAT_PUBLIC_URL` / … | 同上表 | 键名相同，只是环境段不同；每台机器各自一套私钥与 known_hosts |
| `I3_SSH_STAGING_*` 或 `I3_SSH_PRE_*` | — | 归一成「预发」 |
| `I3_SSH_PROD_*` 或 `I3_SSH_PRODUCTION_*` | — | 归一成「生产」 |

- 环境段大小写不敏感，但只能是 `SIT / UAT / 预发 / 生产` 或上面的英文别名；配了别的名字会**启动报错**，不会静默忽略。
- 同一环境只能配一组（例如 `I3_SSH_SIT_ENV=UAT` 与 `I3_SSH_UAT_*` 同时存在会报错）：一个环境发到哪台机器只能有一个答案。
- GitLab 链路（`I3_GITLAB_SIT_*`）仍然只做 SIT；其他环境没有远端目标时走本机进程部署。

## 4. 本地模拟与真容器验证

```sh
bash -n deploy/ssh-sit/receive-app.sh deploy/ssh-sit/entrypoint-dapr.sh deploy/ssh-sit/sync-sit-runtime.sh
python3 deploy/ssh-sit/test_receive_app.py

# 本地构建并真容器验证 MySQL / Redis / PostgreSQL / SQLite + Dapr State Store
docker build -f deploy/ssh-sit/Dockerfile.runtime-dapr -t i3-sit-runtime-dapr:local deploy/ssh-sit
```
