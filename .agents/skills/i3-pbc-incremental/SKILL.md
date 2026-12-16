---
name: i3-pbc-incremental
description: 在既有 PBC 工程按 Story 扩展模块或修改业务逻辑，核对前置依赖、数据范围、增量 SQL 与回归。
---

1. 读取 AGENTS.md、pbc.yaml、pbc.json、docs/story-index.json（如有）、contracts 和目标 specs。核对基线提交、工作区差异、当前迁移清单和具体授权，先列受影响模块、文件、API、事件、历史 Story 及验证方案。
2. 对空工程回到 $i3-pbc。旧工程保留 JDBC 或 MyBatis-Plus 实现，用 modify 修改已有职责，用 extend 增加独立模块。禁止重复生成应用入口、重置认证或覆盖业务文件。
3. Composer V5 直通的操作限单个非唯一文本字段编辑、可空日期、成员名称和非负整数明细。核对服务端范围、写权限、子表归属和验收正反例。其他需求由 $speckit-plan 和 $speckit-tasks 分解后按 $i3-pbc-backend、$i3-pbc-frontend 定制。不能将部分实现报告为整条 Story 完成。
4. 变更表时按 $i3-pbc-database 保留历史 SQL，版本在目标分支现有版本之后。事件需明确主题、消费者兼容性和重复投递策略。旧版派发器无法识别新主题，上线前先停旧派发器，升级库与应用后再启用新写入。回退前停止新增写入并处理新主题积压。
5. 比对变更计划和真实差异。目标基线移动时重算。使用 $i3-pbc-acceptance 验证新增和历史用例、真实 MySQL 空库及旧库升级、浏览器、Dapr 和正式包隔离。不可手改回执或 lock 消除失败。

最近一次 edit 评审确认需收紧文本上限时，保留原 Story 及迁移版本，在原 AT 的 JSON 中首次增加 maxLength（整数 1 至 199），再执行整改。不得将模型推测直接当成业务上限。核对 amendment.json、历史 SQL 摘要、空白及超长拒绝和失败写入不产生事件。
