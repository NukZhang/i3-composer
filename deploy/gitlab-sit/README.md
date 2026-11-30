# GitLab CI 发布 PBC 到 SIT

首期接收器为物资主数据分配一个容器名、固定端口和独立绑定目录。GitLab Runner 测试源码并生成静态 Linux amd64 二进制，SIT 的 Docker 用二进制构建 `scratch` 镜像。Docker 镜像保留在 SIT，作为回滚版本。

## GitLab 项目

1. 把 [CI 模板](.gitlab-ci.yml) 安装为 `i3-products` 下物资主数据项目 `main` 根目录中的 `.gitlab-ci.yml`。i3 把锁定的业务源码写入发布分支的 `src/`，该目录应有 `go.mod` 和可构建的 `main` 包。限制 `main` 与 `i3-sit-*` 分支的写权限，保护发布分支并禁用强制推送。项目专用服务账号需要发布分支写权限和调用流水线 API 的权限。项目流水线变量权限应限定到该受信任角色。
2. 绑定受保护的项目 Runner，使用 `i3-products-sit` 标签并关闭无标签任务。Docker executor 使用 `privileged = false`，项目任务容器不挂载 Docker socket 或宿主机目录。Runner 能拉取模板中的固定镜像和访问 Alpine 软件包镜像站，也能访问 SIT SSH 端口。 [GitLab Runner 配置](https://docs.gitlab.com/ci/runners/configure_runners/)
3. 在项目 CI/CD 设置中，把以下变量设为 **Protected**，将环境范围设为 `sit`，关闭变量展开。部署专用 SSH 私钥以带末尾换行的文件值保存。通过独立受信通道核对 SIT 主机公钥，然后保存 `known_hosts` 行。非默认端口用 `[主机名]:端口`。 [GitLab 变量配置](https://docs.gitlab.com/ci/variables/)

| 变量 | 类型 | 用途 |
| --- | --- | --- |
| `SIT_SSH_HOST` | Variable | SIT SSH 的 DNS 名称或 IPv4 地址 |
| `SIT_SSH_KEY` | File | SIT 部署账号专用私钥 |
| `SIT_SSH_KNOWN_HOSTS` | File | SIT 主机的已核对公钥 |
| `SIT_SSH_USER` | Variable | 默认 `i3-sit` |
| `SIT_SSH_PORT` | Variable | 默认 `22` |

i3 通过流水线 API 传入从导出结果取得的 `I3_RELEASE_SHA`、i3 提交号 `I3_COMMIT` 和 `I3_PUBLIC_URL`。回滚另传 `I3_ROLLBACK_IMAGE` 与该镜像最初构建时的 `I3_ROLLBACK_SOURCE_SHA`。模板要求 API 来源、受保护的 `i3-sit-*` 分支以及与锁定 SHA 一致的源码。 [GitLab 流水线 API](https://docs.gitlab.com/api/pipelines/)

## SIT 接收端

SIT 使用 Linux amd64、Docker Engine，以及 `bash`、`sudo`、`flock`、`curl`、`jq`、OpenSSH 服务和 GNU coreutils。由运维选定空闲端口，确认 i3 和产品同事能访问该端口上的业务地址，并用防火墙限制其访问范围。业务地址直接提供 `/healthz`。

从本目录安装接收脚本和宿主机配置，再将配置中的示例地址改为实际分配值。`PUBLIC_URL` 为完整协议和主机端口，须与 i3 的 `I3_PUBLIC_URL` 一致。

```sh
sudo install -d -o root -g root -m 0755 /etc/i3-sit
sudo install -d -o root -g root -m 0700 /var/lib/i3-sit/material-master
sudo install -o root -g root -m 0755 receive.sh /usr/local/sbin/i3-sit-receive
sudo install -o root -g root -m 0600 material-master.conf.example /etc/i3-sit/material-master.conf
sudoedit /etc/i3-sit/material-master.conf
```

为物资主数据分配一个仅供密钥登录的低权限 SSH 账号 `i3-sit`，账号不加入 Docker 或运维权限组。`authorized_keys` 及上级目录由 root 管理，SSH 账号只需要读取 `.ssh/authorized_keys`。为此账号使用唯一公钥并添加强制命令，替换最后的公钥占位内容。

```text
restrict,command="/usr/bin/sudo -n /usr/local/sbin/i3-sit-receive /etc/i3-sit/material-master.conf" ssh-ed25519 <SIT_DEPLOY_PUBLIC_KEY>
```

通过 `visudo -f /etc/sudoers.d/i3-sit-material-master` 授予此账号一个固定命令，保留 `sudo` 的环境清理。配置文件与脚本路径须由 root 控制。

```sudoers
i3-sit ALL=(root) NOPASSWD: /usr/local/sbin/i3-sit-receive /etc/i3-sit/material-master.conf
```

安装接收器的 systemd 恢复服务，使掉电或进程被终止后也会检查切换记录。恢复使用同一把目标机锁，SSH 账号的固定命令不授予此模式。

```sh
sudo install -o root -g root -m 0644 i3-sit-material-master-recovery.service i3-sit-material-master-recovery.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now i3-sit-material-master-recovery.timer
```

## 回执与恢复

- `deploy_sit` 传输锁定提交、i3 版本、目标地址和静态二进制 SHA-256。SIT 检查传输摘要，在动态分配的回环端口用当前数据的独立副本运行候选容器。探针必须得到 HTTP 200，且返回 `ok: true`、对应单元及 i3 提交号。
- 切换固定端口时，SIT 停止原容器并暂存业务数据快照。新容器在固定端口通过本机探活后提交切换，之后用 `/var/lib/i3-sit/material-master/data` 持续读写。切换探活失败时恢复快照和原容器。两个容器从不同时写入业务目录。
- 回执 `deploy-result.json` 含 `commitSha`、`imageDigest`、`url`，分别为当前 API 流水线的 GitLab SHA、运行容器的实际 Docker 镜像 ID 和配置的业务地址。i3 从发布控制端探活业务地址后才显示发布成功。显式回滚运行上一成功发布的原镜像 ID，回执中的 `commitSha` 为本次回滚流水线的 SHA。为保证可回滚，清理 Docker 镜像时保留仍在发布记录中可选的 `i3-sit/` 镜像。
- 已接受的发布身份持久化在目标机。重试当前批次可重取回执，重试已被替换的批次会被拒绝。升级现有接收器时根据可信历史填充已成功发布的 SHA。
- 在切换前拒绝部署或明确恢复原状态时，接收器返回带锁定 SHA 的拒绝回执。流水线结束但回执身份无法确认时，i3 继续占用目标并显示「等待核对 SIT」。在 GitLab 查看部署作业和会话记录，在目标机核对实际镜像及已接受发布记录后再处理。

## 本地模拟验证

在仓库根目录执行。需 Python 3.9+、Bash、`jq` 和 `sha256sum`。测试对接收器使用真实文件和标准输入，用 Docker、HTTP 和系统安装命令的替身覆盖发布、错误恢复和原镜像回滚。

```sh
bash -n deploy/gitlab-sit/receive.sh
python3 deploy/gitlab-sit/test_receive.py
```
