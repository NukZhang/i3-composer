package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loadWorkerModelFromEnv 环境分支单测（Gitee #IL48ZS 模型 CLI）。
// 不启动进程、不调用真实 claude：二进制一律用临时可执行脚本。

func fakeCLIBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func envMap(m map[string]string) func(string) string {
	return func(key string) string { return m[key] }
}

func TestLoadWorkerModelFromEnvAPIKeyWins(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("test-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bin := fakeCLIBinary(t)
	called := false
	model, err := loadWorkerModelFromEnv(envMap(map[string]string{
		"I3_AGENT_API_KEY_FILE": keyFile,
		"I3_AGENT_BASE_URL":     "https://example.com/v3",
		"I3_AGENT_MODEL":        "http-model",
		"I3_AGENT_CLI":          "claude",
		"I3_AGENT_CLI_BIN":      bin,
	}), func(string) (string, error) {
		called = true
		return bin, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("配置了 I3_AGENT_API_KEY_FILE 时不应探测 CLI")
	}
	if model == nil || model.Backend() != "http" || model.Name() != "http-model" {
		t.Fatalf("应保持 HTTP 后端：%+v", model)
	}
}

func TestLoadWorkerModelFromEnvCLIOff(t *testing.T) {
	for _, v := range []string{"off", "OFF", "none", "None", "0"} {
		t.Run(v, func(t *testing.T) {
			model, err := loadWorkerModelFromEnv(envMap(map[string]string{"I3_AGENT_CLI": v}), func(string) (string, error) {
				t.Fatal("CLI 关闭时不应探测二进制")
				return "", nil
			})
			if err != nil || model != nil {
				t.Fatalf("I3_AGENT_CLI=%q 应返回 nil,nil，实际 %v %v", v, model, err)
			}
		})
	}
}

func TestLoadWorkerModelFromEnvAutoProbe(t *testing.T) {
	// 自动探测不到 claude：保持 nil，不阻断启动。
	model, err := loadWorkerModelFromEnv(envMap(nil), func(string) (string, error) {
		return "", errors.New("not found")
	})
	if err != nil || model != nil {
		t.Fatalf("自动探测失败应返回 nil,nil，实际 %v %v", model, err)
	}

	// 自动探测到：不默认套 HTTP 的 deepseek，Name 返回稳定 claude-code。
	bin := fakeCLIBinary(t)
	var probed string
	model, err = loadWorkerModelFromEnv(envMap(nil), func(name string) (string, error) {
		probed = name
		return bin, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if probed != "claude" {
		t.Fatalf("默认应探测 claude，实际 %q", probed)
	}
	if model == nil || model.Backend() != "cli" || model.Name() != "claude-code" {
		t.Fatalf("默认 CLI 模型名应为 claude-code：%+v", model)
	}
}

func TestLoadWorkerModelFromEnvCLIExplicit(t *testing.T) {
	bin := fakeCLIBinary(t)
	var probed string
	model, err := loadWorkerModelFromEnv(envMap(map[string]string{
		"I3_AGENT_CLI":         "claude",
		"I3_AGENT_CLI_BIN":     bin,
		"I3_AGENT_MODEL":       "claude-opus",
		"I3_AGENT_CLI_TIMEOUT": "120",
	}), func(name string) (string, error) {
		probed = name
		return bin, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if probed != bin {
		t.Fatalf("I3_AGENT_CLI_BIN 应覆盖探测路径，实际 %q", probed)
	}
	if model == nil || model.Backend() != "cli" || model.Name() != "claude-opus" {
		t.Fatalf("显式 CLI 配置不符：%+v", model)
	}

	// 显式设置找不到二进制 → 启动失败，不悄悄回落。
	if _, err := loadWorkerModelFromEnv(envMap(map[string]string{"I3_AGENT_CLI": "no-such-cli"}),
		func(string) (string, error) { return "", errors.New("not found") }); err == nil || !strings.Contains(err.Error(), "I3_AGENT_CLI") {
		t.Fatalf("显式 CLI 不可用应报错并点名配置，实际 %v", err)
	}
	// I3_AGENT_CLI_BIN 显式配置不存在同样失败。
	if _, err := loadWorkerModelFromEnv(envMap(map[string]string{"I3_AGENT_CLI_BIN": "/missing/claude"}),
		func(string) (string, error) { return "", errors.New("not found") }); err == nil {
		t.Fatal("显式 I3_AGENT_CLI_BIN 不可用应报错")
	}
	// 超时不是正整数秒数 → 报错。
	if _, err := loadWorkerModelFromEnv(envMap(map[string]string{
		"I3_AGENT_CLI":         "claude",
		"I3_AGENT_CLI_TIMEOUT": "abc",
	}), func(string) (string, error) { return bin, nil }); err == nil || !strings.Contains(err.Error(), "I3_AGENT_CLI_TIMEOUT") {
		t.Fatalf("非法超时应报错，实际 %v", err)
	}
}

func TestLoadWorkerModelFromEnvHTTPDefaultModelUnchanged(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("k"), 0600); err != nil {
		t.Fatal(err)
	}
	model, err := loadWorkerModelFromEnv(envMap(map[string]string{"I3_AGENT_API_KEY_FILE": keyFile}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if model == nil || model.Name() != "deepseek-v4.1-flash" {
		t.Fatalf("HTTP 默认模型应保持 deepseek-v4.1-flash：%+v", model)
	}
}
