// 仓储接口只声明领域要什么，不规定怎么存：实现在 infrastructure。
package domain

// Entity1Repository 是「账单」聚合的仓储接口。
type Entity1Repository interface {
	Save(Entity1) error
	All() []Entity1
}

// Entity2Repository 是「户号」聚合的仓储接口。
type Entity2Repository interface {
	Save(Entity2) error
	All() []Entity2
}
