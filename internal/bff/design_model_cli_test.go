package bff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 分阶段设计适配器在 CLI 模型后端下的行为（Gitee #IL48ZS 模型 CLI）。
//
// 证明 DesignModel 只看 s.WorkerModel 是否可用，不依赖 I3_AGENT_API_KEY_FILE
// 这种 HTTP 网关概念；纯文本阶段调用能走通并带出模型名与 tokens。

func TestBFFDesignModelUsesCLIBackend(t *testing.T) {
	h := newHarness(t)
	capture := t.TempDir()
	script := filepath.Join(t.TempDir(), "claude")
	body := `#!/bin/sh
{
  printf 'CWD=%s\n' "$PWD"
  for a in "$@"; do printf 'ARG=%s\n' "$a"; done
} > "$FAKE_CLI_CAPTURE/argv"
cat > "$FAKE_CLI_CAPTURE/stdin"
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"subdomains\":[{\"id\":\"SUB-001\"}],\"boundedContexts\":[{\"id\":\"CTX-001\"}],\"pbcs\":[{\"id\":\"PBC-001\"}]}","stop_reason":"end_turn","session_id":"sess-bff","usage":{"input_tokens":30,"output_tokens":10,"cache_read_input_tokens":5},"modelUsage":{"claude-code-test":{"inputTokens":30}}}'
`
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CLI_CAPTURE", capture)

	model, err := agentexec.NewCLIChatModel(script, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	adapter := bffDesignModel{s: h.bff}
	if got := adapter.ModelName(); got != "claude-code" {
		t.Fatalf("ModelName 应返回 CLI 默认稳定模型名，实际 %q", got)
	}
	out, err := adapter.Complete(t.Context(), domain.ADStageInput{
		Run:     domain.ADDesignRun{RunID: "run-cli", ProjectID: "proj-cli", Scope: domain.ADDesignScopeSystem, BRDVersion: "0.1"},
		Stage:   "B",
		BRDText: "# 园区运维需求\n\n- 承包商提交完工申请，运行主管验收",
		Base:    domain.ADContract{},
	})
	if err != nil {
		t.Fatalf("CLI 后端下阶段调用应走通：%v", err)
	}
	if !strings.Contains(string(out.Design), `"pbcs"`) || !strings.Contains(string(out.Design), `"PBC-001"`) {
		t.Fatalf("Design 应来自 CLI result：%s", out.Design)
	}
	if out.Model != "claude-code-test" || out.Tokens != 45 {
		t.Fatalf("模型名/token 应来自 CLI 响应：%+v", out)
	}
	args, err := os.ReadFile(filepath.Join(capture, "argv"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "ARG=--system-prompt") {
		t.Fatalf("应经 CLI 参数契约调用：%s", args)
	}
	stdin, err := os.ReadFile(filepath.Join(capture, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stdin), "阶段：B") || !strings.Contains(string(stdin), "请按阶段 B 的要求输出 JSON 对象") {
		t.Fatalf("stdin 应包含阶段任务正文：%s", stdin)
	}
}
