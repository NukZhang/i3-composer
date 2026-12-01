package dshrunner

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"time"
)

type Docker struct {
	Image   string
	Network string
	Relay   string
}

func (d Docker) run(ctx context.Context, operation string, data []byte) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, RunTimeout)
	defer cancel()
	name := "i3-dsh-" + operation + "-" + rand.Text()
	network := "none"
	if operation == "implement" {
		network = d.Network
	}
	args := []string{"run", "--rm", "-i", "--init", "--pull=never", "--name", name,
		"--network", network, "--user", "65532:65532", "--read-only",
		"--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=768m,mode=1777", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges:true", "--pids-limit", "128", "--memory", "1536m", "--cpus", "2",
		"--log-driver", "none"}
	if operation == "implement" {
		args = append(args, "--env", "I3_DSH_RELAY="+d.Relay)
	}
	args = append(args, d.Image, "work")
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(data)
	stdout := &cappedBuffer{limit: maxResponse}
	stderr := &cappedBuffer{limit: 2048}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	defer func() {
		// 停止 docker CLI 并不保证 daemon 已停止子容器。
		if ctx.Err() != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			_ = exec.CommandContext(cleanup, "docker", "rm", "-f", name).Run()
		}
	}()
	if err := cmd.Run(); err != nil {
		slog.Warn("DSH 容器执行失败", "sandbox", name, "error", err, "stderr", stderr.String())
		return response{}, fmt.Errorf("隔离容器 %s 执行失败：%w", name, err)
	}
	var out response
	if stdout.overflow || decodeOne(bytes.NewReader(stdout.Bytes()), &out) != nil {
		return response{}, fmt.Errorf("隔离容器 %s 返回无效结果", name)
	}
	out.Sandbox = name
	slog.Info("DSH 容器结束", "sandbox", name, "operation", operation, "success", out.Error == "")
	return out, nil
}

func Handler(d Docker, token string) http.Handler {
	active := make(chan struct{}, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/run", func(w http.ResponseWriter, r *http.Request) {
		if len(token) < 24 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			encodeHTTP(w, http.StatusForbidden, response{Error: "DSH Runner 请求未授权"})
			return
		}
		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		case <-r.Context().Done():
			return
		}
		var input request
		if err := decodeOne(http.MaxBytesReader(w, r.Body, maxRequest), &input); err != nil {
			encodeHTTP(w, http.StatusBadRequest, response{Error: "DSH 请求格式无效或过大"})
			return
		}
		if err := input.validate(); err != nil {
			encodeHTTP(w, http.StatusBadRequest, response{Error: err.Error()})
			return
		}
		data, _ := json.Marshal(input)
		out, err := d.run(r.Context(), input.Operation, data)
		if err != nil {
			encodeHTTP(w, http.StatusBadGateway, response{Error: err.Error()})
			return
		}
		encodeHTTP(w, http.StatusOK, out)
	})
	return mux
}
