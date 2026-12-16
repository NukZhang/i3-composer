package httpapi

// 错误码常量来自契约：接口、调用方与测试用同一组码判断。
const (
	// 户号不存在
	ErrCode404 = "404"
	// 幂等冲突
	ErrCode409 = "409"
)
