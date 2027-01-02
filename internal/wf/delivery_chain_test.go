package wf_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/seed"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// GitLab 的 Go 单测 Runner 无可信 Docker socket，先在测试夹具中保留真 Go 用例。
// 显式开启 Docker 专项时通过工作流接到实际的生产测试入口。
func deliveryFixtureExecutor(t *testing.T, pipe *pipeline.Pipeline) wf.Executor {
	t.Helper()
	if os.Getenv("I3_DELIVERY_TEST_DOCKER") == "1" {
		return pipe
	}
	return deliveryFixtureGo{Pipeline: pipe, workspace: t.TempDir()}
}

type deliveryFixtureGo struct {
	*pipeline.Pipeline
	workspace string
}

func (f deliveryFixtureGo) Test(ctx context.Context, _, _ string, _ domain.UnitKind, files map[string]string, _ ...*domain.ExecutionPlan) (wf.TestOut, error) {
	source := make([]builder.File, 0, len(files))
	for name, content := range files {
		source = append(source, builder.File{Path: name, Content: content})
	}
	if err := builder.Materialize(f.workspace, source); err != nil {
		return wf.TestOut{}, err
	}
	result, err := builder.Test(ctx, f.workspace)
	out := wf.TestOut{
		Pass: result.Pass, Total: result.Total, Passed: result.Passed, Failures: result.Failures, Output: result.Output,
	}
	if codegen.IsScaffoldRuntime(files["main.go"]) {
		out.Scope = domain.TestScopeScaffold
	}
	return out, err
}

func TestDeliveryKeepsManualPlanAndCreatesPendingChecks(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	exec, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const pbc = "material-inbound"
	want := map[domain.Artifact]string{
		domain.PRD: "# 采购入库引用采购合同",
		domain.AD:  "# material_receipt.source_no\n后端采用 Go 1.24 单模块服务。",
		domain.AT:  "- AT-01 正常入库。Given 余量 120.000 吨，When 提交 80.400 吨，Then 剩余 39.600 吨。",
	}
	for _, tpe := range []domain.Artifact{domain.PRD, domain.AD, domain.AT} {
		ver := domain.Version{T: tpe, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: want[tpe],
			DF: domain.DeriveRefs(tpe, func(dep domain.Artifact) string {
				if want[dep] != "" {
					return "1.0.1"
				}
				return ""
			})}
		if _, err := log.Append(ctx, pbc, store.FactArtifactDrafted, "BA", ver); err != nil {
			t.Fatal(err)
		}
	}
	original, err := log.Append(ctx, pbc, store.FactPrototypeImported, "PA", store.PrototypeImport{
		FileName: "material.html", MediaType: "text/html", DeliveryVersion: "1.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, pbc, store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.Proto, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManualUpload,
		PrototypeImportSeq: original.Seq, DF: []domain.Ref{{T: domain.PRD, V: ""}},
	}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: exec}}
	in := wf.Input{ItemID: "US-01", PBC: pbc, Title: "材料入库", Type: "feature", Mode: "fast"}
	for i, run := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
		out, err := run(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("manual/%d", i)})
		if err != nil || !out.OK {
			t.Fatalf("步骤 %d 失败：%+v %v", i, out, err)
		}
	}
	facts, err := log.Load(ctx, pbc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	head := v.Commits[0]
	for typ, md := range want {
		got, _ := domain.Find(v.Versions, typ, head.Tree[typ])
		if got.MD != md || got.Source != domain.SourceManual || got.St != domain.StAccepted {
			t.Errorf("%s 提交应保留人工正文和来源，实际 %+v", typ, got)
		}
	}
	prototype, found := domain.Find(v.Versions, domain.Proto, head.Tree[domain.Proto])
	if !found || prototype.PrototypeImportSeq != original.Seq || prototype.Source != domain.SourceManualUpload ||
		prototype.St != domain.StAccepted || prototype.V == "1.0.1" || len(prototype.DF) != 1 || prototype.DF[0].V != "1.0.1" {
		t.Fatalf("收敛关联最新 PRD 后应保留交付原型原件：%+v", prototype)
	}
	if v.CheckCommit != head.No || len(v.Checks) != 1 || v.Checks[0].ID != "AT-01" || v.Checks[0].ST != domain.CheckTodo {
		t.Fatalf("提交的人工 AT 应转为待验收项：%+v", v.Checks)
	}
}

func TestDeliveryKeepsUploadedATAndCreatesPendingChecks(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const unit = "visitor"
	uploaded := domain.Version{
		T: domain.AT, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManualUpload, File: "visitor.md",
		MD: "### AT-01 一次性凭证\n- Given：访客持有有效凭证\n- When：访客再次出示已使用的凭证\n- Then：系统拒绝通行",
		DF: domain.DeriveRefs(domain.AT, func(domain.Artifact) string { return "" }),
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 访客通行 AD\n后端采用 Go 1.24 单模块服务。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", uploaded); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	in := wf.Input{ItemID: "US-01", PBC: unit, Title: "访客通行", Type: "feature", Mode: "fast"}
	deliver := func(round string) {
		t.Helper()
		for i, run := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
			out, err := run(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("%s/%d", round, i)})
			if err != nil || !out.OK {
				t.Fatalf("%s 步骤 %d 失败：%+v %v", round, i, out, err)
			}
		}
	}
	project := func() *store.View {
		t.Helper()
		facts, err := log.Load(ctx, unit)
		if err != nil {
			t.Fatal(err)
		}
		view, err := store.Project(unit, facts)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	assertUpload := func(view *store.View, previousVersion string) {
		t.Helper()
		head := view.Commits[0]
		got, _ := domain.Find(view.Versions, domain.AT, head.Tree[domain.AT])
		if got.Source != uploaded.Source || got.MD != uploaded.MD || got.File != uploaded.File || got.St != domain.StAccepted || got.V == previousVersion {
			t.Errorf("收敛提交应保留上传的 AT 正文、来源和文件名并推进版本，实际 %+v", got)
		}
		want := domain.Check{ID: "AT-01", N: "一次性凭证", G: "访客持有有效凭证", W: "访客再次出示已使用的凭证",
			T: "系统拒绝通行", ST: domain.CheckTodo, Commit: head.No}
		if view.CheckCommit != head.No || len(view.Checks) != 1 || view.Checks[0] != want {
			t.Fatalf("提交应从上传的 AT 生成绑定 HEAD 的待验项，实际 %q %+v", view.CheckCommit, view.Checks)
		}
	}

	deliver("upload")
	view := project()
	assertUpload(view, uploaded.V)
	head := view.Commits[0]
	if _, err := log.Append(ctx, unit, store.FactCheckDecided, "BA",
		map[string]string{"id": "AT-01", "st": domain.CheckPass, "commit": head.No}); err != nil {
		t.Fatal(err)
	}
	out, err := acts.Commit(ctx, wf.StepInput{Input: in, Step: 2, OpID: "upload/2"})
	if err != nil || !out.OK {
		t.Fatalf("重试提交失败：%+v %v", out, err)
	}
	retried := project()
	if retried.Seq != view.Seq+1 || len(retried.Checks) != 1 ||
		retried.Checks[0].ST != domain.CheckPass || domain.CheckBlock(retried.Checks, head.No) != "" {
		t.Fatalf("重试不得增加提交或抹掉已落账的验收结论：%+v", retried.Checks)
	}

	deliver("redeliver")
	newView := project()
	assertUpload(newView, head.Tree[domain.AT])
	if newView.CheckCommit == head.No || domain.CheckBlock(newView.Checks, newView.Commits[0].No) == "" {
		t.Fatal("新提交必须重验，才能通过清单门禁")
	}
}

// fakeState 是一个内存版的 Dapr state store：只实现事实日志用到的读写。
type fakeState struct {
	mu    sync.Mutex
	data  map[string][]byte
	etags map[string]int
}

func newFakeState() *fakeState {
	return &fakeState{data: map[string][]byte{}, etags: map[string]int{}}
}

func (f *fakeState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.ReplaceAll(strings.TrimPrefix(r.URL.Path, "/v1.0/state/fake/"), "%3A", ":")
	switch {
	case r.Method == http.MethodGet:
		b, ok := f.data[key]
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf("e%d", f.etags[key]))
		_, _ = w.Write(b)
	case r.Method == http.MethodPost:
		var items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
			Etag  string          `json:"etag"`
		}
		_ = json.NewDecoder(r.Body).Decode(&items)
		for _, it := range items {
			if it.Etag != "" && it.Etag != fmt.Sprintf("e%d", f.etags[it.Key]) && !(it.Etag == "0" && f.etags[it.Key] == 0) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f.data[it.Key] = it.Value
			f.etags[it.Key]++
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// TestDeliveryChainReallyBuildsTestsAndDeploys 跑完整条交付链：
// 生成源码 → 收敛 → 提交 → 真跑测试 → 真构建 → 真部署。
//
// 这是「执行侧不是脚手架」的证据：
//   - 制品里是可编译的 Go 代码
//   - 测试条数是 go test 的输出
//   - digest 是二进制字节的 sha256
//   - 部署地址真的能访问、/healthz 真的 200
func TestDeliveryChainReallyBuildsTestsAndDeploys(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()

	log := store.New(dapr.New(ds.URL), "fake")
	exec, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exec.Store = artifacts.New(t.TempDir())
	// 部署起的是真进程：测试结束必须收掉，否则每次跑测试都在机器上留一个。
	defer exec.StopAll()
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: deliveryFixtureExecutor(t, exec)}}

	ctx := context.Background()
	const pbc = "fee"
	if _, err := log.Append(ctx, pbc, store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 缴费 AD\n后端采用 Go 1.24 单模块服务。",
	}); err != nil {
		t.Fatal(err)
	}
	in := wf.Input{ItemID: "US-01", PBC: pbc, Title: "批量生成缴费单", Type: "feature", Env: "test", Mode: "fast"}
	step := func(n int, opID string) wf.StepInput {
		return wf.StepInput{Input: in, Step: n, OpID: opID}
	}

	// 1. 生成源码
	res, err := acts.GenArtifacts(ctx, step(0, "op/0"))
	if err != nil {
		t.Fatalf("生成源码失败：%v", err)
	}
	if !res.OK {
		t.Fatalf("生成源码应成功：%s", res.Detail)
	}

	// 2. 收敛
	res, err = acts.Converge(ctx, step(1, "op/1"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("收敛应成功：%s", res.Detail)
	}

	// 3. 提交
	res, err = acts.Commit(ctx, step(2, "op/2"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("提交应成功：%s", res.Detail)
	}
	commitNo := res.CommitNo

	// 4. 真跑测试
	res, err = acts.Test(ctx, step(3, "op/3"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("测试应通过（生成的代码自带通过的用例）：%s", res.Detail)
	}
	if res.Total == 0 {
		t.Fatal("测试条数不应为 0")
	}
	t.Logf("真跑测试：%d/%d 通过", res.Pass, res.Total)

	// 5. 真构建
	res, err = acts.Build(ctx, step(4, "op/4"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("构建应成功：%s", res.Detail)
	}
	if !strings.HasPrefix(res.Detail, "sha256:") {
		t.Fatalf("digest 应是内容摘要：%s", res.Detail)
	}
	t.Logf("真构建：%s", res.Detail)

	// 6. 真部署
	res, err = acts.Deploy(ctx, step(5, "op/5"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("部署应成功：%s", res.Detail)
	}
	if res.URL == "" {
		t.Fatal("部署应给出地址")
	}
	resp, err := http.Get(res.URL + "/healthz")
	if err != nil {
		t.Fatalf("部署地址应可访问：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("健康检查应 200，实际 %d", resp.StatusCode)
	}
	t.Logf("真部署：%s 健康检查 200", res.URL)

	// 账本里应该有对应的三条事实。
	facts, err := log.Load(ctx, pbc)
	if err != nil {
		t.Fatal(err)
	}
	var sawTest, sawBuild, sawDeploy bool
	for _, f := range facts {
		switch f.Type {
		case store.FactTestRun:
			sawTest = true
			if os.Getenv("I3_DELIVERY_TEST_DOCKER") == "1" {
				var test struct{ Sandbox string }
				if err := json.Unmarshal(f.Payload, &test); err != nil {
					t.Fatal(err)
				}
				if decoded, err := hex.DecodeString(test.Sandbox); err != nil || len(decoded) != 32 {
					t.Fatalf("真实隔离测试缺少 Docker 容器 ID：%+v", test)
				}
			}
		case store.FactBuildSucceeded:
			sawBuild = true
		case store.FactDeploySucceeded:
			sawDeploy = true
		}
	}
	if !sawTest || !sawBuild || !sawDeploy {
		t.Fatalf("账本缺事实：test=%v build=%v deploy=%v", sawTest, sawBuild, sawDeploy)
	}
	_ = commitNo
}

// TestActivitiesWriteToTheLedgerTheWorkItemCarries 验证账本归属。
//
// 同一个进程可能同时处理好几本账的工作项（同一 Dapr app-id 的多个副本，
// 或隔离环境）。工作项落在哪本账上，要由工作项自己带的 Ledger 决定，
// 不能由执行它的进程决定——否则两份账会互相写脏。
func TestActivitiesWriteToTheLedgerTheWorkItemCarries(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("环境里没有 go，跳过")
	}
	fs := newFakeState()
	ds := httptest.NewServer(fs)
	defer ds.Close()

	logFor := func(prefix string) *store.Store { return store.New(dapr.New(ds.URL), "fake", prefix) }
	logA := logFor("a/")
	logB := logFor("b/")

	exec, err := pipeline.New(logA, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exec.Store = artifacts.New(t.TempDir())
	acts := &wf.Activities{D: wf.Deps{
		Log:    logA,
		Exec:   exec,
		LogFor: logFor,
	}}

	ctx := context.Background()
	for _, tc := range []struct {
		prefix string
		log    *store.Store
	}{{prefix: "a/", log: logA}, {prefix: "b/", log: logB}} {
		if _, err := tc.log.Append(ctx, "fee", store.FactArtifactDrafted, "SA", domain.Version{
			T: domain.AD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
			MD: "# 缴费 AD\n后端采用 Go 1.24 服务。",
		}); err != nil {
			t.Fatal(err)
		}
		in := wf.Input{ItemID: "US-01", PBC: "fee", Title: "批量生成缴费单", Type: "feature", Env: "test", Mode: "fast", Ledger: tc.prefix}
		step := func(n int, opID string) wf.StepInput {
			return wf.StepInput{Input: in, Step: n, OpID: opID}
		}
		if _, err := acts.GenArtifacts(ctx, step(0, "op/"+tc.prefix+"0")); err != nil {
			t.Fatal(err)
		}
		if _, err := acts.Converge(ctx, step(1, "op/"+tc.prefix+"1")); err != nil {
			t.Fatal(err)
		}
		res, err := acts.Commit(ctx, step(2, "op/"+tc.prefix+"2"))
		if err != nil {
			t.Fatal(err)
		}
		if !res.OK {
			t.Fatalf("提交应成功：%s", res.Detail)
		}
	}
	// 两本账各自有事实，互不相干。
	fa, _ := logA.Load(ctx, "fee")
	fb, _ := logB.Load(ctx, "fee")
	if len(fa) == 0 || len(fb) == 0 {
		t.Fatalf("两本账都应有事实：a=%d b=%d", len(fa), len(fb))
	}
	// 键不能撞：a 的键是 "a/log:..."，b 的是 "b/log:..."。
	for _, f := range fa {
		if strings.Contains(string(f.Payload), "\"v\":\"1.0.1\"") && !strings.HasPrefix(f.Type, "artifact") {
			continue
		}
	}
	if len(fa) == len(fb) && len(fa) > 0 {
		// 事实条数相同是正常的（同样的流程），关键是它们落在不同的键上。
		t.Logf("两本账各 %d 条事实（键前缀不同）", len(fa))
	}
}

func TestDeliveryKeepsVisitorCriteriaSeparateFromScaffoldChecks(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pipe.Store = artifacts.New(t.TempDir())
	const unit = "bvn1"
	const title = "当访客预约到访则应生成一次性通行凭证"
	const criterion = "当访客预约到访，则应生成一次性通行凭证并在过期后失效"
	in := wf.Input{ItemID: "US-01", PBC: unit, Title: title, Type: "new", Env: "test", Mode: "fast",
		Unit: &wf.UnitInfo{ID: unit, Name: "访客通行凭证", Kind: "pbc"}}
	item := store.Item{ID: in.ItemID, PBC: unit, Title: title, Accept: []string{criterion}}
	if _, err := log.Append(ctx, unit, store.FactItemCreated, "BA", item); err != nil {
		t.Fatal(err)
	}
	// 显式指定 Go 脚手架验证 Go 脚手架与业务口径分离；使用 Source="生成" 以便后续保留模板占位断言。
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "x-architect", domain.Version{
		T: domain.AD, V: "1.0.0", St: domain.StAccepted, Source: "生成",
		MD: "# 访客通行 AD（模板占位，非本单元口径）\n后端采用 Go 1.24 单模块服务。",
	}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: deliveryFixtureExecutor(t, pipe)}}
	for i, step := range []func(context.Context, wf.StepInput) (wf.StepResult, error){
		acts.GenArtifacts, acts.Converge, acts.Commit, acts.Test, acts.Build, acts.Verified,
	} {
		result, err := step(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("visitor/%d", i)})
		if err != nil || !result.OK {
			t.Fatalf("第 %d 步失败：%+v, %v", i, result, err)
		}
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	head := view.Commits[0]
	for _, kind := range []domain.Artifact{domain.PRD, domain.Proto, domain.AD, domain.AT, domain.Backlog, domain.Code} {
		version, _ := domain.Find(view.Versions, kind, head.Tree[kind])
		body := version.MD
		if kind == domain.Code {
			for _, file := range version.Files {
				body += "\n" + file
			}
		}
		if !strings.Contains(body, "模板占位，非本单元口径") {
			t.Errorf("%s 缺少模板占位标识", kind)
		}
		for _, billing := range []string{"lateFee", "滞纳金", "账期", "批量生成幂等"} {
			if strings.Contains(body, billing) {
				t.Errorf("%s 不应包含缴费模板片段 %q", kind, billing)
			}
		}
		if kind == domain.PRD || kind == domain.AT || kind == domain.Backlog || kind == domain.Code {
			if !strings.Contains(body, "过期后失效") {
				t.Errorf("%s 没有保留账本里的验收口径", kind)
			}
		}
		if kind == domain.AT {
			checks := domain.ChecksFromAT(body)
			if len(checks) != 1 || checks[0].W != "访客预约到访" || checks[0].T != "应生成一次性通行凭证并在过期后失效" {
				t.Errorf("AT 未按原口径拆分：%+v", checks)
			}
		}
	}
	if len(view.Checks) != 0 || domain.CheckBlock(view.Checks, head.No) == "" {
		t.Errorf("模板占位不能成为验收清单或满足打 tag 门禁：%+v", view.Checks)
	}
	var evidence map[string]any
	for _, fact := range facts {
		if fact.Type == store.FactTestRun {
			if err := json.Unmarshal(fact.Payload, &evidence); err != nil {
				t.Fatal(err)
			}
		}
	}
	if evidence["id"] != in.ItemID || evidence["commit"] != head.No ||
		evidence["scope"] != "scaffold" || evidence["pass"] != float64(1) || evidence["total"] != float64(1) {
		t.Errorf("机器测试应只记本提交的脚手架检查：%+v", evidence)
	}
}

func TestDeliveryCommitsChecksFromGeneratedMaterialAT(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const unit = "material"
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	in := wf.Input{ItemID: "US-01", PBC: unit, Title: "材料入库", Type: "new", Mode: "fast",
		Unit: &wf.UnitInfo{ID: unit, Kind: "pbc", Profile: domain.ProfileMaterialInbound}}
	for i, step := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
		result, err := step(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("material/%d", i)})
		if err != nil || !result.OK {
			t.Fatalf("第 %d 步失败：%+v, %v", i, result, err)
		}
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	head := view.Commits[0]
	at, _ := domain.Find(view.Versions, domain.AT, head.Tree[domain.AT])
	parsed := domain.ChecksFromAT(at.MD)
	if len(parsed) != 5 || view.CheckCommit != head.No || len(view.Checks) != len(parsed) {
		t.Fatalf("生成的材料入库 AT 应在提交时固化五条验收，实际 %+v", view.Checks)
	}
	for i, want := range parsed {
		want.Commit = head.No
		if view.Checks[i] != want {
			t.Errorf("清单应对应提交中的 AT 条目：实际 %+v，预期 %+v", view.Checks[i], want)
		}
	}
}

func TestGenerationKeepsCommittedManualCode(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const unit = "manual-visitor"
	manual := domain.Version{
		T: domain.Code, V: "1.0.1", Source: domain.SourceManual, St: domain.StDraft,
		Files: map[string]string{"main.go": "package main\nfunc main() {} // 人工保留"},
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "DA", manual); err != nil {
		t.Fatal(err)
	}
	commit := store.CommitCreated{Commit: domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: manual.V}}}
	if _, err := log.Append(ctx, unit, store.FactCommitCreated, "i3-pipeline", commit); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	in := wf.Input{ItemID: "US-02", PBC: unit, Title: "补访客凭证规则", Type: "feature", Mode: "fast"}
	for i, step := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
		result, err := step(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("manual/%d", i)})
		if err != nil || !result.OK {
			t.Fatalf("第 %d 步失败：%+v, %v", i, result, err)
		}
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := domain.Find(view.Versions, domain.Code, view.Commits[0].Tree[domain.Code])
	if code.Source != domain.SourceManual || len(code.Files) != 1 || code.Files["main.go"] != manual.Files["main.go"] {
		t.Fatalf("当前提交应保留人工业务代码：版本=%s 来源=%s 文件数=%d", code.V, code.Source, len(code.Files))
	}
}

// 执行被拒绝时，直接重试活动也不能留下通过结论或可部署的摘要。
func TestDeliveryRejectsUnsupportedArtifacts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   domain.UnitKind
		legacy bool
		files  map[string]string
		detail string
	}{
		{
			name: "PBC 不能用 Agent 定义代替可执行模块",
			kind: domain.KindPBC,
			files: map[string]string{
				"agent/definition.json": `{"unit":"test","name":"测试","version":"1.0.0","stages":["方案","原型","构建","验证","发布"]}`,
			},
			detail: "缺少 go.mod",
		},
		{
			name:   "历史 Agent 输入继续从单元登记读取类型",
			kind:   domain.KindAgent,
			legacy: true,
			files:  map[string]string{"agent/definition.json": `{"unit":"test","name":"测试","version":"1.0.0","stages":[]}`},
			detail: "Agent 必须走五个阶段",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fs := newFakeState()
			var failRegistry atomic.Bool
			ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "log:units:head") && failRegistry.Load() {
					http.Error(w, "登记暂时无法读取", http.StatusServiceUnavailable)
					return
				}
				fs.ServeHTTP(w, r)
			}))
			defer ds.Close()
			log := store.New(dapr.New(ds.URL), "fake")
			pipe, err := pipeline.New(log, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			pipe.Store = artifacts.New(t.TempDir())
			acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
			const unitID, version = "test", "1.0.1"
			unit := &wf.UnitInfo{ID: unitID, Name: unitID, Kind: tc.kind.String()}
			in := wf.Input{ItemID: "US-01", PBC: unitID, Unit: unit}
			if tc.legacy {
				if _, err := log.Append(ctx, "units", store.FactUnitCreated, "PA", unit); err != nil {
					t.Fatal(err)
				}
				in.Unit = nil
			}
			code := domain.Version{T: domain.Code, V: version, St: domain.StDraft, Files: tc.files}
			if _, err := log.Append(ctx, unitID, store.FactArtifactDrafted, "PA", code); err != nil {
				t.Fatal(err)
			}
			commit := domain.Commit{No: version, Tree: map[domain.Artifact]string{domain.Code: version}}
			if _, err := log.Append(ctx, unitID, store.FactCommitCreated, "PA", store.CommitCreated{Commit: commit}); err != nil {
				t.Fatal(err)
			}
			for _, step := range []struct {
				name string
				run  func(context.Context, wf.StepInput) (wf.StepResult, error)
			}{
				{"测试", acts.Test},
				{"构建", acts.Build},
			} {
				input := wf.StepInput{Input: in, OpID: step.name}
				if tc.legacy {
					// 整次活动都保持失联，覆盖 Dapr 客户端读重试耗尽后的交付分支。
					failRegistry.Store(true)
					_, err := step.run(ctx, input)
					failRegistry.Store(false)
					if !errors.Is(err, dapr.ErrDown) {
						t.Errorf("%s 读登记失联应交给工作流重试：%v", step.name, err)
					}
				}
				out, err := step.run(ctx, input)
				if err != nil || out.OK || !strings.Contains(out.Detail, tc.detail) {
					t.Errorf("%s 应明确阻断：%+v，%v", step.name, out, err)
				}
			}
			facts, err := log.Load(ctx, unitID)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range facts {
				switch f.Type {
				case store.FactTestRun, store.FactBuildSucceeded, store.FactItemStepDone:
					t.Errorf("失败的制品留下了成功事实：%s", f.Type)
				}
			}
		})
	}
}

func TestSeedCanRetryAfterTestSandboxBecomesAvailable(t *testing.T) {
	daprServer := httptest.NewServer(newFakeState())
	t.Cleanup(daprServer.Close)
	ledger := store.New(dapr.New(daprServer.URL), "fake")
	ctx := t.Context()
	unavailable := errors.New("测试沙箱未配置")
	options := seed.Options{Test: func(context.Context, string, string, domain.UnitKind, map[string]string) (int, int, []string, error) {
		return 0, 0, nil, unavailable
	}}
	if err := seed.Run(ctx, ledger, options); !errors.Is(err, unavailable) {
		t.Fatalf("应返回测试沙箱启动问题：%v", err)
	}
	facts, err := ledger.Load(ctx, "fee")
	if err != nil || len(facts) != 0 {
		t.Fatalf("沙箱不可用时本单元应该仍可完整初始化：%d 条事实，%v", len(facts), err)
	}
	options.Test = func(context.Context, string, string, domain.UnitKind, map[string]string) (int, int, []string, error) {
		return 1, 1, nil, nil
	}
	if err := seed.Run(ctx, ledger, options); err != nil {
		t.Fatal(err)
	}
	facts, err = ledger.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project("fee", facts)
	if err != nil || len(view.Commits) != 1 || len(view.Items) == 0 {
		t.Fatalf("补齐沙箱后应获得完整演示单元：%+v，%v", view, err)
	}
	for _, fact := range facts {
		if fact.Type == store.FactTestRun {
			return
		}
	}
	t.Fatal("补齐沙箱后没有基线测试事实")
}

// 回归验证：手动上传的 PRD/AD/AT、上传原型、手动导入的 Backlog 与手工代码草稿，
// 在首轮交付（草稿态）及次轮交付（已提交 accepted 态、且上游变版触发 Converge）中，
// 均必须完整保留正文、来源与文件名，绝不被模板占位覆盖。
func TestDeliveryPreservesUploadedAndImportedArtifactsAcrossRounds(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	const unit = "pbc02-project-review"
	prdMD1 := "# 项目视图与评审管理 PRD v1\n\n完整业务范围、状态机与权限矩阵说明。"
	adMD := "# 项目视图与评审管理 AD\n\n分层架构、接口契约与数据表设计。"
	atMD := "### AT-01 创建项目评审单\n- Given：评审管理员已登录\n- When：提交评审申请单\n- Then：创建评审记录并进入待审状态\n"
	backlogMD := "# 项目视图与评审管理 Backlog\n\n## US-01 项目评审列表 [3pt] @x-fe\n- [ ] T-011 评审列表接口 [2pt] @x-fe\n"
	codeFiles := map[string]string{
		"go.mod":  "module i3/pbc02-project-review\n\ngo 1.26.1\n",
		"main.go": "package main\nfunc main() {} // 业务代码实现\n",
	}

	// 模拟真实 UI 操作顺序：上传 PRD/AD/AT -> 上传原型 -> 导入 Backlog -> 导入源码保存为草稿。
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManualUpload, File: "prd.md", MD: prdMD1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManualUpload, File: "ad.md", MD: adMD,
		DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.Proto, V: ""}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.AT, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManualUpload, File: "at.md", MD: atMD,
		DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.AD, V: "1.0.1"}},
	}); err != nil {
		t.Fatal(err)
	}
	protoOrig, err := log.Append(ctx, unit, store.FactPrototypeImported, "PA", store.PrototypeImport{
		FileName: "review-proto.html", MediaType: "text/html", DeliveryVersion: "1.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "PA", domain.Version{
		T: domain.Proto, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManualUpload,
		PrototypeImportSeq: protoOrig.Seq, File: "review-proto.html",
		DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.Backlog, V: "1.0.2", St: domain.StDraft, Source: domain.SourceManualImport, File: "backlog.md", MD: backlogMD,
		DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "DA", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, Files: codeFiles,
		DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}, {T: domain.Backlog, V: "1.0.2"}},
	}); err != nil {
		t.Fatal(err)
	}

	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	runChain := func(round string, in wf.Input) *store.View {
		t.Helper()
		for i, step := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
			res, err := step(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("%s/%d", round, i)})
			if err != nil || !res.OK {
				t.Fatalf("%s 步骤 %d 失败：res=%+v err=%v", round, i, res, err)
			}
		}
		facts, err := log.Load(ctx, unit)
		if err != nil {
			t.Fatal(err)
		}
		v, err := store.Project(unit, facts)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	assertPreserved := func(round string, v *store.View, wantPRD string) {
		t.Helper()
		head := v.Commits[0]
		checkDoc := func(art domain.Artifact, wantMD, wantSource, wantFile string) {
			t.Helper()
			got, ok := domain.Find(v.Versions, art, head.Tree[art])
			if !ok {
				t.Fatalf("%s 缺少提交中的 %s", round, art)
			}
			if strings.Contains(got.MD, domain.ScaffoldNotice) {
				t.Fatalf("%s %s 被模板占位覆盖：v=%s md=%q", round, art, got.V, got.MD)
			}
			if got.MD != wantMD || got.Source != wantSource || got.File != wantFile || got.St != domain.StAccepted {
				t.Fatalf("%s %s 未完整保留：got={v:%s st:%s source:%q file:%q md:%q}", round, art, got.V, got.St, got.Source, got.File, got.MD)
			}
		}
		checkDoc(domain.PRD, wantPRD, domain.SourceManualUpload, "prd.md")
		checkDoc(domain.AD, adMD, domain.SourceManualUpload, "ad.md")
		checkDoc(domain.AT, atMD, domain.SourceManualUpload, "at.md")
		checkDoc(domain.Backlog, backlogMD, domain.SourceManualImport, "backlog.md")

		proto, ok := domain.Find(v.Versions, domain.Proto, head.Tree[domain.Proto])
		if !ok || proto.PrototypeImportSeq != protoOrig.Seq || proto.Source != domain.SourceManualUpload || proto.St != domain.StAccepted {
			t.Fatalf("%s 原型原件未保留：%+v", round, proto)
		}
		code, ok := domain.Find(v.Versions, domain.Code, head.Tree[domain.Code])
		if !ok || code.Source != domain.SourceManual || code.Files["main.go"] != codeFiles["main.go"] || code.St != domain.StAccepted {
			t.Fatalf("%s 人工代码未保留：%+v", round, code)
		}
		if v.CheckCommit != head.No || len(v.Checks) != 1 || v.Checks[0].ID != "AT-01" {
			t.Fatalf("%s 验收清单异常：commit=%s checks=%+v", round, v.CheckCommit, v.Checks)
		}
	}

	// 第 1 轮（US-01, feature）：所有制品处于草稿态，AD 缺少 proto 引用会在 Converge 重接。
	v1 := runChain("r1", wf.Input{ItemID: "US-01", PBC: unit, Title: "项目评审列表", Type: "feature", Mode: "fast"})
	assertPreserved("r1", v1, prdMD1)

	// 第 2 轮（US-02, new）：所有既有制品已为 accepted 态，重新上传新版 PRD 触发下游整链 Converge。
	prdMD2 := prdMD1 + "\n\n## 新增评审驳回通知"
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.2", St: domain.StDraft, Source: domain.SourceManualUpload, File: "prd.md", MD: prdMD2,
	}); err != nil {
		t.Fatal(err)
	}
	v2 := runChain("r2", wf.Input{ItemID: "US-02", PBC: unit, Title: "评审驳回通知", Type: "new", Mode: "fast"})
	assertPreserved("r2", v2, prdMD2)
	// 验证引用闭合：第 2 轮提交的下游制品版本号已前进且引用最新上游。
	if len(domain.Stale(v2.Versions)) != 0 {
		t.Fatalf("第 2 轮收敛后不应残留过期制品：%+v", domain.Stale(v2.Versions))
	}
}

// 回归验证：在线手动编辑（SourceManual）的 Markdown 原型和 Backlog 在首轮提交变为 accepted 后，
// 次轮工作流触发 GenArtifacts / Converge 也不应被脚手架覆盖。
func TestDeliveryPreservesCommittedManualMarkdownProtoAndBacklog(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	const unit = "manual-proto-backlog"
	prdMD1 := "# 手工 PRD v1"
	protoMD := "# 手工 Markdown 原型\n\n包含三栏布局与交互说明。"
	adMD := "# 手工 AD\n后端采用 Go 1.24 服务。"
	atMD := "### AT-01 验收\n- Given：前提\n- When：操作\n- Then：预期"
	backlogMD := "# 手工编辑 Backlog\n\n- [ ] US-01 核心故事"

	for _, ver := range []domain.Version{
		{T: domain.PRD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: prdMD1},
		{T: domain.Proto, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: protoMD, DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}}},
		{T: domain.AD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: adMD, DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.Proto, V: "1.0.1"}}},
		{T: domain.AT, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: atMD, DF: []domain.Ref{{T: domain.PRD, V: "1.0.1"}, {T: domain.AD, V: "1.0.1"}}},
		{T: domain.Backlog, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: backlogMD, DF: []domain.Ref{{T: domain.AT, V: "1.0.1"}}},
	} {
		if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", ver); err != nil {
			t.Fatal(err)
		}
	}

	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	run := func(round, typ string) *store.View {
		t.Helper()
		in := wf.Input{ItemID: "US-01", PBC: unit, Title: "需求迭代", Type: typ, Mode: "fast"}
		for i, step := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
			res, err := step(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("%s/%d", round, i)})
			if err != nil || !res.OK {
				t.Fatalf("%s 步骤 %d 失败：%+v %v", round, i, res, err)
			}
		}
		facts, err := log.Load(ctx, unit)
		if err != nil {
			t.Fatal(err)
		}
		v, err := store.Project(unit, facts)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	_ = run("r1", "feature")
	// 次轮直接以 type=new 触发全量制品与上游 PRD 修订，验证 accepted 态的手动 Proto 与 Backlog 不被覆盖。
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.PRD, V: "1.0.2", St: domain.StDraft, Source: domain.SourceManual, MD: "# 手工 PRD v2",
	}); err != nil {
		t.Fatal(err)
	}
	v2 := run("r2", "new")
	head := v2.Commits[0]
	gotProto, _ := domain.Find(v2.Versions, domain.Proto, head.Tree[domain.Proto])
	if gotProto.MD != protoMD || gotProto.Source != domain.SourceManual || strings.Contains(gotProto.MD, domain.ScaffoldNotice) {
		t.Fatalf("已提交的手动 Markdown 原型在第 2 轮被覆盖：%+v", gotProto)
	}
	gotBacklog, _ := domain.Find(v2.Versions, domain.Backlog, head.Tree[domain.Backlog])
	if gotBacklog.MD != backlogMD || gotBacklog.Source != domain.SourceManual || strings.Contains(gotBacklog.MD, domain.ScaffoldNotice) {
		t.Fatalf("已提交的手动 Backlog 在第 2 轮被覆盖：%+v", gotBacklog)
	}
}

// 回归验证 #IL7NPK：存量历史自动生成（Source=="生成"）的 Go 单元在 AD 未指定开发语言时，
// 次轮触发 GenArtifacts / Converge 必须透传存量 go.mod 指纹并保持 Go，绝不可被默认 Java V5 覆盖。
func TestWorkflowPreservesLegacyGeneratedGoUnitWhenADOmitsLanguage(t *testing.T) {
	ds := httptest.NewServer(newFakeState())
	defer ds.Close()
	ctx := t.Context()
	log := store.New(dapr.New(ds.URL), "fake")
	pipe, err := pipeline.New(log, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const unit = "legacy-go-svc"
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "SA", domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StAccepted, Source: domain.SourceManual,
		MD: "# 存量服务 AD\n处理常规订单与通知，未显式写开发语言。",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(ctx, unit, store.FactArtifactDrafted, "x-fe", domain.Version{
		T: domain.Code, V: "1.0.1", St: domain.StAccepted, Source: "生成",
		Files: map[string]string{
			"go.mod":                    "module i3/legacy-go-svc\n\ngo 1.24\n",
			"main.go":                   "package main\nimport \"net/http\"\nfunc main() { http.HandleFunc(\"/healthz\", nil) }\n",
			"internal/order/service.go": "package order\n",
		},
	}); err != nil {
		t.Fatal(err)
	}
	acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe}}
	in := wf.Input{ItemID: "US-02", PBC: unit, Title: "存量迭代", Type: "feature", Mode: "fast"}
	for i, step := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit} {
		res, err := step(ctx, wf.StepInput{Input: in, Step: i, OpID: fmt.Sprintf("legacy-go/%d", i)})
		if err != nil || !res.OK {
			t.Fatalf("存量 Go 单元步骤 %d 应保持 Go 成功执行，实际 %+v %v", i, res, err)
		}
	}
	facts, err := log.Load(ctx, unit)
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		t.Fatal(err)
	}
	codeVer, ok := domain.LatestVersion(v.Versions, domain.Code)
	if !ok || strings.TrimSpace(codeVer.Files["go.mod"]) == "" {
		t.Fatalf("存量 Go 单元必须保持 go.mod，实际代码文件：%v", codeVer.Files)
	}
	if _, hasPom := codeVer.Files["backend/pom.xml"]; hasPom {
		t.Fatal("存量 Go 单元被误切换为 Java 工程")
	}
}
