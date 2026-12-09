package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	projectID  = "il1o7n-demo"
	principal  = "local:il1o7n-demo"
	role       = "BA"
	ledger     = "il1o7n-conversation-demo/"
	appURL     = "http://app:8080"
	daprURL    = "http://daprd:3500"
	publicHost = "127.0.0.1:18797"
	gatewayDir = "/run/demo-gateway"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("需要指定演示 Compose 服务")
	}
	var err error
	switch os.Args[1] {
	case "prepare":
		err = prepare()
	case "seed":
		err = seedProject()
	case "gateway":
		err = serve()
	case "password":
		var password string
		password, err = readSecret(gatewayDir, "browser-password")
		if err == nil {
			fmt.Println(password)
		}
	default:
		log.Fatal("未知演示 Compose 服务")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func seedProject() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// 种子只登记一个空项目，重启继续使用原项目和账本。
	s := store.New(dapr.New(daprURL), "statestore", ledger)
	_, err := s.AppendOp(ctx, "projects", "il1o7n-demo/project", store.FactProjectCreated, seed.ActorSeed,
		map[string]string{"id": projectID, "name": "本机合成对话演示", "owner": role})
	return err
}

func prepare() error {
	const appDir, gatewayVol = "/vol/app-secrets", "/vol/gateway-secrets"
	for _, dir := range []string{appDir, gatewayVol, "/vol/transcripts", "/vol/artifacts", "/vol/scheduler"} {
		if err := os.Chmod(dir, 0700); err != nil {
			return err
		}
		if err := os.Chown(dir, 65532, 65532); err != nil {
			return err
		}
	}
	for _, file := range []struct{ dir, name string }{
		{appDir, "session-key"},
		{appDir, "model-key"},
		{gatewayVol, "ingress-key"},
		{gatewayVol, "browser-password"},
	} {
		if _, err := readSecret(file.dir, file.name); errors.Is(err, os.ErrNotExist) {
			if err := writePrivate(file.dir, file.name, []byte(rand.Text()+rand.Text())); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	ingress, err := readSecret(gatewayVol, "ingress-key")
	if err != nil {
		return err
	}
	// BFF 只需要网关凭据摘要，网关只需要自己持有的入站凭据。
	hash := sha256.Sum256([]byte(ingress))
	if err := writePrivate(appDir, "ingress-sha256", []byte(hex.EncodeToString(hash[:]))); err != nil {
		return err
	}
	config, err := json.Marshal(map[string]any{"projectId": projectID, "authors": []string{principal}, "auditors": []string{}})
	if err != nil {
		return err
	}
	return writePrivate(appDir, "project.json", config)
}

func writePrivate(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, ".prepare-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Chown(65532, 65532); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func readSecret(dir, name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	if len(data) != 52 || strings.ContainsAny(string(data), "\r\n") {
		return "", fmt.Errorf("演示凭据文件 %s 无效", name)
	}
	return string(data), nil
}

func serve() error {
	ingress, err := readSecret(gatewayDir, "ingress-key")
	if err != nil {
		return err
	}
	password, err := readSecret(gatewayDir, "browser-password")
	if err != nil {
		return err
	}
	// 仅 Docker 将入口发布到宿主的 IPv4 回环地址。
	server := &http.Server{
		Addr: ":18797", Handler: newGateway(password, ingress),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}
	return server.ListenAndServe()
}
