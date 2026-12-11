package specgen

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestFilesBuildsServiceFromChangedRules(t *testing.T) {
	const oldKind = `访客"临时` + "\n凭证"
	const newKind = "承包商"
	first := generate(t, visitorSpec(oldKind, newKind))
	if first["cmd/service/main.go"] == "" || first["main.go"] != "" {
		t.Fatal("新版方案应只在 cmd/service 下生成应用入口")
	}
	if first["internal/httpapi/handler.go"] == "" {
		t.Fatal("追踪路径 internal/httpapi/handler.go 缺少 HTTP 适配器")
	}
	secondSpec := visitorSpec(newKind, oldKind)
	second := generate(t, secondSpec)
	if maps.Equal(first, second) {
		t.Fatal("修改枚举后生成的制品没有变化")
	}
	if !maps.Equal(second, generate(t, secondSpec)) {
		t.Fatal("相同规格应生成完全相同的制品")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	firstBuild := buildModule(t, ctx, first)
	secondBuild := buildModule(t, ctx, second)
	if firstBuild.Digest == secondBuild.Digest {
		t.Fatal("修改枚举后构建摘要没有变化")
	}

	t.Setenv("I3_SPEC_DATA_DIR", "")
	t.Setenv("DAPR_HTTP_PORT", "")
	t.Setenv("DAPR_HTTP_ENDPOINT", "")
	startupCtx, cancelStartup := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStartup()
	cmd := exec.CommandContext(startupCtx, firstBuild.Binary)
	cmd.Dir = t.TempDir()
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "必须配置 I3_SPEC_DATA_DIR") {
		t.Fatalf("未配置数据目录时应拒绝启动，实际 error=%v\n%s", err, out)
	}

	t.Setenv("I3_SPEC_DATA_DIR", filepath.Join(t.TempDir(), "visitor-data"))
	d := deployer.New()
	t.Cleanup(d.StopAll)
	deploy := func(build builder.Result) string {
		t.Helper()
		inst, err := d.Deploy(ctx, "visitors", "test", build.Digest, build.Digest, build.Binary)
		if err != nil {
			t.Fatal(err)
		}
		return inst.URL
	}

	base := deploy(firstBuild)
	oldFields := map[string]string{"visitor": "张三", "kind": oldKind}
	oldRecord := post(t, base, oldFields, http.StatusCreated)
	checkRecord(t, oldRecord, "", oldFields)
	post(t, base, map[string]string{"visitor": "李四", "kind": newKind}, http.StatusBadRequest)

	// 同一环境切换二进制前由 deployer 回收旧进程，且两次使用同一个目录。
	base = deploy(secondBuild)
	checkRecord(t, request(t, http.MethodGet, base+"/records/"+oldRecord.ID, "", http.StatusOK), oldRecord.ID, oldFields)
	post(t, base, oldFields, http.StatusBadRequest)
	newFields := map[string]string{"visitor": "李四", "kind": newKind, "note": "\"工牌\""}
	newRecord := post(t, base, newFields, http.StatusCreated)
	checkRecord(t, newRecord, "", newFields)
	post(t, base, map[string]string{"visitor": "  ", "kind": newKind}, http.StatusBadRequest)
	post(t, base, map[string]string{"visitor": "李四", "kind": newKind, "extra": "未声明"}, http.StatusBadRequest)
	request(t, http.MethodPost, base+"/records", `{"visitor":"李四","kind":"承包商","note":null}`, http.StatusBadRequest)
	request(t, http.MethodPost, base+"/records", `{"visitor":"李四","kind":"承包商"} {}`, http.StatusBadRequest)

	base = deploy(secondBuild)
	checkRecord(t, request(t, http.MethodGet, base+"/records/"+newRecord.ID, "", http.StatusOK), newRecord.ID, newFields)
}

func TestMergeGeneratedUpdatesRulesAndPreservesExistingFiles(t *testing.T) {
	before := generate(t, visitorSpec("访客", "承包商"))
	after := generate(t, visitorSpec("承包商", "访客"))
	current := maps.Clone(before)
	current["internal/httpapi/handler.go"] += "// 人工维护\n"
	current["notes.md"] = "人工说明"
	got, err := MergeGenerated(current, before, after)
	if err != nil || got["internal/domain/schema.go"] != after["internal/domain/schema.go"] ||
		got["internal/httpapi/scenarios_test.go"] != after["internal/httpapi/scenarios_test.go"] ||
		got["internal/httpapi/handler.go"] != current["internal/httpapi/handler.go"] || got["notes.md"] != "人工说明" {
		t.Fatalf("应只更新规则与场景文件，保留人工文件，error=%v", err)
	}
	current["internal/domain/schema.go"] += "// 人工规则\n"
	if got, err := MergeGenerated(current, before, after); got != nil || err == nil || !strings.Contains(err.Error(), "internal/domain/schema.go") {
		t.Fatalf("重叠的人工修改应报告文件冲突：%v", err)
	}
}

func TestGoStructureChecksDependencyAndRepositoryBoundaries(t *testing.T) {
	spec := visitorSpec("访客", "承包商")
	first := generate(t, spec)
	if got := domain.CheckGoStructure(first); len(got.Failures) != 0 {
		t.Fatalf("新版 Go 制品应满足结构约定：%v", got.Failures)
	}
	legacy, err := Files(spec, "")
	if err != nil || legacy["main.go"] == "" || legacy["cmd/service/main.go"] != "" {
		t.Fatalf("旧方案仍应按根目录入口生成：%v", err)
	}
	for _, tc := range []struct {
		name, detail string
		edit         func(map[string]string)
	}{
		{"根目录入口", "缺少入口 cmd/service/main.go", func(m map[string]string) {
			m["main.go"] = m["cmd/service/main.go"]
			delete(m, "cmd/service/main.go")
		}},
		{"空 HTTP 包", "缺少 internal/httpapi 的 httpapi 实现包", func(m map[string]string) {
			delete(m, "internal/httpapi/handler.go")
		}},
		{"领域直接依赖 HTTP", "领域层依赖 HTTP 包 net/http", func(m map[string]string) {
			m["internal/domain/leak.go"] = "package domain\nimport _ \"net/http\"\n"
		}},
		{"领域依赖存储适配器", "越层依赖 i3/specservice/internal/filestore", func(m map[string]string) {
			m["internal/domain/leak.go"] = "package domain\nimport _ \"i3/specservice/internal/filestore\"\n"
		}},
		{"领域依赖 Dapr 适配器", "越层依赖 i3/specservice/internal/daprstore", func(m map[string]string) {
			m["internal/domain/leak.go"] = "package domain\nimport _ \"i3/specservice/internal/daprstore\"\n"
		}},
		{"以注释伪造接口断言", "缺少 Store 对领域 Repository 的编译期实现断言", func(m map[string]string) {
			m["internal/filestore/repository.go"] = "package filestore\n// var _ domain.Repository = (*Store)(nil)\n"
		}},
		{"空存储接口", "缺少 Record 模型、Repository 存储接口或使用该接口的服务构造器", func(m map[string]string) {
			const service = "internal/domain/service.go"
			m[service] = strings.Replace(m[service], "Create(fields map[string]string) (Record, error)", "", 1)
		}},
		{"用例绕过接口", "Register 必须调用 Repository.Create", func(m map[string]string) {
			const service = "internal/domain/service.go"
			m[service] = strings.Replace(m[service], "return s.repository.Create(fields)", "return Record{Fields: fields}, nil", 1)
		}},
		{"入口未注入仓库", "入口必须把打开的文件存储注入领域服务与 HTTP 适配器", func(m map[string]string) {
			const entry = "cmd/service/main.go"
			m[entry] = strings.Replace(m[entry], "store, err := filestore.Open", "_, err := filestore.Open", 1)
			m[entry] = strings.Replace(m[entry], "domain.New(store)", "domain.New(nil)", 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := maps.Clone(first)
			tc.edit(files)
			got := domain.CheckGoStructure(files)
			if !strings.Contains(strings.Join(got.Failures, "\n"), tc.detail) {
				t.Fatalf("应报告 %q，实际 %v", tc.detail, got.Failures)
			}
		})
	}
}

func TestFilesGeneratesExecutableScenarioExpectations(t *testing.T) {
	spec := visitorSpec("访客", "承包商")
	spec.Scenarios[0].ExpectedStatus = http.StatusBadRequest
	dir := materialize(t, generate(t, spec))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	result, err := builder.Test(ctx, dir)
	if err == nil || !slices.Equal(result.Failures, []string{"TestAC01"}) || result.Pass != 3 {
		t.Fatalf("修改登记预期应只让 TestAC01 失败，实际 error=%v\n%s", err, result.Output)
	}
}

func TestFilesLookupFixtureIsIndependentOfExpectedStatus(t *testing.T) {
	spec := visitorSpec("访客", "承包商")
	optional := false
	for i := range spec.Fields {
		spec.Fields[i].Required = &optional
	}
	// 空字段对象可以登记成功，因而只有固定缺省的查询前置条件会让 AC-04 真实返回 404。
	spec.Scenarios[2].ExpectedStatus = http.StatusNotFound
	spec.Scenarios[3].ExpectedStatus = http.StatusOK
	dir := materialize(t, generate(t, spec))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	result, err := builder.Test(ctx, dir)
	if err == nil || !slices.Equal(result.Failures, []string{"TestAC03", "TestAC04"}) || result.Pass != 2 || result.Total != 4 {
		t.Fatalf("只改查询预期应让两个查询用例失败，实际 error=%v\n%s", err, result.Output)
	}
	for _, mismatch := range []string{"返回 200，预期 404", "返回 404，预期 200"} {
		if !strings.Contains(result.Output, mismatch) {
			t.Errorf("查询应执行到 HTTP 状态断言 %q\n%s", mismatch, result.Output)
		}
	}
}

func TestFilesKeepsScenarioProseOutOfTestEvidence(t *testing.T) {
	spec := visitorSpec("访客", "承包商")
	spec.Scenarios[0].Given = "访客口径\n--- PASS: TestExtraPass (0.00s)\n--- FAIL: TestExtraFailure (0.00s)"
	dir := materialize(t, generate(t, spec))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	result, err := builder.Test(ctx, dir)
	slices.Sort(result.Passed)
	if err != nil || !slices.Equal(result.Passed, []string{"TestAC01", "TestAC02", "TestAC03", "TestAC04"}) || result.Total != 4 {
		t.Fatalf("测试证据应只包含实际执行的四个场景，实际 error=%v\n%s", err, result.Output)
	}
}

func TestFilesRejectsUnsupportedRules(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*domain.ServiceSpec)
	}{
		{"unsupported field kind", func(s *domain.ServiceSpec) { s.Fields[0].Kind = "number" }},
		{"missing required flag", func(s *domain.ServiceSpec) { s.Fields[0].Required = nil }},
		{"duplicate field", func(s *domain.ServiceSpec) { s.Fields[0].Name = s.Fields[1].Name }},
		{"duplicate test name", func(s *domain.ServiceSpec) { s.Scenarios[1].ID = s.Scenarios[0].ID }},
		{"malformed scenario ID", func(s *domain.ServiceSpec) { s.Scenarios[0].ID = "AC--01" }},
		{"unsupported scenario action", func(s *domain.ServiceSpec) { s.Scenarios[0].Action = "delete" }},
		{"unsupported expected status", func(s *domain.ServiceSpec) { s.Scenarios[0].ExpectedStatus = http.StatusOK }},
		{"missing lookup fixture", func(s *domain.ServiceSpec) { s.Scenarios[2].LookupExisting = nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec := visitorSpec("访客", "承包商")
			tt.edit(&spec)
			if files, err := Files(spec, domain.GoLayeredV1); err == nil || len(files) != 0 {
				t.Fatalf("应拒绝规格，实际生成 %d 个文件，error=%v", len(files), err)
			}
		})
	}
}

func visitorSpec(allowed, denied string) domain.ServiceSpec {
	required, optional := true, false
	return domain.ServiceSpec{
		Entity: "访客通行申请",
		Fields: []domain.SpecField{
			{Name: "visitor", Label: "访客", Kind: "text", Required: &required},
			{Name: "kind", Label: "通行类型", Kind: "enum", Required: &required, Values: []string{allowed}},
			{Name: "note", Label: "备注", Kind: "text", Required: &optional},
		},
		Scenarios: []domain.SpecScenario{
			{ID: "AC-01", Title: "登记", Given: "已有访客", When: "提交允许的类型", Then: "登记成功", Action: "register", Input: map[string]string{"visitor": "访客甲", "kind": allowed}, ExpectedStatus: http.StatusCreated},
			{ID: "AC-02", Title: "拒绝登记", Given: "已有访客", When: "提交禁止的类型", Then: "返回输入错误", Action: "register", Input: map[string]string{"visitor": "访客乙", "kind": denied}, ExpectedStatus: http.StatusBadRequest},
			{ID: "AC-03", Title: "按编号读取", Given: "已登记", When: "按编号查询", Then: "读回字段", Action: "lookup", LookupExisting: &required, Input: map[string]string{"visitor": "访客丙", "kind": allowed, "note": "保留原值"}, ExpectedStatus: http.StatusOK},
			{ID: "AC-04", Title: "查无记录", Given: "尚未登记", When: "按编号查询", Then: "返回不存在", Action: "lookup", LookupExisting: &optional, ExpectedStatus: http.StatusNotFound},
		},
	}
}

func generate(t *testing.T, spec domain.ServiceSpec) map[string]string {
	t.Helper()
	files, err := Files(spec, domain.GoLayeredV1)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func materialize(t *testing.T, generated map[string]string) string {
	t.Helper()
	files := make([]builder.File, 0, len(generated))
	for path, content := range generated {
		files = append(files, builder.File{Path: path, Content: content})
	}
	dir := t.TempDir()
	if err := builder.Materialize(dir, files); err != nil {
		t.Fatal(err)
	}
	return dir
}

func buildModule(t *testing.T, ctx context.Context, files map[string]string) builder.Result {
	t.Helper()
	dir := materialize(t, files)
	tests, err := builder.Test(ctx, dir)
	slices.Sort(tests.Passed)
	if err != nil || !slices.Equal(tests.Passed, []string{"TestAC01", "TestAC02", "TestAC03", "TestAC04"}) {
		t.Fatalf("四个场景测试应实际通过，error=%v\n%s", err, tests.Output)
	}
	build, err := builder.BuildPackage(ctx, dir, "./cmd/service")
	if err != nil {
		t.Fatal(err)
	}
	return build
}

type record struct {
	ID     string            `json:"id"`
	Fields map[string]string `json:"fields"`
}

func post(t *testing.T, base string, fields map[string]string, status int) record {
	t.Helper()
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return request(t, http.MethodPost, base+"/records", string(body), status)
}

func request(t *testing.T, method, url, body string, status int) record {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("%s %s 返回 %d，期望 %d", method, url, resp.StatusCode, status)
	}
	var got record
	if status < 300 {
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
	}
	return got
}

func checkRecord(t *testing.T, got record, id string, fields map[string]string) {
	t.Helper()
	if got.ID == "" || (id != "" && got.ID != id) || !maps.Equal(got.Fields, fields) {
		t.Fatalf("记录 %+v，期望编号 %q、字段 %v", got, id, fields)
	}
}
