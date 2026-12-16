// Package pipeline 是「执行侧」的真实实现：把账本上的制品变成跑起来的东西。
//
// 它把四件事接在一起：
//
//	账本（制品内容） → 生成器 → 真实代码/文档
//	真实代码        → 构建器 → 二进制 + 内容 digest
//	二进制          → 产物仓库 → 按 digest 取回
//	二进制          → 部署器 → 进程 + 健康检查
//
// 每一步的产物都进账本（artifact.drafted / build.succeeded / deploy.succeeded），
// 所以「构建出的是什么」「部署的是哪个字节」都能从事实里查出来。
package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func stamp() string { return time.Now().Format("01-02 15:04") }

// Pipeline 是执行侧的实现集合。
type Pipeline struct {
	Log   *store.Store
	Store *artifacts.Store
	Dep   *deployer.Deployer
	Work  string // 工作区根目录（临时目录）
	// LogFor 给出任意一本账的日志。执行侧不猜自己连的是哪本账：
	// 单元登记在哪本书里，就从哪本书里读。
	LogFor func(prefix string) *store.Store
}

// Root 是产物仓库根目录。产物不在仓库里时要把它报出来：
// 账本记 digest，不记「字节放在哪个目录」，换目录重启后就对不上了（#52）。
func (p *Pipeline) Root() string { return p.Store.Root() }

// logOf 按前缀取账本；没有 LogFor 时用 Log。
func (p *Pipeline) logOf(prefix string) *store.Store {
	if p.LogFor != nil {
		if s := p.LogFor(prefix); s != nil {
			return s
		}
	}
	return p.Log
}

// New 造一个执行侧。
func New(log *store.Store, work string) (*Pipeline, error) {
	if work == "" {
		work = filepath.Join(os.TempDir(), "i3-composer-work")
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	return &Pipeline{
		Log:   log,
		Store: artifacts.New(""),
		Dep:   deployer.New(),
		Work:  work,
	}, nil
}

// specOf 拼出生成器需要的输入。
func specOf(in wf.GenerationInput) codegen.Spec {
	u := in.Unit
	name := u.Name
	if name == "" {
		name = u.ID
	}
	return codegen.Spec{
		UnitID:   u.ID,
		UnitName: name,
		Kind:     u.Kind,
		Profile:  u.Profile,
		Title:    in.Title,
		Change:   in.Change,
		Accept:   in.Accept,
		ADText:   in.ADText,
		// 已确认的结构化契约原样带进生成上下文（#IL2RJA）；没有就是 nil，回退到 ADText。
		ADContract: in.ADContract,
		At:         stamp(),
	}
}

// specOf 是方法形式的入口：Acceptances 拿到的是拆开的 (unit, title, change)，
// 拼回 GenerationInput 后交给包级 specOf，保证与 Code/Doc 走同一套 profile 与术语。
func (p *Pipeline) specOf(ctx context.Context, in wf.GenerationInput) codegen.Spec {
	return specOf(in)
}

// Doc 产出文档类制品的内容。
func (p *Pipeline) Doc(_ context.Context, in wf.GenerationInput, t domain.Artifact) (string, error) {
	docs := codegen.Docs(specOf(in))
	md, ok := docs[t]
	if !ok {
		return "", fmt.Errorf("制品 %s 没有可生成的文档", t)
	}
	return md, nil
}

// Acceptances 把 AT 制品里的验收标准做成清单条目。
//
// 文档里写着 AC-1..AC-5，账本里就得有对应的五条待验——否则「文档说一套、
// 账本里没有」：新拆出来的单元照样能打 tag（#70）。Commit 由调用方填，
// 因为「这份 AT 属于哪个提交」只有落账那一刻才知道。
func (p *Pipeline) Acceptances(ctx context.Context, u wf.UnitInfo, title, change string) []domain.Check {
	out := []domain.Check{}
	// 复用生成侧取 spec 的唯一入口：Acceptances 与 Code/Doc 必须看到同一份术语与 profile。
	spec := p.specOf(ctx, wf.GenerationInput{Unit: u, Title: title, Change: change})
	for _, a := range spec.Acceptance() {
		out = append(out, domain.Check{ID: a.ID, N: a.Name, G: a.Given, W: a.When, T: a.Then, ST: domain.CheckTodo})
	}
	return out
}

// Code 产出代码类制品的文件。
//
// PBC 与组合单元产出可编译的 Go 服务；Agent 单元产出的是编排定义本身
// （它的产物是「一份编排 + 一个 digest」，不是一个进程）。
func (p *Pipeline) Code(_ context.Context, in wf.GenerationInput) (map[string]string, error) {
	spec := specOf(in)
	if spec.Kind == "agent" {
		return agentFiles(spec), nil
	}
	// 当单元 AD 明确声明 Java / Spring Boot（如 Vue 3 + Java Spring Boot 3）时，
	// 严格禁止静默退回 Go 脚手架覆盖已有代码：若当前运行容器缺少 JDK 21 / Maven / Vue 3 工具链，
	// 直接报错拦截并指出缺失项，要求使用仓库根目录 Dockerfile 的 app 阶段镜像运行（#IL1PPO）。
	// 若单元已上传 HTML 交互原型，从内容寻址仓库原样读入以实现 100% 原型还原（#IL1Q8V）。
	if codegen.IsJavaVueStack(spec.ADText) {
		if missing := JavaVueToolchainMissing(); len(missing) > 0 {
			return nil, fmt.Errorf("AD 架构声明为 Java Spring Boot / Vue 3，但当前运行容器缺少离线工具链（%s）；已拦截执行，拒绝静默降级为 Go 脚手架覆盖源码，请使用仓库根目录 Dockerfile 构建完整镜像后重试", strings.Join(missing, "、"))
		}
		if in.ProtoDigest != "" && p.Store != nil {
			if raw, err := p.Store.Get(in.ProtoDigest); err == nil && len(raw) > 0 {
				spec.ProtoHTML = string(raw)
				spec.ProtoFileName = in.ProtoFileName
			}
		}
		out := map[string]string{}
		for _, f := range codegen.JavaVueFiles(spec) {
			out[f.Path] = f.Content
		}
		// 已确认的结构化契约同样进这一条生成上下文（#IL2RJA）：前端接口与后端控制器
		// 都按它对齐，而不是再从 AD 散文里读一遍。
		for p, content := range codegen.ADContractFiles(spec) {
			if _, taken := out[p]; taken {
				continue
			}
			out[p] = content
		}
		return out, nil
	}
	out := map[string]string{}
	for _, f := range codegen.Files(spec) {
		out[f.Path] = f.Content
	}
	// 已确认的结构化 AD 契约放进生成上下文（#IL2RJA）：代码与评审都能按字段读，
	// 不用再从散文里猜。没有已确认契约时 ADContractFiles 返回空表，这里什么也不加——
	// 未确认的结构不会出现在交付物里，回退原因写在 ADStructure 上。
	for p, content := range codegen.ADContractFiles(spec) {
		if _, taken := out[p]; taken {
			continue
		}
		out[p] = content
	}
	return out, nil
}

// agentFiles 是 Agent 单元的代码制品：一份可读可评审的定义。
//
// 它的「构建」是内容摘要（编排变了 digest 就变），它的「部署」没有独立进程。
func agentFiles(spec codegen.Spec) map[string]string {
	def := map[string]any{
		"unit":      spec.UnitID,
		"name":      spec.UnitName,
		"version":   "0.1.0",
		"title":     spec.Title,
		"generated": spec.At,
		"stages":    []string{"方案", "原型", "构建", "验证", "发布"},
	}
	b, _ := json.MarshalIndent(def, "", "  ")
	return map[string]string{
		"agent/definition.json": string(b),
		"agent/README.md": fmt.Sprintf(`# %s · Agent 定义

> 由 X-全栈工程师生成 · %s

本单元交付的是一份编排定义，不是一个进程。
它的构建产物是「编排 + digest」：编排变了，digest 就变；没换 digest 就不是新版本。

改动会经过四闸：上游闭合 / 工具白名单 / digest 一致 / 评测达标。
`, spec.UnitName, spec.At),
	}
}

// Test 真跑测试。
//
// 只有登记为 Agent 的单元能用编排结构检查代替服务测试。
func (p *Pipeline) Test(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execution ...*domain.ExecutionPlan) (wf.TestOut, error) {
	if len(execution) != 0 && execution[0] != nil {
		if kind != domain.KindPBC {
			return wf.TestOut{}, fmt.Errorf("TypeScript 执行方案仅支持 PBC")
		}
		return p.testNode(ctx, files, execution[0])
	}
	if len(files) == 0 {
		return wf.TestOut{}, fmt.Errorf("制品里没有可测的文件")
	}
	if kind == domain.KindAgent {
		checks, failures := validateAgentFiles(files)
		out := wf.TestOut{Pass: checks - len(failures), Total: checks, Failures: failures}
		if len(failures) != 0 {
			return out, fmt.Errorf("Agent 定义校验失败：%s", strings.Join(failures, "、"))
		}
		return out, nil
	}
	if IsJavaVueFiles(files) {
		return p.testJavaVue(ctx, files)
	}
	return testDeliveryGo(ctx, pbc+"\x00"+commit, files, runBacklogTestSandbox)
}

func testDeliveryGo(ctx context.Context, runID string, files map[string]string, run backlogTestRunner) (wf.TestOut, error) {
	var out wf.TestOut
	if _, ok := files["go.mod"]; !ok {
		return wf.TestOut{}, fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
	}
	var log backlogTestLog
	execution, err := run(ctx, runID, files, &log)
	out.Sandbox = execution.sandbox
	cases := log.finish()
	for _, test := range cases {
		switch test.Status {
		case "passed":
			out.Passed = append(out.Passed, test.Name)
		case "failed":
			out.Failures = append(out.Failures, test.Name)
		}
	}
	out.Pass, out.Total = len(out.Passed), len(out.Passed)+len(out.Failures)
	out.Output = deliveryGoTestOutput(&log)
	onlyHealthTest := out.Total == 1 && out.Pass == 1 && out.Passed[0] == codegen.ScaffoldHealthTest
	if onlyHealthTest || codegen.IsScaffoldRuntime(files["main.go"]) {
		out.Scope = domain.TestScopeScaffold
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		return out, fmt.Errorf("%s", backlogSandboxReportError(err))
	}
	if detail := log.evidenceError(cases); detail != "" {
		return out, fmt.Errorf("%s", detail)
	}
	if execution.exitCode != 0 {
		if out.Output == "" {
			return out, fmt.Errorf("go test 未通过，请核对工具链和测试代码")
		}
		return out, fmt.Errorf("go test 失败：%s", out.Output)
	}
	if out.Total == 0 || out.Total != out.Pass {
		return out, fmt.Errorf("go test 没有全部通过的有效用例")
	}
	return out, nil
}

func deliveryGoTestOutput(log *backlogTestLog) string {
	const limit = 8192

	var diag strings.Builder
	// 1) 优先拼装编译错误与根因包，完整保留 file.go:line:col 诊断行，不被后续通过用例日志顶出窗口（#IL281E）。
	if len(log.buildErrors) > 0 || len(log.failedBuildPkgs) > 0 {
		if len(log.failedBuildPkgs) > 0 {
			fmt.Fprintf(&diag, "=== 编译错误（根因包：%s）===\n", strings.Join(log.failedBuildPkgs, "、"))
		} else {
			diag.WriteString("=== 编译错误 ===\n")
		}
		if len(log.buildErrors) > 0 {
			diag.WriteString(strings.Join(log.buildErrors, "\n"))
			diag.WriteByte('\n')
		}
	}

	// 2) 其次拼装失败单测诊断，过滤通过用例的 === RUN / --- PASS / ok 噪声。
	var failedBlocks []string
	for _, tc := range log.cases {
		if tc.row.Status != "failed" {
			continue
		}
		lines := log.failedTestOutputs[tc.key]
		if len(lines) == 0 && tc.row.Actual != "" {
			lines = []string{tc.row.Actual}
		}
		if len(lines) == 0 {
			failedBlocks = append(failedBlocks, fmt.Sprintf("--- FAIL: %s (%s)", tc.row.Name, tc.row.Package))
			continue
		}
		var block strings.Builder
		fmt.Fprintf(&block, "[%s] %s\n", tc.row.Package, tc.row.Name)
		block.WriteString(strings.Join(lines, "\n"))
		failedBlocks = append(failedBlocks, block.String())
	}
	if len(failedBlocks) > 0 {
		if diag.Len() > 0 {
			diag.WriteByte('\n')
		}
		diag.WriteString("=== 失败单测诊断 ===\n")
		diag.WriteString(strings.Join(failedBlocks, "\n"))
	}

	var text string
	if diag.Len() > 0 {
		text = strings.TrimSpace(diag.String())
		// 诊断段首部是最先出现的编译器报错与首个失败用例，超限时优先保留头部而非截尾。
		if len(text) > limit {
			text = strings.ToValidUTF8(text[:limit], "…") + "\n…"
		}
	} else {
		// 既无编译错误也无失败用例时，回退原始尾部日志以保留常规运行线索。
		var output strings.Builder
		for _, line := range bytes.Split(log.content.Bytes(), []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			var event struct{ Output string }
			if err := json.Unmarshal(line, &event); err == nil {
				output.WriteString(event.Output)
			} else {
				output.Write(line)
				output.WriteByte('\n')
			}
		}
		text = strings.TrimSpace(output.String())
		if len(text) > limit {
			text = "…" + strings.ToValidUTF8(text[len(text)-limit:], "…")
		}
	}

	if log.eventLost {
		text += "\n" + lostGoTestEvent
	} else if log.clipped {
		text += "\n测试日志超过保留范围"
	}
	return strings.TrimSpace(text)
}

// validateAgentFiles 校验 Agent 定义：JSON 能解析、关键字段在、阶段齐全。
func validateAgentFiles(files map[string]string) (int, []string) {
	total := 0
	var fails []string
	def, ok := files["agent/definition.json"]
	if !ok {
		return 1, []string{"缺少 agent/definition.json"}
	}
	total++
	var m map[string]any
	if err := json.Unmarshal([]byte(def), &m); err != nil {
		return total, []string{"definition.json 不是合法 JSON：" + err.Error()}
	}
	for _, k := range []string{"unit", "name", "version", "stages"} {
		total++
		if _, has := m[k]; !has {
			fails = append(fails, "定义缺少字段 "+k)
		}
	}
	total++
	if st, ok := m["stages"].([]any); !ok || len(st) != 5 {
		fails = append(fails, "Agent 必须走五个阶段")
	}
	return total, fails
}

// Build 真构建。
//
// 编译型产物：go build 出二进制，digest 是二进制字节的 sha256（内容寻址）。
// 非编译型产物（Agent 定义）：digest 是文件内容的 sha256，同样内容寻址。
func (p *Pipeline) Build(ctx context.Context, pbc, commit string, kind domain.UnitKind, files map[string]string, execution ...*domain.ExecutionPlan) (wf.BuildOut, error) {
	if len(execution) != 0 && execution[0] != nil {
		if kind != domain.KindPBC {
			return wf.BuildOut{}, fmt.Errorf("TypeScript 执行方案仅支持 PBC")
		}
		return p.buildNode(ctx, files, execution[0])
	}
	if len(files) == 0 {
		return wf.BuildOut{}, fmt.Errorf("制品里没有可构建的文件")
	}
	if kind != domain.KindAgent {
		if IsJavaVueFiles(files) {
			return p.buildJavaVue(ctx, pbc, commit, files)
		}
		if _, ok := files["go.mod"]; !ok {
			return wf.BuildOut{}, fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
		}
		dir, err := p.workspace(pbc, commit)
		if err != nil {
			return wf.BuildOut{}, err
		}
		if err := builder.Materialize(dir, toFiles(files)); err != nil {
			return wf.BuildOut{}, err
		}
		target := goBuildTarget(files)
		res, err := builder.BuildPackage(ctx, dir, target)
		if err != nil {
			return wf.BuildOut{}, err
		}
		bin, err := os.ReadFile(res.Binary)
		if err != nil {
			return wf.BuildOut{}, err
		}
		d, size, err := p.Store.Put(bin)
		if err != nil {
			return wf.BuildOut{}, err
		}
		return wf.BuildOut{
			Digest: d, Size: size, Binary: true,
			Detail: fmt.Sprintf("go build %s · %d 字节 · %s", res.Package, size, res.GoVersion),
		}, nil
	}
	// 构建活动可能单独重试，须先确认定义有效再保存内容摘要。
	if _, failures := validateAgentFiles(files); len(failures) != 0 {
		return wf.BuildOut{}, fmt.Errorf("Agent 定义校验失败：%s", strings.Join(failures, "、"))
	}
	// 保留定义制品的摘要算法，旧版本仍可按原规则复算。
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var buf strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&buf, "%s\n%s\n", p, files[p])
	}
	d, size, err := p.Store.Put([]byte(buf.String()))
	if err != nil {
		return wf.BuildOut{}, err
	}
	return wf.BuildOut{Digest: d, Size: size, Binary: false,
		Detail: fmt.Sprintf("内容摘要（%d 个文件，无独立进程）", len(paths))}, nil
}

// goBuildTarget 统一决定 Go 交付单元的编译入口，保证本地构建与跨架构构建口径一致。
// 保留旧模块的根入口；新版方案只生成 cmd/service 时走子包入口。
func goBuildTarget(files map[string]string) string {
	if files[domain.GoServiceEntry] != "" && !domain.HasRootGoSource(files) {
		return "./cmd/service"
	}
	return "."
}

// BuildGoForTarget 在独立的目标平台子目录下交叉编译静态 Go 二进制（CGO_ENABLED=0），
// 绝不覆盖提交工作区根目录下的本地原生 app.bin，也不改写产物仓库中锁定的原生 digest。
// 仅供远端 SSH SIT 遇到跨架构 Go 产物时按锁定提交重建目标平台可执行文件。
func (p *Pipeline) BuildGoForTarget(ctx context.Context, pbc, commit string, files map[string]string, goos, goarch string) ([]byte, string, error) {
	if len(files) == 0 {
		return nil, "", fmt.Errorf("制品里没有可构建的文件")
	}
	if strings.TrimSpace(files["go.mod"]) == "" {
		return nil, "", fmt.Errorf("服务制品缺少 go.mod，Go 执行方案需要模块声明")
	}
	goos = strings.TrimSpace(goos)
	goarch = strings.TrimSpace(goarch)
	if goos == "" || goarch == "" {
		return nil, "", fmt.Errorf("跨架构构建必须指定目标 GOOS 与 GOARCH")
	}
	base, err := p.workspace(pbc, commit)
	if err != nil {
		return nil, "", err
	}
	// 落盘到 <work>/<pbc>/<commit>/<goos>-<goarch> 独立子目录，避免覆盖本地原生 app.bin，
	// 并在写入前清空该目标子目录以防同提交重试残留旧文件。
	dir := filepath.Join(base, safeName(goos)+"-"+safeName(goarch))
	if err := os.RemoveAll(dir); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	if err := builder.Materialize(dir, toFiles(files)); err != nil {
		return nil, "", err
	}
	res, err := builder.BuildPackageForTarget(ctx, dir, goBuildTarget(files), goos, goarch)
	if err != nil {
		return nil, "", err
	}
	bin, err := os.ReadFile(res.Binary)
	if err != nil {
		return nil, "", err
	}
	digest := artifacts.DigestOf(bin)
	if digest != res.Digest {
		return nil, "", fmt.Errorf("跨架构构建产物摘要不一致：构建返回 %s，复算 %s", res.Digest, digest)
	}
	return bin, digest, nil
}

// Deploy 真部署：把产物跑起来，等它健康。
//
// 没有可执行产物（Agent 定义）时如实说「没有独立进程」，不编一个 URL。
func (p *Pipeline) Deploy(ctx context.Context, pbc, env, commit, digest string, binary bool, execution ...*domain.ExecutionPlan) (wf.DeployResult, error) {
	if binary {
		isolated, err := p.Store.RequiresIsolatedRuntime(digest)
		if err != nil {
			return wf.DeployResult{}, err
		}
		if isolated {
			return wf.DeployResult{}, fmt.Errorf("此制品需要独立运行环境，当前本机进程部署不支持")
		}
	}
	if len(execution) != 0 && execution[0] != nil {
		if !binary {
			return wf.DeployResult{}, fmt.Errorf("TypeScript 提交缺少可部署产物")
		}
		return p.deployNode(ctx, pbc, env, commit, digest, execution[0])
	}
	if !binary {
		return wf.DeployResult{Skipped: true, Detail: "该产物没有独立进程（编排 + digest 即交付物）"}, nil
	}
	bin, err := p.Store.Get(digest)
	if err != nil {
		return wf.DeployResult{}, err
	}
	// Spring Boot 打包产物是可执行 JAR（ZIP 魔数 PK\x03\x04），走 java -jar 进程部署。
	if isZipMagic(bin) {
		return p.deployJavaJar(ctx, pbc, env, commit, digest, bin)
	}
	path, err := p.binPath(pbc, env, commit, digest)
	if err != nil {
		return wf.DeployResult{}, err
	}
	// 同一环境重发同一摘要时旧进程可能仍在执行。原子替换路径，旧进程仍可使用原文件，
	// Linux 也允许新部署完整落盘之后再收旧进程。
	tmp, err := os.CreateTemp(filepath.Dir(path), ".app-*.tmp")
	if err != nil {
		return wf.DeployResult{}, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(bin)
	if err == nil {
		err = tmp.Chmod(0o755)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return wf.DeployResult{}, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return wf.DeployResult{}, err
	}
	runtimeEnv, err := p.previewRuntimeEnv(pbc, env)
	if err != nil {
		return wf.DeployResult{}, err
	}
	inst, err := p.Dep.Deploy(ctx, pbc, env, commit, digest, path, runtimeEnv...)
	if err != nil {
		return wf.DeployResult{}, err
	}
	return wf.DeployResult{RuntimeID: inst.RuntimeID, URL: inst.URL, PID: inst.PID, Health: inst.Health}, nil
}

// specDataDir 返回某本账、单元与环境对应的持久化数据目录。
// 该目录落在产物仓库的 spec-data 下，独立于每次运行的临时工作目录，
// 避免版本切换或进程回收清理临时目录时误删业务持久化数据。
func (p *Pipeline) specDataDir(pbc, env string) (string, error) {
	prefix := ""
	if p.Log != nil {
		prefix = p.Log.Prefix()
	}
	identity := artifacts.DigestOf([]byte(prefix + "\x00" + pbc + "\x00" + env))
	dir, err := filepath.Abs(filepath.Join(p.Store.Root(), "spec-data", strings.TrimPrefix(identity, "sha256:")))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// previewRuntimeEnv 统一生成本机预览进程的数据目录与单元标识环境变量：
// 同时注入兼容旧脚手架的 I3_SPEC_DATA_DIR 与新版统一的 I3_DATA_DIR、I3_UNIT_ID。
func (p *Pipeline) previewRuntimeEnv(pbc, env string) ([]string, error) {
	dir, err := p.specDataDir(pbc, env)
	if err != nil {
		return nil, err
	}
	return []string{
		"I3_SPEC_DATA_DIR=" + dir,
		"I3_DATA_DIR=" + dir,
		"I3_UNIT_ID=" + pbc,
	}, nil
}

// Stop 停掉某个部署（回滚用）。
func (p *Pipeline) Stop(pbc, env string) { p.Dep.Stop(pbc, env) }

// StopAll 停掉所有部署。服务退出前必须调它——
// 部署起的进程是这个流水线起的，不收就留在机器上。
func (p *Pipeline) StopAll() { p.Dep.StopAll() }

// Alive 判定部署是否还在跑。
func (p *Pipeline) Alive(pbc, env string) bool { return p.Dep.Alive(pbc, env) }

// binPath 给出某次部署用的可执行文件路径。
//
// 文件名按摘要 + 环境分：同一份构建产物推到 SIT 与 UAT，是**两个**正在运行的进程，
// 必须各自有一份文件。归到提交目录下是为了排查时一眼看到它是哪个版本的部署。
// 重发同一版本使用同一路径，部署写入通过原子替换保留旧进程正在使用的文件。
func (p *Pipeline) binPath(pbc, env, commit, digest string) (string, error) {
	dir, err := p.workspace(pbc, commit)
	if err != nil {
		return "", err
	}
	sum := digest
	if i := strings.Index(sum, ":"); i >= 0 {
		sum = sum[i+1:]
	}
	if len(sum) > 16 {
		sum = sum[:16]
	}
	return filepath.Join(dir, "app-"+safeName(env)+"-"+sum+".bin"), nil
}

// safeName 把环境名变成文件名里安全的片段（只留字母数字和横竖线）。
func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

// workspace 给出某个提交的工作目录（同一提交复用，便于复算）。
func (p *Pipeline) workspace(pbc, commit string) (string, error) {
	dir := filepath.Join(p.Work, pbc, commit)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func toFiles(m map[string]string) []builder.File {
	paths := make([]string, 0, len(m))
	for p := range m {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := make([]builder.File, 0, len(paths))
	for _, p := range paths {
		out = append(out, builder.File{Path: p, Content: m[p]})
	}
	return out
}
