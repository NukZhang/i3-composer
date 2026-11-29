# 规格驱动交付首版实施计划

启用一个可人工澄清、经 DA 确认后生成和交付的 Go 服务试点。产品规格和决定进入单元账本，由新的 Dapr 工作流调度并复用机器步骤。生成器接收已批准的结构化业务规则，工作项详情提供 BA 与 DA 的操作及历史证据入口。[已确认首版设计](../specs/2026-11-29-spec-driven-delivery-design.md)

## 约束

- 账本 CAS 与幂等写入为准。服务端会话区分 BA 和 DA。历史实例保留原调度。
- 首版 Go 标准库与文件存储。可追溯到实际运行的测试及提交。
- 业务验收及五套回归使用隔离 Compose 和新账本，按仓库顺序执行。

## 验收重点

- 重复、并发或陈旧的人工决定交给账本序号校验。
- 业务输入改动或人工制品冲突时，禁止沿用旧批准覆盖当前树。
- Workflow 重启后从账本恢复已写入的决定。
- 端到端从独立客户端验证业务规则和运行目录持久化。
- 跨单元和切换工作项时详情与动作绑定到同一账本。

### 任务一 · 规格数据与账本

**文件** `internal/domain/spec_delivery.go`、`internal/store/spec_delivery.go`、`internal/store/project.go`、`internal/store/facts.go`。

- [x] 用单测验证缺失业务决定、完整规格和历史投影。
- [x] 实现 `domain.ServiceSpec`、`domain.SpecDelivery`、规格校验及问题列表。用 `store.FactSpecDelivery` 和 `store.SpecDeliveryFact` 追加该工作项的规格轮次。
- [x] 跑 `go test ./internal/domain ./internal/store`。

### 任务二 · Go 服务生成

**文件** `internal/specgen/`。入口 `specgen.Files(spec domain.ServiceSpec) (map[string]string, error)`，生成测试名称与场景 ID 关联。应用支持环境变量 `I3_SPEC_DATA_DIR`、健康检查、登记与按编号查找。

- [x] 编写失败测试，证明更换输入的允许值会改变可执行代码与业务行为。
- [x] 生成分层模块、文件存储、HTTP 路由和独立场景测试。
- [x] 跑 `go test ./internal/specgen`。

### 任务三 · 工作项交互、执行和验收

**文件** `internal/bff/spec_delivery.go`、`internal/wf/spec_delivery.go`、现有活动及打 tag 入口、`web/src/components/SpecDeliveryPanel.vue`、`web/src/views/ItemView.vue` 和 `web/src/api.js`。

- [x] 对权限、陈旧审批、发布锁定及丢失唤醒后的恢复写失败测试。
- [x] 实现工作项接口 `GET/POST /api/items/{id}/spec-delivery`、版本化工作流和现有测试构建证据对接。
- [x] BA 能在工作项编辑结构化输入并回答澄清，DA 能批准或退回。页面刷新后回读当前阶段与历史版本。
- [x] 汇总专项、工程验证和五套本地回归，归档截图与账本证据。
