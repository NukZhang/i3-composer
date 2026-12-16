# 收费缴费 · 代码（DDD 基本分层）

> 依据已确认的结构化 AD 契约生成（Gitee #IL2RJB）。

- 契约来源：AD 1.0.1；确认人 PA · 12-16 06:48
- 分层：`domain/`（实体、值对象、仓储接口）→ `app/`（用例）→ `interfaces/`（路由、DTO、事件）→ `infrastructure/`（内存仓储实现）。
- 跨单元：只经契约声明的 API 或事件；生成阶段扫描到其它单元的内部包会直接报错。
- **不做 Event Sourcing，不做 CQRS**：状态由仓储直接读写，没有事件溯源流，也没有读写模型分离。
- 生成物只用 Go 标准库，可离线 `go test ./...` 与 `go build`。

## 契约 → 代码映射

| 契约条目 | 代码落点 |
|---|---|
| 实体 账单 | `domain.Entity1` |
| 实体 户号 | `domain.Entity2` |
| GET `/api/fees` | `interfaces/httpapi` 路由 + `GETFeesRequest` / `GETFeesResponse` |
| POST `/api/fees/generate` | `interfaces/httpapi` 路由 + `POSTFeesGenerateRequest` / `POSTFeesGenerateResponse` |
| 事件 `fee.bill.created`（发布） | `interfaces/events.TopicFeeBillCreated` + `FeeBillCreatedPayload` |

## 契约 → 代码一致性

契约 5 条，代码里都找到对应物（只说明找得到，不说明业务正确）
