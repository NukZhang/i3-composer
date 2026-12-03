package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/dshrunner"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("需要 runner、relay 或 work 模式")
	}
	var handler http.Handler
	switch args[0] {
	case "work":
		ctx, done := context.WithTimeout(context.Background(), dshrunner.RunTimeout-10*time.Second)
		defer done()
		return dshrunner.Work(ctx, os.Stdin, os.Stdout)
	case "runner":
		token := os.Getenv("I3_DSH_RUNNER_TOKEN")
		docker := dshrunner.Docker{Image: os.Getenv("I3_DSH_WORKER_IMAGE"),
			Network: os.Getenv("I3_DSH_WORKER_NETWORK"), Relay: os.Getenv("I3_DSH_RELAY")}
		if len(token) < 24 || docker.Image == "" || docker.Network == "" || docker.Relay == "" {
			return fmt.Errorf("DSH Runner 环境配置不完整")
		}
		handler = dshrunner.Handler(docker, token)
	case "relay":
		data, err := os.ReadFile(os.Getenv("I3_ARK_API_KEY_FILE"))
		key := strings.TrimSpace(string(data))
		if err != nil || key == "" {
			return fmt.Errorf("模型中转无法读取方舟密钥文件")
		}
		handler = dshrunner.Relay(key)
	default:
		return fmt.Errorf("未知 DSH 运行模式")
	}
	addr := os.Getenv("I3_DSH_ADDR")
	if addr == "" {
		addr = ":8123"
	}
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: dshrunner.RunTimeout + time.Minute, IdleTimeout: 60 * time.Second}
	return server.ListenAndServe()
}
