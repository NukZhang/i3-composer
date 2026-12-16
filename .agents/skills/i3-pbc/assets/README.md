# @@title@@

使用 [RUN.md](RUN.md) 构建和启动。示例数据来自 pbc.json，不代表客户真实需求。

| 入口 | 内容 |
|---|---|
| [需求](docs/requirements/PRD.md) | 操作和角色 |
| [规格](specs/001-@@module@@/spec.md) | 故事、计划与任务 |
| [架构](docs/architecture/AD.md) | 后端分层、授权与一致性 |
| [字段](docs/database/data-dictionary.md) | 数据库映射与范围 |
| [OpenAPI](contracts/openapi/api.json) | 同源会话与接口 |
| [验收](docs/acceptance/traceability.md) | 验收编号、账号与可见记录 |
| [增量迁移与数据隔离](database/README.md) | 版本和制品检查 |
| [部署](deploy/ENVIRONMENTS.md) | 资源绑定及迁移 |
| [AI 指引](AGENTS.md) | 增量开发约定 |

pbc.yaml 为工程描述，pbc.json 保存脚手架输入。不要对已有工程重新覆盖生成。

## V4 导航
- [项目宪法](.specify/memory/constitution.md) · [当前规格](.specify/feature.json) · [企业集成](docs/integrations/README.md) · [依赖清单](integrations.yaml)
- 在根目录执行 `.specify/scripts/bash/check-prerequisites.sh --paths-only --json`，按 AGENTS.md 选择技能。工程内置十个 Spec Kit 和七个 PBC 技能。工程内的 $i3-pbc 用于增量开发，新建项目使用独立生成器包。
