package pipeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// newTestStore 造一个落在临时目录里的产物仓库。
func newTestStore(t *testing.T) *artifacts.Store {
	t.Helper()
	return artifacts.New(t.TempDir())
}

// newTestPipeline 造一条执行流水线：工作区与产物仓库都在临时目录里。
//
// 产物仓库必须显式指定：默认是仓库根下的 ./.i3-artifacts，
// 测试跑在包目录下时会在源码树里留下产物。
func newTestPipeline(t *testing.T) *Pipeline {
	t.Helper()
	p, err := New(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p.Store = newTestStore(t)
	// 测试起的是真进程：哪怕测试中途失败，也得把它收掉。
	t.Cleanup(p.StopAll)
	return p
}

// testSpec 是测试用的交付单元输入。
func testSpec() codegen.Spec {
	return codegen.Spec{
		UnitID: "fee", UnitName: "收费缴费", Kind: "pbc",
		Title: "测试基线", Change: "new", At: "11-24 10:00",
	}
}

func filesOf(s codegen.Spec) []codegen.File { return codegen.Files(s) }

// 已确认的结构化 AD 契约要进生成上下文；未确认/没有结构时不能带进去（Gitee #IL2RJA）。
func TestCodeUsesConfirmedADContractAsGenerationContext(t *testing.T) {
	ctx := t.Context()
	pipe := newTestPipeline(t)
	unit := wf.UnitInfo{ID: "visitor", Kind: "pbc"}

	confirmed := &domain.ADContract{
		Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00",
		APIs: []domain.ADAPI{{Method: "GET", Path: "/api/visitor/passes", Response: "id"}},
	}
	files, err := pipe.Code(ctx, wf.GenerationInput{
		Unit: unit, Title: "访客通行凭证", ADText: "# 老正文\n后端采用 Go 1.24 服务。\n", ADContract: confirmed,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := files["ad-contract.json"]
	if !ok {
		t.Fatalf("已确认的契约应写进生成上下文：%v", keysOf(files))
	}
	if !strings.Contains(got, "/api/visitor/passes") || !strings.Contains(got, `"confirmed": true`) {
		t.Fatalf("上下文里应是那份已确认的契约：%s", got)
	}

	// 未确认（nil）时什么都不加：没有契约比一份没人确认过的契约更安全。
	plain, err := pipe.Code(ctx, wf.GenerationInput{Unit: unit, Title: "访客通行凭证", ADText: "# 老正文\n后端采用 Go 1.24 服务。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plain["ad-contract.json"]; ok {
		t.Fatal("没有已确认契约时不该产出契约文件")
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// 全链路：生成 → 构建 → 产物仓库 → 部署 → 健康检查 → 停止。
//
// 这条测试是「执行侧真的能跑」的证据：它真的编译了代码、真的起了进程、
// 真的等到 /healthz 返回 200。它需要 go 工具链；没有就跳过。
func TestRealBuildAndDeploy(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	ctx := context.Background()
	p := newTestPipeline(t)

	spec := testSpec()
	files := map[string]string{}
	for _, f := range filesOf(spec) {
		files[f.Path] = f.Content
	}
	// 老模块有独立辅助命令时，仍应构建原来的根包。
	files["server.go"] = files["main.go"]
	delete(files, "main.go")
	files["cmd/service/main.go"] = "package main\nfunc main() {}\n"

	// 构建：必须是真编译，且 digest 是二进制字节的摘要。
	out, err := p.Build(ctx, "fee", "1.0.1", domain.KindPBC, files)
	if err != nil {
		t.Fatalf("构建应成功：%v", err)
	}
	if !out.Binary {
		t.Fatal("PBC 制品应产出可执行文件")
	}
	if !strings.HasPrefix(out.Digest, "sha256:") || len(out.Digest) != len("sha256:")+64 {
		t.Fatalf("digest 格式不对：%s", out.Digest)
	}
	// 同样的源码必须得到同样的 digest：内容寻址。
	out2, err := p.Build(ctx, "fee", "1.0.1", domain.KindPBC, files)
	if err != nil {
		t.Fatal(err)
	}
	if out2.Digest != out.Digest {
		t.Fatalf("同样内容的 digest 应相同：%s vs %s", out.Digest, out2.Digest)
	}

	// 产物仓库：按 digest 能取回，且内容校验通过。
	got, err := p.Store.Get(out.Digest)
	if err != nil {
		t.Fatalf("应能按 digest 取回产物：%v", err)
	}
	if len(got) == 0 {
		t.Fatal("取回的产物为空")
	}
	if _, err := p.Store.Get("sha256:00000000000000"); err == nil {
		t.Fatal("不存在的 digest 应报错")
	}

	// 部署：真起进程，等健康检查真的 200。
	dep, err := p.Deploy(ctx, "fee", "test", "1.0.1", out.Digest, true)
	if err != nil {
		t.Fatalf("部署应成功：%v", err)
	}
	if dep.Skipped {
		t.Fatal("有可执行产物时不应跳过部署")
	}
	if dep.Health == "" {
		t.Fatal("部署结果应带健康检查结论")
	}
	resp, err := http.Get(dep.URL + "/healthz")
	if err != nil {
		t.Fatalf("部署地址应可访问：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("健康检查应 200，实际 %d", resp.StatusCode)
	}
	if !p.Alive("fee", "test") {
		t.Fatal("部署进程应还活着")
	}

	// 停止：回滚走这条路，进程要真的结束。
	p.Stop("fee", "test")
	if p.Alive("fee", "test") {
		t.Fatal("停止后不应还活着")
	}
}

// Agent 单元的代码制品是编排定义：没有独立进程，部署要如实说「跳过」。
func TestAgentArtifactHasNoProcess(t *testing.T) {
	ctx := context.Background()
	p := newTestPipeline(t)
	code := map[string]string{
		"agent/definition.json": `{"unit":"qa","name":"交付质检 Agent","version":"1.0.0","stages":["方案","原型","构建","验证","发布"]}`,
		"agent/README.md":       "# 定义\n",
		// 即使夹带 Go 模块文件，也按登记类型校验定义。
		"go.mod": "module example.com/notes\n",
	}
	res, err := p.Test(ctx, "qa", "1.0.1", domain.KindAgent, code)
	if err != nil {
		t.Fatalf("Agent 制品的结构校验应通过：%v", err)
	}
	if res.Total == 0 || res.Pass != res.Total {
		t.Fatalf("结构校验应全过：%+v", res)
	}
	out, err := p.Build(ctx, "qa", "1.0.1", domain.KindAgent, code)
	if err != nil {
		t.Fatalf("Agent 制品应能构建（内容摘要）：%v", err)
	}
	if out.Binary {
		t.Fatal("Agent 定义没有独立进程")
	}
	dep, err := p.Deploy(ctx, "qa", "test", "1.0.1", out.Digest, false)
	if err != nil {
		t.Fatal(err)
	}
	if !dep.Skipped || dep.URL != "" {
		t.Fatalf("没有进程就不该编 URL：%+v", dep)
	}
}

// 坏掉的制品必须让测试失败，而不是被当成全绿。
func TestBrokenCodeFailsTheTest(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	ctx := context.Background()
	files := map[string]string{
		"go.mod":       "module i3/broken\n\ngo 1.21\n",
		"main.go":      "package main\n\nfunc main() { this is not go }\n",
		"main_test.go": "package main\n",
	}
	out, err := testDeliveryGo(ctx, "broken", files, runBacklogTestOnHost)
	if err == nil || out.Total != 0 || !strings.Contains(out.Output, "main.go") {
		t.Fatalf("编译错误必须保留诊断，不计入用例：%+v, %v", out, err)
	}
}

func TestScaffoldScopeFollowsExecutedTestsAndRuntime(t *testing.T) {
	ctx := t.Context()
	pipe := newTestPipeline(t)
	spec := wf.GenerationInput{Unit: wf.UnitInfo{ID: "visitor", Kind: "pbc"}, Title: "访客通行凭证", ADText: "# AD\n后端采用 Go 1.24 服务。"}
	files, err := pipe.Code(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("删说明不能把健康检查变成业务测试", func(t *testing.T) {
		withoutReadme := maps.Clone(files)
		delete(withoutReadme, "README.scaffold.md")
		result, err := testDeliveryGo(ctx, "visitor", withoutReadme, runBacklogTestOnHost)
		if err != nil || result.Total != 1 || result.Scope != "scaffold" {
			t.Fatalf("应标为脚手架：%+v, %v", result, err)
		}
	})
	t.Run("加技术检查仍只有脚手架", func(t *testing.T) {
		extra := maps.Clone(files)
		extra["main.go"] = strings.Replace(extra["main.go"], `"ok": true`, `"ok": true, "ready": true`, 1)
		extra["manual_test.go"] = `package main
import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)
func TestManualHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var response map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response["ready"] != true {
		t.Fatalf("健康检查应返回 ready，实际 %s", rec.Body)
	}
}
`
		result, err := testDeliveryGo(ctx, "visitor", extra, runBacklogTestOnHost)
		if err != nil || result.Total != 2 || result.Scope != "scaffold" {
			t.Fatalf("应标为脚手架：%+v, %v", result, err)
		}
	})
	t.Run("人工实现和业务测试不受遗留说明影响", func(t *testing.T) {
		withBusiness := maps.Clone(files)
		withBusiness["main.go"] = strings.Replace(withBusiness["main.go"], `i3ScaffoldHealthScope = "scaffold"`, `i3ScaffoldHealthScope = "business"`, 1)
		withBusiness["main.go"] = strings.Replace(withBusiness["main.go"], "\treturn mux", `	mux.HandleFunc("/visitor/pass", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode("valid")
	})
	return mux`, 1)
		withBusiness["main_test.go"] = strings.Replace(withBusiness["main_test.go"], `body["scope"] != "scaffold"`, `body["scope"] != "business"`, 1) + `
func TestVisitorPass(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/visitor/pass", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("访客凭证接口应返回 200，实际 %d", rec.Code)
	}
}
`
		result, err := testDeliveryGo(ctx, "visitor", withBusiness, runBacklogTestOnHost)
		if err != nil || result.Total != 2 || result.Scope == "scaffold" {
			t.Fatalf("技术和业务测试同时通过：%+v, %v", result, err)
		}
	})
	t.Run("AI 整改实现业务路由与单测但遗留脚手架常量时仍判为业务态且可自动提升", func(t *testing.T) {
		reworked := maps.Clone(files)
		reworked["internal/biz/service.go"] = "package biz\nfunc Label() string { return \"ok\" }\n"
		reworked["main.go"] = strings.Replace(reworked["main.go"], "\treturn mux", `	mux.HandleFunc("/api/v1/items", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode("ok")
	})
	return mux`, 1)
		reworked["main_test.go"] = reworked["main_test.go"] + `
func TestBusinessItemsRoute(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/items", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("业务路由应返回 200，实际 %d", rec.Code)
	}
}
`
		result, err := testDeliveryGo(ctx, "visitor-reworked", reworked, runBacklogTestOnHost)
		if err != nil || result.Total != 2 || result.Scope == "scaffold" {
			t.Fatalf("具备业务路由与业务单测时不应误标 scaffold：%+v, %v", result, err)
		}
		if !codegen.PromoteScaffoldRuntimeToBusiness(reworked) {
			t.Fatal("PromoteScaffoldRuntimeToBusiness 应将遗留脚手架常量提升为 business")
		}
		if codegen.IsScaffoldRuntime(reworked["main.go"]) {
			t.Fatal("提升后 main.go 不应再命中 IsScaffoldRuntime")
		}
		promotedRes, err := testDeliveryGo(ctx, "visitor-promoted", reworked, runBacklogTestOnHost)
		if err != nil || promotedRes.Total != 2 || promotedRes.Scope == "scaffold" {
			t.Fatalf("提升后单测应全绿且非 scaffold：%+v, %v", promotedRes, err)
		}
	})
}

// 同一单元推到两个环境：两个进程必须同时活着（#19）。
//
// 根因是所有环境共用一个 app.bin，第二个环境的 WriteFile 覆盖了第一个环境
// 正在执行的可执行文件，那个进程当场退出。这里按真实路径起两个进程来验。
func TestSameUnitTwoEnvsStayAlive(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	ctx := context.Background()
	p := newTestPipeline(t)

	spec := testSpec()
	files := map[string]string{}
	for _, f := range filesOf(spec) {
		files[f.Path] = f.Content
	}
	out, err := p.Build(ctx, "fee", "1.0.1", domain.KindPBC, files)
	if err != nil {
		t.Fatalf("构建应成功：%v", err)
	}
	a, err := p.Deploy(ctx, "fee", "SIT", "1.0.1", out.Digest, true)
	if err != nil {
		t.Fatalf("部署 SIT 应成功：%v", err)
	}
	b, err := p.Deploy(ctx, "fee", "UAT", "1.0.1", out.Digest, true)
	if err != nil {
		t.Fatalf("部署 UAT 应成功：%v", err)
	}
	if a.URL == b.URL {
		t.Fatalf("两个环境应是两个进程，URL 却相同：%s", a.URL)
	}
	if !p.Alive("fee", "SIT") {
		t.Fatal("部署 UAT 之后 SIT 的进程不应被带走")
	}
	if !p.Alive("fee", "UAT") {
		t.Fatal("UAT 的进程应活着")
	}
	// 两个地址都要真的能应答：只看登记表不够，进程可能已经死了而哨兵还没清。
	for _, u := range []string{a.URL, b.URL} {
		resp, err := http.Get(u + "/healthz")
		if err != nil {
			t.Fatalf("%s 应可访问：%v", u, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s 健康检查应 200，实际 %d", u, resp.StatusCode)
		}
	}
	// 停一个环境不连坐另一个：回滚只收回自己那一份。
	p.Stop("fee", "SIT")
	if p.Alive("fee", "SIT") {
		t.Fatal("停掉 SIT 之后不应还活着")
	}
	if !p.Alive("fee", "UAT") {
		t.Fatal("停掉 SIT 不应把 UAT 的进程一起收掉")
	}
}

func TestIsolatedBuildCannotRunInComposer(t *testing.T) {
	repo := newTestStore(t)
	digest, _, err := repo.PutIsolated([]byte("验收用制品"))
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{Store: repo}
	_, err = p.Deploy(t.Context(), "material", "test", "1.0.1", digest, true)
	if err == nil || !strings.Contains(err.Error(), "需要独立运行环境") {
		t.Fatalf("应在接触本机部署器之前拒绝隔离制品：%v", err)
	}
}

func TestBuildGoForTargetPreservesNativeBinary(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	ctx := context.Background()
	p := newTestPipeline(t)

	files := map[string]string{
		"go.mod":  "module example.com/crossunit\n\ngo 1.22\n",
		"main.go": "package main\nfunc main() {}\n",
	}

	// 1. 先按宿主机原生架构走常规构建，记录本地 app.bin 与产物仓库字节。
	nativeOut, err := p.Build(ctx, "fee", "1.0.1", domain.KindPBC, files)
	if err != nil {
		t.Fatalf("原生构建失败：%v", err)
	}
	nativeBinPath := filepath.Join(p.Work, "fee", "1.0.1", "app.bin")
	nativeBinBefore, err := os.ReadFile(nativeBinPath)
	if err != nil {
		t.Fatalf("读取原生 app.bin 失败：%v", err)
	}

	// 2. 跨架构编译 linux/amd64，即使宿主机是 arm64 也必须产出 e_machine=0x003e 的静态 ELF。
	amd64Bin, amd64Digest, err := p.BuildGoForTarget(ctx, "fee", "1.0.1", files, "linux", "amd64")
	if err != nil {
		t.Fatalf("BuildGoForTarget(linux/amd64) 失败：%v", err)
	}
	if len(amd64Bin) < 20 || amd64Bin[0] != 0x7f || amd64Bin[1] != 'E' || amd64Bin[2] != 'L' || amd64Bin[3] != 'F' {
		t.Fatalf("linux/amd64 产物不是合法 ELF")
	}
	if amd64Bin[4] != 2 || amd64Bin[5] != 1 {
		t.Fatalf("期望 64 位小端 ELF，实际 class=%d data=%d", amd64Bin[4], amd64Bin[5])
	}
	if got := binary.LittleEndian.Uint16(amd64Bin[18:20]); got != 0x003e {
		t.Fatalf("期望 linux/amd64 e_machine=0x003e，实际 0x%04x", got)
	}
	if want := artifacts.DigestOf(amd64Bin); amd64Digest != want {
		t.Fatalf("digest 不一致：got %s want %s", amd64Digest, want)
	}

	// 3. 验证隔离目录已产出，且原生 app.bin 与产物仓库均未被覆盖或改动。
	if _, err := os.Stat(filepath.Join(p.Work, "fee", "1.0.1", "linux-amd64", "app.bin")); err != nil {
		t.Fatalf("期望独立子目录保留 linux-amd64/app.bin：%v", err)
	}
	nativeBinAfter, err := os.ReadFile(nativeBinPath)
	if err != nil {
		t.Fatalf("重读原生 app.bin 失败：%v", err)
	}
	if !bytes.Equal(nativeBinBefore, nativeBinAfter) {
		t.Fatal("BuildGoForTarget 不得覆盖或修改原生 app.bin")
	}
	storedNative, err := p.Store.Get(nativeOut.Digest)
	if err != nil || !bytes.Equal(storedNative, nativeBinBefore) {
		t.Fatalf("原生 digest 在产物仓库中的字节不应受影响：%v", err)
	}

	// 4. 验证新版 cmd/service 子包布局也能正确交叉编译到 linux/arm64。
	svcFiles := map[string]string{
		"go.mod":              "module example.com/crosssvc\n\ngo 1.22\n",
		domain.GoServiceEntry: "package main\nfunc main() {}\n",
	}
	arm64Bin, arm64Digest, err := p.BuildGoForTarget(ctx, "fee-svc", "1.0.2", svcFiles, "linux", "arm64")
	if err != nil {
		t.Fatalf("BuildGoForTarget(cmd/service, linux/arm64) 失败：%v", err)
	}
	if got := binary.LittleEndian.Uint16(arm64Bin[18:20]); got != 0x00b7 {
		t.Fatalf("期望 linux/arm64 e_machine=0x00b7，实际 0x%04x", got)
	}
	if arm64Digest != artifacts.DigestOf(arm64Bin) {
		t.Fatalf("arm64 digest 不一致")
	}
}

func TestGoPreviewInjectsDataDirUnitIDAndStripsHostDaprEnv(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	t.Setenv("DAPR_HTTP_PORT", "3500")
	t.Setenv("DAPR_HTTP_ENDPOINT", "http://127.0.0.1:3500")
	t.Setenv("DAPR_GRPC_PORT", "50001")
	t.Setenv("DAPR_API_TOKEN", "workbench-secret")

	ctx := context.Background()
	p := newTestPipeline(t)

	files := map[string]string{
		"go.mod": "module example.com/envcheck\n\ngo 1.22\n",
		"main.go": `package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
)

func main() {
	ln, err := net.Listen("tcp", os.Getenv("ADDR"))
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"ok\":true}"))
	})
	mux.HandleFunc("/env", func(w http.ResponseWriter, _ *http.Request) {
		m := map[string]string{}
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok {
				m[k] = v
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(m)
	})
	fmt.Fprintf(os.Stderr, "listen=%s\n", ln.Addr().String())
	if err := http.Serve(ln, mux); err != nil {
		panic(err)
	}
}
`,
	}

	out, err := p.Build(ctx, "billing-unit", "1.0.1", domain.KindPBC, files)
	if err != nil {
		t.Fatalf("构建 Go 预览服务失败：%v", err)
	}
	dep, err := p.Deploy(ctx, "billing-unit", "test", "1.0.1", out.Digest, true)
	if err != nil {
		t.Fatalf("部署 Go 预览服务失败：%v", err)
	}

	resp, err := http.Get(dep.URL + "/env")
	if err != nil {
		t.Fatalf("读取 Go 预览服务 /env 失败：%v", err)
	}
	defer resp.Body.Close()
	var envMap map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&envMap); err != nil {
		t.Fatalf("解析 /env 响应失败：%v", err)
	}

	wantDir, err := p.specDataDir("billing-unit", "test")
	if err != nil {
		t.Fatal(err)
	}
	if envMap["I3_SPEC_DATA_DIR"] != wantDir {
		t.Fatalf("I3_SPEC_DATA_DIR=%q，期望 %q", envMap["I3_SPEC_DATA_DIR"], wantDir)
	}
	if envMap["I3_DATA_DIR"] != wantDir {
		t.Fatalf("I3_DATA_DIR=%q，期望 %q", envMap["I3_DATA_DIR"], wantDir)
	}
	if envMap["I3_UNIT_ID"] != "billing-unit" {
		t.Fatalf("I3_UNIT_ID=%q，期望 billing-unit", envMap["I3_UNIT_ID"])
	}
	for _, key := range []string{"DAPR_HTTP_PORT", "DAPR_HTTP_ENDPOINT", "DAPR_GRPC_PORT", "DAPR_API_TOKEN"} {
		if v, ok := envMap[key]; ok {
			t.Fatalf("Go 预览进程不应继承宿主 %s=%q", key, v)
		}
	}
}

// ---------- 契约先行 + DDD 分层（Gitee #IL2RJB）----------

func dddContract() *domain.ADContract {
	return &domain.ADContract{Confirmed: true, ConfirmedBy: "PO", ConfirmedAt: "12-16 10:00", ExtractedFrom: "1.0.4",
		APIs: []domain.ADAPI{
			{Method: "GET", Path: "/api/fees", Request: "account", Response: "id"},
			{Method: "POST", Path: "/api/fees/generate", Request: "account", Response: "id",
				Errors: []domain.ADApiError{{Code: "409", Meaning: "幂等冲突"}}},
		},
		Events:   []domain.ADEvent{{Topic: "fee.bill.created", Direction: "pub", Payload: "id"}},
		Entities: []domain.ADEntity{{Name: "账单", Fields: []domain.ADField{{Name: "id", Type: "bigint", Required: true}}}},
	}
}

// 契约不合格时拒绝生成，错误逐条点名。
func TestCodeRefusesInvalidConfirmedContractWithPerItemReasons(t *testing.T) {
	pipe := newTestPipeline(t)
	bad := dddContract()
	bad.APIs[0].Path = "api/fees" // 路径非法
	bad.APIs[0].Errors = []domain.ADApiError{{Code: "409", Meaning: "冲突"}}
	bad.APIs[1].Errors = []domain.ADApiError{{Code: "409", Meaning: "重复"}} // 同一码两套含义
	bad.Events[0].Direction = ""
	bad.Entities[0].Fields = nil
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: "# 老正文\n", ADContract: bad,
	})
	if err == nil {
		t.Fatalf("不合格的契约必须拒绝生成，实际产出 %d 个文件", len(files))
	}
	if files != nil {
		t.Fatal("拒绝时不应产出任何文件")
	}
	for _, want := range []string{"必须以 / 开头", "含义不一致", "没写方向", "没有字段"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误要逐条点名 %q，实际：%v", want, err)
		}
	}
}

// 无已确认契约时回退 AD 正文，并在交付说明里写清原因——不允许假装用了契约。
func TestCodeWithoutConfirmedContractFallsBackAndSaysWhy(t *testing.T) {
	pipe := newTestPipeline(t)
	res := domain.ADResolution{Authority: domain.ADAuthorityMarkdown,
		Reason: "结构化区块未确认（抽取只是预填），按 Markdown 正文生成"}
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "visitor", Kind: "pbc"}, Title: "访客通行", ADText: "# 老正文\n后端采用 Go 1.24 服务。\n", ADStructure: &res,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["ad-contract.json"]; ok {
		t.Fatal("没有已确认契约时不该带契约文件")
	}
	body := files["README.fallback.md"] + files["README.md"]
	if !strings.Contains(body, "未使用已确认契约") || !strings.Contains(body, "未确认") {
		t.Fatalf("回退说明要写清原因：%v", keysOf(files))
	}
	if _, ok := files["domain/domain.go"]; ok {
		t.Fatal("没有契约时不该生成 DDD 分层代码")
	}
}

// Go 路径：DDD 分层齐全、路由与 DTO 逐条生成、生成物能编译且单测通过。
func TestCodeGeneratesDDDLayersForConfirmedContract(t *testing.T) {
	pipe := newTestPipeline(t)
	c := dddContract()
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: "# 老正文\n后端采用 Go 1.24 服务。\n", ADContract: c,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"domain/domain.go", "app/gateway.go", "interfaces/httpapi/router.go",
		"interfaces/events/events.go", "infrastructure/memory/repository.go", "cmd/service/main.go",
	} {
		if files[want] == "" {
			t.Fatalf("DDD 分层缺少 %s：%v", want, keysOf(files))
		}
	}
	if !strings.Contains(files["interfaces/httpapi/router.go"], "POST /api/fees/generate") {
		t.Fatal("路由要按契约逐条生成")
	}
	if !strings.Contains(files["README.md"], "契约 → 代码一致性") {
		t.Fatal("生成结果里要带一致性校验结论")
	}
	if !strings.Contains(files["README.md"], "不做 Event Sourcing") {
		t.Fatal("README 要写明不做 ES / CQRS")
	}
	// 真编译 + 真跑单测。
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过编译")
	}
	dir := t.TempDir()
	for p, content := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("test", "-count=1", "./..."); err != nil {
		t.Fatalf("生成单元内的 go test 应通过：%v\n%s", err, out)
	}
	if out, err := run("build", "-o", "app.bin", "./cmd/service"); err != nil {
		t.Fatalf("生成物应能编译：%v\n%s", err, out)
	}
}

// Java+Vue 路径：工具链缺失时走既有拦截分支，并断言拦截原因。
func TestCodeGeneratesDDDForJavaVue(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("I3_JAVA_M2", filepath.Join(emptyDir, "missing-m2"))
	t.Setenv("I3_VUE_TOOLCHAIN", filepath.Join(emptyDir, "missing-vue3"))
	pipe := &Pipeline{}
	ad := "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3 + 达梦 DM8"
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit:  wf.UnitInfo{ID: "pbc-gz", Name: "智慧监管平台", Kind: "pbc"},
		Title: "智慧监管平台", ADText: ad, ADContract: dddContract(),
	})
	if err == nil {
		t.Fatalf("工具链缺失时应拦截，实际产出 %d 个文件", len(files))
	}
	if !strings.Contains(err.Error(), "拒绝静默降级为 Go 脚手架") || !strings.Contains(err.Error(), "Maven (mvn)") {
		t.Fatalf("拦截原因要点名缺失工具链：%v", err)
	}
	if files != nil {
		t.Fatal("拦截时不应返回文件")
	}
}

// 跨单元内部包引用在生成阶段就被拦住。
//
// 两件事分开验：
//   - 扫描函数认得出「引用别的单元内部包」与「引用了未声明依赖的单元」；
//   - Pipeline.Code 真的在落文件之前调它，并且一条违规就让整次生成失败（不落半成品）。
func TestCodeRefusesCrossUnitInternalImport(t *testing.T) {
	c := dddContract()
	c.Dependencies = []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}
	leaked := map[string]string{"domain/leak.go": "package domain\n\nimport \"i3/notice/internal/db\"\n\nvar _ = db.Open\n"}
	if bad := codegen.CrossUnitViolations("fee", c.Dependencies, leaked); len(bad) == 0 {
		t.Fatal("跨单元内部包必须被扫描拦住")
	}

	// 把生成器换成一个「会写出违规引用」的版本：Code 必须报错且不返回文件。
	original := dddGoFiles
	t.Cleanup(func() { dddGoFiles = original })
	dddGoFiles = func(spec codegen.Spec) map[string]string {
		out := original(spec)
		out["domain/leak.go"] = "package domain\n\nimport \"i3/notice/internal/db\"\n\nvar _ = db.Open\n"
		return out
	}
	pipe := newTestPipeline(t)
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: "# 老正文\n后端采用 Go 1.24 服务。\n", ADContract: c,
	})
	if err == nil {
		t.Fatalf("生成阶段就该拒绝，实际落出 %d 个文件：%v", len(files), keysOf(files))
	}
	if files != nil {
		t.Fatal("拒绝时不应返回半成品")
	}
	if !strings.Contains(err.Error(), "内部包") || !strings.Contains(err.Error(), "notice") {
		t.Fatalf("错误要点名是哪一条跨单元引用：%v", err)
	}
}

// fakeJavaToolchain 让 Java+Vue 分支真的走到生成那一步。
//
// 只指目录不够：JavaVueToolchainMissing 还要 exec.LookPath("java") 与 exec.LookPath("mvn")，
// 精简的 Alpine go-test 容器没有宿主机自带的 /usr/bin/java，因此必须把 PATH 隔离到
// 临时目录并同时提供可执行的假 java（返回 JDK 21 版本串）和假 mvn，避免在宿主机上
// 静默穿透到宿主 /usr/bin/java。这样测的是跨单元拦截，不是工具链拦截。
func fakeJavaToolchain(t *testing.T) {
	t.Helper()
	m2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(m2, "org", "springframework", "boot"), 0o755); err != nil {
		t.Fatal(err)
	}
	vue := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vue, "node_modules", "vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vue, "node_modules", "vite", "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	javaStub := "#!/bin/sh\necho 'openjdk version \"21.0.6\" 2025-01-21' >&2\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "java"), []byte(javaStub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "mvn"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_JAVA_M2", m2)
	t.Setenv("I3_VUE_TOOLCHAIN", vue)
	t.Setenv("PATH", bin)
	if missing := JavaVueToolchainMissing(); len(missing) > 0 {
		t.Fatalf("假工具链没搭好，仍缺：%v", missing)
	}
}

// Java+Vue 单元：AD 正文里写死别的单元的 Java 包，生成阶段就拒绝。
//
// 与 Go 路径拦的是同一件事（issue 第 3 条没限定语言）。这条用例曾经直接走进
// 工具链拦截分支，测不到跨单元——所以先把假工具链搭起来，确认真的到了生成。
func TestCodeRefusesCrossUnitImportInJavaAD(t *testing.T) {
	fakeJavaToolchain(t)
	pipe := newTestPipeline(t)
	ad := "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3\n\n" +
		"通知直接读通知单元的仓储实现：\n\n```java\nimport com.gzw.supervision.notice.NoticeRepository;\n```\n"
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: ad, ADContract: dddContract(),
	})
	if err == nil {
		t.Fatalf("Java 单元引用别的单元的包应被拒绝，实际产出 %d 个文件：%v", len(files), keysOf(files))
	}
	if files != nil {
		t.Fatal("拒绝时不应返回半成品")
	}
	if !strings.Contains(err.Error(), "跨单元") || !strings.Contains(err.Error(), "notice") {
		t.Fatalf("错误要点名是哪一条跨单元引用：%v", err)
	}
}

// Java+Vue 分支返回前也要扫生成树，而不是只有 Go 分支扫。
//
// 生成器本身不写跨单元引用，所以把 javaNeutralFiles 换成一个「多写一个文件」的
// 版本，验证 Code 真的在 return 前扫过整棵树。
func TestCodeRefusesCrossUnitImportInJavaTree(t *testing.T) {
	fakeJavaToolchain(t)
	original := javaNeutralFiles
	t.Cleanup(func() { javaNeutralFiles = original })
	javaNeutralFiles = func(unit, ad string) (map[string]string, error) {
		files, err := original(unit, ad)
		if err != nil {
			return nil, err
		}
		files["backend/src/main/java/com/gzw/supervision/domain/Leak.java"] = "package com.gzw.supervision.domain;\n\nimport com.gzw.supervision.ghost.Repo;\n\npublic class Leak {}\n"
		return files, nil
	}
	pipe := newTestPipeline(t)
	ad := "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3"
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: ad, ADContract: dddContract(),
	})
	if err == nil {
		t.Fatalf("Java 生成树里的跨单元引用应被拒绝，实际产出 %d 个文件", len(files))
	}
	if !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("错误要点名是哪个单元的包：%v", err)
	}
}

// AD 里引用的是契约声明过的依赖单元：放行，不误拦正常交付。
func TestCodeAllowsDeclaredDependencyInJavaAD(t *testing.T) {
	fakeJavaToolchain(t)
	pipe := newTestPipeline(t)
	ad := "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3\n\n```java\nimport com.gzw.supervision.notice.NoticeClient;\n```\n"
	c := dddContract()
	c.Dependencies = []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}
	files, err := pipe.Code(t.Context(), wf.GenerationInput{
		Unit: wf.UnitInfo{ID: "fee", Kind: "pbc"}, Title: "批量生成缴费单", ADText: ad, ADContract: c,
	})
	if err != nil {
		t.Fatalf("已声明依赖不应被拦：%v", err)
	}
	if len(files) == 0 {
		t.Fatal("应正常产出文件")
	}
}

// 验证 #IL7NPK：AD 未指定语言且仓内无源码时，默认生成企业标准 Java V5（PostgreSQL 16+ + MyBatis-Plus + Flyway + ArchUnit + Vue 3.5）；
// 同时验证仓内已有 go.mod（即使 AD 未写语言）时必须保持 Go 不被误切为 Java。
func TestCodeDefaultsToJavaV5AndProtectsExistingGoRepo(t *testing.T) {
	t.Run("空 AD 默认生成企业标准 Java V5（含 ADContract 与 PostgreSQL 16+）", func(t *testing.T) {
		fakeJavaToolchain(t)
		pipe := newTestPipeline(t)
		files, err := pipe.Code(t.Context(), wf.GenerationInput{
			Unit:       wf.UnitInfo{ID: "order-center", Name: "订单中心", Kind: "pbc"},
			Title:      "订单初始化",
			ADText:     "# 架构设计\n订单与台账管理，未显式指定语言与数据库。",
			ADContract: dddContract(),
		})
		if err != nil {
			t.Fatalf("默认 Java V5 生成失败：%v", err)
		}
		if _, hasGo := files["go.mod"]; hasGo {
			t.Fatal("默认生成不应产出 go.mod")
		}
		for _, want := range []string{
			"pbc.yaml",
			"backend/pom.xml",
			"backend/src/main/resources/application.yml",
			"database/migrations/common/V001__init.sql",
			"database/migrations.lock.json",
			"frontend/package.json",
			"ad-contract.json",
			codegen.UnitPackageManifestFile,
		} {
			if strings.TrimSpace(files[want]) == "" {
				t.Fatalf("默认 Java V5 缺少关键文件 %s", want)
			}
		}
		if !strings.Contains(files["pbc.yaml"], "provider: postgresql16") || !strings.Contains(files["pbc.yaml"], "access: mybatis-plus") {
			t.Fatalf("默认 Java V5 应使用 PostgreSQL 16+ 与 MyBatis-Plus：%s", files["pbc.yaml"])
		}
		if !strings.Contains(files["backend/pom.xml"], "mybatis-plus-spring-boot3-starter") || !strings.Contains(files["backend/pom.xml"], "archunit") {
			t.Fatalf("backend/pom.xml 应含 MyBatis-Plus 与 ArchUnit")
		}
		if !strings.Contains(files["README.md"], "契约 → 代码一致性") {
			t.Fatalf("带 ADContract 时 README 应包含契约一致性校验结论")
		}
	})

	t.Run("空 AD 但已有存量 go.mod 指纹必须保持 Go 不被误切 Java", func(t *testing.T) {
		// 刻意不配置假 Java 工具链：如果误走 Java 分支会直接报缺少工具链！
		pipe := newTestPipeline(t)
		files, err := pipe.Code(t.Context(), wf.GenerationInput{
			Unit:               wf.UnitInfo{ID: "legacy-go", Name: "存量 Go 服务", Kind: "pbc"},
			Title:              "存量维护",
			ADText:             "# 架构设计\n通用业务台账，未提语言。",
			ExistingStackFiles: []string{"go.mod"},
		})
		if err != nil {
			t.Fatalf("存量 go.mod 单元应保持 Go 而不受默认 Java 影响：%v", err)
		}
		if strings.TrimSpace(files["go.mod"]) == "" {
			t.Fatalf("存量 go.mod 单元应继续产出 Go 工程：%v", keysOf(files))
		}
		if _, hasPom := files["backend/pom.xml"]; hasPom {
			t.Fatal("存量 go.mod 单元不得被切换为 Java")
		}
	})

	t.Run("AD 显式声明 Python 时拒绝静默生成其他语言", func(t *testing.T) {
		pipe := newTestPipeline(t)
		files, err := pipe.Code(t.Context(), wf.GenerationInput{
			Unit:   wf.UnitInfo{ID: "ai-gw", Name: "推理网关", Kind: "pbc"},
			Title:  "Python 网关",
			ADText: "# 架构设计\n后端采用 Python FastAPI 实现。",
		})
		if err == nil || files != nil || !strings.Contains(err.Error(), "Python") {
			t.Fatalf("显式 Python AD 应明确拦截报错，实际 files=%v err=%v", files, err)
		}
	})
}
