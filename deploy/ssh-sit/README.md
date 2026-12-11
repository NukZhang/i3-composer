# 直连 SSH 发布 PBC 到远端 SIT（支持多应用自动路由与 Spring Boot 3 / Go）

该方案让 `i3-composer` 直接通过受限 SSH 通道，将产物仓库中已锁定 `digest` 的真实构建产物推送到 SIT 应用服务器，以独立 Docker 容器完成候选探活、原子切换与原镜像一键回滚。

支持两种部署模式：
- **多应用网关模式（`ROUTING_MODE=path`，推荐）**：产品在 i3 页面新建的每个交付单元自动运行独立容器（`i3-sit-<unit>`）和隔离数据目录，由统一 Nginx 网关监听单个端口（如 `18082`）按 `/app/<unit>/` 自动路由，并在根路径 `/` 提供已部署应用的导航门户；无需为每个新系统开端口，也互不覆盖。
- **单应用模式（`ROUTING_MODE=single`）**：单个容器直接占用固定端口。

与 GitLab CI 自动部署 `i3-composer` 自身（`/srv/i3-composer`）完全隔离，互不冲突。

## 1. 在 SIT 目标机准备 JRE 21 基础镜像与接收器

```sh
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

## 4. 本地模拟验证

```sh
bash -n deploy/ssh-sit/receive-app.sh
python3 deploy/ssh-sit/test_receive_app.py
```
