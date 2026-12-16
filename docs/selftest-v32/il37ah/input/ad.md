# 项目管理架构
Java 21 + Spring Boot 3 + Vue 3 + TypeScript，Maven 和 Vite。工程生成选择 i3-pbc-v4。数据持久化采用 MySQL 8 + JDBC，Flyway 管理增量迁移。
GET /api/projects 分页检索预算汇总
GET /api/projects/{id} 查询详情
POST /api/projects 新增项目
POST /api/i3-session/login 账号密码登录
POST /api/i3-session/logout 退出
biz_projects 表保存项目，pbc_principal 提供服务端会话的账号依据，pbc_scope 提供区域名称。详情使用 Dapr State Redis 缓存，pbc_outbox 通过 Dapr Pub/Sub 发布 projects.created 至 Redis Streams。无外部 OA 集成。部署凭据由环境注入。