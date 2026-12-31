# i3-pbc V5 代码模板 Skill 套件研发使用手册

> - **所属产品**：**Ginloop**（原 i3 / 锦程，仓库沿用 `tombegin/i3-composer`）
> - **适用读者**：Java 后端、Vue 前端、测试（QA）及架构研发同事
> - **核验基线**：`i3-composer` 仓库 `origin/main`（提交 `bf9611c`）源码实核
> - **定位说明**：本文面向一线研发落地实战，完整覆盖 `i3-pbc` V5 Skill 套件架构、目录职责、安装分发、从零建项、多 Story 增量演进、专项子 Skill 调用、编码守卫红线与高频避坑指南。文中所有路径、脚本参数、版本号与命令均逐一核对源码，可直接复制执行。

---

## 目录

- [第 1 章：概述与适用场景](#第-1-章概述与适用场景)
  - [1.1 一句话定位与核心差异](#11-一句话定位与核心差异)
  - [1.2 技术栈基线（源码实核）](#12-技术栈基线源码实核)
  - [1.3 8 个并列 Skill 角色分工总表](#13-8-个并列-skill-角色分工总表)
- [第 2 章：Skill 套件自身的目录结构与用途说明](#第-2-章skill-套件自身的目录结构与用途说明)
  - [2.1 套件整体目录树](#21-套件整体目录树)
  - [2.2 `i3-pbc/` 8 个核心子目录用途详解](#22-i3-pbc-8-个核心子目录用途详解)
  - [2.3 `references/` 规范文档速查表](#23-references-规范文档速查表)
  - [2.4 `scripts/` 11 个 Python 脚本签名与单测命令](#24-scripts-11-个-python-脚本签名与单测命令)
  - [2.5 `examples/` 8 个官方样例文件用途](#25-examples-8-个官方样例文件用途)
- [第 3 章：最终生成 PBC 工程的完整目录结构与每个目录用途](#第-3-章最终生成-pbc-工程的完整目录结构与每个目录用途)
  - [3.1 生成工程完整目录树（初始 V5 与叠加增量对比）](#31-生成工程完整目录树初始-v5-与叠加增量对比)
  - [3.2 根目录元文件与 AI 协作目录](#32-根目录元文件与-ai-协作目录)
  - [3.3 `backend/`：Java 21 后端分层与边界](#33-backendjava-21-后端分层与边界)
  - [3.4 `frontend/`：Vue 3 前端模块化结构](#34-frontendvue-3-前端模块化结构)
  - [3.5 `database/`：Flyway 迁移与测试数据隔离](#35-databaseflyway-迁移与测试数据隔离)
  - [3.6 其余工程目录详解（`contracts/`、`dapr/`、`deploy/`、`docs/`、`specs/`、`scripts/`、`tests/`）](#36-其余工程目录详解contractsdaprdeploydocsspecsscriptstests)
- [第 4 章：研发同事如何使用（分场景完整实战手册）](#第-4-章研发同事如何使用分场景完整实战手册)
  - [4.1 环境前置依赖](#41-环境前置依赖)
  - [4.2 获取与安装 Skill 套件](#42-获取与安装-skill-套件)
  - [4.3 场景一：从零新建一个 PBC 业务工程（V5 标准流程）](#43-场景一从零新建一个-pbc-业务工程v5-标准流程)
  - [4.4 场景二：在已有 PBC 工程上做多 Story 增量开发（V5 高频流程）](#44-场景二在已有-pbc-工程上做多-story-增量开发v5-高频流程)
  - [4.5 场景三：专项任务怎么用对应子 Skill（附可复制 Prompt）](#45-场景三专项任务怎么用对应子-skill附可复制-prompt)
- [第 5 章：研发必守的 Java / 前端 / 数据库核心规范红线（一页速查表）](#第-5-章研发必守的-java--前端--数据库核心规范红线一页速查表)
  - [5.1 ArchUnit 5 重编译期边界守卫](#51-archunit-5-重编译期边界守卫)
  - [5.2 后端 8 条核心编码纪律](#52-后端-8-条核心编码纪律)
  - [5.3 前端 4 条交互与构建纪律](#53-前端-4-条交互与构建纪律)
  - [5.4 数据库与迁移 4 条底线](#54-数据库与迁移-4-条底线)
- [第 6 章：常见问题与避坑指南（FAQ）](#第-6-章常见问题与避坑指南faq)

---

## 第 1 章：概述与适用场景

### 1.1 一句话定位与核心差异

**一句话定位**：`i3-pbc` V5 是一套面向 AI 编程助手（Codex / Claude / Antigravity 等）与研发团队的**可执行工程脚手架 + 规范守卫 + 多 Story 增量开发 Skill 套件**，用于将冻结的业务契约（Story / PRD / AD / 原型 / AT）直接落地为可运行、可验收、符合分层边界的 **Vue 3 + Java 21 / Spring Boot 3 + MySQL 8 + Dapr** 业务工程，既支持研发本地独立生成与增量演进，也支持 Ginloop（仓库 `i3-composer`）直通流水线。

| 对比维度 | 传统代码脚手架（如手写模板 / Archetype） | 纯 Wiki 规范文档 | `i3-pbc` V5 Skill 套件 |
|---|---|---|---|
| **初始生成** | 只生成空壳骨架，业务契约与测试手补 | 靠人工逐字阅读落地 | 从冻结 JSON 契约确定性生成前后端、Flyway SQL、OpenAPI、权限测试、Compose 与 K8s 模板 |
| **持续演进** | 一次性生成，二次运行易覆盖手写代码 | 迭代后迅速与代码漂移 | 内置 `i3-pbc-incremental` + `preview.py` 增量补丁机制 + Spec Kit，保留历史 SQL 与手写代码 |
| **规范执行** | 靠 Code Review 人工抽查 | 靠自觉遵守，容易漏检 | 自动化门禁闭环：ArchUnit 编译期 5 重守卫 + `migrations.lock.json` + JAR 隔离校验 + 视觉/E2E 验收 |
| **持久化演进** | 难以平滑兼容多版本工程 | 无执行约束 | V5 默认 MyBatis-Plus 3.5.7 + XML（`--v5`），同时完全兼容 V4 Spring JDBC 既有工程，**增量不切换持久化框架** |

### 1.2 技术栈基线（源码实核）

以下版本全部核对自 [`assets/backend/pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml)、[`scripts/mybatis.py`](../.agents/skills/i3-pbc/scripts/mybatis.py)、[`assets/frontend/package.json`](../.agents/skills/i3-pbc/assets/frontend/package.json)、[`assets/compose.yaml`](../.agents/skills/i3-pbc/assets/compose.yaml)、[`assets/deploy/docker/Dockerfile`](../.agents/skills/i3-pbc/assets/deploy/docker/Dockerfile) 及 [`references/new-pbc.md`](../.agents/skills/i3-pbc/references/new-pbc.md)：

| 层次 | 技术组件 | 精确版本 / 规格 | 来源文件 |
|---|---|---|---|
| **后端语言与运行时** | Java / Eclipse Temurin | **Java 21**（运行镜像 `eclipse-temurin:21-jre`） | [`assets/backend/pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml)、[`Dockerfile`](../.agents/skills/i3-pbc/assets/deploy/docker/Dockerfile) |
| **后端应用框架** | Spring Boot | **3.3.5**（Web、JDBC、Validation、Test） | [`assets/backend/pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml) |
| **后端构建工具** | Maven | **3.9**（容器基线 `maven:3.9-eclipse-temurin-21`） | [`assets/compose.yaml`](../.agents/skills/i3-pbc/assets/compose.yaml)、[`RUN.md`](../.agents/skills/i3-pbc/assets/RUN.md) |
| **数据访问层（V5 默认）** | MyBatis-Plus + XML | **3.5.7**（`com.baomidou:mybatis-plus-spring-boot3-starter:3.5.7`） | [`scripts/mybatis.py`](../.agents/skills/i3-pbc/scripts/mybatis.py) |
| **数据访问层（V4 兼容）** | Spring JDBC | `spring-boot-starter-jdbc`（随 Boot 3.3.5） | [`assets/backend/pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml) |
| **数据库迁移** | Flyway | `flyway-core` + `flyway-mysql`（随 Boot 3.3.5） | [`assets/backend/pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml) |
| **关系数据库** | MySQL / H2 | **MySQL 8**（`mysql:8.0`、`mysql-connector-j`）/ **H2**（仅 `test` 作用域） | [`assets/compose.yaml`](../.agents/skills/i3-pbc/assets/compose.yaml)、[`pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml) |
| **分布式运行时** | Dapr + Redis | **Dapr 1.19.0**（`daprio/daprd:1.19.0`）+ **Redis 7**（`redis:7-alpine`，`state.redis` 缓存 + `pubsub.redis` Streams） | [`assets/compose.yaml`](../.agents/skills/i3-pbc/assets/compose.yaml)、`dapr/components/*.yaml` |
| **架构守卫** | ArchUnit | **1.3.0**（`com.tngtech.archunit:archunit:1.3.0`） | [`assets/backend/pom.xml`](../.agents/skills/i3-pbc/assets/backend/pom.xml) |
| **前端框架与语言** | Vue + TypeScript | **Vue 3.5.13** + **TypeScript 5.9.3** | [`assets/frontend/package.json`](../.agents/skills/i3-pbc/assets/frontend/package.json) |
| **前端构建工具** | Vite + Node.js | **Vite 6.0.7**（`@vitejs/plugin-vue: 5.2.1`），运行需 **Node 22+** | [`assets/frontend/package.json`](../.agents/skills/i3-pbc/assets/frontend/package.json)、[`RUN.md`](../.agents/skills/i3-pbc/assets/RUN.md) |
| **本地编排与验收** | Docker Compose / Playwright | **Docker Compose v2** + **Playwright**（Chromium） | [`assets/RUN.md`](../.agents/skills/i3-pbc/assets/RUN.md)、[`tests/e2e/verify.cjs`](../.agents/skills/i3-pbc/assets/tests/e2e/verify.cjs) |
| **生成与检查脚本** | Python | **Python 3.9+**（仅使用标准库，零第三方依赖） | [`SKILL.md`](../.agents/skills/i3-pbc/SKILL.md)、`scripts/*.py` |

### 1.3 8 个并列 Skill 角色分工总表

套件由 `.agents/skills/` 下 **8 个并列目录**组成，总控技能负责路由，其余 7 个专项技能各司其职（**必须 8 个目录并列完整放置**，生成器会强制校验数量）：

| 序号 | Skill 名称 | 版本属性 | 一句话职责 | 何时触发调用 |
|---|---|---|---|---|
| 1 | [**`i3-pbc`**](../.agents/skills/i3-pbc/SKILL.md) | 核心总控（V4/V5） | 业务边界分析、新 PBC 脚手架生成（新建工作区）或已有工程的 Spec Kit / 子技能总调度（业务工程内） | 从零新建 PBC 工程；或在已有工程入口需要统筹多领域改动时 |
| 2 | [**`i3-pbc-incremental`**](../.agents/skills/i3-pbc-incremental/SKILL.md) | **V5 新增** | 在既有 PBC 工程按 Story 扩展新模块（`extend`）或修改既有职责（`modify`），核对依赖、权限、增量 SQL 与回归 | **已有 PBC 工程新增 Story / 需求变更 / 文本长度整改时的第一入口** |
| 3 | [**`i3-pbc-backend`**](../.agents/skills/i3-pbc-backend/SKILL.md) | 专项子技能 | 新增或调整 Java 模块、复杂查询、DTO、领域规则、跨模块门面与 `port/` 端口，验证 MyBatis-Plus/XML 或既有 JDBC 分层 | 编写或重构后端接口、查询 SQL、事务、权限逻辑或排查 ArchUnit 边界时 |
| 4 | [**`i3-pbc-database`**](../.agents/skills/i3-pbc-database/SKILL.md) | 专项子技能 | 分配与审核 Flyway UTC 迁移版本、校验 `migrations.lock.json`、验证空库/存量双库升级与 JAR 隔离 | 新增/修改表结构、评审正式字典数据、处理合并迁移冲突时 |
| 5 | [**`i3-pbc-frontend`**](../.agents/skills/i3-pbc-frontend/SKILL.md) | 专项子技能 | 按 OpenAPI 与原型实现 Vue 3 模块化页面、分页、表单、空态、服务端权限控制与会话清理 | 开发或调整前端列表、弹窗、表单交互与前后端联调时 |
| 6 | [**`i3-pbc-prototype`**](../.agents/skills/i3-pbc-prototype/SKILL.md) | 专项子技能 | 将产品静态 HTML 原型保真迁移为 Vue 3 组件，维护 `mapping.json` 并用 Playwright 做视觉基准 Diff | 业务提供静态 HTML 原型，需要 1:1 还原布局并跑视觉回归验收时 |
| 7 | [**`i3-pbc-integration`**](../.agents/skills/i3-pbc-integration/SKILL.md) | 专项子技能 | 接入企业 OA / ERP / 身份 / 组织 / 第三方 API 与回调，维护 `integrations.yaml`、契约、适配器与环境绑定 | 任何外部系统出站调用、入站 Webhook 回调、凭据绑定与联调时 |
| 8 | [**`i3-pbc-acceptance`**](../.agents/skills/i3-pbc-acceptance/SKILL.md) | 专项子技能 | 在独立隔离 Compose + `fixtures` 环境执行跨层验收：守卫、构建、视觉 Diff、E2E DOM/越权、MySQL 与 Dapr 消息证据 | Story 完成准备提测/打 tag 前，需要产出完整可追溯验收证据时 |

> **注意区分同名技能的两种形态**：
> - **新建工作区（如 `i3-composer` 仓库或独立解压的 factory 目录）中的 `i3-pbc`**：包含完整 161 文件（含 `scripts/generate.py`、模板与样例），用于**从零生成新工程**。
> - **已生成 PBC 业务工程内的 `.agents/skills/i3-pbc/SKILL.md`**：仅包含路由指令（**不含 `scripts/generate.py`**），用于**协调增量开发**，防止误覆盖已有工程。

---

## 第 2 章：Skill 套件自身的目录结构与用途说明

### 2.1 套件整体目录树

整个套件位于 `.agents/skills/` 下，包含 **8 个并列目录，共计 168 个文件**（主技能 `i3-pbc` 161 文件 + 7 个子技能各 1 个 `SKILL.md`）：

```text
.agents/skills/
├── i3-pbc/                       # 主技能目录（共 161 文件）
│   ├── SKILL.md                  # 主技能总入口（1 文件）
│   ├── assets/                   # Java/Vue/DB/Deploy/SpecKit 基础脚手架模板（87 文件）
│   ├── bundle/                   # 生成工程随身携带的 Spec Kit 技能与 .specify 工作流（24 文件）
│   ├── examples/                 # 官方 JSON 契约与静态 HTML 原型样例（8 文件）
│   ├── extensions/               # 企业级外部集成完整参考扩展：approval/ OA 审批（14 文件）
│   ├── incremental/              # [V5] 多 Story 增量 Java/XML/Vue/Test 模板（7 文件）
│   ├── mybatis/                  # [V5] MyBatis-Plus 3.5.7 + XML 持久化模板（5 文件）
│   ├── references/               # 核心操作手册、复杂查询规划与契约规范（4 文件）
│   └── scripts/                  # 生成、增量预览、整改、原型归档与单元测试脚本（11 文件）
├── i3-pbc-acceptance/
│   └── SKILL.md                  # 跨层验收子技能（1 文件）
├── i3-pbc-backend/
│   └── SKILL.md                  # 后端分层与查询子技能（1 文件）
├── i3-pbc-database/
│   └── SKILL.md                  # 数据库迁移与隔离子技能（1 文件）
├── i3-pbc-frontend/
│   └── SKILL.md                  # Vue 3 前端交互子技能（1 文件）
├── i3-pbc-incremental/           # [V5 新增]
│   └── SKILL.md                  # 多 Story 增量开发子技能（1 文件）
├── i3-pbc-integration/
│   └── SKILL.md                  # 企业外部集成子技能（1 文件）
└── i3-pbc-prototype/
    └── SKILL.md                  # 静态 HTML 原型保真迁移子技能（1 文件）
```

### 2.2 `i3-pbc/` 8 个核心子目录用途详解

| 子目录 | 文件数 | 版本 | 核心用途与内部机制说明 |
|---|---:|---|---|
| **`assets/`** | 87 | V4/V5 | 基础全栈脚手架模板，涵盖 `backend/`、`frontend/`、`database/`、`dapr/`、`deploy/`、`docs/`、`specs/`、`scripts/`、`tests/` 及根目录配置文件。采用三大模板机制：<br>1. **路径与内容占位**：`@@module@@`、`@@entity@@`、`@@slug@@`、`@@table@@` 等由 `generate.py` 自动替换，生成后严禁残留 `@@`；<br>2. **条件区块裁剪**：`@@write@@ ... @@end@@`（只读模块自动剔除写服务/Outbox/PubSub）与 `@@unique@@ ... @@endunique@@`（启用 `unique` 时注入 409 冲突处理）；<br>3. **`.tmpl` 去后缀**：如 `assets/.agents/skills/i3-pbc/SKILL.md.tmpl` 复制后去掉 `.tmpl` 成为工程内增量路由技能。 |
| **`mybatis/`** | 5 | **V5** | V5 MyBatis-Plus 替换模板（`Queries.java`、`Writes.java`、`Record.java`、`SqlMapper.java`、`SqlMapper.xml`）。当执行 `generate.py --v5` 时跳过 `assets/` 中的 `jdbc` 目录，由 `scripts/mybatis.py` 渲染并安装至 `repository/mybatis/` 与 `resources/mapper/<域>/`。 |
| **`incremental/`** | 7 | **V5** | V5 多 Story 增量代码骨架模板：`Controller.java`、`Service.java`、`Repository.java`（MyBatis-Plus）、`Repository.xml`、`Legacy.java`（兼容 V4 JDBC 工程的增量仓储）、`Panel.vue`、`Test.java`。 |
| **`extensions/`** | 14 | V4/V5 | 企业级外部系统集成的完整范例，目前提供 `extensions/approval/`（项目立项 OA 审批），包含 `ApprovalPort`、`HttpApprovalAdapter`、`ApprovalWebhook`、`ApprovalController`/`Service`/`Store`、`V004__project_approval.sql`、`ApprovalPanel.vue`、`specs/002-project-approval/`、Mock 服务 `tests/mocks/oa.py` 及契约测试 `tests/contracts/approval.{py,cjs}`。仅在契约显式声明 `integrationProfile: "project-approval"` 时启用。 |
| **`bundle/`** | 24 | V4/V5 | 生成工程随身携带的 **10 个 Codex 版 Spec Kit 技能**（`speckit-specify`、`clarify`、`plan`、`tasks`、`analyze`、`checklist`、`constitution`、`converge`、`implement`、`taskstoissues`，均以 `SKILL.md.tmpl` 存放）以及 `.specify/` 下的 5 个 bash 脚本、5 个文档模板、工作流配置与初始化选项。 |
| **`references/`** | 4 | V4/V5 | 4 份权威规范文档（详见 2.3 节），分别覆盖 V5 多 Story、V4/本地新建、复杂关系查询与输入契约边界。 |
| **`scripts/`** | 11 | V4/V5 | 零依赖 Python 3.9+ 核心工具集（详见 2.4 节），覆盖脚手架生成、增量补丁、本地预览、长度整改、数值强校验、原型归档与 15 条自动化单元测试。 |
| **`examples/`** | 8 | V4/V5 | 6 份官方 JSON 契约样例 + 1 套静态 HTML 原型（2 文件），供研发演练、自动化单测和契约对照（详见 2.5 节）。 |

### 2.3 `references/` 规范文档速查表

| 文件路径 | 核心内容 | 何时查阅 |
|---|---|---|
| [`references/v5.md`](../.agents/skills/i3-pbc/references/v5.md) | V5 本地预览命令、Composer 直通 4 步、4 种增量模式（`edit`/`date`/`member`/`amount`）、`maxLength` 文本整改、`amount`/`date` 严格校验及上线前双库/派发器切换规范 | **V5 新建或增量开发必读**，特别是配置 Composer 直通块或做整改/升级时 |
| [`references/new-pbc.md`](../.agents/skills/i3-pbc/references/new-pbc.md) | 首次安装技能包、用 `suppliers.json` 跑通端到端演练、正式项目 AI 对话模板、本地 Compose 联调、浏览器验收、Spec Kit 二期开发与 V4 直通 | 新同事首次上手、搭建独立新建工作区、或需要查看标准 AI 提示词与排障表时 |
| [`references/relational-queries.md`](../.agents/skills/i3-pbc/references/relational-queries.md) | 复杂跨表查询五问法、权限与筛选/分页/汇总一致性、一对多防放大（`EXISTS` 与先聚合后关联）、默认不缓存原则与反例设计 | 设计多表关联列表、成员权限、汇总报表或导出功能前必读 |
| [`references/contract.md`](../.agents/skills/i3-pbc/references/contract.md) | 输入契约 JSON 所有必填/可选字段约束、OpenAPI 响应约定、`unique` 字段行为、AI 扩展检查点（会话、缓存 TTL、Outbox、BigDecimal 金额等） | 编写或排错 `pbc.json` 初始输入契约、核对生成器能力边界时 |

### 2.4 `scripts/` 11 个 Python 脚本签名与单测命令

> 所有脚本均位于 `.agents/skills/i3-pbc/scripts/`，仅需 Python 3.9+ 标准库。建议执行时统一加 `python3 -B`，避免在仓库生成 `__pycache__` 污染 Git 工作区。

| 脚本文件 | 类型 | 精确职责 | CLI 签名 / 调用方式 |
|---|---|---|---|
| [**`generate.py`**](../.agents/skills/i3-pbc/scripts/generate.py) | 主入口 CLI | 从冻结 JSON 契约生成独立 PBC 工程（目标目录必须尚不存在，失败时自动清理半成品目录） | `python3 -B scripts/generate.py <contract.json> <output_dir> [--prototype <html_dir>] [--v5]` |
| [**`preview.py`**](../.agents/skills/i3-pbc/scripts/preview.py) | 本地增量 CLI | 读取已有工程（自动跳过 `.git`/`target`/`node_modules`/`dist`/`__pycache__`），调用 `increment.apply()` 并将**仅发生变化/新增的文件**输出到工程外的新目录供审查合并 | `python3 -B scripts/preview.py <project_dir> <story_contract.json> <preview_out_dir>` |
| [**`increment.py`**](../.agents/skills/i3-pbc/scripts/increment.py) | 增量引擎 CLI / 模块 | 接受内存文件映射与单条增量契约，输出增量补丁 JSON（支持 `edit`/`date`/`member`/`amount`、自动路由 `amend.py` 与 `values.py`，不执行目标工程脚本） | 通过 stdin/stdout 管道调用（Composer 直通使用）：<br>`python3 -B scripts/increment.py < req.json`（stdin 为 `{"files":{...},"contract":{...}}`） |
| [**`amend.py`**](../.agents/skills/i3-pbc/scripts/amend.py) | 内部模块 | 由 `increment.py` 在检测到 `maxLength`（1–199）时调用：对最近一次 `edit` 增量执行去空白 + 收紧长度整改，保留历史 SQL 与原计划，生成 `amendment.json` 并补齐优雅停机配置 | 无独立 CLI，由 `increment.apply()` 自动触发 |
| [**`values.py`**](../.agents/skills/i3-pbc/scripts/values.py) | 内部模块 | 由 `increment.py` 自动调用：为 `amount`/`date` 增量注入 `JsonNode` 严格类型解析、`INVALID_<NAME>_VALUE`（HTTP 400）、前端 `data-testid` 标记及反例测试；对旧模板生成的同类 Story 支持按原契约无损升级并写 `values-upgrade.json` | 无独立 CLI，由 `increment.apply()` 自动触发 |
| [**`mybatis.py`**](../.agents/skills/i3-pbc/scripts/mybatis.py) | 内部模块 | 由 `generate.py --v5` 调用：安装 `mybatis/` 下模板、向 `pom.xml` 注入 MyBatis-Plus 3.5.7、改写 `pbc.yaml` 为 `access: mybatis-plus`，并在 `Application.java` 注入禁用雪花 ID 的 Bean | 无独立 CLI，由 `generate.py --v5` 调用 |
| [**`artifacts.py`**](../.agents/skills/i3-pbc/scripts/artifacts.py) | 内部模块 | 由 `generate.py` 调用：从契约派生 `database/{demo,fixtures}/dataset.json`、`contracts/openapi/api.json`、`contracts/schemas/item.json`、`contracts/events/*.json` 及 `docs/` 下的 PRD/数据字典/验收追溯表 | 无独立 CLI，由 `generate.py` 调用 |
| [**`v4.py`**](../.agents/skills/i3-pbc/scripts/v4.py) | 内部模块 | 由 `generate.py` 调用：安装 `bundle/` 中的 10 个 Spec Kit 技能与 `.specify/`，校验 8 个 PBC 技能齐全，生成 `integrations.yaml`、`.specify/feature.json`，并在声明 `integrationProfile: "project-approval"` 时装配 `extensions/approval/` | 无独立 CLI，由 `generate.py` 调用 |
| [**`prototype.py`**](../.agents/skills/i3-pbc/scripts/prototype.py) | 内部模块 | 由 `generate.py --prototype` 调用：校验并归档独立静态 HTML 原型（白名单后缀、禁符号链接）至 `docs/prototype/original/`，生成带 SHA-256 与视口阈值（`[1360,820]`/`[390,844]`、`maxDiffRatio: 0.005`）的 `manifest.json` 及初稿 `mapping.json` | 无独立 CLI，由 `generate.py --prototype` 调用 |
| [**`test_generate.py`**](../.agents/skills/i3-pbc/scripts/test_generate.py) | 单元测试（10 用例） | 验证新工程生成、只读/可写裁剪、`unique` 409、OA 审批装配、安全反例与 18 技能包完整性 | `python3 -B .agents/skills/i3-pbc/scripts/test_generate.py` |
| [**`test_increment.py`**](../.agents/skills/i3-pbc/scripts/test_increment.py) | 单元测试（5 用例） | 验证 4 条增量顺序演进、冲突拦截、`preview.py` 保留手改、`maxLength` 整改与旧模板值校验升级 | **无 `__main__` 入口**，需用 `unittest` 运行（见下方统一命令） |

**运行套件全部 15 条单元测试的标准命令**（仓库根目录执行，耗时 < 1 秒）：

```bash
python3 -B -m unittest discover -s .agents/skills/i3-pbc/scripts -p 'test_*.py' -v
```

### 2.5 `examples/` 8 个官方样例文件用途

| 样例路径 | 类型 | 用途说明 |
|---|---|---|
| [`examples/v5-project.json`](../.agents/skills/i3-pbc/examples/v5-project.json) | V5 初始契约 | **V5 首选参考蓝本**：项目管理（`US-01`），可写、含 6 字段、`budget` 整数汇总、`ranges` 校验、3 角色（`director`/`manager`/`viewer`）、8 条夹具、4 条验收用例，且开启 `"unique": "code"`（生成 `V004__unique_key.sql`） |
| [`examples/v5-increments.json`](../.agents/skills/i3-pbc/examples/v5-increments.json) | V5 增量数组 | **V5 多 Story 演练蓝本**：包含 4 条依次依赖 `US-01` 的增量 Story——`US-02`（`modify`/`edit` 项目名称编辑）、`US-03`（`extend`/`member` 项目成员子表）、`US-04`（`extend`/`amount` 预算明细子表）、`US-07`（`modify`/`date` 预计完成日期） |
| [`examples/suppliers.json`](../.agents/skills/i3-pbc/examples/suppliers.json) | 新手入门契约 | 供应商名录（`SUP-001`），最精简的可写双角色样例（`director`/`buyer`），无外部集成，适合新同事 10 分钟跑通建项与验收 |
| [`examples/projects.json`](../.agents/skills/i3-pbc/examples/projects.json) | 只读契约 | 项目清单（`EXAMPLE-01`），`writers: []` 只读样例，用于验证只读模式下不生成 `CommandService`、`Outbox.java` 与 `pubsub.yaml` |
| [`examples/tickets.json`](../.agents/skills/i3-pbc/examples/tickets.json) | 最小可写契约 | 维修工单（`EXAMPLE-02`），极简双字段可写样例，常用于验证可写模式下的事件与部署组件生成 |
| [`examples/project-management.json`](../.agents/skills/i3-pbc/examples/project-management.json) | OA 集成契约 | 显式声明 `"integrationProfile": "project-approval"` 的项目管理完整样板，用于演示企业 OA 审批扩展（含 Mock OA 与 Webhook 回调测试）；**其他真实业务切勿直接照搬该字段** |
| [`examples/project-prototype/index.html`](../.agents/skills/i3-pbc/examples/project-prototype/index.html) | 静态 HTML 原型 | 配合 `project-management.json` 与 `--prototype` 演示原型归档与视觉比对的静态页面基准 |
| [`examples/project-prototype/layout.css`](../.agents/skills/i3-pbc/examples/project-prototype/layout.css) | 原型样式表 | 与上述 `index.html` 配套的本地静态样式资源 |

---

## 第 3 章：最终生成 PBC 工程的完整目录结构与每个目录用途

### 3.1 生成工程完整目录树（初始 V5 与叠加增量对比）

基于 `examples/v5-project.json` 生成的**初始 V5 工程**包含 **108 个目录、136 个文件**；按 `examples/v5-increments.json` 依次应用 4 条 Story（`US-02`、`US-03`、`US-04`、`US-07`）后，演进为 **126 个目录、181 个文件**（净增 **18 个目录、45 个文件**，修改 **7 个**初始文件）。

下方目录树合并展示了初始 V5 完整骨架与 4 条增量后的典型演进结构（图例：`[+US-xx]` 表示对应增量 Story 新增，`[~增量修改]` 表示增量过程按锚点更新的既有文件）：

```text
<pbc-project>/                                    # 初始 108 目录 / 136 文件；4 条增量后 126 目录 / 181 文件
├── .agents/skills/                               # 工程内置 18 个技能：10 个 speckit-* + 8 个 i3-pbc*（不含新建脚本）
│   ├── i3-pbc/SKILL.md                           # 工程内增量路由总控
│   ├── i3-pbc-{acceptance,backend,database,frontend,incremental,integration,prototype}/SKILL.md
│   └── speckit-{analyze,checklist,clarify,constitution,converge,implement,plan,specify,tasks,taskstoissues}/SKILL.md
├── .specify/                                     # Spec Kit 规格驱动引擎
│   ├── feature.json                              # 当前活跃特性指针（如 specs/001-project）
│   ├── init-options.json / integration.json      # Spec Kit 初始化与客户端集成元数据
│   ├── integrations/codex.manifest.json          # 10 个 Spec Kit 技能 SHA-256 校验清单
│   ├── memory/constitution.md                    # 本 PBC 独立项目宪法（6 条核心原则）
│   ├── scripts/bash/                             # check-prerequisites.sh / common.sh / create-new-feature.sh / setup-{plan,tasks}.sh
│   ├── templates/                                # spec / plan / tasks / checklist / constitution 模板
│   └── workflows/                                # speckit/workflow.yml 与 workflow-registry.json
├── backend/                                      # Java 21 + Spring Boot 3.3.5 + MyBatis-Plus 3.5.7 后端
│   ├── pom.xml                                   # Maven 依赖与资源打包规则（前端 dist -> static，common SQL -> db/migration/common）
│   └── src/
│       ├── main/
│       │   ├── java/pbc/
│       │   │   ├── Application.java              # 启动入口（/healthz + 显式禁用雪花 ID Bean）
│       │   │   ├── infrastructure/               # 跨模块共享基础设施
│       │   │   │   ├── dapr/Dapr.java            # [~增量修改] Dapr State/PubSub HTTP 客户端（增量追加 publishChange）
│       │   │   │   ├── messaging/Outbox.java     # [~增量修改] 每 3 秒扫描 pbc_outbox 派发事件（增量支持 event_type 路由）
│       │   │   │   └── security/SessionController.java  # PBKDF2-HMAC-SHA256 登录与 HttpSession 主体解析
│       │   │   ├── shared/exception/ApiErrors.java      # 全局异常映射（400/403/404）
│       │   │   └── modules/                      # 按业务领域分包（ArchUnit 严格隔离）
│       │   │       ├── project/                  # 初始主模块（modify 类增量落入此模块）
│       │   │       │   ├── api/ProjectFacade.java               # 跨模块唯一公开门面
│       │   │       │   ├── controller/
│       │   │       │   │   ├── ProjectController.java           # 列表/详情/新增 + DuplicateKey->409
│       │   │       │   │   ├── ProjectNameChangeController.java            # [+US-02 modify/edit]
│       │   │       │   │   └── ProjectExpectedEndDateChangeController.java # [+US-07 modify/date]
│       │   │       │   ├── domain/
│       │   │       │   │   ├── Project.java                     # 纯领域实体 record（零 Spring 依赖）
│       │   │       │   │   └── ProjectAccessPolicy.java         # 纯角色可见范围与写入权限策略
│       │   │       │   ├── dto/
│       │   │       │   │   ├── request/{CreateProjectRequest,ProjectQueryRequest}.java
│       │   │       │   │   └── response/{ProjectPageResponse,ProjectResponse}.java
│       │   │       │   ├── event/ProjectCreatedEvent.java       # 领域事件载荷（含 eventId）
│       │   │       │   ├── mapper/ProjectMapper.java            # Domain <-> Response DTO 转换
│       │   │       │   ├── repository/
│       │   │       │   │   ├── ProjectQueryRepository.java      # 查询仓储接口
│       │   │       │   │   ├── ProjectRepository.java           # 写入仓储接口（只读模块省略）
│       │   │       │   │   ├── mybatis/                         # [V5] MyBatis-Plus 实现（V4 为 jdbc/）
│       │   │       │   │   │   ├── ProjectRecord.java           # @TableName + @TableId(IdType.INPUT) 持久化对象
│       │   │       │   │   │   ├── ProjectSqlMapper.java        # extends BaseMapper<ProjectRecord>
│       │   │       │   │   │   ├── ProjectQueries.java          # 排序白名单校验 + 调用 XML 查询
│       │   │       │   │   │   └── ProjectWrites.java           # BaseMapper 插入 + 同事务写 pbc_outbox
│       │   │       │   │   ├── ProjectNameChangeRepository.java            # [+US-02]
│       │   │       │   │   └── ProjectExpectedEndDateChangeRepository.java # [+US-07]
│       │   │       │   └── service/
│       │   │       │       ├── ProjectCommandService.java       # 写服务（@Transactional）
│       │   │       │       ├── ProjectQueryService.java         # [~增量修改] 读服务（实现 Facade，首条增量后关闭详情缓存）
│       │   │       │       ├── ProjectNameChangeService.java               # [+US-02]
│       │   │       │       └── ProjectExpectedEndDateChangeService.java    # [+US-07]
│       │   │       ├── member/                   # [+US-03 extend/member 独立新模块]
│       │   │       │   └── {controller,repository,service}/ProjectMemberChange*.java
│       │   │       └── allocation/               # [+US-04 extend/amount 独立新模块]
│       │   │           └── {controller,repository,service}/ProjectAllocationChange*.java
│       │   └── resources/
│       │       ├── application.yml               # 数据源环境变量、优雅停机、Jackson 严格反序列化、Cookie 策略、Dapr 端口
│       │       └── mapper/                       # [V5] MyBatis XML 映射目录
│       │           ├── project/
│       │           │   ├── ProjectSqlMapper.xml                     # 共用 visible/filtered SQL 片段、#{...} 参数化与白名单排序
│       │           │   ├── ProjectNameChangeRepository.xml          # [+US-02]
│       │           │   └── ProjectExpectedEndDateChangeRepository.xml # [+US-07]
│       │           ├── member/ProjectMemberChangeRepository.xml     # [+US-03]
│       │           └── allocation/ProjectAllocationChangeRepository.xml # [+US-04]
│       └── test/java/pbc/
│           ├── ModuleBoundaryTest.java           # ArchUnit 1.3.0 五重编译期包边界守卫
│           ├── ProjectTest.java                  # 按契约 cases 生成的权限/查询/唯一冲突/写入集成测试
│           └── Project{Name,Member,Allocation,ExpectedEndDate}ChangeTest.java  # [+US-02/03/04/07]
├── frontend/                                     # Vue 3.5.13 + TypeScript 5.9.3 + Vite 6.0.7 前端
│   ├── index.html / package.json / package-lock.json / tsconfig.json / vite.config.ts
│   └── src/
│       ├── App.vue / main.ts / styles/main.css   # 应用外壳与基础样式
│       ├── infrastructure/http/request.ts        # 统一同源 fetch 封装（cache: no-store 与状态码语义化）
│       └── modules/
│           ├── project/                          # 初始业务模块前端
│           │   ├── api/projectApi.ts             # 接口调用封装
│           │   ├── components/
│           │   │   ├── CreateForm.vue            # 新增弹窗表单（只读模块省略）
│           │   │   ├── ProjectTable.vue          # 数据表格组件
│           │   │   ├── ProjectNameChange.vue            # [+US-02]
│           │   │   └── ProjectExpectedEndDateChange.vue # [+US-07]
│           │   ├── composables/useProjectList.ts # 分页/筛选/排序/权限状态组合函数
│           │   ├── types/project.ts              # 前后端对齐的 TS 接口定义
│           │   └── views/ProjectList.vue         # [~增量修改] 主列表视图（增量自动挂载子面板组件）
│           ├── member/components/ProjectMemberChange.vue     # [+US-03]
│           └── allocation/components/ProjectAllocationChange.vue # [+US-04]
├── database/                                     # Flyway 正式迁移与测试/演示数据严格隔离区
│   ├── README.md                                 # 迁移与数据隔离维护约定
│   ├── migrations.lock.json                      # [~增量修改] 正式迁移文件 SHA-256 锁定清单
│   ├── migrations/common/                        # 唯一进入正式 JAR 的 SQL 目录
│   │   ├── V001__business.sql                    # 建 pbc_principal、业务主表 biz_<slug>、pbc_outbox（可写时）
│   │   ├── V002__scope_directory.sql             # 建范围展示表 pbc_scope 及联合索引 idx_scope_id
│   │   ├── V003__record_created_time.sql         # 追加可空 created_at 列
│   │   ├── V004__unique_key.sql                  # 可选（契约声明 unique 时生成唯一索引 uq_f_<col>）
│   │   ├── V20261217090000__US_02_name.sql       # [+US-02] 首次增量自动追加 pbc_outbox.event_type
│   │   ├── V20261217090100__US_03_member.sql     # [+US-03] 建子表 biz_member 及外键索引
│   │   ├── V20261217090200__US_04_allocation.sql # [+US-04] 建子表 biz_allocation 及外键索引
│   │   └── V20261217090300__US_07_expected_end_date.sql # [+US-07] 主表追加可空 DATE 列
│   ├── demo/{dataset.json,init-local.sh}         # 本地演示数据与隔离容器初始化脚本（严禁进正式 JAR）
│   ├── fixtures/dataset.json                     # 自动化浏览器回归测试数据集（严禁进正式 JAR）
│   ├── reference/README.md                       # 正式字典数据的评审来源说明（不进 JAR）
│   └── performance/README.md                     # 独立压测指南（不进 JAR）
├── contracts/                                    # 机器可读契约
│   ├── openapi/api.json                          # [~增量修改] OpenAPI 3.0.3 完整接口与安全契约
│   ├── events/                                   # 事件载荷契约（projects.created.json + [+增量新增 4 份事件契约]）
│   └── schemas/                                  # item.json + integration-{catalog,binding}.schema.json
├── dapr/components/{cache.yaml,pubsub.yaml}      # 本地 Compose 专用 Dapr 组件（只读模块无 pubsub.yaml）
├── deploy/                                       # 生产容器与 Kubernetes 多环境部署模板
│   ├── ENVIRONMENTS.md                           # 客户环境绑定、凭据注入与迁移演练规范
│   ├── bindings/local/integrations.yaml          # 本地外部依赖绑定清单
│   ├── components/{cache,pubsub,kustomization}.yaml  # 生产 Dapr 组件（通过 K8s Secret 引用凭据）
│   ├── docker/Dockerfile                         # 生产镜像（eclipse-temurin:21-jre，非 root 用户 10001）
│   └── kubernetes/{base,overlays/{test,staging,production}}/ # Kustomize 基础与三环境覆盖配置
├── docs/                                         # 可追溯交付文档
│   ├── requirements/PRD.md                       # 角色权限与需求摘要
│   ├── architecture/AD.md                        # 分层架构、缓存与 Outbox 一致性说明
│   ├── database/data-dictionary.md               # API 字段与表列映射字典
│   ├── acceptance/traceability.md                # AC 编号、case 账号、可见 ID 与 Java 测试追溯表
│   ├── decisions/001-integration.md              # 集成架构决策记录
│   ├── integrations/README.md                    # 外部系统联调状态记录
│   └── story-index.json                          # [+US-02 新增，后续增量更新] 多 Story 增量索引台账
├── specs/                                        # Spec Kit 特性规格目录
│   ├── 001-project/{spec.md,plan.md,tasks.md}    # 初始 Story 规格、计划与任务
│   └── {002-name,003-member,004-allocation,007-expected_end_date}/{spec.md,story.json,plan.json} # [+增量新增]
├── scripts/                                      # 工程内置构建、迁移、快照、灌数与集成校验脚本（6 文件）
│   └── {build.sh,ci.sh,migrations.py,schema.py,seed.py,validate-integrations.py}
├── tests/                                        # 守卫、目录校验、Playwright E2E 与视觉比对脚本
│   ├── integration/{check_guards.py,check_catalog.py}
│   ├── e2e/verify.cjs
│   └── visual/compare.cjs
├── AGENTS.md / README.md / RUN.md                # AI 工程总约定、项目导航、本地构建与验收手册
├── pbc.yaml                                      # [~增量修改] 工程元数据（V5 声明 access: mybatis-plus）
├── pbc.json                                      # 初始脚手架冻结契约输入（增量后保持原样不覆盖）
├── compose.yaml                                  # 本地 MySQL 8 + Redis 7 + App + Dapr 隔离联调编排
├── integrations.yaml                             # 企业外部依赖目录清单（i3/v1 IntegrationCatalog）
└── .env.example / .gitignore / .dockerignore     # 环境变量示例与忽略规则
```

### 3.2 根目录元文件与 AI 协作目录

| 文件 / 目录 | 职责说明 | 研发修改边界 |
|---|---|---|
| **`AGENTS.md`** | 生成工程内 AI 助手的最高级工程约定（模块入口、分层、迁移、CI、Spec Kit 路由） | 架构或协作约定变更时同步维护，不可删除 |
| **`README.md` / `RUN.md`** | 项目文档导航，以及本地构建、独立 Compose 启动、`seed.py` 灌数、Playwright 验收与环境回收操作指令 | 业务扩展新增联调步骤时同步更新 `RUN.md` |
| **`pbc.yaml`** | 机器可读工程元数据：声明 `architecture.persistence.access`（`mybatis-plus` 或 `jdbc`）、`modules`、`capabilities`、`verification` 命令等 | 新增模块（`extend`）或调整缓存/消息能力时同步更新；增量脚本会自动维护 |
| **`pbc.json`** | 初始脚手架冻结契约快照，部分测试脚本（如 `verify.cjs`、`validate-integrations.py`）会读取其中的 `slug`、`fields`、`roles` | 仅作初始基线记录，**不要通过重新运行 `generate.py` 覆盖整个工程** |
| **`compose.yaml`** | 本地专用隔离联调编排：MySQL 8 与 Redis 7 均使用 `tmpfs` 内存盘且不暴露宿主机端口，App 仅绑定 `127.0.0.1:${PBC_PORT:-18080}` | 仅限本地开发/验收；新增本地外部 Mock 服务（如 OA）时在此追加 |
| **`integrations.yaml`** | 企业外部依赖目录（JSON 兼容 YAML，遵循 `contracts/schemas/integration-catalog.schema.json`） | 接入任何外部系统必须在此登记并运行 `scripts/validate-integrations.py` |
| **`.agents/skills/`** | 随工程分发的 **18 个内置技能**（10 个 `speckit-*` + 8 个 `i3-pbc*`），纳入 Git 管理，团队成员克隆工程即可获得统一 AI 能力 | 保留在业务仓库中，不把外置生成器脚本拷贝进来 |
| **`.specify/`** | Spec Kit 工作流引擎，含独立宪法 `.specify/memory/constitution.md`、当前特性指针 `.specify/feature.json` 与 bash 脚本 | 切特性目录时可通过 `SPECIFY_FEATURE_DIRECTORY` 指定 |

### 3.3 `backend/`：Java 21 后端分层与边界

后端代码位于 `backend/src/main/java/pbc/`，采用**模块化单体 + 严格分层**架构：

1. **`Application.java`**：Spring Boot 启动类，提供 `/healthz`（执行 `SELECT id FROM biz_<slug> WHERE 1=0` 探活数据库）及 `ADDR` 环境变量解析。**V5 工程中额外注入 `IdentifierGenerator explicitIds()` Bean**，显式禁用 MyBatis-Plus 默认雪花 ID，强制业务显式传入主键。
2. **`infrastructure/`（共享基础设施，跨模块复用）**：
   - `dapr/Dapr.java`：封装 Dapr HTTP Sidecar（默认 `http://127.0.0.1:3500`，连接超时 1s、读取超时 2s），提供 `read()` / `cache()`（TTL 30s）与 `publish()`（V5 增量后追加 `publishChange()` 支持按 `event_type` 动态路由主题）。
   - `messaging/Outbox.java`：定时任务（`@Scheduled(fixedDelay = 3000)`，受 `pbc.dispatch` 开关控制，默认开启），每次取 `pbc_outbox` 前 50 条发往 Dapr Pub/Sub，发布成功后才删除记录（At-Least-Once 语义，消费端按 `eventId` 去重）。
   - `security/SessionController.java`：提供 `POST /api/i3-session/login` 与 `/logout`，采用 `PBKDF2WithHmacSHA256`（600,000 次迭代，防时序探测常量时间比对）核验 `pbc_principal`，登录态存于 `HttpSession`（Cookie 名 `PBC_biz_<slug>`，`SameSite=Strict`），每次请求均实时查库读取当前 `Principal(role, scope)`。
3. **`shared/exception/ApiErrors.java`**：全局 `@RestControllerAdvice`，统一将 `IllegalArgumentException` → `400`、`SecurityException` → `403`、`NoSuchElementException` → `404`。
4. **`modules/<域>/`（每个业务域独立分包，严禁跨包越界访问）**：
   - `api/`：跨模块**唯一公开门面**（如 `ProjectFacade`），供本模块 Controller 及其他模块 Service 调用。
   - `controller/`：Java `record` 控制器，仅管 HTTP 路由、`@Valid` 入参校验、调用 `SessionController.principal(request)` 取可信主体、返回 `CacheControl.noStore()` 及 `X-Can-Create` 头，以及局部异常映射（如唯一键冲突 `DuplicateKeyException` → `409`，数值/日期非法 → `400`）。
   - `service/`：**读写分离**——`CommandService` 负责 `@Transactional` 写入与授权检查；`QueryService` 实现 `api/*Facade`，在 `@Transactional(readOnly = true, isolation = REPEATABLE_READ)` 下保证分页列表与总数/汇总同快照一致。
   - `domain/`：纯领域模型（如 `Project` record）与权限策略（如 `ProjectAccessPolicy`），**零 Spring 依赖**。
   - `dto/request/` 与 `dto/response/`：请求白名单 DTO（配合 `application.yml` 中 `fail-on-unknown-properties: true` 拒绝未知字段）与显式输出响应 DTO。
   - `mapper/`：Domain 与 DTO 间的显式转换器（如 `ProjectMapper`）。
   - `event/`：领域事件定义（如 `ProjectCreatedEvent`，包含 `eventId` 与业务 `id`）。
   - `repository/` 与 `repository/mybatis/`（V5）：
     - `repository/` 放面向领域的抽象接口（`ProjectQueryRepository`、`ProjectRepository`）以及增量 Story 的独立 Mapper 接口；
     - `repository/mybatis/` 放 V5 MyBatis-Plus 持久化实现：`Record`（`@TableName`、`@TableId(type = IdType.INPUT)`）、`SqlMapper`（`extends BaseMapper<Record>`）、`Queries`（白名单排序校验后委托 XML）与 `Writes`（`BaseMapper.insert` + `JdbcTemplate` 同事务写 `pbc_outbox`）。（V4 工程为 `repository/jdbc/`。）
   - `port/`（按需，外部集成时新增）：业务侧定义的外部能力接口（如 `ApprovalPort`），由 `pbc.integrations.<能力>.<提供方>` 实现。
5. **`resources/mapper/<域>/*.xml`（V5）**：复杂查询（`<sql id="visible">`、`<sql id="filtered">`、`totals`、`page`、`detail`）及增量 Story 的 SQL 映射文件，全部参数使用 `#{...}` 预编译占位符。
6. **`src/test/java/pbc/`**：`ModuleBoundaryTest.java`（ArchUnit 5 重架构测试）及各模块按冻结验收用例生成的集成测试（`ProjectTest.java` 与各增量 `*ChangeTest.java`）。

### 3.4 `frontend/`：Vue 3 前端模块化结构

前端代码位于 `frontend/src/`，构建产物 `frontend/dist/` 由 Maven 自动打包进 Spring Boot JAR 的 `static/` 目录，同源托管，无跨域 Cookie 问题：

| 路径 | 职责与改代码边界 |
|---|---|
| `src/infrastructure/http/request.ts` | 统一同源 `fetch` 客户端（GET 强制 `cache: 'no-store'`，POST 统一 JSON，映射 400/403/409 语义错误 `HttpError`）。**所有模块 API 必须统一经此调用** |
| `src/modules/<域>/types/` | 与 `contracts/openapi/api.json` 严格对齐的 TypeScript 数据结构 |
| `src/modules/<域>/api/` | 仅封装 HTTP 请求与参数编码，不含 UI 状态 |
| `src/modules/<域>/composables/` | 封装列表查询、分页、排序、关键词筛选、加载/错误/空态与 `X-Can-Create` 写权限标志 |
| `src/modules/<域>/components/` | 表格、新增表单、以及增量扩展出的独立交互面板（如 `ProjectNameChange.vue`、`ProjectAllocationChange.vue`） |
| `src/modules/<域>/views/` | 业务主视图，组装组件并响应事件；切换角色/退出登录时必须清空本地私有数据 |
| `src/styles/main.css` | 全局基础样式；有静态原型时优先在组件内保留原型类名与样式，避免修改全局样式破坏原型保真度 |

### 3.5 `database/`：Flyway 迁移与测试数据隔离

| 路径 | 用途说明 | 是否进入正式 JAR |
|---|---|---|
| **`database/migrations/common/`** | Flyway 正式迁移脚本：初始含 `V001__business.sql`、`V002__scope_directory.sql`、`V003__record_created_time.sql`（及可选 `V004__unique_key.sql`），后续全部为 `V<14位UTC时间>__<任务号>_<说明>.sql` | **是**（Maven 仅打包 `V*__*.sql` 到 `BOOT-INF/classes/db/migration/common/`） |
| **`database/migrations.lock.json`** | `migrations/common/*.sql` 的 SHA-256 校验锁清单，防止篡改或删除已发布迁移 | 否（仅用于 CI/构建校验） |
| **`database/reference/`** | 经客户确认的正式字典/编码评审来源文档（变更须走版本化迁移，严禁放演示账号） | 否 |
| **`database/demo/`** | 本地演示数据集 `dataset.json` 与隔离容器初始化脚本 `init-local.sh`（创建 `local_guard.environment` 标记库与仅本容器 socket 可登的 `pbc_seed` 账号） | **严禁进入正式制品** |
| **`database/fixtures/`** | 浏览器自动化验收数据集 `dataset.json`（与 `demo/` 独立维护） | **严禁进入正式制品** |
| **`database/performance/`** | 独立压测指南（构造代表性样本采集执行计划与 P95） | 否 |

> **隔离强制检查**：`scripts/migrations.py check --jar <jar>` 会扫描最终 JAR 内全部条目，一旦发现 `demo`、`fixtures`、`prototype`、`tests`、`performance`、`pbc.json`、`seed.sql`、`data.sql` 或非批准路径下的 `.sql`，以及前端静态资源中的 `fixture-only`/`pbc_seed` 标记，立即阻断构建！

### 3.6 其余工程目录详解（`contracts/`、`dapr/`、`deploy/`、`docs/`、`specs/`、`scripts/`、`tests/`）

- **`contracts/`**：机器可读契约源，包含 `openapi/api.json`（OpenAPI 3.0.3，前后端与联调唯一接口基准）、`events/*.json`（CloudEvent `data` 载荷契约）与 `schemas/`（`item.json` 及 `integrations.yaml` 校验用的两份 JSON Schema）。
- **`dapr/components/`**：本地 `compose.yaml` 专用 Dapr Redis 组件配置（`cache.yaml`、`pubsub.yaml`，含空密码与本地 `redis:6379`，**严禁用于客户生产**）。
- **`deploy/`**：生产容器化与多环境部署资产，含 `Dockerfile`（非 root 用户 `10001`）、`components/`（通过 K8s Secret 引用凭据的 Dapr 组件）、`kubernetes/base/` + `overlays/{test,staging,production}/`、`bindings/local/integrations.yaml` 与 `ENVIRONMENTS.md`（详细说明客户机房/云上/裸机 Secret 绑定及停写排空 Outbox 迁移演练步骤）。
- **`docs/`**：可追溯业务与技术文档，含 `requirements/PRD.md`、`architecture/AD.md`、`database/data-dictionary.md`、`acceptance/traceability.md`、`decisions/001-integration.md`、`integrations/README.md`，以及 V5 增量后自动维护的 `story-index.json`（和启用原型时的 `docs/prototype/{original,manifest.json,mapping.json}`）。
- **`specs/`**：Spec Kit 特性规格目录。初始为 `001-<模块>/`（`spec.md`、`plan.md`、`tasks.md`），每次 V5 增量追加 `NNN-<资源名>/`（`spec.md`、`story.json`、`plan.json`，以及整改/升级时的 `amendment.json` / `values-upgrade.json`）。
- **`tests/`**：自动化验证脚本集：
  - `tests/integration/check_guards.py`：在临时副本反向验证迁移篡改、版本号冲突、空迁移、非法 JAR 打包与非本地 `seed.py` 均能被正确拦截；
  - `tests/integration/check_catalog.py`：在临时副本正反验证 `integrations.yaml` 与环境绑定校验器；
  - `tests/e2e/verify.cjs`：Playwright 浏览器全流程 E2E 验收（未登录 403、逐账号登录核对分页/汇总/单元格/详情、越权详情 404、空态搜索、可写账号新增 201 闭环）；
  - `tests/visual/compare.cjs`：基于 `docs/prototype/manifest.json` 离线渲染静态原型基准并与真实页面逐像素 Diff（输出至 `EVIDENCE` 环境变量指定目录，默认 `visual-results/`）。
- **`scripts/`（生成工程内置的 6 个运维/研发脚本速查）**：

| 脚本 | 精确 CLI 用法 | 作用说明 |
|---|---|---|
| `scripts/build.sh` | `sh scripts/build.sh` | 串联执行：依赖清单校验 → 迁移检查 → 前端 `npm ci && npm run build` → 后端 `mvn clean package` → 正式 JAR 迁移与隔离检查 |
| `scripts/ci.sh` | `sh scripts/ci.sh <目标分支SHA或ref>` | 合并前试合并门禁：基于目标基线提交校验迁移历史 → `check_guards.py` → `check_catalog.py` → `build.sh` |
| `scripts/migrations.py` | `python3 scripts/migrations.py {new <描述>\|record\|check} [--base <ref>] [--jar <jar>]` | 分配 UTC 迁移草稿（`new`）、登记 SHA-256 锁（`record`）、校验历史与 JAR 制品（`check`） |
| `scripts/schema.py` | `python3 scripts/schema.py [--check]` | 启动**无网络、无挂载临时 `mysql:8.0` 容器**重放全部已审核迁移，导出 `database/schema/current.sql` 与 `tables.json`（`--check` 校验快照是否过期） |
| `scripts/seed.py` | `python3 scripts/seed.py {fixtures\|demo}` | 仅向本机 Unix socket 上名称与 `local_guard` 均匹配的临时 Compose MySQL 装载测试数据，并向 stdout 输出随机临时密码 |
| `scripts/validate-integrations.py` | `python3 scripts/validate-integrations.py [--binding <yaml>] [--environment <env>]` | 按 JSON Schema 校验 `integrations.yaml` 与环境绑定；非 `local` 环境强制拒绝 `mock`、拒绝 `oa:8090` 并要求 REST 端点为 HTTPS |

---

## 第 4 章：研发同事如何使用（分场景完整实战手册）

### 4.1 环境前置依赖

| 使用阶段 | 必需工具与版本要求 |
|---|---|
| **仅运行 Skill 生成器 / 预览增量 / 跑套件单测** | **Python 3.9+**（无需 `pip install` 任何第三方包） |
| **本地编译与运行后端/前端单测** | **JDK 21**、**Maven 3.9**、**Node.js 22+**、**npm** |
| **本地隔离联调与跨层验收** | **Docker Desktop / Docker Engine**（支持本机 Unix socket 与 **Docker Compose v2**）、**OpenSSL**、**curl**、**Playwright + Chromium** |

> 可通过以下命令一键核对本机环境：
> ```bash
> python3 --version && java -version && mvn -version && node -v && npm -v && docker compose version
> ```

### 4.2 获取与安装 Skill 套件

#### 方式 A：在 `i3-composer` 仓库内直接使用（推荐本仓成员）

在 `i3-composer` 仓库根目录打开 AI 助手即可自动发现 `.agents/skills/` 下的全部 8 个技能。先运行套件自检确认环境正常：

```bash
export SKILL_DIR="$PWD/.agents/skills/i3-pbc"
test -f "$SKILL_DIR/scripts/generate.py" && \
  python3 -B -m unittest discover -s "$SKILL_DIR/scripts" -p 'test_*.py' -v
```

预期看到 **15 tests OK**（`test_generate.py` 10 条 + `test_increment.py` 5 条）。

#### 方式 B：导出独立 V5 离线压缩包分发给跨项目同事

> **避坑提醒**：仓库中旧文档 [`docs/pbc-v4/README.md`](pbc-v4/README.md) 里的 `git archive` 命令只列了 7 个目录，**漏掉了 V5 新增的 `i3-pbc-incremental`**！如果直接抄旧命令打包，新同事安装后运行 `generate.py` 会报错 `请完整安装八个 i3-pbc 技能及 bundle`。请务必使用下方**修正后的 V5 完整 8 目录打包命令**：

```bash
dest=$(mktemp -d)
git archive --format=zip -o "$dest/i3-pbc-skills-v5.zip" HEAD:.agents/skills \
  i3-pbc i3-pbc-incremental i3-pbc-backend i3-pbc-frontend i3-pbc-database \
  i3-pbc-prototype i3-pbc-integration i3-pbc-acceptance
printf '%s\n' "$dest/i3-pbc-skills-v5.zip"
```

#### 方式 C：在其他项目 / 独立新建工作区安装（支持 Codex / Claude / WorkBuddy / Antigravity）

建议建立一个**专用的新建工作区目录**存放生成器套件（不要把带 `generate.py` 的全套生成器直接解压覆盖到已有的业务 PBC 仓库里）：

```bash
export FACTORY="$HOME/work/i3-pbc-factory"
mkdir -p "$FACTORY/.agents/skills"
unzip -q "$HOME/Downloads/i3-pbc-skills-v5.zip" -d "$FACTORY/.agents/skills"
cd "$FACTORY"
ls -1 .agents/skills
python3 -B -m unittest discover -s .agents/skills/i3-pbc/scripts -p 'test_*.py' -v
```

确认 `.agents/skills/` 下出现 **8 个并列的 `i3-pbc*` 目录**（注意不要多解压一层目录）且 15 条单测全部通过后，在对应客户端打开 `$FACTORY` 根目录即可调用：
- **Codex / Antigravity / WorkBuddy**：自动扫描工作区 `.agents/skills/`，对话中使用 `$i3-pbc` 等触发；
- **Claude Code**：若项目需要 `.claude/skills/`，可将这 8 个目录同步/软链至 `.claude/skills/` 后使用 `/i3-pbc` 触发。

---

### 4.3 场景一：从零新建一个 PBC 业务工程（V5 标准流程）

#### 第 1 步：准备输入契约 JSON

先核对业务需求，按 [`references/contract.md`](../.agents/skills/i3-pbc/references/contract.md) 编写一份冻结 JSON（可基于 [`.agents/skills/i3-pbc/examples/v5-project.json`](../.agents/skills/i3-pbc/examples/v5-project.json) 修改）。生成器采用**严格白名单校验**，存在未知键或缺少必填键会直接拒绝：

| 字段名 | 必填 | 格式与校验规则 | 示例（来自 `v5-project.json`） |
|---|---|---|---|
| `story` | 是 | 故事编号（正则 `[A-Za-z0-9_/-]{1,48}`） | `"US-01"` |
| `title` | 是 | 中文页面标题（纯文本标签，最多 80 字符） | `"项目管理"` |
| `entity` | 是 | Java 业务类名前缀（大驼峰，避开 Java/框架保留名） | `"Project"` |
| `slug` | 是 | 小写资源名（决定 `/api/{slug}`、表名 `biz_<slug>`、Dapr app-id、事件前缀；不可为 `i3-session` 或以 `-` 结尾） | `"projects"` |
| `fields` | 是 | 1–32 个字段：`[英文驼峰名, 中文标签, "text" \| "int"]`；表列为 `f_<小写字段名>`；`text` 限 200 字符，V5 禁止字段名与 `scopeName`/`createdAt` 重名 | `[["code","项目编号","text"], ["budget","预算（万元）","int"], ...]` |
| `roles` | 是 | 角色到数据范围的映射：`all`（看全部）或 `scope`（仅看本人 `scope_key`） | `{"director":"all","manager":"scope","viewer":"scope"}` |
| `writers` | 是 | 允许新增的角色数组（须为 `roles` 子集）；为空数组 `[]` 时生成只读模块（无 `CommandService`/`Outbox`/`pubsub.yaml`） | `["director","manager"]` |
| `fixtures` | 是 | 脱敏测试行：`[字符串id, scope_key, 各字段值...]`；存在 `scope` 角色时须至少包含 2 个不同范围 | `[["A","east","PR-026",...], ["B","south","PR-027",...]]` |
| `cases` | 是 | 验收用例：`[AC编号, 角色, 登录范围, 预期可见ID升序数组]`；覆盖每个角色，受限角色至少 1 组同时存在可见与不可见记录 | `[["AC1","director","east",["A","B",...]], ...]` |
| `summary` | 否 | 需汇总的单个 `int` 字段名（统计全部匹配行，空集为 `0`） | `"budget"` |
| `ranges` | 否 | `int` 字段的闭区间约束 `[min, max]` | `{"budget":[0,100000000],"progress":[0,100]}` |
| `scopes` | 否 | 范围键到中文展示名映射（写入 `pbc_scope`，仅展示不参与授权） | `{"east":"华东区","south":"华南区","north":"华北区"}` |
| `unique` | 否 | 仅可写模块可用的单个 `text` 字段名：自动生成 `V004__unique_key.sql` 唯一索引与 HTTP `409` 冲突映射 | `"code"` |
| `integrationProfile` | 否 | 仅支持 `"project-approval"`（限可写 `Project`/`projects` 且含文本 `name`），一般业务**不要填** | 省略 |

#### 第 2 步：执行生成命令

在新建工作区（如 `i3-composer` 根目录或 `$FACTORY`）执行。目标输出目录必须**尚不存在**：

```bash
export SKILL_DIR="$PWD/.agents/skills/i3-pbc"
export OUTPUT="$HOME/work/my-project-pbc"

# 1. V5 标准生成（默认推荐：MyBatis-Plus 3.5.7 + XML）
python3 -B "$SKILL_DIR/scripts/generate.py" \
  "$SKILL_DIR/examples/v5-project.json" "$OUTPUT" --v5

# 2. 若业务提供了静态 HTML 原型目录（含 index.html），附加 --prototype 归档并生成映射初稿
python3 -B "$SKILL_DIR/scripts/generate.py" \
  "$CONTRACT_JSON" "$OUTPUT" --v5 --prototype /path/to/prototype-dir

# 3. 仅在兼容旧 V4 Spring JDBC 基线时省略 --v5
python3 -B "$SKILL_DIR/scripts/generate.py" \
  "$SKILL_DIR/examples/suppliers.json" "$HOME/work/suppliers-v4"
```

> 注：新工程首版生成直接执行 `generate.py`；`preview.py` 用于**已有工程**做增量 Story 补丁预览（见 4.4 节）。

#### 第 3 步：本地构建与独立隔离启动联调

切换到生成的 PBC 工程根目录，在同一个干净终端内依次执行：

```bash
cd "$OUTPUT"

# 1. 核对工程技能与 Spec Kit 入口（预期技能数 = 18）
find .agents/skills -name SKILL.md | wc -l
.specify/scripts/bash/check-prerequisites.sh --paths-only --json

# 2. 完整构建（自动校验集成清单、迁移锁、编译前端、打包后端与校验正式 JAR 隔离）
sh scripts/build.sh

# 3. 启动独立隔离 Compose（开发手工演示可将 PBC_DATA_MODE 改为 demo）
export PBC_DATA_MODE=fixtures
export COMPOSE_PROJECT_NAME="pbc-$PBC_DATA_MODE-$(openssl rand -hex 5)"
export PBC_DB_PASSWORD=$(openssl rand -hex 24)
export PBC_SEED_PASSWORD=$(openssl rand -hex 20)
export PBC_PORT=18080
export BASE="http://127.0.0.1:$PBC_PORT"
docker compose up -d
curl --retry 25 --retry-all-errors --retry-delay 1 -fsS "$BASE/healthz"

# 4. 显式装载合成数据并获取一次性随机口令（切勿把口令粘入日志/工单）
PASS=$(python3 scripts/seed.py "$PBC_DATA_MODE") && export PASS
printf '%s\n' "$PASS"
```

浏览器打开 `http://127.0.0.1:18080`，使用 `case1`、`case2` 等账号（与 `docs/acceptance/traceability.md` 一一对应）及上述 `$PASS` 登录。服务端验证 `pbc_principal` 后下发 `SameSite=Strict` 的 `PBC_biz_<slug>` 会话 Cookie，列表响应头 `X-Can-Create` 控制前端是否渲染“新增”按钮。

#### 第 4 步：执行自动化守卫、快照、单测与 E2E 验收

```bash
# 1. 运行工程内置守卫、目录校验与迁移检查
python3 tests/integration/check_guards.py
python3 tests/integration/check_catalog.py
python3 scripts/validate-integrations.py
python3 scripts/migrations.py check

# 2. 运行后端 Maven 单元测试（含 ArchUnit ModuleBoundaryTest 与业务权限/冲突测试）
(cd backend && mvn test)

# 3. 导出/校验无网络临时 MySQL 8 结构快照（生成 database/schema/current.sql 与 tables.json）
python3 scripts/schema.py
python3 scripts/schema.py --check

# 4. 运行 Playwright 浏览器验收（若已有本地 Playwright/Chromium，可直接设置 NODE_PATH 和 CHROMIUM_PATH）
export PW_DIR=$(mktemp -d)
npm install --prefix "$PW_DIR" playwright
export NODE_PATH="$PW_DIR/node_modules"
"$PW_DIR/node_modules/.bin/playwright" install chromium
if [ -f docs/prototype/manifest.json ]; then node tests/visual/compare.cjs; fi
node tests/e2e/verify.cjs

# 5. 核对真实 MySQL 落库、Outbox 排空与 Dapr Redis Streams 事件证据（以 projects 为例）
docker compose exec -T mysql sh -c \
  'MYSQL_PWD="$MYSQL_PASSWORD" mysql --default-character-set=utf8mb4 -upbc pbc -e "SELECT id,created_at FROM biz_projects; SELECT COUNT(*) FROM pbc_outbox"'
docker compose exec -T redis redis-cli XRANGE projects.created - +

# 6. 合并前对照目标分支基线执行完整 CI 门禁（初始化 Git 并有基线提交后）
sh scripts/ci.sh <目标分支SHA或ref>

# 7. 回收临时环境
docker compose down
unset PASS PBC_DB_PASSWORD PBC_SEED_PASSWORD COMPOSE_PROJECT_NAME PBC_DATA_MODE BASE PBC_PORT PW_DIR NODE_PATH
```

---

### 4.4 场景二：在已有 PBC 工程上做多 Story 增量开发（V5 高频流程）

#### `modify` vs `extend` 选型原则

在已有工程上迭代新 Story 时，**绝对不要用 `generate.py` 重建覆盖**，也不要在增量中切换持久化框架（V5 保持 MyBatis-Plus，V4 保持 JDBC）。根据职责边界二选一：

| `mode` | `operation` | 适用场景 | 生成内容与落点 |
|---|---|---|---|
| **`modify`** | `edit` | 修改既有主表上某个**非唯一**文本字段 | 落在既有模块（如 `modules/project/`），提供 `GET/POST /api/<slug>/{id}/<name>`，支持可选 `maxLength`（1–199）收紧整改 |
| **`modify`** | `date` | 在既有主表追加一个可空 `DATE` 字段并提供读写 | 落在既有模块，增量迁移 `ALTER TABLE ... ADD COLUMN f_<name> DATE NULL`，严格校验 `YYYY-MM-DD`（1000–9999 年） |
| **`extend`** | `member` | 为父资源新增独立关联子表，记录文本值（如项目成员） | 新建独立模块（如 `modules/member/`）、建子表 `biz_member` 与外键、更新 `pbc.yaml` 的 `modules` 列表 |
| **`extend`** | `amount` | 为父资源新增独立整数明细子表并自动汇总（如预算明细） | 新建独立模块（如 `modules/allocation/`）、建子表 `biz_allocation`、严格校验非负 32 位整数并汇总 `total`（不改主表原预算列） |

> **超出上述 4 种标准直通操作的需求**（如删除、状态机、多轮审批、复杂关联报表、自定义细粒度授权等），使用下方“方式 2”通过 `$i3-pbc-incremental` + Spec Kit + 专项子 Skill 拆解定制。

#### 方式 1：使用 `preview.py`（底层调用 `increment.py`）生成增量骨架并审查合入

本地研发推荐通过 **`preview.py`** 执行增量生成（它会把补丁隔离输出到工程外的新目录，不直接覆盖你的工作区），以 [`examples/v5-increments.json`](../.agents/skills/i3-pbc/examples/v5-increments.json) 的第一条 `US-02` 为例：

```bash
S="$PWD/.agents/skills/i3-pbc"
PROJECT="$HOME/work/my-project-pbc"     # 已有 V5 工程目录
W=$(mktemp -d)

# 1. 从官方样例数组抽出第 1 条 Story（US-02：项目名称编辑）
python3 -c 'import json,sys;print(json.dumps(json.load(open(sys.argv[1]))[0],ensure_ascii=False))' \
  "$S/examples/v5-increments.json" > "$W/us02-edit.json"

# 2. 在工程外的新预览目录生成增量补丁（仅输出新增/修改的文件）
python3 -B "$S/scripts/preview.py" "$PROJECT" "$W/us02-edit.json" "$W/changes-us02"

# 3. 核对自动生成的变更计划（含前置依赖、回归列表、每个文件修改前后 SHA-256 摘要）
cat "$W/changes-us02/specs/002-name/plan.json"

# 4. 逐文件 diff 审阅无误后合入独立 Git 任务分支，再运行 ci.sh 验证
diff -ru "$PROJECT" "$W/changes-us02" || true
```

> **若需自动化脚本直接调用 `increment.py`**：它从 stdin 读取 `{"files": {"相对路径": "文件内容", ...}, "contract": <单条增量对象>}`，向 stdout 输出 `{"相对路径": "新文件内容", ...}` 的 JSON 补丁，绝不执行目标工程内任何脚本。

**关于文本长度整改（`maxLength`）与旧模板升级**：
- 若评审要求收紧最近一次 `edit` 的最大长度，在原 Story 契约 JSON 中**保持其他全部字段、迁移号、样例不变**，仅追加整数 `"maxLength": 100`（范围 1–199），再次运行 `preview.py` / `increment.py`。脚本会自动更新 Controller（`.strip()` + `@Size(max=100)`）、Vue `maxlength`、OpenAPI、反例测试并生成 `specs/NNN-<name>/amendment.json`，**不改动任何历史 SQL 和 `migrations.lock.json`**。
- 若最近一次 `amount` / `date` 由旧模板生成，用原始冻结契约重试即可自动升级严格校验并写入 `values-upgrade.json`。

#### 方式 2：在 AI 助手中配合 `$i3-pbc-incremental` + Spec Kit + 专项子 Skill（附标准 Prompt）

**直接打开生成的业务 PBC 工程根目录**（而非新建工作区），按顺序发送以下可直接复制的 Prompt：

**Prompt 1：增量影响评估（第一步，先分析不写代码）**
```text
$i3-pbc-incremental
请先读取本工程的 AGENTS.md、pbc.yaml、pbc.json、docs/story-index.json（如有）、contracts/openapi/api.json 以及 database/migrations.lock.json。
我们要新增 Story【US-08：项目停用与恢复】：仅 manager 可停用/恢复本区项目，viewer 仅可查看，停用后保留历史记录且重复停用不重复发送事件。
请先不要改代码：判断应采用 modify 还是 extend，列出受影响模块、API、事件主题、新增迁移表结构、历史 Story 回归点与待确认问题。
```

**Prompt 2：用 Spec Kit 固化规格、设计与任务拆解**
```text
$speckit-specify
按已确认的【US-08：项目停用与恢复】边界生成规格说明与正反验收用例（含越权、重复操作幂等、空态与回滚要求）。
```
确认规格后依次推进：
- `$speckit-clarify`（有需求歧义时澄清）
- `$speckit-plan`（产出前后端、SQL、权限与测试技术方案）
- `$speckit-tasks`（拆解带文件定位的可执行任务清单）
- `$speckit-analyze`（核对规格/计划/任务一致性）
- `$speckit-implement`（按任务逐项编码并跑测试，过程中会自动路由 `$i3-pbc-database`、`$i3-pbc-backend`、`$i3-pbc-frontend`）

---

### 4.5 场景三：专项任务怎么用对应子 Skill（附可复制 Prompt）

#### 1. 新增 / 修改数据库表与迁移：`i3-pbc-database` + `scripts/migrations.py`

**命令行标准四步**：
```bash
# 1. 分配 UTC 时间戳迁移草稿
python3 scripts/migrations.py new US08_add_disabled_flag

# 2. 编辑生成的新 SQL 文件（遵循：先扩展兼容 -> 回填 -> 核对 -> 后续再收缩），人工评审
# 3. 审核通过后登记 SHA-256 锁并校验
python3 scripts/migrations.py record
python3 scripts/migrations.py check

# 4. 刷新 MySQL 8 结构快照，并在试合并后跑基线 CI
python3 scripts/schema.py
sh scripts/ci.sh <目标分支SHA>
```

**可复制 Prompt**：
```text
$i3-pbc-database
请核对 database/README.md 与当前 database/migrations.lock.json，为 US-08 新增可空字段 disabled_at（TIMESTAMP NULL）。
使用 python3 scripts/migrations.py new US08_add_disabled_at 创建草稿并编写兼容升级 SQL，禁止修改历史 SQL，严禁在迁移中写入 demo/fixtures 数据。
完成后执行 record、check、schema.py，并说明空库与上一版本存量库的双库升级验证方案。
```

#### 2. 静态 HTML 原型保真转 Vue 3：`i3-pbc-prototype` + `mapping.json` + `compare.cjs`

生成时带 `--prototype <原型目录>` 会自动生成 `docs/prototype/original/`、`manifest.json`（默认校验 `[1360, 820]` 桌面端与 `[390, 844]` 移动端双视口，默认像素差异上限 `maxDiffRatio: 0.005`）和初稿 `mapping.json`。

**视觉比对命令**（在独立 `fixtures` 环境已装载数据、**执行会写数据的 E2E 之前**运行）：
```bash
EVIDENCE=visual-results node tests/visual/compare.cjs
```
结果写入 `visual-results/`（含 `baseline`、`actual`、`diff` PNG 及 `result.json`）。

**可复制 Prompt**：
```text
$i3-pbc-prototype
请读取 docs/prototype/manifest.json、docs/prototype/mapping.json 及 original/ 下的静态原型 HTML/CSS。
先补全 mapping.json 中的控件、Vue 文件、角色、API 与字段映射，再将原型迁移为 frontend/src/modules/<域>/ 下的 Vue 3 单文件组件。
保留原型 DOM 结构、类名与静态资源，禁止使用 iframe、v-html 或把原型演示数组带入生产代码；数据全部绑定真实 API。
最后在独立 fixtures 环境运行 node tests/visual/compare.cjs 核对视觉差异，禁止通过替换基准或放宽阈值绕过失败。
```

#### 3. 接入企业 OA / ERP / 身份 / 第三方回调：`i3-pbc-integration` + `integrations.yaml`

企业集成可参考套件内 [`.agents/skills/i3-pbc/extensions/approval/`](../.agents/skills/i3-pbc/extensions/approval) 的完整六件套范例：
- 业务端口：`modules/<域>/port/ApprovalPort.java`
- 外部适配器与回调：`integrations/approval/http/{HttpApprovalAdapter,ApprovalWebhook}.java`
- 版本化契约：`contracts/external/approval/{openapi.json,mapping.yaml}`、`contracts/webhooks/approval.json`
- 环境绑定与校验：`integrations.yaml` + `deploy/bindings/<env>/integrations.yaml`

**校验不同环境绑定的真实命令**：
```bash
# 本地校验
python3 scripts/validate-integrations.py

# 测试/预发/生产环境绑定校验（自动拦截 mock、oa:8090 与非 HTTPS 地址）
python3 scripts/validate-integrations.py \
  --binding /path/to/staging/integrations.yaml \
  --environment staging
```

**可复制 Prompt**：
```text
$i3-pbc-integration
请依据 docs/external/erp/ 下的客户脱敏接口文档，为本 PBC 接入 ERP 同步能力。
先分析方向、数据归属、认证方式、超时重试、幂等键与冲突终态处理，未知项列入待澄清清单，禁止凭厂商名猜测协议。
在 contracts/external/ 维护版本化契约与映射，在 modules/<域>/port/ 定义业务端口，在 integrations/erp/ 实现适配器（外部请求放在本地事务外执行）。
同步更新 integrations.yaml、deploy/bindings/（凭据只写引用名）及 Mock/契约测试，运行 python3 scripts/validate-integrations.py，并在 docs/integrations/README.md 区分模拟联调与真实环境（未联调标 Unknown）。
```

#### 4. 提交前跨层验收：`i3-pbc-acceptance`

**可复制 Prompt**：
```text
$i3-pbc-acceptance
请按 docs/acceptance/traceability.md、pbc.yaml 和 RUN.md，使用独立新建的 Compose 项目和干净 fixtures 数据库对本次改动执行完整跨层验收。
依次核对：check_guards.py、scripts/build.sh（含 JAR 隔离检查）、视觉比对（有原型时）、tests/e2e/verify.cjs（含越权详情 404 与空态）、真实 MySQL 落库与 pbc_outbox 排空、Dapr Redis Streams 事件 data.id / data.eventId，以及外部集成 verification（如有）。
验收结束后回收本轮临时容器，并按 AC 编号输出实测命令、结果证据、模拟组件清单与未验证项（无证据标 Unknown）。
```

---

## 第 5 章：研发必守的 Java / 前端 / 数据库核心规范红线（一页速查表）

### 5.1 ArchUnit 5 重编译期边界守卫

以下 5 条规则直接固化在 `backend/src/test/java/pbc/ModuleBoundaryTest.java`，每次 `mvn test` / `scripts/build.sh` 自动编译期强检，违规即构建失败：

| 序号 | 守卫规则（源码实核） | 严禁行为 | 正确做法 |
|---|---|---|---|
| **1** | `pbc.modules..` 不得依赖 `pbc.integrations..` | 业务 Service/Controller 直接 `import` 外部厂商适配器或 SDK | 在 `pbc.modules.<域>.port` 定义业务语义接口，由 `pbc.integrations.<能力>.<提供方>` 实现该接口（依赖倒置） |
| **2** | `pbc.modules.(*)..` 切片无循环依赖 | 模块 A 依赖模块 B，同时模块 B 又反过来依赖模块 A | 抽离共享事件异步解耦，或梳理领域归属改为单向依赖 |
| **3** | `..controller..` 不得依赖 `..repository..`、`..domain..`、`org.springframework.jdbc..` | Controller 直接注入 Mapper/Repository/JdbcTemplate，或直接操作/返回 Domain 实体 | Controller 只调用 `api/*Facade` 或 `service/*Service`，入参出参全部走 `dto/request` 与 `dto/response` |
| **4** | `..domain..` 不得依赖 `..controller..`、`..service..`、`..dto..`、`..repository..`、`org.springframework..` | 在 Domain 实体或策略类里加 Spring 注解（`@Service`/`@Component`）或引用 DTO/Repository | 保持 `domain/` 为纯 Java POJO/record 与纯函数权限策略，零框架侵入 |
| **5** | 跨模块依赖白名单：`pbc.modules.<A>..` 仅可依赖 `pbc.modules.<B>.(api\|dto\|event)(..*)` | 模块 A 直接引用模块 B 的 `service`、`repository`、`domain`、`mapper` 或 `controller` | 跨模块协作一律通过目标模块暴露的 `api/*Facade`、公开 `dto` 或 `event` 契约进行 |

### 5.2 后端 8 条核心编码纪律

| # | 红线纪律 | 具体执行要求 |
|---|---|---|
| **1** | **禁 Entity / 内部 Record 直出浏览器** | Controller 只收白名单 `dto/request`（配合 `fail-on-unknown-properties: true`），只返显式 `dto/response`，经 `mapper/` 显式转换，绝不暴露 `Record` 或内部 `scope_key` 等敏感列 |
| **2** | **读写分离与 Outbox 同事务提交** | 写操作走 `CommandService` 的 `@Transactional`，业务表写入与 `pbc_outbox` 入队在同一本地事务内原子提交；读操作走 `QueryService`（`REPEATABLE_READ`）；**外部 HTTP 调用严禁放进本地数据库事务内**，应先持久化幂等键再外呼 |
| **3** | **禁创建空 `ServiceImpl`** | 单个实现的 Service 直接写具体类（如 `ProjectCommandService`），不为单一实现额外套一层毫无意义的 `XxxService` + `XxxServiceImpl` |
| **4** | **MyBatis-Plus 严禁 SQL 拼接，排序走白名单** | 单表简单新增用 `BaseMapper`；复杂查询写到 `resources/mapper/<域>/*.xml`，全部参数必须使用 `#{...}`（禁 `${...}`）；动态排序先用 `Set.of(...)` 白名单校验再 `<choose>` 映射固定列名，非主键排序用 `, b.id ASC` 打破平局 |
| **5** | **防一对多关联放大与口径一致** | 列表、计数、汇总与导出必须复用同一 `<sql id="visible">` / `<sql id="filtered">` 授权与筛选片段；一对多关系优先用 `EXISTS` 判成员资格、先按业务主键聚合明细再关联，保证每行对应唯一业务主键 |
| **6** | **金额严格使用 `BigDecimal`** | 真实财务/合同金额必须采用 `BigDecimal` 并明确精度、币种与舍入规则，**禁止塞进 `int`/`float`/`double`**（样例中的整数万元/整数明细仅为受限演示口径） |
| **7** | **强输入校验与规范状态码** | 唯一字段依赖数据库 `UNIQUE INDEX` 捕获 `DuplicateKeyException` 返回 **`HTTP 409`**（禁止应用层“先查后写”竞态）；`amount`/`date` 用 `JsonNode` 先校验 JSON 原生类型（拒绝小数截断、数字字符串、非法闰日），失败返回 **`HTTP 400`** 且响应体 `{"code": "INVALID_<资源名大写>_VALUE"}`；文本编辑先 `.strip()` 去首尾空白再校验 `maxLength` |
| **8** | **模块间走 Facade，外部系统走 Port** | 跨模块只调 `api/*Facade`；外部系统只调 `modules/<域>/port/` 接口，适配器集中在 `integrations/<能力>/<提供方>/`，凭据只通过环境变量 / K8s Secret 引用注入，代码与配置严禁硬编码密钥 |

### 5.3 前端 4 条交互与构建纪律

1. **统一网络出口**：所有请求统一走 `frontend/src/infrastructure/http/request.ts`，不绕过封装私自散落 `fetch`，遵循同源会话与 `no-store` 策略。
2. **筛选重置与防竞态**：切换搜索条件/排序时重置 `page = 1`，忽略过期异步响应；无数据时明确渲染空态提示。
3. **身份切换清缓存**：退出登录、切换账号或收到 `403` 时立即清空内存中的业务列表、详情与私有状态；写操作成功后按当前筛选条件重查真实接口。
4. **先构前端再打 JAR**：修改 Vue 代码后必须重新执行前端构建并打包后端 JAR（推荐直接跑 `sh scripts/build.sh`），避免验收时运行旧的静态资源。

### 5.4 数据库与迁移 4 条底线

1. **UTC 版本单调递增**：增量迁移一律通过 `python3 scripts/migrations.py new <任务号>_<英文说明>` 分配 14 位 UTC 版本号，且新版本必须严格大于已登记最大版本号。
2. **历史不可篡改**：严禁修改或删除已合入的 `database/migrations/common/V*__*.sql`，严禁手工篡改 `migrations.lock.json` 或对共享库运行 `flyway repair` / `clean` 掩盖冲突。
3. **真实 MySQL 双库升级验收**：每次涉及迁移变更，必须在**两套隔离的真实 MySQL 8** 分别验证“空库全新初始化”与“从上一发布版本存量升级”，逐字段核对旧数据完整性；**仅 H2 测试绿灯不算迁移验收通过**。
4. **测试数据绝对不进正式制品**：`demo/`、`fixtures/`、`performance/`、`reference/`、`prototype/` 均不得打入正式 JAR，生产环境通过独立迁移作业执行正式迁移，**严禁对生产/客户库执行 `scripts/seed.py` 或开启启动自动建表**。

---

## 第 6 章：常见问题与避坑指南（FAQ）

### Q1：V4 和 V5 有什么区别？为什么照着 `docs/pbc-v4/README.md` 打包后给同事装会报错？

- **核心差异**：
  - **V4（不带 `--v5`）**：使用 Spring JDBC（`repository/jdbc/`），`pbc.yaml` 声明 `access: jdbc`。
  - **V5（追加 `--v5`）**：使用 MyBatis-Plus 3.5.7 + XML（`repository/mybatis/` + `resources/mapper/`），`pbc.yaml` 声明 `access: mybatis-plus`，并新增 `i3-pbc-incremental` 技能、`preview.py`/`increment.py` 多 Story 增量引擎与 `amend.py`/`values.py` 整改升级机制。
  - **重要原则**：**已有 V4 工程做增量时保留 JDBC，不要强行切换为 MyBatis-Plus**（`increment.py` 会自动读取 `pbc.yaml` 并为 JDBC 工程使用 `incremental/Legacy.java`）。
- **打包漏目录坑**：[`docs/pbc-v4/README.md`](pbc-v4/README.md) 中的旧 `git archive` 命令只打包了 7 个目录，漏掉了 V5 新增的 `i3-pbc-incremental`。同事解压后运行 `generate.py` 会触发 `v4.py` 强校验报错：`请完整安装八个 i3-pbc 技能及 bundle`。请务必使用本文 **4.2 节方式 B 的完整 8 目录打包命令**。

### Q2：为什么 V5 生成的 `Application.java` 里专门写了一个会抛异常的 `explicitIds()` Bean 禁用雪花 ID？

在 `scripts/mybatis.py` 中，V5 会向 `Application.java` 注入：

```java
@org.springframework.context.annotation.Bean
com.baomidou.mybatisplus.core.incrementer.IdentifierGenerator explicitIds() {
  return entity -> { throw new IllegalStateException("业务必须显式分配主键"); };
}
```

原因有两点：
1. MyBatis-Plus 默认雪花算法（`DefaultIdentifierGenerator`）在初始化时会尝试解析宿主机名和网卡地址，在无网/隔离容器或受限 K8s 环境中容易启动卡顿或解析失败；
2. 套件约定所有持久化实体的主键一律声明为 `@TableId(type = IdType.INPUT)`，由业务服务显式分配 `UUID.randomUUID().toString()` 或确定性业务主键，避免隐式主键生成带来的不可控副作用。

### Q3：`migrations.lock.json` 校验失败，或者两个并行分支的增量迁移版本号冲突了怎么解？

- **情况 A：新写的本地 SQL 还没登记** → 评审无误后执行 `python3 scripts/migrations.py record`，提交新 SQL 与更新后的 `migrations.lock.json`。
- **情况 B：两个并行分支撞号或合入顺序落后于目标分支** →
  - 如果你的 SQL **尚未在任何共享库/环境执行过**（仅在你的任务分支草稿阶段），在试合并后删除旧草稿文件名，重新用 `scripts/migrations.py new` 分配晚于目标分支最新版本的 UTC 版本号，再执行 `record` 并运行 `sh scripts/ci.sh <目标分支SHA>` 验证。
  - 如果冲突版本**已在共享测试/预发库执行过**，**禁止**手改历史 SQL、手改 `migrations.lock.json` 或自动执行 `flyway repair`，必须人工核对涉及的数据库、版本号与 SHA-256 摘要，并走正式补偿迁移评审。

### Q4：为什么复杂查询默认不加缓存？而且应用第一条 V5 增量后，原来的详情缓存还被自动关掉了？

- 初始只增不改的单表模板对单条详情启用了 30 秒 Dapr State 缓存（键含 `slug` + 契约摘要 + `scope` + `id`），但源码注释已明确警告：“此模板仅支持新增。若引入转移或撤权，须先实现失效策略或取消详情缓存。”
- 一旦引入第一条 V5 增量（如 `edit` 修改字段），继续读取 30 秒缓存会导致用户改完字段后详情仍返回旧值；因此 `increment.py` 在首次增量时会自动将 `QueryService.detail()` 改为直查数据库，并将 `pbc.yaml` 改为 `detailCache: {enabled: false}`。
- 复杂多表/动态权限查询同理：默认直查 MySQL 8 并优先优化索引与 SQL；仅在实测性能不足且明确设计了含“环境 + 客户 + 权限版本 + 筛选分页”的缓存键与实时失效方案后，才评估启用 Dapr State 缓存。

### Q5：运行 `mvn test` 时 `ModuleBoundaryTest` 报 ArchUnit 违规怎么排查？

按报错栈中的违规包路径对照 **5.1 节 5 条守卫**快速定位：
- **`controller` 依赖了 `repository`/`domain`/`JdbcTemplate`**：把查询/写入逻辑下沉到本模块 `service/`，返回值改用 `dto/response/`。
- **`modules.<A>` 依赖了 `modules.<B>` 内部类**：在模块 B 的 `api/` 下定义门面接口（如 `XxxFacade`）并在 `dto/` 暴露公开数据结构，模块 A 只依赖模块 B 的 `api`、`dto` 或 `event`。
- **`modules.*` 依赖了 `integrations.*`**：在 `modules/<域>/port/` 抽出业务端口接口，把适配器移入 `pbc.integrations.<能力>.<提供方>` 实现该端口。
- **`domain` 依赖了 `org.springframework.*`**：移除领域类上的 Spring 注解，将其保持为纯 Java 类，由 `service` 负责事务与装配。

### Q6：怎么运行 `i3-pbc` 套件自带的 Python 单测？为什么直接运行 `python3 test_increment.py` 没有任何输出？

查看源码可知：`test_generate.py` 末尾包含 `if __name__ == '__main__': unittest.main()`，而 **`test_increment.py` 没有 `__main__` 入口**，直接执行 `python3 test_increment.py` 会静默退出 0 且一条用例也不跑。

正确做法是统一使用 `unittest discover` 并加 `-B`（禁止生成 `.pyc` 污染仓库）：

```bash
python3 -B -m unittest discover -s .agents/skills/i3-pbc/scripts -p 'test_*.py' -v
```

正常会执行并输出全部 **15 条用例 OK**。

### Q7：`scripts/seed.py` 拒绝执行，或增量引入新事件主题后如何安全上线/回退？

- **`seed.py` 报拒绝执行**：该脚本内置四重安全防线防止误灌客户/远程库：
  1. 环境变量 `COMPOSE_PROJECT_NAME` 必须匹配 `pbc-(demo|fixtures)-[a-z0-9]{6,32}` 且前缀与传入的模式参数一致；
  2. 不允许设置 `DOCKER_HOST` 或 `DOCKER_CONTEXT`；
  3. 当前默认 Docker 上下文端点必须是本机 `unix://` socket（拒绝远程 Docker）；
  4. 目标 MySQL 中 `local_guard.environment` 的标记必须与请求模式一致。

  请严格按 `RUN.md` 在本机默认 Docker 环境启动临时 Compose，**切勿绕过或删改安全检查**。
- **增量新增事件主题的发布与回退顺序**：第一条 V5 增量会向 `pbc_outbox` 追加可空列 `event_type` 以路由新事件主题（历史记录 `event_type IS NULL` 仍发原 `<slug>.created` 主题）。旧版 `Outbox` 派发器不识别新列，因此升级顺序必须为：**先停旧版派发器（可设 `PBC_DISPATCH=false`） → 执行数据库迁移并升级新版本应用 → 恢复派发并开放新写入**；若需回退，必须先停止新写入并等待新主题待发记录排空后再切回旧版。
