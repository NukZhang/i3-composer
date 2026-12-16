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
		Unit: unit, Title: "访客通行凭证", ADText: "# 老正文\n", ADContract: confirmed,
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
	plain, err := pipe.Code(ctx, wf.GenerationInput{Unit: unit, Title: "访客通行凭证", ADText: "# 老正文\n"})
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
	spec := wf.GenerationInput{Unit: wf.UnitInfo{ID: "visitor", Kind: "pbc"}, Title: "访客通行凭证"}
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
