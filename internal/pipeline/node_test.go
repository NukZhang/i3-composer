package pipeline

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/specgen"
)

func TestTypeScriptTestsRequireSandboxImage(t *testing.T) {
	t.Setenv("DELIVERY_TEST_NODE_IMAGE", "")
	t.Setenv("I3_NODE24", t.TempDir()+"/host-node-must-not-run")
	plan := domain.NodeExecutionPlan()
	files := map[string]string{
		"tsconfig.json":     "{}",
		"src/main.ts":       "export {};",
		"test/safe.test.ts": "import { test } from 'node:test'; test('safe', () => {});",
	}
	out, err := newTestPipeline(t).Test(t.Context(), "visitor", "1", domain.KindPBC, files, &plan)
	if err == nil || !strings.Contains(err.Error(), "DELIVERY_TEST_NODE_IMAGE") || out.Total != 0 || out.Pass != 0 {
		t.Fatalf("缺少镜像应直接阻断 Node 测试：%+v，%v", out, err)
	}
}

func TestTypeScriptExecution(t *testing.T) {
	if os.Getenv("I3_DELIVERY_TEST_NODE_DOCKER") != "1" {
		t.Skip("需要显式启用 Docker 测试并预装 Node 工具链镜像")
	}
	if os.Getenv("I3_NODE_TOOLCHAIN") == "" {
		t.Skip("需要安装固定工具链并设置 I3_NODE_TOOLCHAIN")
	}
	p := newTestPipeline(t)
	ctx := t.Context()
	plan := domain.NodeExecutionPlan()
	fields := map[string]string{"name": "Lin", "kind": "guest"}
	spec := domain.ServiceSpec{
		Entity: "visitor",
		Fields: []domain.SpecField{
			{Name: "name", Label: "姓名", Kind: "text", Required: new(true)},
			{Name: "kind", Label: "类型", Kind: "enum", Values: []string{"guest"}, Required: new(true)},
		},
		Scenarios: []domain.SpecScenario{
			{ID: "AC-01", Action: "register", Input: fields, ExpectedStatus: 201},
			{ID: "AC-02", Action: "register", Input: map[string]string{"name": "Lin", "kind": "bad"}, ExpectedStatus: 400},
			{ID: "AC-03", Action: "lookup", LookupExisting: new(true), Input: fields, ExpectedStatus: 200},
			{ID: "AC-04", Action: "lookup", LookupExisting: new(false), ExpectedStatus: 404},
		},
	}
	files, err := specgen.Files(spec, domain.NodeLayeredV1)
	if err != nil {
		t.Fatal(err)
	}
	// 人工实现可以导入 TypeScript ESM 模块，编译及发布都要保留其 .mjs 输出。
	files["src/identity.mts"] = "export function identity<T>(value: T): T { return value; }"
	path := "src/httpapi/handler.ts"
	files[path] = "import { identity } from '../identity.mjs';\n" + strings.Replace(files[path],
		"JSON.stringify(value)", "JSON.stringify(identity(value))", 1)
	result, err := p.Test(ctx, "visitor", "1", domain.KindPBC, files, &plan)
	wantTests := []string{"TestAC01", "TestAC02", "TestAC03", "TestAC04"}
	if err != nil || result.Pass != 4 || result.Total != 4 || !reflect.DeepEqual(result.Passed, wantTests) {
		t.Fatalf("测试证据 %+v，错误 %v", result, err)
	}
	build, err := p.Build(ctx, "visitor", "1", domain.KindPBC, files, &plan)
	if err != nil || !build.Binary || !p.Store.Exists(build.Digest) {
		t.Fatalf("构建产物 %+v，错误 %v", build, err)
	}
	repeat, err := p.Build(ctx, "visitor", "2", domain.KindPBC, files, &plan)
	if err != nil || repeat.Digest != build.Digest {
		t.Fatalf("同一源码摘要不稳定：%+v，%v", repeat, err)
	}

	launch := func() string {
		t.Helper()
		instance, err := p.Deploy(ctx, "visitor", "SIT", "1", build.Digest, true, &plan)
		if err != nil || instance.Health != "200 OK" {
			t.Fatalf("部署 %+v，错误 %v", instance, err)
		}
		return instance.URL
	}
	url := launch()
	healthResponse, err := http.Get(url + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var health struct {
		OK           bool
		Unit, Commit string
	}
	err = json.NewDecoder(healthResponse.Body).Decode(&health)
	healthResponse.Body.Close()
	if err != nil || !health.OK || health.Unit != "visitor" || health.Commit != "1" {
		t.Fatalf("健康检查标识 %+v，错误 %v", health, err)
	}
	response, err := http.Post(url+"/records", "application/json", strings.NewReader(`{"name":"Lin","kind":"guest"}`))
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		ID     string
		Fields map[string]string
	}
	err = json.NewDecoder(response.Body).Decode(&record)
	response.Body.Close()
	if err != nil || response.StatusCode != 201 || record.ID == "" || !reflect.DeepEqual(record.Fields, fields) {
		t.Fatalf("登记：状态 %d，记录 %+v，错误 %v", response.StatusCode, record, err)
	}
	p.Stop("visitor", "SIT")
	if p.Alive("visitor", "SIT") {
		t.Fatal("停止后进程仍在运行")
	}
	response, err = http.Get(launch() + "/records/" + record.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var restored struct {
		ID     string
		Fields map[string]string
	}
	err = json.NewDecoder(response.Body).Decode(&restored)
	if err != nil || response.StatusCode != 200 || record.ID != restored.ID || !reflect.DeepEqual(restored.Fields, fields) {
		t.Fatalf("重启后查询：状态 %d，记录 %+v，错误 %v", response.StatusCode, restored, err)
	}
	t.Run("真实场景失败", func(t *testing.T) {
		spec.Scenarios[0].Input = map[string]string{"kind": "guest"}
		broken, err := specgen.Files(spec, domain.NodeLayeredV1)
		if err != nil {
			t.Fatal(err)
		}
		failed, err := p.Test(ctx, "visitor", "3", domain.KindPBC, broken, &plan)
		if err == nil || failed.Total != 4 || failed.Pass != 3 || len(failed.Failures) != 1 ||
			!strings.Contains(failed.Failures[0], "TestAC01") {
			t.Fatalf("失败 case 证据 %+v，错误 %v", failed, err)
		}
	})
	t.Run("嵌套用例", func(t *testing.T) {
		path := "test/nested.test.ts"
		t.Cleanup(func() { delete(files, path) })
		files[path] = "import {describe, it} from 'node:test'; describe('suite', () => it('nested', () => {}));"
		result, err := p.Test(ctx, "visitor", "4", domain.KindPBC, files, &plan)
		if err != nil || result.Total != 5 || result.Pass != 5 || !strings.Contains(strings.Join(result.Passed, " "), "nested") {
			t.Fatalf("嵌套用例证据 %+v，错误 %v", result, err)
		}
	})
	t.Run("测试文件不算用例", func(t *testing.T) {
		path := "test/scenarios.test.ts"
		scenarios := files[path]
		t.Cleanup(func() { files[path] = scenarios })
		files[path] = "export {};"
		failed, err := p.Test(ctx, "visitor", "4", domain.KindPBC, files, &plan)
		if err == nil || failed.Total != 0 || failed.Pass != 0 {
			t.Fatalf("空文件返回了测试证据 %+v，%v", failed, err)
		}
	})
	t.Run("编译错误", func(t *testing.T) {
		files["src/main.ts"] += "\nconst bad: number = '类型错误';"
		failed, err := p.Build(ctx, "visitor", "4", domain.KindPBC, files, &plan)
		if err == nil || !strings.Contains(err.Error(), "TS2322") || failed.Digest != "" {
			t.Fatalf("编译错误返回了 %+v，%v", failed, err)
		}
	})
	t.Run("工具链未安装", func(t *testing.T) {
		t.Setenv("I3_NODE_TOOLCHAIN", t.TempDir())
		failed, err := p.Build(ctx, "visitor", "5", domain.KindPBC, files, &plan)
		if err == nil || !strings.Contains(err.Error(), "锁文件") || failed.Digest != "" {
			t.Fatalf("缺少工具链返回了 %+v，%v", failed, err)
		}
	})
}

func TestNodePreviewInjectsDataDirUnitIDAndPreservesDataAcrossCleanup(t *testing.T) {
	realNode, err := exec.LookPath("node")
	if err != nil {
		t.Skip("环境里没有 node，跳过 Node 预览环境变量与持久化目录测试")
	}
	plan := domain.NodeExecutionPlan()

	// 包装本机 node 以满足 plan.Runtime 版本校验，使单测无需 Docker 或特定 Node 24 二进制即可覆盖 deployNode 全链路。
	wrapper := filepath.Join(t.TempDir(), "node24-wrapper.sh")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  printf '%%s\\n' %q\n  exit 0\nfi\nexec %q \"$@\"\n", plan.Runtime, realNode)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_NODE24", wrapper)
	t.Setenv("NODE_OPTIONS", "--max-old-space-size=256")
	t.Setenv("DAPR_HTTP_PORT", "3500")
	t.Setenv("DAPR_HTTP_ENDPOINT", "http://127.0.0.1:3500")
	t.Setenv("DAPR_GRPC_PORT", "50001")
	t.Setenv("DAPR_API_TOKEN", "workbench-secret")

	mainJS := `import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';

const [host, portStr] = (process.env.ADDR || '127.0.0.1:0').split(':');
const dataDir = process.env.I3_DATA_DIR || '';
const server = http.createServer((req, res) => {
  if (req.url === '/healthz') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  if (req.url === '/env') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      cwd: process.cwd(),
      env: process.env,
    }));
    return;
  }
  if (req.method === 'POST' && req.url === '/persist') {
    fs.writeFileSync(path.join(dataDir, 'persist.txt'), 'kept-after-cleanup');
    res.writeHead(201, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ ok: true }));
    return;
  }
  res.writeHead(404);
  res.end();
});

process.on('SIGTERM', () => {
  if (dataDir) {
    fs.writeFileSync(path.join(dataDir, 'sigterm.txt'), 'flushed-on-sigterm');
  }
  server.close(() => process.exit(0));
});

server.listen(Number(portStr), host, () => {
  const addr = server.address();
  console.error('listen=' + addr.address + ':' + addr.port);
});
`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"package.json": nodeManifest,
		nodeEntry:      mainJS,
	} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	p := newTestPipeline(t)
	digest, _, err := p.Store.Put(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	dep, err := p.Deploy(t.Context(), "visitor-node", "SIT", "1.0.1", digest, true, &plan)
	if err != nil {
		t.Fatalf("deployNode 失败：%v", err)
	}

	resp, err := http.Get(dep.URL + "/env")
	if err != nil {
		t.Fatalf("读取 Node 预览服务 /env 失败：%v", err)
	}
	var payload struct {
		Cwd string            `json:"cwd"`
		Env map[string]string `json:"env"`
	}
	err = json.NewDecoder(resp.Body).Decode(&payload)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("解析 Node /env 失败：%v", err)
	}

	wantDir, err := p.specDataDir("visitor-node", "SIT")
	if err != nil {
		t.Fatal(err)
	}
	if payload.Env["I3_SPEC_DATA_DIR"] != wantDir {
		t.Fatalf("I3_SPEC_DATA_DIR=%q，期望 %q", payload.Env["I3_SPEC_DATA_DIR"], wantDir)
	}
	if payload.Env["I3_DATA_DIR"] != wantDir {
		t.Fatalf("I3_DATA_DIR=%q，期望 %q", payload.Env["I3_DATA_DIR"], wantDir)
	}
	if payload.Env["I3_UNIT_ID"] != "visitor-node" {
		t.Fatalf("I3_UNIT_ID=%q，期望 visitor-node", payload.Env["I3_UNIT_ID"])
	}
	for _, key := range []string{"DAPR_HTTP_PORT", "DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN", "NODE_OPTIONS"} {
		if v, ok := payload.Env[key]; ok {
			t.Fatalf("Node 预览进程不应继承宿主 %s=%q", key, v)
		}
	}
	if payload.Cwd == wantDir || strings.HasPrefix(wantDir, payload.Cwd+string(os.PathSeparator)) {
		t.Fatalf("数据目录 %q 不得落在临时运行目录 %q 内", wantDir, payload.Cwd)
	}

	postResp, err := http.Post(dep.URL+"/persist", "application/json", nil)
	if err != nil {
		t.Fatalf("写入持久化文件失败：%v", err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusCreated {
		t.Fatalf("写入持久化文件状态码异常：%d", postResp.StatusCode)
	}

	// 停止进程并等待临时工作目录被 cleanup 清理：验证临时目录已删除，但数据目录中的业务数据与优雅停机落盘文件完好保留。
	p.Stop("visitor-node", "SIT")
	if p.Alive("visitor-node", "SIT") {
		t.Fatal("停止后 Node 进程不应继续存活")
	}
	if _, err := os.Stat(payload.Cwd); !os.IsNotExist(err) {
		t.Fatalf("临时运行目录 %q 应已被清理，实际 stat err=%v", payload.Cwd, err)
	}
	if raw, err := os.ReadFile(filepath.Join(wantDir, "persist.txt")); err != nil || string(raw) != "kept-after-cleanup" {
		t.Fatalf("临时目录清理不应影响 I3_DATA_DIR 持久化数据：data=%q err=%v", string(raw), err)
	}
	if raw, err := os.ReadFile(filepath.Join(wantDir, "sigterm.txt")); err != nil || string(raw) != "flushed-on-sigterm" {
		t.Fatalf("Node 预览进程停机时应收到 SIGTERM 完成刷盘：data=%q err=%v", string(raw), err)
	}
}
