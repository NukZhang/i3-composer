# 实施任务 · PBC 远端 SIT

**输入** [规格](spec.md)、[计划](plan.md)、[研究](research.md)、[数据模型](data-model.md)、[契约](contracts/remote-sit.md)、[验收速查](quickstart.md)

任务仅在对应实现或实际验收证据可复核后勾选。`[P]` 表示在前置完成后可并行。

## 第一阶段 · 准备

- [x] T001 [P] 在 `docs/EXECUTION.md` 记录隔离 i3 工作台、GitLab 私有项目、Runner 和固定远端站点的配置项，维护凭据文件、可信作业与目标接收权限的边界。
- [ ] T002 [P] 使用 `specs/003-gitlab-pbc-sit/quickstart.md` 准备两版向后兼容的物资主数据 Go PBC、固定端口、独立数据卷和合成数据样本。

## 第二阶段 · 通用基础

- [x] T003 [P] 在 `internal/store/facts.go` 和 `internal/store/releases.go` 实现远端批次、受理与进度事实及兼容重放，支持幂等追加和并发受理条件。
- [x] T004 [P] 在 `internal/gitlab/client.go` 实现项目受限的快照提交、流水线创建与查询、按作业读取回执，收紧重定向、错误和访问令牌的范围。
- [x] T005 [P] 在 `internal/store/releases_test.go` 和 `internal/gitlab/client_test.go` 验证历史重放、身份失配、GitLab 写入响应丢失、回执归属及错误脱敏。
- [x] T006 在 `cmd/i3-composer/main.go` 和 `internal/bff/gitlab_release.go` 装配固定目标配置，确保隔离工作台启动后可以重新发现相同目标上的未完成操作。

## 第三阶段 · US1 从项目发布编排上线已验收 PBC

**独立验证** 从 i3 发布 A 并对照其 CODE、GitLab、镜像和业务页。

- [x] T007 [P] [US1] 在 `internal/bff/gitlab_release_test.go` 覆盖非 SA、无 tag、冻结 CODE、成功回执及运行身份失配。
- [x] T008 [P] [US1] 在 `deploy/gitlab-sit/` 和 `internal/gitlab/` 维护项目可信 CI 基线、Go 测试构建和二进制制品，将目标访问凭证限制于可信 `deploy_sit` 作业。
- [x] T009 [P] [US1] 在 `deploy/gitlab-sit/receive.sh` 实现受限远端接收、摘要校验、目标 Docker 构建、候选健康及固定端口切换。
- [x] T010 [US1] 在 `internal/bff/release.go`、`internal/bff/gitlab_release.go` 接入签名 SA 权限、单个配置单元校验、精确锁定 CODE、HTTP 202 与事实写入。
- [x] T011 [US1] 在 `internal/bff/release_health.go` 和 `web/src/views/OrchView.vue` 显示实际批次状态、流水线和镜像证据、已核对业务链接。
- [x] T012 [US1] 按 `specs/003-gitlab-pbc-sit/quickstart.md` 在独立环境采集一次工件来源一致的真实页面发布证据。

## 第四阶段 · US2 跟踪失败、并发和重启后的进度

**独立验证** 成功部署 A 后尝试连续发布，制造测试与健康失败，并在执行中重启 i3。

- [ ] T013 [P] [US2] 在 `internal/bff/gitlab_release_test.go` 覆盖受理状态重放、同目标并行请求、GitLab 查询失败、流水线失败和结果丢失恢复。
- [x] T014 [P] [US2] 在 `deploy/gitlab-sit/test_receive.py` 覆盖二进制摘要不匹配、健康失败、切换后核对失败、重复操作，且上一成功版本及业务数据仍可核对。
- [x] T015 [US2] 在 `internal/bff/gitlab_release.go` 和 `internal/store/releases.go` 持久化待执行和实际进行中的进度及终态，确保同目标执行串行、重启接续原 ref 和流水线。
- [x] T016 [US2] 在 `deploy/gitlab-sit/receive.sh` 保留或恢复上一成功实例，记录可核对的失败证据。
- [ ] T017 [US2] 按 `specs/003-gitlab-pbc-sit/quickstart.md` 记录真实 CI 测试失败、远端健康失败、竞争及 i3 重启后的事实与运行证据。

## 第五阶段 · US3 回滚并验证数据

**独立验证** 按顺序运行 A → B → A，核对同一 URL、旧镜像和独立业务数据。

- [x] T018 [P] [US3] 在 `internal/store/releases_test.go` 和 `deploy/gitlab-sit/test_receive.py` 验证历史来源选择、实际镜像回滚、旧批次禁用和兼容卷复用。
- [x] T019 [US3] 在 `internal/bff/release.go`、`internal/bff/gitlab_release.go` 与 `internal/store/releases.go` 接入显式回滚，冻结当前批次与上一成功来源，追加可恢复的新操作并核对回执。
- [x] T020 [US3] 在 `deploy/gitlab-sit/receive.sh` 执行精确历史镜像和数据卷的回滚，核对真实入口、活动版本及持久化生命周期。
- [ ] T021 [US3] 按 `specs/003-gitlab-pbc-sit/quickstart.md` 记录 A → B → A、固定入口与重启后读取合成数据的证据。

## 第六阶段 · 验收和发布记录

- [x] T022 [P] 按 `specs/003-gitlab-pbc-sit/quickstart.md` 运行工程验证并记录命令与结果。
- [ ] T023 [P] 在干净演示账本按 `AGENTS.md` 要求运行 `web/e2e/` 的五套常规验证。
- [x] T024 在 `docs/selftest-*/` 同轮汇总隔离 i3 发布事实和页面截图、独立目标运行证据、原有公网和本地 SIT 对照，以及所有未验证环节。

## 依赖与顺序

- T003–T005 分别准备交付与验证接口，T006 将远端执行接上实际应用生命周期。
- US1 先完成远端发布最小闭环。第二、三故事共享目标和批次状态，使用 US1 成功版本作为验收前提。
- 可信 CI 和 GitLab API 客户端可并行准备。BFF 对照契约接入后再运行真实流水线。恢复和回滚的目标脚本可以分别准备，但修改同一脚本时顺序集成。
- T022 与 T023 分别使用工程环境和干净账本。T024 使用 T012、T017、T021–T023 的实际输出。
