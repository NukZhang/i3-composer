// Package warmup 声明容器构建阶段需要离线预热到 /app/toolchains/gomod 的四类数据库驱动。
// 选型均兼容 CGO_ENABLED=0（其中 sqlite 使用纯 Go 实现 modernc.org/sqlite），
// 保证无外网沙箱与静态交叉编译链路开箱可用（#IL2143）。
package warmup

import (
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/redis/go-redis/v9"
	_ "modernc.org/sqlite"
)
