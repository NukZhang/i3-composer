# 实现方案

使用 [分层设计](../../docs/architecture/AD.md) 和 [HTTP 契约](../../contracts/openapi/api.json)。数据库由 Flyway 升级，先验证隔离库，再按目标客户的迁移窗口检查历史版本。Vue 由同一 JAR 托管。
