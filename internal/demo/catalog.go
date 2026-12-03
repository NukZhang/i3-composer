package demo

import (
	_ "embed"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 演示候选目录：只是「加入已有」的一屏示例数据，放在数据文件里而不是写死在
// 投影或业务代码中。默认仅在演示模式提供；I3_DEMO_CATALOG=0 或配置了
// I3_CATALOG_FILE 时改由外部决定（#231）。

//go:embed catalog.json
var catalogJSON []byte

// Catalog 返回内置的演示候选目录。
func Catalog() store.Catalog {
	c, err := store.ParseCatalog(catalogJSON)
	if err != nil {
		return store.Catalog{}
	}
	return c
}
