---
name: i3-pbc
description: 根据 PBC 的 Story、架构设计、原型和验收要求生成或扩展 Vue 3 + Java 21 / Spring Boot 3 业务工程，使用 MySQL 8 或 PostgreSQL 16+、Dapr Redis 缓存与 Redis Streams。适用于新 PBC 脚手架、业务代码生成和跨层验收，包含模块化读写、分页、汇总、Flyway 和 OpenAPI，支持独立生成及 Composer 直通流水线。
---

# 从业务故事生成 PBC

## V5 调用入口

新建项目默认在下方生成命令中追加 --v5，业务表走 MyBatis-Plus 和 XML。兼容的 V4 命令不带此参数。已有工程先用 $i3-pbc-incremental。参阅 [V5 多 Story 操作手册](references/v5.md)，增量不切换持久化框架。

## V4 兼容入口

首次安装、从产品资料新建项目或排查生成问题时，参阅[新建 PBC 操作手册](references/new-pbc.md)和[供应商练习契约](examples/suppliers.json)。

新建 PBC 先运行下方生成器。已有项目按任务选择同目录下的配套技能。后端分层和模块边界用 `$i3-pbc-backend`，Flyway 或演示数据用 `$i3-pbc-database`，产品 HTML 转换用 `$i3-pbc-prototype`，Vue 增量开发用 `$i3-pbc-frontend`，企业集成用 `$i3-pbc-integration`，交付检查用 `$i3-pbc-acceptance`。生成器仅复制实际安装的配套技能。请将技能包内八个目录并列放在 .agents/skills 下。

## 先确定业务边界

定位用户指定的 PBC、Story、冻结的 PRD、AD、数据字典、原型和验收项。优先使用已有资料，缺少会改变权限、字段语义或事件契约的决定时再询问。原型只提供交互和展示要求。检查目标仓库与工作树，已有工程先读它的约定和迁移历史。

整理每条验收项的来源、操作、会话身份、允许与禁止的数据、预期响应及页面结果。保留原始编号。示例中的角色、字段和数据全是合成样例，不能当作用户需求。不要把真实凭据或客户数据带进契约。

## 选择生成范围

企业 PBC 默认采用关系型查询与本地事务，Dapr 承担缓存和消息。涉及多表、成员权限、动态筛选、分页、汇总或导出时，先按 [复杂查询规划](references/relational-queries.md) 确定查询粒度、授权与验收口径。复杂查询默认不沿用单表全量缓存。

- 单业务模块支持范围目录关联、关键词搜索、排序、分页、详情、可选整数汇总和新增，按 [契约说明](references/contract.md) 写一份业务 JSON。用 [只读示例](examples/projects.json) 、[可写示例](examples/tickets.json) 或 [项目管理完整样板](examples/project-management.json) 了解结构。预期记录来自验收材料，禁止根据实现反推。
- 涉及审批、编辑、删除、自定义关联、复杂授权、外部身份、事件消费、原型还原等，先标出需定制的验收项。只生成匹配的基础部分，随后直接在目标工程实现缺口和对应测试。无清单需求时只复用匹配的基础设施文件，按业务编写模块。无法确定业务规则时报告具体缺口，不能以样例工程交差。
- 使用本技能所在目录作为 SKILL_DIR。新工程输出到尚不存在的目录，已有工程在临时目录生成并按差异合入，保留手写代码及已有 API。一个 PBC 有多个故事时共享应用入口和认证，复用已有表、事件和会话契约。

```sh
python3 "$SKILL_DIR/scripts/generate.py" "$CONTRACT" "$OUTPUT"
```

有完整静态原型时附加 `--prototype <含 index.html 的目录>`。它归档文件并生成待核实的映射；实际组件转换与交互绑定由 AI 按原型技能完成。仅以下示范使用内置静态基准，不能用演示原型代替产品资料。

```sh
python3 "$SKILL_DIR/scripts/generate.py" "$SKILL_DIR/examples/project-management.json" ./project-management --prototype "$SKILL_DIR/examples/project-prototype"
```

脚本仅需 Python 3.9+ 标准库。先从 pbc.yaml 查看生成工程，再按 [输入契约](references/contract.md) 检查 pbc.json。后端模块按 controller、service、repository（按工程使用 mybatis 或 jdbc）、domain、dto、mapper、api 和可选 event 分层，前端按同名模块分离视图、组件、组合函数和 API。按需生成写服务、Outbox 和消息组件。本地启动时 Flyway 按版本执行 database/migrations/common 与所选方言目录，下发客户环境先由独立作业升级。按 [迁移约定](assets/database/README.md) 检查清单和隔离。检查生成的表、SQL 条件、会话授权、API、Vue、事件和测试是否逐项对应本次 Story。按输入原型补齐布局与交互，页面以真实接口响应为准。复杂需求按 [扩展说明](references/contract.md) 修改，避免向共享模板写入某个 PBC 的业务常量。

## 工程维护

- 保留一级 AGENTS.md、.agents/skills、docs、specs 和 contracts 作为生成项目的 AI 入口。业务来源可追溯时将真实材料及编号写入对应目录，禁止把脚本推导的说明冒充原始 PRD。已有项目按增量开发，不以模板覆盖。
- v2 列表已改为分页对象，使用 contracts/openapi/api.json 核对客户端。v1 的数组响应、手工 schema.sql 和缓存键不能直接套用到 v2。升级前需制定兼容接口和 Flyway 基线。
- 新业务模块按实体分包。跨模块复用会话、数据源与 Dapr。合入第二个可写模块前，为事件增加明确的类型和路由，禁止复用单一主题派发不同事件。

## 客户部署与迁移

涉及云服务、私有化或更换中间件时，按 [环境绑定与迁移](assets/deploy/ENVIRONMENTS.md) 核对依赖。关系型事务保留 JDBC，键值缓存和消息通过 Dapr。新增数据库引擎先隔离持久化实现并验证事务、方言和迁移。部署配置与业务契约分开，客户密钥只通过引用注入。分别报告配置验证、数据迁移和目标环境实测状态。

## 验收与交付

按生成工程中的 [运行说明](assets/RUN.md) 构建并验证。至少检验未登录、不同范围、空数据、拒绝访问及相关写入路径。对高风险条件做一次反向验证，例如改错临时副本的预期 ID，确认测试失败。区分 Java 测试、浏览器验收和外部依赖实测。

按验收编号报告实现文件、可复现命令、实测结果、未覆盖项。明确使用的模拟组件。只交付用户指定范围，Composer 直通按 [操作手册](references/new-pbc.md) 冻结契约，保留人工验收与发布状态。

## Spec Kit 与集成
新工程内置 Codex 版 Spec Kit 和独立宪法。现有项目保留宪法、默认规格和已安装的本地修改。仅明确要演示项目 OA 时使用 examples/project-management.json 的 integrationProfile=project-approval。它使用独立的模拟服务，不代表客户协议。其他模块默认无外部业务系统，按 $i3-pbc-integration 增量实现真实依赖。生成后验证 scripts/validate-integrations.py、Spec Kit 目标和各验收路径。分发时保留 bundle 及 extensions 目录。
