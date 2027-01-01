# @@title@@ 工程约定

从 pbc.yaml 定位模块，从 docs/requirements/PRD.md 和 docs/acceptance/traceability.md 核对权限与预期。pbc.json 是初始生成输入，已有工程通过增量变更维护。

- 后端入口为 backend/src/main/java/pbc/modules/@@module@@。查询共用权限、筛选和排序规则，写入事务在应用服务。不要信任客户端传来的角色和数据范围。
- Vue 在 frontend/src/modules/@@module@@。页面只能展示后端授权结果。修改字段要同步 contracts、前后端、迁移与测试。
- 已发布迁移保持不变。新增迁移按方言放在 database/migrations/common 或 database/migrations/@@dbVendor@@。环境凭据由部署注入。
- 交付前按 RUN.md 实测。区分 H2、真实 @@persistenceProvider@@、Dapr 和浏览器证据。不要向客户库装载样例。

- controller 接收显式请求 DTO，service 应用权限和事务，根据 pbc.yaml 使用 repository/jdbc 或 repository/mybatis 和 resources/mapper 下的 XML，mapper 只映射允许响应的字段。跨模块只访问公开 api、dto 和 event。ModuleBoundaryTest 验证编译后依赖。
- 读取 database/README.md。正式、演示和测试数据分开维护。集成前对目标分支 SHA 运行 scripts/ci.sh。
- 有原型时先核实 docs/prototype/manifest.json 与 mapping.json，保留原始资源。先做视觉比对再执行会写入的浏览器测试。无基准不能报告还原通过。

## Spec Kit 与企业集成
先读 .specify/memory/constitution.md。运行 .specify/scripts/bash/check-prerequisites.sh --paths-only --json 核实完整规格目录及标题。需要其他规格时显式设置 SPECIFY_FEATURE_DIRECTORY。按 $speckit-specify、$speckit-clarify（按需）、$speckit-plan、$speckit-tasks、$speckit-analyze、$speckit-implement 推进。已有工程从当前任务继续，勿重建已有规格。
规划时读 integrations.yaml，只加载相关契约和绑定。实现时按 $i3-pbc 路由专项技能。外部依赖变更使用 $i3-pbc-integration，验收遵循 $i3-pbc-acceptance。实际联调记录按客户和环境区分。
