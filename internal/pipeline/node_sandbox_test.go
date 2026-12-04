package pipeline

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestTypeScriptSandboxHardTimeoutRealDocker(t *testing.T) {
	if os.Getenv("I3_DELIVERY_TEST_NODE_DOCKER") != "1" {
		t.Skip("需要显式启用 Docker 测试并预装 Node 工具链镜像")
	}
	// 客户端仍有余量时容器必须自行退出，不能以客户端超时作为通过证据。
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	command := withNodeSandboxTimeout(`printf '%s\n' 'entered fixture'
/bin/sleep 30
printf '%s\n' 'completed fixture'`, 1)
	var stdout, stderr bytes.Buffer
	execution, err := runDeliveryNodeTestSandbox(ctx, "node-hard-timeout-fixture",
		map[string]string{"fixture.txt": "timeout regression"}, command, nil, &stdout, &stderr)
	if err != nil || ctx.Err() != nil || execution.startedAt.IsZero() ||
		(execution.exitCode != 137 && execution.exitCode != 124) {
		t.Fatalf("容器应先于客户端自行超时退出：exit=%d, error=%v, stderr=%q", execution.exitCode, err, stderr.String())
	}
	if stdout.String() != "entered fixture\n" {
		t.Fatalf("容器未在等待期间停止：%q", stdout.String())
	}
}

func TestNodeTestReportCountsCasesAndRedactsDiagnostics(t *testing.T) {
	raw := []byte(`{"name":"suite","isCase":false,"pass":false,"message":"password=synthetic-suite"}
{"name":"passed","isCase":true,"pass":true}
{"name":"failed","isCase":true,"pass":false,"message":"token=synthetic-case"}
`)
	out := wf.TestOut{}
	if err := collectNodeTestEvents(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 2 || out.Pass != 1 || !reflect.DeepEqual(out.Passed, []string{"passed"}) ||
		!reflect.DeepEqual(out.Failures, []string{"suite password=[REDACTED]", "failed token=[REDACTED]"}) {
		t.Fatal("应保留真实用例计数和脱敏后的文件及用例失败原因")
	}
}

func TestTypeScriptSandboxRealDocker(t *testing.T) {
	if os.Getenv("I3_DELIVERY_TEST_NODE_DOCKER") != "1" {
		t.Skip("需要显式启用 Docker 测试并预装 Node 工具链镜像")
	}
	t.Setenv("I3_NODE_SANDBOX_CANARY", "synthetic-node-host-marker")
	t.Setenv("I3_NODE24", t.TempDir()+"/host-node-must-not-run")
	t.Setenv("I3_NODE_TOOLCHAIN", t.TempDir())
	plan := domain.NodeExecutionPlan()
	p := newTestPipeline(t)
	files := map[string]string{
		"package.json": nodeManifest,
		"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"NodeNext","types":["node"],"strict":true},
			"include":["src/**/*.ts","test/**/*.ts"]}`,
		"src/main.ts": "export const answer: number = 42;",
		"test/isolation.test.ts": `import assert from 'node:assert/strict';
import { networkInterfaces } from 'node:os';
import { test } from 'node:test';
import { answer } from '../src/main.js';

test('isolated fixture', () => {
  assert.equal(answer, 42);
  assert.equal(process.platform, 'linux');
  assert.equal(process.getuid?.(), 65532);
  assert.equal(process.getgid?.(), 65532);
  assert.equal(process.env.HOME, '/work/home');
  assert.equal(process.env.TMPDIR, '/work/tmp');
  assert.equal(process.env.I3_NODE_SANDBOX_CANARY, undefined);
  const addresses = Object.values(networkInterfaces()).flat();
  assert.ok(addresses.length > 0 && addresses.every(address => address?.internal));
  console.log('fixture stdout is not a case');
});`,
	}
	run := func(t *testing.T) (wf.TestOut, error) {
		return p.Test(t.Context(), "visitor", "1", domain.KindPBC, files, &plan)
	}
	out, err := run(t)
	if err != nil || out.Total != 1 || out.Pass != 1 || out.Sandbox == "" || !reflect.DeepEqual(out.Passed, []string{"isolated fixture"}) {
		t.Fatalf("隔离运行：%+v，错误 %v", out, err)
	}

	t.Run("用例失败保留脱敏诊断", func(t *testing.T) {
		files["test/failure.test.ts"] = `import { test } from 'node:test';
test('fixture failure', () => { throw new Error('token=synthetic-node-diagnostic'); });`
		t.Cleanup(func() { delete(files, "test/failure.test.ts") })
		out, err := run(t)
		failures := strings.Join(out.Failures, "\n")
		if err == nil || out.Total != 2 || out.Pass != 1 ||
			!strings.Contains(failures, "fixture failure") || !strings.Contains(failures, "[REDACTED]") ||
			strings.Contains(failures+out.Output+err.Error(), "synthetic-node-diagnostic") {
			t.Fatalf("失败证据计数 %d/%d 或脱敏不符", out.Pass, out.Total)
		}
	})

	t.Run("编译错误不会报告测试通过", func(t *testing.T) {
		files["src/main.ts"] = "export const answer: number = 'wrong type';"
		out, err := run(t)
		if err == nil || out.Total != 0 || out.Pass != 0 || out.Sandbox == "" || !strings.Contains(out.Output, "TS2322") {
			t.Fatalf("沙箱编译失败缺少诊断：%+v，错误 %v", out, err)
		}
	})
}
