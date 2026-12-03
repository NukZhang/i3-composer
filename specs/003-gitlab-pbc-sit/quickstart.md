# 验收速查 · PBC 远端 SIT

## 准备

1. 为物资主数据配置一套隔离的 i3 工作台、账本和工作流，按仓库约定使用单独 Compose 项目、制品目录和数据。现有工作台和本地 SIT 可用性作为对照。
2. 私有 GitLab `i3-products` 项目中准备可信 `main`、CI 定义和可用 Runner。确认基线没有遗留的 `src/` 内容。确认 Runner 能完成 Go 测试、编译目标架构产物，并且仅可信部署作业拥有访问独立 SIT 的受限 SSH 凭证。
3. 确认独立目标的 Docker、固定公网 IP 和端口、专用数据卷及目标接收器可用。准备两版向后兼容的物资主数据 PBC 和可重复使用的合成业务样本。
4. 在隔离的 i3 实例配置 `I3_GITLAB_SIT_UNIT`、`I3_GITLAB_SIT_PROJECT`、`I3_GITLAB_SIT_ORIGIN`、`I3_GITLAB_SIT_URL`、`I3_GITLAB_SIT_TOKEN_FILE`。凭据文件由部署环境提供。公网地址、主机密钥及访问数据取自运行环境配置。
5. 使用当前验收实例的 `/api/health` 核对 `pubsub.ok`。记录本轮编号及隔离环境标识。需要写入业务或发布状态的动作均指向本轮隔离环境。

## 工程验证

在仓库根目录运行。

```sh
go vet ./...
go test ./...
python3 deploy/gitlab-sit/test_receive.py
npm --prefix web ci
npm --prefix web run build
```

对现有本地路径用新的干净演示账本运行常规回归。按顺序各执行一次 `acceptance_v32.cjs`、`acceptance_exec.cjs`、`acceptance_flow.cjs`、`acceptance_full.cjs`、`acceptance_v26.cjs`。使用 `BASE`、`RUN_TAG`、`SHOTS` 区分本轮结果，容器按 `web/e2e/run-docker.sh` 配置 Chromium。保存测试输出并和实际远端流水线记录分别列证。

## 远端验收

| 顺序 | 操作 | 应记录的证据 |
| --- | --- | --- |
| 1 | 用签名非 SA 会话请求发布和回滚。再尝试将无 tag 或缺精确源码的单元送入远端流程。 | 403 与无新增写入的账本检查。非法候选无远端部署，必要时显示缺失证据。 |
| 2 | SA 在项目发布编排选择版本 A 并点击 SIT 发布。产品同事打开成功批次的业务链接。 | 先观察受理状态，再对照 i3 提交/tag/digest、GitLab SHA/pipeline、执行日志、目标镜像和业务页。抽核私有项目导出文件与 CODE 快照字节一致。 |
| 3 | 在 A 上写入唯一合成物资记录。安排一个测试失败版本和一个候选健康失败版本，分别从页面发起发布。 | 各故障的 CI 日志和 i3 批次原因。通过固定地址读取 A 及同一个合成物资记录。 |
| 4 | 发布 B 时再次触发同目标操作。确认只有一个操作进入实际执行。在流水线未完成时重启隔离 i3。 | 受理批次在重启前后引用同一 GitLab ref、SHA 和已创建的 pipeline ID。保留第二次请求排队或冲突的证据，并核对部署串行。 |
| 5 | B 上线后从固定入口确认 B 及数据，再对 B 发起显式回滚。 | 新回滚批次引用 A 的锁定来源和精确镜像。真实业务地址与初次发布相同，可核对 A，B 的批次已回滚。 |
| 6 | 重启独立远端实例并按主键读合成记录。核对现有公网工作台和本地 SIT。 | 远端健康、A 的镜像身份和重启后数据响应。原工作台及本地 SIT 的可用性和数据对照。 |

验收报告在 `docs/selftest-*/` 保存同轮浏览器截图、相关事实序号和精简外部证据。GitLab 日志或制品地址只引用有权限的记录。以实际执行的日志及结果填写 [tasks.md](tasks.md)。无远端环境的本地验证只支持工程与模拟验证结论。
