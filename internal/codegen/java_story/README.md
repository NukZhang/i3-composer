# 业务服务

前端依赖 Vue 3 / Vite，服务通过 Spring Boot 和 JDBC 访问数据库。按 `ADDR` 指定监听地址。使用 `DM_JDBC_URL`、`DM_DRIVER_CLASS_NAME`、`DM_USERNAME` 和 `DM_PASSWORD` 连接实际数据库。未配置数据源时，独立本地运行使用文件型 H2。

业务账号由数据库管理员写入 `story_principal`。使用 `[[.Root]].common.SessionController.passwordHash` 生成密码哈希，登记账号名、哈希、审批过的角色代码和数据范围。用户登录时只提交账号与密码。前端随后通过同源会话调用业务接口。

在离线 Maven 缓存可用的环境中运行 `mvn -o test`。业务测试由选定 Story 的验收用例生成。`docs/story-inputs/` 保存生成输入的版本、摘要及业务用例索引。
