# @@title@@ 的环境绑定与迁移

同一份 JAR 可部署到客户机房和云上。发布记录分别锁定制品摘要、数据库迁移版本、组件清单版本和凭据引用。环境切换不要求重新生成业务代码。表结构、授权或事件契约变化需单独评审。

## 每个客户、环境与 PBC 分配独立资源

| 依赖 | 应用契约 | 环境提供 |
|---|---|---|
| 业务库 | Spring JDBC + @@persistenceProvider@@，DM_JDBC_URL、DM_USERNAME、DM_PASSWORD | Secret `@@slug@@-db` 的 url、username、password；独立 schema 与账号，按客户 CA 配置 TLS 和主机名验证 |
| 缓存 | DAPR_STATE_STORE=`@@slug@@-cache` | Secret `@@slug@@-cache-connection` 的 host、username、password；host 为主机名和端口，默认 TLS |
@@write@@
| 消息 | DAPR_PUBSUB_NAME=`@@slug@@-events`，主题 `@@slug@@.created` | Secret `@@slug@@-events-connection` 的 host、username、password；使用支持 Streams 的持久实例，独立于可淘汰的缓存 |
@@end@@

1. **本地开发**使用根目录 compose.yaml 与 dapr/components/，它们包含仅供联调的空密码和临时存储。
2. **云上或私有 Kubernetes** 在已安装 Dapr 的客户专属环境 namespace 中配置以上 Secret，用 `docker build -f deploy/docker/Dockerfile -t <镜像> .` 构建已打包的 JAR。通过对应 overlay 替换 registry.invalid 镜像和 namespace，再用 `kubectl kustomize deploy/kubernetes/overlays/test` 预览。组件与应用已在 base 中引用。组件默认解析同 namespace 的 Kubernetes Secret。部署模板关闭启动迁移，先由独立迁移账号执行正式迁移，生产禁止调用 scripts/seed.py。迁移作业须独立接入客户发布系统，样板只含应用工作负载和组件清单。
3. **客户虚机或裸机** 由进程管理器向应用注入表中环境变量，Dapr sidecar 使用 app-id `@@slug@@`，仅加载本环境的组件副本。给副本设置 metadata.namespace，与 sidecar 的 NAMESPACE 对齐。配置客户可用的 Dapr Secret Store，设置组件 auth.secretStore，并按该存储重映射 secretKeyRef。只向应用开放本机 sidecar。组件样例默认面向 Kubernetes，裸机需先完成上述适配。

Dapr scopes 只控制组件加载。相同 app-id 指向共享 Redis 时仍可能读到相同键。以独立实例、网络策略和凭据隔离客户及环境。共享基础设施须另外验证底层访问边界。多副本上线前处理当前 HttpSession 的会话共享或粘性路由。

## 迁移演练

- 先备份并在隔离目标恢复 @@persistenceProvider@@，核对表结构、字符集、排序、行数、账号范围和业务抽样。更换数据库引擎时单独适配驱动、SQL、迁移和事务测试。禁止将首次建表脚本直接重放到存量库。
- 在切换窗口冻结源端写入，完成最终增量同步。目标缓存从空实例启动，避免历史权限和数据残留。验证跨客户同名账号、同范围 ID 互不可见，缓存故障能回源，TTL 符合契约。
@@write@@
- 停写后先排空旧 outbox，核对旧消息积压和消费进度，再同步最终快照。无法排空时先制定积压迁移与重放方案。任一时刻只保留一端派发，目标验证期间可设 PBC_DISPATCH=false。确认消费端按 data.eventId 去重，再开放写入。更换消息组件时实测重试、顺序、重复、死信和恢复。
@@end@@
- 使用同一制品对目标验证健康、真实会话、业务查询和权限，记录目标配置版本及证据。开放写入前可切回原配置。开放后回退需先停写、对账和反向同步，避免丢失目标新增数据。

参考 [Dapr 组件作用域](https://docs.dapr.io/operations/components/component-scopes/) 与 [组件密钥引用](https://docs.dapr.io/operations/components/component-secrets/)。
