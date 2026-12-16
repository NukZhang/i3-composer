// Package domain 是本单元的领域层：实体、值对象、仓储接口。
//
// 实体与字段从已确认的 AD 契约推导；只做 DDD 基本分层，不做 Event Sourcing、
// 不做 CQRS：状态由仓储直接读写。（Gitee #IL2RJB）
package domain

// EntityName1 是 AD 数据模型里的实体原名。
const EntityName1 = "账单"

// Entity1 对应 AD 数据模型实体「账单」。
type Entity1 struct {
	ID     int64  `json:"id"`
	Amount string `json:"amount"`
}

// EntityName2 是 AD 数据模型里的实体原名。
const EntityName2 = "户号"

// Entity2 对应 AD 数据模型实体「户号」。
type Entity2 struct {
	Account string `json:"account"`
}

// RecordStore 是应用层依赖的最小仓储能力：接口骨架按路由逐条留痕。
type RecordStore interface {
	Append(api string, body map[string]any) map[string]any
	List(api string) []map[string]any
}
