package codegen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func sampleContract() *domain.ADContract {
	// 两个实体 + 两条接口 + 两个事件：单实体时「每个聚合一个仓储」的重载问题不会暴露，
	// 所以夹具刻意给两个实体（线上验收就栽在这里过）。
	return &domain.ADContract{Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00", ExtractedFrom: "1.0.4",
		APIs: []domain.ADAPI{
			{Method: "GET", Path: "/api/fees", Request: "account", Response: "id, amount"},
			{Method: "POST", Path: "/api/fees/generate", Request: "account", Response: "id", Errors: []domain.ADApiError{{Code: "409", Meaning: "幂等冲突"}}},
		},
		Events:   []domain.ADEvent{{Topic: "fee.bill.created", Direction: "pub", Payload: "id"}, {Topic: "fee.payment.done", Direction: "sub", Payload: "id"}},
		Entities: []domain.ADEntity{{Name: "账单", Fields: []domain.ADField{{Name: "id", Type: "bigint", Required: true}, {Name: "amount", Type: "decimal"}}}},
	}
}

func TestDDDGoFilesBuildAndTest(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("没有 go")
	}
	files := DDDGoFiles(Spec{UnitID: "fee", UnitName: "收费缴费", Title: "批量生成缴费单", At: "12-16 10:00", ADContract: sampleContract()})
	if len(files) == 0 {
		t.Fatal("有契约时应生成 DDD 代码")
	}
	dir := t.TempDir()
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		full := filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(files[p]), 0o644)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(context.Background(), "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("vet", "./..."); err != nil {
		t.Fatalf("vet: %v\n%s", err, out)
	}
	if out, err := run("test", "-count=1", "./..."); err != nil {
		t.Fatalf("test: %v\n%s", err, out)
	}
	if out, err := run("build", "-o", "app.bin", "./cmd/service"); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
}

func TestDDDGoFilesNeedConfirmedContract(t *testing.T) {
	if got := DDDGoFiles(Spec{UnitID: "fee"}); len(got) != 0 {
		t.Fatalf("没有契约时必须回退，不能假装用了契约：%v", got)
	}
	if got := DDDJavaVueFiles(Spec{UnitID: "pbc-gz"}); len(got) != 0 {
		t.Fatalf("Java 路径同样只在有契约时生成：%v", got)
	}
}

// DDD 分层目录要齐，路由与 DTO 由契约逐条生成。
func TestDDDGoFilesLayeringAndCoverage(t *testing.T) {
	files := DDDGoFiles(Spec{UnitID: "fee", UnitName: "收费缴费", ADContract: sampleContract()})
	for _, want := range []string{
		"domain/domain.go", "domain/repository.go",
		"app/gateway.go",
		"interfaces/httpapi/router.go", "interfaces/httpapi/dto.go", "interfaces/httpapi/errors.go",
		"interfaces/events/events.go",
		"infrastructure/memory/repository.go",
		"cmd/service/main.go",
	} {
		if strings.TrimSpace(files[want]) == "" {
			t.Fatalf("DDD 分层缺少 %s", want)
		}
	}
	router := files["interfaces/httpapi/router.go"]
	for _, want := range []string{
		`"GET /api/fees"`, `"POST /api/fees/generate"`,
		"GETFeesRequest", "POSTFeesGenerateResponse",
	} {
		if !strings.Contains(router+"\n"+files["interfaces/httpapi/dto.go"], want) {
			t.Fatalf("契约逐条生成的产物里应有 %q", want)
		}
	}
	events := files["interfaces/events/events.go"]
	if !strings.Contains(events, "fee.bill.created") || !strings.Contains(events, "fee.payment.done") {
		t.Fatal("事件主题要按契约逐条生成")
	}
	if !strings.Contains(files["interfaces/httpapi/errors.go"], "ErrCode409") {
		t.Fatal("错误码要落成常量")
	}
	// 契约没给的实体不会被编出来：AD 原名要保留在领域层。
	if !strings.Contains(files["domain/domain.go"], "账单") {
		t.Fatal("领域层要保留 AD 数据模型的实体原名")
	}
	// 明确不做 ES / CQRS：这条边界写进生成的 README。
	for _, ban := range []string{"Event Sourcing", "CQRS"} {
		if !strings.Contains(files["README.md"], "不做 "+ban) {
			t.Fatalf("README 要写明不做 %s", ban)
		}
	}
	if rep := CheckContractCoverage(sampleContract(), files); len(rep.Gaps) != 0 || !rep.OK() {
		t.Fatalf("自己生成的代码应当能对上契约：%+v", rep)
	}
}

// 契约多一条接口而代码少一条时必须报出来，且不判绿。
func TestContractCoverageReportsMissingAPI(t *testing.T) {
	c := sampleContract()
	files := DDDGoFiles(Spec{UnitID: "fee", UnitName: "收费缴费", ADContract: c})
	// 把 POST 路由删掉：模拟「手改掉了生成物」。
	router := files["interfaces/httpapi/router.go"]
	files["interfaces/httpapi/router.go"] = strings.Replace(router, "\tmux.HandleFunc(\"POST /api/fees/generate\", handlePOSTFeesGenerate(g))\n", "", 1)
	rep := CheckContractCoverage(c, files)
	if rep.OK() {
		t.Fatal("缺一条接口不能判绿")
	}
	found := false
	for _, g := range rep.Gaps {
		if g.Kind == "api" && g.Ref == "POST /api/fees/generate" {
			found = true
		}
	}
	if !found || !strings.Contains(rep.Note, "POST /api/fees/generate") {
		t.Fatalf("应点名缺的那条接口：%+v", rep)
	}

	// 契约多一条事件，代码没有对应主题。
	c.Events = append(c.Events, domain.ADEvent{Topic: "fee.dunning.started", Direction: "pub"})
	rep = CheckContractCoverage(c, files)
	eventGap := false
	for _, g := range rep.Gaps {
		if g.Kind == "event" && g.Ref == "fee.dunning.started" {
			eventGap = true
		}
	}
	if !eventGap {
		t.Fatalf("契约多一条事件时也要报出来：%+v", rep)
	}
	if rep.OK() {
		t.Fatal("有缺口时 OK 必须为假")
	}
}

// 跨单元引用在生成阶段就被拦住。
func TestCrossUnitViolationsBlockInternalImports(t *testing.T) {
	deps := []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}
	files := DDDGoFiles(Spec{UnitID: "fee", UnitName: "收费缴费", ADContract: sampleContract()})
	if got := CrossUnitViolations("fee", deps, files); len(got) != 0 {
		t.Fatalf("自己生成的代码不该跨单元：%v", got)
	}

	// 直接引用别的单元的内部包：拦。
	files["domain/leak.go"] = "package domain\n\nimport \"i3/notice/internal/db\"\n\nvar _ = db.Open\n"
	got := CrossUnitViolations("fee", deps, files)
	if len(got) != 1 || !strings.Contains(got[0], "内部包") || !strings.Contains(got[0], "notice") {
		t.Fatalf("跨单元内部包必须在生成阶段被拦下：%v", got)
	}

	// 引用未声明依赖的单元包：同样拦（跨单元只经契约声明的 API / 事件）。
	delete(files, "domain/leak.go")
	files["app/notify.go"] = "package app\n\nimport \"i3/ghost/client\"\n\nvar _ = client.New\n"
	if got := CrossUnitViolations("fee", deps, files); len(got) != 1 || !strings.Contains(got[0], "契约没有声明") {
		t.Fatalf("未声明依赖的跨单元包也要拦：%v", got)
	}

	// 已声明依赖的单元包不算违规：契约里就是经 API / 事件调它。
	delete(files, "app/notify.go")
	files["app/notice.go"] = "package app\n\nimport \"i3/notice/client\"\n\nvar _ = client.New\n"
	if got := CrossUnitViolations("fee", deps, files); len(got) != 0 {
		t.Fatalf("已声明依赖不应算违规：%v", got)
	}
}

// 非 Go / Java 文件里的同名文本不算跨单元引用。
//
// 这条挡住过一次误判：V4 生成物里 contracts/schemas/integration-catalog.schema.json
// 有一行以引号开头的 "$ref": "i3/v1"，按「行首是引号就当 import」扫就会把正常工程
// 判成「引用了单元 v1」。判据现在只看扩展名，JSON / 文档 / 前端资源一律不扫。
func TestCrossUnitViolationsIgnoreNonSourceFiles(t *testing.T) {
	deps := []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}
	files := map[string]string{
		"contracts/schemas/integration-catalog.schema.json": "{\n  \"callbacks\": {\n    \"$ref\": \"i3/v1\"\n  }\n}\n",
		"docs/ad.md":           "依赖：\"i3/notice/internal/db\"\n",
		"frontend/src/App.vue": "<template>\n  <p>i3/notice/internal/db</p>\n</template>\n",
	}
	if got := CrossUnitViolations("fee", deps, files); len(got) != 0 {
		t.Fatalf("非源码文件不该按 import 判：%v", got)
	}

	// 同样的内容放进 .go 文件就是真引用，仍然要拦——排除的是文件类型，不是内容。
	files["app/notice.go"] = "package app\n\nvar ref = \"i3/v1\"\n"
	if got := CrossUnitViolations("fee", deps, files); len(got) != 0 {
		t.Fatalf("字符串字面量里的模块名不是 import，不该拦：%v", got)
	}
	files["app/notice.go"] = "package app\n\nimport \"i3/notice/client\"\n\nvar _ = client.New\n"
	if got := CrossUnitViolations("fee", deps, files); len(got) != 0 {
		t.Fatalf("已声明依赖的 import 应放行：%v", got)
	}
}

// Java 侧跨单元判定要按工程实际的包根走，不写死默认包名。
//
// AD 指定 org.qa.archives 时，org.qa.archives.notice.* 就是别的单元的内部实现；
// 反过来 org.qa.archives.domain.* 是本工程自己的分层，不能误判成跨单元。
func TestCrossUnitViolationsFollowJavaRootPackage(t *testing.T) {
	deps := []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}
	files := map[string]string{
		"backend/src/main/java/org/qa/archives/domain/RecordStore.java": "package org.qa.archives.domain;\n\nimport org.qa.archives.interfaces.rest.DddDtos;\n\npublic interface RecordStore {}\n",
	}
	if got := CrossUnitViolations("archives", deps, files); len(got) != 0 {
		t.Fatalf("本工程自己的分层包不算跨单元：%v", got)
	}

	files["backend/src/main/java/org/qa/archives/domain/Leak.java"] = "package org.qa.archives.domain;\n\nimport org.qa.archives.ghost.Repo;\n\npublic class Leak {}\n"
	got := CrossUnitViolations("archives", deps, files)
	if len(got) != 1 || !strings.Contains(got[0], "ghost") {
		t.Fatalf("未声明依赖的 Java 单元包要拦：%v", got)
	}

	// 契约里声明过 notice，经它的包访问就不算违规。
	delete(files, "backend/src/main/java/org/qa/archives/domain/Leak.java")
	files["backend/src/main/java/org/qa/archives/app/Notify.java"] = "package org.qa.archives.app;\n\nimport org.qa.archives.notice.Client;\n\npublic class Notify {}\n"
	if got := CrossUnitViolations("archives", deps, files); len(got) != 0 {
		t.Fatalf("已声明依赖不应算违规：%v", got)
	}
}

// AD 正文里写死的跨单元 import 也要在生成前拦住。
//
// 为什么不能只扫生成树：Java 中性骨架不原样抄 AD 正文，AD 里那行 import
// 到树里根本不存在——只扫树会漏掉「人提前写明要直接引别的单元实现」这件事。
func TestCrossUnitADViolationsReadsADText(t *testing.T) {
	deps := []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}
	ad := "# 架构\n前端 Vue 3，后端 Java 21 + Spring Boot 3\n\n```java\nimport com.gzw.supervision.archive.ArchiveRepository;\n```\n"
	got := CrossUnitADViolations("fee", deps, ad)
	if len(got) != 1 || !strings.Contains(got[0], "archive") || !strings.Contains(got[0], "AD 正文") {
		t.Fatalf("AD 正文里的跨单元 import 要拦并标明位置：%v", got)
	}

	// 同一行换成契约声明过的依赖：放行。
	ok := strings.Replace(ad, "archive", "notice", 1)
	if got := CrossUnitADViolations("fee", deps, ok); len(got) != 0 {
		t.Fatalf("已声明依赖不应算违规：%v", got)
	}

	// 本单元自己的包（同名单元）不算跨单元。
	if got := CrossUnitADViolations("fee", deps, "import com.gzw.supervision.fee.domain.RecordStore;\n"); len(got) != 0 {
		t.Fatalf("本单元自己的包不算跨单元：%v", got)
	}

	// AD 声明了别的根包时，按那个根包判。
	rooted := "Java 根包：org.qa.archives。\n\nimport org.qa.archives.ghost.Repo;\n"
	if got := CrossUnitADViolations("archives", deps, rooted); len(got) != 1 || !strings.Contains(got[0], "ghost") {
		t.Fatalf("AD 声明的根包下的其它单元包也要拦：%v", got)
	}
}

// Java 路径同样按契约补 DDD 分层；工具链缺失时由 pipeline 拦（见 pipeline 用例）。
func TestDDDJavaVueFilesLayering(t *testing.T) {
	files := DDDJavaVueFiles(Spec{UnitID: "pbc-gz", UnitName: "智慧监管平台", ADContract: sampleContract()})
	byPath := map[string]string{}
	for _, f := range files {
		byPath[f.Path] = f.Content
	}
	for _, want := range []string{
		"backend/src/main/java/com/gzw/supervision/domain/DddEntities.java",
		"backend/src/main/java/com/gzw/supervision/domain/RecordStore.java",
		"backend/src/main/java/com/gzw/supervision/domain/DddRepositories.java",
		"backend/src/main/java/com/gzw/supervision/application/DddUseCases.java",
		"backend/src/main/java/com/gzw/supervision/interfaces/rest/DddContracts.java",
		"backend/src/main/java/com/gzw/supervision/interfaces/rest/DddDtos.java",
		"backend/src/main/java/com/gzw/supervision/interfaces/events/DddEvents.java",
		"backend/src/main/java/com/gzw/supervision/infrastructure/memory/InMemoryRecordStore.java",
	} {
		if strings.TrimSpace(byPath[want]) == "" {
			t.Fatalf("Java DDD 分层缺少 %s", want)
		}
	}
	contracts := byPath["backend/src/main/java/com/gzw/supervision/interfaces/rest/DddContracts.java"]
	for _, want := range []string{`"GET"`, `"/api/fees"`, `"POST"`, `"/api/fees/generate"`} {
		if !strings.Contains(contracts, want) {
			t.Fatalf("Java 契约表应逐条列出接口，缺 %q", want)
		}
	}
	events := byPath["backend/src/main/java/com/gzw/supervision/interfaces/events/DddEvents.java"]
	if !strings.Contains(events, "fee.bill.created") || !strings.Contains(events, "fee.payment.done") {
		t.Fatal("Java 事件主题要按契约逐条生成")
	}
	for _, ent := range []string{"账单", "ENTITY_NAME_1"} {
		if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/domain/DddEntities.java"], ent) {
			t.Fatalf("Java 领域层要保留 AD 实体名：%s", ent)
		}
	}
	if rep := CheckContractCoverage(sampleContract(), byPath); len(rep.Gaps) != 0 {
		t.Fatalf("Java 产物应与契约对得上：%+v", rep)
	}
}

// AD 声明了别的 Java 根包时，DDD 分层要跟着走同一条根包。
//
// 这条用例挡住过一次真实缺陷：分层文件曾写死 com.gzw.supervision，与
// JavaNeutralFiles 按 AD 派生的根包不一致——Spring 扫不到，生成出来是死代码。
func TestDDDJavaVueFilesFollowADRootPackage(t *testing.T) {
	files := DDDJavaVueFiles(Spec{UnitID: "archives", UnitName: "档案库",
		ADText:     "Java 21 Spring Boot 3 Vue 3；Java 根包：org.qa.archives。",
		ADContract: sampleContract()})
	byPath := map[string]string{}
	for _, f := range files {
		byPath[f.Path] = f.Content
	}
	wantPath := "backend/src/main/java/org/qa/archives/domain/DddEntities.java"
	if strings.TrimSpace(byPath[wantPath]) == "" {
		t.Fatalf("分层目录要按 AD 根包落盘，缺 %s（实际：%v）", wantPath, sortedFilePaths(byPath))
	}
	for path, body := range byPath {
		if strings.Contains(path, "com/gzw/supervision") {
			t.Fatalf("根包已由 AD 指定，不能还往默认包写：%s", path)
		}
		if !strings.Contains(body, "package org.qa.archives.") {
			t.Fatalf("%s 的 package 声明要与 AD 根包一致", path)
		}
	}
	if rep := CheckContractCoverage(sampleContract(), byPath); len(rep.Gaps) != 0 {
		t.Fatalf("换根包不影响契约一致性：%+v", rep)
	}
}

// 回退说明必须说清「没吃契约」，不能假装用了。
func TestFallbackNoticeStatesContractNotUsed(t *testing.T) {
	files := map[string]string{"go.mod": "module i3/e\n"}
	ApplyFallbackNotice(files, "结构化区块未确认（抽取只是预填），按 Markdown 正文生成")
	body := files["README.md"] + files["README.fallback.md"]
	if !strings.Contains(body, "未使用已确认契约") || !strings.Contains(body, "未确认") {
		t.Fatalf("回退说明要写清原因：%s", body)
	}
}

// v2 契约以物理表（Tables）建模而未填旧版 Entities 时，生成的 DDD Go 代码必须能直接通过 vet / test / build，
// 且根路径 `/` 提供可交互 HTML 预览页。
func TestDDDGoFilesV2ContractWithoutLegacyEntitiesBuildsAndTests(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("没有 go")
	}
	v2 := &domain.ADContract{
		SchemaVersion: 2,
		Confirmed:     true,
		ConfirmedBy:   "PA",
		ConfirmedAt:   "01-01 07:31",
		ExtractedFrom: "pbc-detail-run:adrun-test",
		APIs: []domain.ADAPI{
			{ID: "API-01", Method: "POST", Path: "/api/carbon-factors", Request: "factorCode, version", Response: "id"},
			{ID: "API-02", Method: "GET", Path: "/api/carbon-factors/{factorCode}", Request: "factorCode", Response: "items"},
		},
		Events: []domain.ADEvent{
			{ID: "EVT-01", Topic: "energy.carbon_factor.published", Direction: "pub", Payload: "factorCode, version"},
		},
		Tables: []domain.ADTable{
			{ID: "TBL-01", Name: "carbon_factor", Columns: []domain.ADColumn{{Name: "id"}, {Name: "factor_code"}}},
		},
	}
	files := DDDGoFiles(Spec{UnitID: "pbc-energy", UnitName: "能碳管理域", Title: "发布碳因子", At: "01-01 08:00", ADContract: v2})
	if len(files) == 0 {
		t.Fatal("v2 契约应生成 DDD 代码")
	}
	if !strings.Contains(files["domain/domain.go"], "type RecordStore interface") {
		t.Fatalf("v2 无旧 Entities 时仍须声明 domain.RecordStore：%s", files["domain/domain.go"])
	}
	if rep := CheckContractCoverage(v2, files); len(rep.Gaps) != 0 || !rep.OK() {
		t.Fatalf("v2 生成代码契约一致性应全绿：%+v", rep)
	}
	dir := t.TempDir()
	for p, body := range files {
		full := filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(context.Background(), "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("vet", "./..."); err != nil {
		t.Fatalf("vet: %v\n%s", err, out)
	}
	if out, err := run("test", "-v", "-count=1", "./..."); err != nil {
		t.Fatalf("test: %v\n%s", err, out)
	} else if !strings.Contains(out, "TestPreviewRootServesHTML") {
		t.Fatalf("期望包含根路径预览页单测：\n%s", out)
	}
	if out, err := run("build", "-o", "app.bin", "./cmd/service"); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
}

// 验证内置业务预览 HTML 的 <head> 均携带零开销 data favicon，避免浏览器控制台报 /favicon.ico 404。
func TestDDDPreviewHTMLIncludesDataFavicon(t *testing.T) {
	const wantIcon = `<link rel="icon" href="data:,">`
	shape := ShapeOf(Spec{UnitID: "pbc-energy", UnitName: "能碳管理域", ADContract: sampleContract()})
	html := dddPreviewHTML(shape)
	headStart := strings.Index(html, "<head>")
	headEnd := strings.Index(html, "</head>")
	if headStart < 0 || headEnd <= headStart {
		t.Fatalf("dddPreviewHTML 缺少 <head>...</head>：%s", html)
	}
	if !strings.Contains(html[headStart:headEnd], wantIcon) {
		t.Fatalf("dddPreviewHTML 的 <head> 应包含 %s，实际：\n%s", wantIcon, html[headStart:headEnd])
	}

	files := DDDGoFiles(Spec{UnitID: "pbc-energy", UnitName: "能碳管理域", ADContract: sampleContract()})
	router := files["interfaces/httpapi/router.go"]
	if !strings.Contains(router, `<link rel=\"icon\" href=\"data:,\">`) {
		t.Fatalf("生成的 router.go 预览页常量应包含 data favicon")
	}

	// 同包其余内置预览 HTML 同步检查。
	matFiles := materialCode(Spec{UnitID: "mat-demo", UnitName: "材料入库"})
	if !strings.Contains(matFiles["web/index.html"], wantIcon) {
		t.Fatalf("materialinbound/web/index.html 应包含 %s", wantIcon)
	}
	if body, err := javaStoryTemplates.ReadFile("java_story/index.html"); err != nil || !strings.Contains(string(body), wantIcon) {
		t.Fatalf("java_story/index.html 应包含 %s (err=%v)", wantIcon, err)
	}
	jvFiles := legacyJavaVueFiles(Spec{UnitID: "pbc-jv", UnitName: "监管域", Title: "列表", ADText: "Vue 3 + Spring Boot 3"})
	foundJV := false
	for _, f := range jvFiles {
		if f.Path == "frontend/index.html" {
			foundJV = true
			if !strings.Contains(f.Content, `<link rel="icon" href="data:,"`) {
				t.Fatalf("Java+Vue 内置 frontend/index.html 应包含 data favicon：%s", f.Content)
			}
		}
	}
	if !foundJV {
		t.Fatal("未找到 Java+Vue 内置 frontend/index.html")
	}
}
