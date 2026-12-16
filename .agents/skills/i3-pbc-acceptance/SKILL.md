---
name: i3-pbc-acceptance
description: 对 i3 PBC 做跨层验收，检查迁移与数据隔离、真实接口、DOM、HTML 视觉差异和 Dapr 消息证据。
---
从目标工程 docs/acceptance、pbc.yaml 和 RUN.md 确认范围。用独立 Compose 项目和干净的 fixtures 数据库。勿复用演示库或客户库。

- 先跑 tests/integration/check_guards.py 与 scripts/build.sh。确认未显式装载时没有样例行。记录 Flyway 版本和 JAR 资源检查结果。
- 初始化 fixtures 后，先对有原型的页面执行 tests/visual/compare.cjs，再执行 tests/e2e/verify.cjs。没有基准的页面只能报告业务验证结果。
- 将实际账号、期望 ID、返回行和 DOM 对照，检查禁止访问的详情。可写模块对照新增记录、事件 data.id、data.eventId 和待发队列。只读模块不要求产生事件。
- 回收本轮临时资源，按编号列出实测、失败和未验证项。禁止用 H2 或健康检查代替真实组件结果。
- 先按 integrations.yaml 逐项执行 verification，并核对回调后的业务状态和数据库。若有 tests/contracts/approval.cjs，使用独立 fixtures 在初次验收执行。按客户、环境、契约版本区分模拟联调和真实结果。
