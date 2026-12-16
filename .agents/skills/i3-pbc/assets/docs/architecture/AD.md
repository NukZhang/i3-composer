# @@title@@ 架构

Vue 入口为 frontend/src/modules/@@module@@。页面只读取同源接口的授权结果。Java 模块位于 backend/src/main/java/pbc/modules/@@module@@，按 controller、service、repository/jdbc、domain、dto/request、dto/response、mapper 分层。API 门面只接收已验证主体。写入模块的 event 描述消息载荷。模块间只能依赖 api、dto 和 event，ArchUnit 检查循环依赖和禁止的引用。身份和 Dapr 客户端位于共享 infrastructure。

业务表 @@table@@ 通过 scope_key 左连接 pbc_scope。缺失范围名称时回显范围键。可见集由 pbc_principal 的角色和范围决定。列表在同一可重复读事务内统计和分页，按字段白名单排序，非主键排序用 id 打破平局。搜索是数据库子串匹配，生产大表需按真实负载评估执行计划。

详情按资源、授权范围和 ID 缓存 30 秒，缓存异常回源。状态变化、移交或字段级授权需扩展失效策略。当前使用单实例 HttpSession。
@@write@@
新增通过 Spring 事务写入业务行和 pbc_outbox。每 3 秒尝试派发，成功后删除。Dapr Pub/Sub 主题为 @@slug@@.created。订阅方按 data.eventId 去重。事件契约描述 CloudEvent 的 data，业务消费端由订阅方实现。
@@end@@
