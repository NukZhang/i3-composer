---
name: i3-pbc-backend
description: 在 i3 PBC 工程新增或调整 Java 模块、查询、DTO、领域规则和跨模块依赖，验证 MyBatis-Plus、XML 或已有 Spring JDBC 分层。
---
在用户指定的 PBC 根目录读取 pbc.yaml、AGENTS.md 和目标 Story。已有 API 以 contracts/openapi 为准，调用者变更必须一起迁移。

- 先按业务名定位 backend/src/main/java/pbc/modules，再确定修改职责。controller 只处理 HTTP 和可信会话。dto/request 限制允许输入的字段，dto/response 显式列出可见字段。mapper 完成转换，禁止直接把实体或内部行模型序列化给浏览器。
- service 分读写。写服务负责本地事务，业务行和 outbox 同事务提交。domain 保存实体与权限规则，repository 管接口，按 pbc.yaml 选择实现。MyBatis-Plus 使用 BaseMapper 和独立持久化对象，复杂查询放 resources/mapper 对应的模块 XML，参数使用 #{...}，动态排序使用白名单，禁用用户拼接 SQL。已有 JDBC 保留 repository/jdbc。不为单一实现创建空 ServiceImpl。
- 查询权限、筛选、总数与汇总复用同一数据范围。关联后每行仍须对应一个业务主键。构造越权、同值排序和重复关联反例。缓存命中也要符合当前权限。
- 跨模块调用使用 api 门面和公开数据契约。按需生成 event。检查 ModuleBoundaryTest 并运行后端测试，变更表时同步增量迁移，核对 DTO、OpenAPI 和 Vue 类型。
- 企业依赖在 modules/<业务>/port 定义接口，在 integrations/<能力>/<提供方> 实现。读 integrations.yaml 并按 $i3-pbc-integration 更新契约和验证，禁止业务模块直接依赖厂商类。
