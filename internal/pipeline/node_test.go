package pipeline

import (
	"encoding/json"
	"net/http"
	"os"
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
