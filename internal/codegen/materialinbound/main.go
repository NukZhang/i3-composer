package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const unitID = "material-inbound"

// resolveLedgerPath 按稳定目录优先级确定入库账本路径：
// 优先 I3_SPEC_DATA_DIR，其次 I3_DATA_DIR，最后回落 ARTIFACT_DIR / 默认目录。
// 路径中绝不混入版本号、commit 或 tag，确保同环境升级后继续重放既有账本。
func resolveLedgerPath(env string) string {
	if dir := strings.TrimSpace(os.Getenv("I3_SPEC_DATA_DIR")); dir != "" {
		return filepath.Join(dir, "receipts.json")
	}
	if dir := strings.TrimSpace(os.Getenv("I3_DATA_DIR")); dir != "" {
		return filepath.Join(dir, "receipts.json")
	}
	root := strings.TrimSpace(os.Getenv("ARTIFACT_DIR"))
	if root == "" {
		root = ".i3-artifacts"
	}
	// 不同单元和环境各用一份业务账本，同一环境换版本后继续重放。
	return filepath.Join(root, "material-inbound", filepath.Base(unitID), filepath.Base(env), "receipts.json")
}

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	env := os.Getenv("ENV")
	if env == "" {
		env = "test"
	}
	path := resolveLedgerPath(env)
	h, err := newHandler(path, env, os.Getenv("COMMIT"))
	if err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		log.Printf("listen=%s", ln.Addr())
		if err := s.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		if err != nil {
			log.Fatal(err)
		}
	case <-ctx.Done():
		stop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Shutdown(shutdownCtx); err != nil {
			log.Printf("优雅停机失败: %v", err)
			_ = s.Close()
		}
		if err := <-serveErr; err != nil {
			log.Fatal(err)
		}
	}
}
