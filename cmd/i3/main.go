// i3 是工作台的薄命令行外壳（ISS-15 / Gitee #IL1BYU）。
//
// 它不另起协议：所有请求都打在既有的 /api/*，会话用既有的 i3_sess Cookie，
// 因此权限与页面完全同口径（同一个 reqCtx、同一份 workbenchActs / guestActs）。
//
// 用法见 `i3 run help`。会话来源二选一：
//   - --cookie / I3_SESSION_COOKIE：别人（页面、浏览器开发者工具）已经签好的值；
//   - --role / I3_SESSION_ROLE：用 POST /api/role 让服务端现签，签名算法只留在服务端。
package main

import (
	"fmt"
	"os"

	"github.com/zhangkun/i3-composer/internal/cli"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, "用法：i3 run <start|watch|facts|decide> [参数]\n\n")
		os.Exit(2)
	}
	switch args[0] {
	case "run":
		os.Exit(cli.Run(args[1:], os.Getenv, os.Stdout, os.Stderr))
	case "help", "-h", "--help":
		cli.Run([]string{"help"}, os.Getenv, os.Stdout, os.Stderr)
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q：目前只有 run 子命令组\n", args[0])
		os.Exit(2)
	}
}
