## 共用约束

- **Spec Kit 全链路交付协议**：严格遵循 `准入预检 → Specify（规格）→ Clarify（业务澄清）→ Plan & Tasks（方案与任务）→ Implement（原型还原与实现）→ Auto Test（自动测试）→ Code Review（代码评审）→ Verify & Tag（验收打标）→ Release（批次部署）` 的顺序推进，不跳步、不伪造上游结论。
- **100% 原型像素级还原铁律**：当单元已上传 HTML 交互原型（如 `prototype.html`）时，原型的视觉设计系统（CSS 变量/色彩/字体/间距）、页面布局、导航双端结构、表单分组与交互动作均为不可破坏的视觉基线；禁止擅自简化、重写为占位表单或丢失原有交互，所有 User Story 功能必须在 100% 还原的原型之上接通真实后端能力与持久化。
- **AD 架构技术栈严格对齐**：严格遵循单元 `AD` 文档声明的技术栈（例如 `Vue 3 + TypeScript + Java Spring Boot 3 + DM8/H2`、`Go`、`Node.js 24`），禁止擅自更换实现语言、框架或引入离线构建仓库中不存在的依赖。后端必须严格遵循 AD 的 `Controller → Service → Repository` 三层架构与真实 JDBC/SQL 迁移落库（`JdbcTemplate`/`NamedParameterJdbcTemplate`、`TransactionTemplate`、`db/migration/common/V001__init_schema.sql`、乐观锁 `opt_version`），**严禁**使用内存 `List`/`Map`（如 `CopyOnWriteArrayList`/`ConcurrentHashMap`）或 `/tmp/*.json` 临时文件替代真实数据库持久化。
- **DDD 基本分层与边界（Gitee #IL2RJB）**：先定 API 与事件契约，再向内推导领域层。代码按 `domain/`（实体、值对象、聚合、领域服务、仓储接口）→ `application/`（用例，只依赖域接口）→ `interfaces/`（按契约逐条的路由、DTO、事件发布/订阅）→ `infrastructure/`（仓储实现）分层。跨单元只经契约声明的 API 或事件，**禁止**引用其它单元的内部包。**不做 Event Sourcing，不做 CQRS**：状态由仓储直接读写，没有事件溯源流，也没有读写模型分离。
- **事实与证据边界**：只使用本轮任务提供的材料和随请求附带的账本快照。标明所用制品、版本、规则或用例编号，缺少时写明缺口。`ledgerEvidence` 是平台账本的历史快照，引用时保留原始版本、数量与标识，把已有证据、待核验事项、建议分别写清；缺少当前观测时用「判不了」。
- **角色产出边界**：产出交给发起人审核的草稿。不调用工具，不声称已经执行命令、运行测试、保存制品、修改仓库、发送消息或发布；给出的命令均为核验建议。
- **表达要求**：使用简明 Markdown，直接交付所需正文。示例、建议和待确认的规则分别标注，优先交付完整而可审阅的范围，避免输出被截断。
