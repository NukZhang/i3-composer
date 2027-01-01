# 输入契约与扩展边界

脚本一次生成一个独立资源。表中键必填，遇到未知键直接拒绝。生成器只接收数据，业务规则由调用技能的 AI 依据原始材料实现。

| 键 | 约定 |
|---|---|
| story、title | 故事标识与中文页面标题。保留来源版本及验收项映射到业务工程文档 |
| entity、slug | Java 类名前缀和小写资源名。后者决定 /api/{slug}、biz_ 表名、Dapr app-id 和事件前缀，跨 PBC 不复用 |
| fields | 有序的 [英文驼峰名, 中文标签, text 或 int]。text 必填且最多 200 字符，int 是有符号 32 位整数。表列用 f_ 加小写字段名 |
| roles | 服务端角色到 all（全部）或 scope（本人 scope_key 等值匹配）的映射。未列入的角色拒绝访问。scope 必须由可信账号系统分配 |
| writers | 允许新增的角色数组，新增记录归登录人的 scope。空数组只生成查询，不启用事件发布 |
| fixtures | 脱敏样例 [字符串 id, 范围, 各字段值…]。受限角色需跨范围样例。使用可稳定排序的简单 ID |
| cases | [验收编号, 角色, 登录人范围, 预期可见 ID 数组]。按数据库 id 升序明确给出，覆盖每个角色；受限角色至少有一组同时含可见、不可见记录 |

## v2 可选键和输出

- scopes 为范围键到显示名的字典，供本地夹具写入 pbc_scope。授权以会话为准，显示名不参与决策。
- summary 为一个 int 字段名，合计覆盖全部匹配行，空集为 0。缺省时 sum 为 null。ranges 为 int 字段到 [最小值, 最大值] 的闭区间映射。示例按整数万元记录预算，真实金额和精度须由 AD 确认。
- GET /api/{slug} 返回 rows、total 和 sum。每行含 item 和 scopeName。q 为子串，sort 只接受字段名或 id，desc 控制方向，page 从 1 开始，size 最大 100。详情 ID 为可放入单个 URL 路径段的字符串。
- pbc.yaml 是独立项目元数据；pbc.json 保存脚手架输入。样板只生成已声明的一个业务模块和真实使用的适配器。项目管理契约演示三种角色、四个会话用例和八条合成数据。

## AI 扩展时的检查点

- 身份由 SessionController 按登录账号每次从 pbc_principal 读取。当前为单实例 HttpSession，登录名与 scope_key 限 64 字节。外部 SSO、多实例会话、租户、项目成员关系需按 AD 接入。三个角色不一定等于三种数据权限。两种范围不足时先写越权反例，扩展 SQL 和缓存键，再开放接口。
- Controller 鉴权，查询仓储用参数化 JDBC 读取，Vue 仅渲染返回值。增加字段时一起改 Java record、输入校验、SQL 映射、迁移、表单、显示和断言。金额使用 BigDecimal 和明确精度，不能塞进 int。大清单需增加有界分页和对应的缓存维度。
- 只缓存授权范围内的单条详情，TTL 30 秒。列表和合计直接查库。外部写库、成员变更、动态字段脱敏需增加失效机制或关闭相关缓存，避免跨主体复用。MySQL 为准，缓存异常回源。不同环境隔离 Dapr 组件和数据库。
- 新增时将业务行和 outbox 一起提交。定时发布 {slug}.created，事件数据包含 eventId 与 id。成功后删待发记录，失败保留重试。消费端按 data.eventId 幂等，业务订阅、死信、监控及多实例争用策略按需求实现。只读故事不会产生事件。
- 修改现有项目时使用增量迁移。不要重放首次建表 SQL。复杂业务把规则放在对应领域类，抽出查询与持久化逻辑。表单和原型中的演示数据只用于测试，验收要能追溯到数据库记录。

V4 可选 integrationProfile 仅支持 project-approval，仅用于可写的 Project、projects、文本 name 字段。示例测试基于 examples/project-management.json 的四组账号和项目 A、B、C。其他业务先不指定该字段，依据客户资料使用 $i3-pbc-integration。不得照搬示例审批字段。

### 可选唯一字段

有 writers 的工程可声明一个文本字段，如 `"unique": "code"`。生成器追加 V004 唯一约束，重复新增返回 HTTP 409，事务不产生第二条业务记录和事件。升级前先按目标库排序规则对该字段执行 GROUP BY 和 HAVING COUNT(*) > 1 检查。遇到重复值先由业务确认修正方案，禁止自动删行或改写已执行的 Flyway 文件。

## PostgreSQL 16+

省略 `database` 时使用 MySQL 8。以下片段可合入包含文本字段 `name` 的单模块契约。约束使用生成后的物理列名，普通业务字段为 `f_` 加小写字段名。可选 `pgColumns` 只扩展可空存储列，支持 `timestamptz`、`varchar(64)`、`integer`，不会把审批字段自动开放给客户端。

```json
{
  "database": "postgresql",
  "pgExtensions": ["btree_gist"],
  "pgColumns": {
    "deleted_at": "timestamptz", "device_id": "varchar(64)",
    "start_at": "timestamptz", "end_at": "timestamptz",
    "approver_id": "varchar(64)", "submitter_id": "varchar(64)",
    "executor_id": "varchar(64)", "verifier_id": "varchar(64)"
  },
  "partialUniqueIndexes": [{"name":"uq_active","columns":["f_name"],"where":"deleted_at IS NULL"}],
  "exclusionConstraints": [{"name":"excl_window","columns":["device_id"],"range":["start_at","end_at"]}],
  "checkConstraints": [{"name":"chk_roles","expression":"(approver_id IS NULL OR approver_id <> submitter_id) AND (verifier_id IS NULL OR verifier_id <> executor_id)"}]
}
```

索引与排斥约束自动加上 tenant_id。排斥时间窗按左闭右开计算，可附加 where。表达式仅支持已声明列与列、整数或简单字符串的比较、IS NULL、IS NOT NULL、AND、OR 和括号。旧 unique 字段仍表示无条件唯一。PG 默认启用 btree_gist，无排斥约束时可用空数组关闭。迁移需使用具备相应扩展权限的账号。

离线测试用 H2 执行 common。设置 PBC_PG_TEST_JDBC_URL 指向独立 PostgreSQL 16+ 测试库，凭据通过 DM_USERNAME、DM_PASSWORD 注入，执行 mvn -o test 时另建临时 schema 验证 Flyway。Story 可在 backend/src/test/resources/pg-constraints.sql 提供触发反例，失败时抛出异常。运行服务用 PBC_JDBC_URL。

ginloop-security-v1 默认只认会话。仅在隔离网段且网关覆盖客户端同名头时开启 GINLOOP_TRUST_GATEWAY_HEADERS。GET /api/security/context 返回身份、完整角色列表和追踪信息，原单角色业务使用第一项，需提供用户及组织范围。tenant_id 仅预留，尚无租户数据隔离。
