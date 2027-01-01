package bff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const backlogInputsPath = "/api/projects/p1/units/fee/backlog-inputs"

type testBacklogPreflight struct {
	Ready  bool   `json:"ready"`
	Token  string `json:"token"`
	Inputs []struct {
		Kind, Version, Digest, Status, Reason, Location string
		SourceSeq                                       int
	} `json:"inputs"`
	Snapshots []struct {
		Seq       int
		By        string
		Freshness string
		Changed   []string
		Pins      []struct {
			Kind, Version, Digest string
			SourceSeq             int
		}
	}
}

func (p testBacklogPreflight) check(t *testing.T, kind, status, version, digest string) {
	t.Helper()
	for _, row := range p.Inputs {
		if row.Kind != kind {
			continue
		}
		if row.Status != status || row.Version != version || row.Digest != digest || row.Location == "" ||
			(status != "ready" && row.Reason == "") {
			t.Fatalf("%s 输入 = %+v，期望 %s / %s / %s", kind, row, status, version, digest)
		}
		return
	}
	t.Fatalf("缺少 %s 输入行：%+v", kind, p)
}

func backlogRequest(t *testing.T, h http.Handler, method, path string, role Role, body any, status ...int) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	result := prototypeReviewRequest(h, method, path, bytes.NewReader(b), "application/json", role, nil)
	if !slices.Contains(status, result.Code) {
		t.Fatalf("%s %s 状态码 = %d，期望 %v，body = %s", method, path, result.Code, status, result.Body.String())
	}
	return result
}

func backlogPreflight(t *testing.T, h http.Handler, path string) testBacklogPreflight {
	t.Helper()
	result := backlogRequest(t, h, "GET", path, RoleBA, nil, 200)
	var p testBacklogPreflight
	if err := json.Unmarshal(result.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Inputs) != 5 || p.Ready != (p.Token != "") {
		t.Fatalf("预检应返回五类输入，且就绪才能拿到核对凭据：%+v", p)
	}
	return p
}

func backlogFact(t *testing.T, log *store.Store, ledger, typ string, payload any) store.Fact {
	t.Helper()
	f, err := log.Append(t.Context(), ledger, typ, "PA", payload)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func backlogDraft(t *testing.T, log *store.Store, unit string, kind domain.Artifact, version, state, text string) store.Fact {
	t.Helper()
	return backlogFact(t, log, unit, store.FactArtifactDrafted, domain.Version{T: kind, V: version, St: state, MD: text})
}

func backlogBRD(t *testing.T, log *store.Store, proj, version, state, text string) store.Fact {
	t.Helper()
	return backlogFact(t, log, unitsLog, store.FactBRDSaved, map[string]string{"proj": proj, "v": version, "st": state, "text": text})
}

func backlogReadyDrafts(t *testing.T, log *store.Store) {
	t.Helper()
	backlogBRD(t, log, "", "v0.1", "accepted", "# 项目需求\n")
	for _, kind := range []domain.Artifact{domain.PRD, domain.AD, domain.AT, domain.Proto} {
		backlogDraft(t, log, "fee", kind, "1.0.1", "draft", "# "+string(kind)+"\n")
	}
}

func TestBacklogPreflightLatestOnlyAndScope(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, store.Unit{ID: "remote", Proj: "p2", Kind: "pbc"})
	backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, store.Unit{ID: "agent", Proj: "p1", Kind: "agent"})
	backlogBRD(t, s.Log, "p2", "v0.9", "draft", "# 其他项目")
	backlogDraft(t, s.Log, "other", domain.PRD, "1.0.1", "accepted", "# 其他 PBC")
	p := backlogPreflight(t, h, backlogInputsPath+"?pbc=other")
	for _, kind := range []string{"brd", "prd", "ad", "at", "proto"} {
		p.check(t, kind, "missing", "", "")
	}
	for _, url := range []string{
		"/api/projects/p2/units/fee/backlog-inputs", "/api/projects/p1/units/agent/backlog-inputs",
		"/api/projects/p1/units/absent/backlog-inputs",
	} {
		backlogRequest(t, h, "GET", url, RoleBA, nil, 404)
	}
	remote := backlogPreflight(t, h, "/api/projects/p2/units/remote/backlog-inputs")
	remote.check(t, "brd", "invalid", "v0.9", "")
	remote.check(t, "prd", "missing", "", "")

	backlogReadyDrafts(t, s.Log)
	p = backlogPreflight(t, h, backlogInputsPath)
	raw := backlogRequest(t, h, "GET", backlogInputsPath, RoleBA, nil, 200)
	if !p.Ready || strings.Contains(raw.Body.String(), "# 项目需求") {
		t.Fatalf("有效草稿应可锁定且列表仅含摘要：%+v", p)
	}
	for _, kind := range []string{"prd", "ad", "at", "proto"} {
		p.check(t, kind, "ready", "1.0.1", artifacts.DigestOf([]byte("# "+kind+"\n")))
	}
	p.check(t, "brd", "ready", "v0.1", artifacts.DigestOf([]byte("# 项目需求\n")))
	token := p.Token

	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.1", "accepted", "# 曾接受")
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", " \n")
	backlogDraft(t, s.Log, "fee", domain.AD, "1.0.2", "parsing", "")
	backlogDraft(t, s.Log, "fee", domain.AT, "1.0.2", "unrecognized", "# 无法判断")
	backlogBRD(t, s.Log, "p1", "v0.2", "draft", "")
	p = backlogPreflight(t, h, backlogInputsPath)
	p.check(t, "prd", "invalid", "1.0.2", artifacts.DigestOf([]byte(" \n")))
	p.check(t, "ad", "parsing", "1.0.2", "")
	p.check(t, "at", "unknown", "1.0.2", artifacts.DigestOf([]byte("# 无法判断")))
	p.check(t, "brd", "ready", "v0.1", artifacts.DigestOf([]byte("# 项目需求\n")))
	block := backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": token}, 409)
	if !strings.Contains(block.Body.String(), "前置检查") || !strings.Contains(block.Body.String(), "parsing") {
		t.Fatalf("拒绝锁定时应返回最新预检：%s", block.Body.String())
	}
}

func TestBacklogSnapshotPinsAndFreshness(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	const html = "<!doctype html><h1>原版</h1>"
	reviewStatus(t, uploadDeliveryPrototype(t, h, "?pbc=fee", "prototype.html", html, RolePA), 201)
	reviewStatus(t, uploadPrototypeFixture(t, h, "?pbc=fee", "review.html", []byte("<h1>仅评审</h1>"), RolePA), 201)

	p := backlogPreflight(t, h, backlogInputsPath)
	p.check(t, "proto", "ready", "1.0.2", artifacts.DigestOf([]byte(html)))
	body := map[string]string{"token": p.Token, "role": "PA"}
	backlogRequest(t, h, "POST", backlogInputsPath, "", body, 403)
	if got := backlogPreflight(t, h, backlogInputsPath); len(got.Snapshots) != 0 {
		t.Fatalf("越权写入：%+v", got.Snapshots)
	}

	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, body, 201)
	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, body, 200)
	locked := backlogPreflight(t, h, backlogInputsPath)
	if len(locked.Snapshots) != 1 || locked.Snapshots[0].By != "PA" || locked.Snapshots[0].Freshness != "current" {
		t.Fatalf("锁定结果 = %+v", locked.Snapshots)
	}
	snapshot := locked.Snapshots[0]
	facts, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	f := facts[snapshot.Seq-1]
	if f.Actor != "PA" || f.Type != "backlog.inputs.locked" || strings.Contains(string(f.Payload), "原版") {
		t.Fatalf("快照必须由 PA 追加到 PBC 账本且只保存引用：%+v", f)
	}

	// 另一项目 BRD 和仅评审原型都不影响这一份已锁输入。
	backlogBRD(t, s.Log, "p2", "v1", "accepted", "其他 BRD")
	reviewStatus(t, uploadPrototypeFixture(t, h, "?pbc=fee", "review2.html", []byte("<h1>评审二版</h1>"), RolePA), 201)
	if got := backlogPreflight(t, h, backlogInputsPath); got.Snapshots[0].Freshness != "current" || got.Token != p.Token {
		t.Fatalf("无关事实误判为输入更新：%+v", got)
	}

	// 内容相同的新版本事实不算输入变化（执行流水线收敛时会这样重算 AD/AT）；
	// 只有正文真的变了才算变化。这里 PRD 重存同样正文 ⇒ 不判变化，BRD/原型换了正文 ⇒ 判变化。
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.1", "draft", "# prd\n")
	backlogBRD(t, s.Log, "p1", "v0.2", "accepted", "# 新项目需求\n")
	reviewStatus(t, uploadDeliveryPrototype(t, h, "?pbc=fee", "prototype.html", "<h1>新版</h1>", RolePA), 201)
	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, body, 409)
	changed := backlogPreflight(t, h, backlogInputsPath)
	if !changed.Ready || len(changed.Snapshots) != 1 ||
		changed.Snapshots[0].Freshness != "changed" ||
		!slices.Equal(changed.Snapshots[0].Changed, []string{"brd", "proto"}) ||
		!slices.Equal(changed.Snapshots[0].Pins, snapshot.Pins) {
		t.Fatalf("替换后快照应保持旧引用并标记变化：%+v", changed)
	}

	for kind, original := range map[string]string{"brd": "# 项目需求\n", "prd": "# prd\n", "proto": html} {
		path := fmt.Sprintf("%s/%d/%s", backlogInputsPath, snapshot.Seq, kind)
		content := backlogRequest(t, h, "GET", path, RoleBA, nil, 200)
		var got struct{ Text string }
		if err := json.Unmarshal(content.Body.Bytes(), &got); err != nil || got.Text != original {
			t.Fatalf("历史 %s 正文 = %q, %v", kind, got.Text, err)
		}
	}
	backlogRequest(t, h, "GET", fmt.Sprintf("/api/projects/p1/units/other/backlog-inputs/%d/proto", snapshot.Seq), RoleBA, nil, 404)
	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": changed.Token}, 201)
	got := backlogPreflight(t, h, backlogInputsPath)
	if len(got.Snapshots) != 2 || got.Snapshots[0].Freshness != "current" || got.Snapshots[1].Freshness != "changed" {
		t.Fatalf("预期新快照在前，旧快照仍可追溯：%+v", got.Snapshots)
	}
}

func TestBacklogSnapshotIgnoresContentIdenticalRecompute(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogBRD(t, s.Log, "", "v0.1", "accepted", "# 项目需求\n")
	for _, kind := range []domain.Artifact{domain.PRD, domain.AD, domain.AT, domain.Proto} {
		backlogFact(t, s.Log, "fee", store.FactArtifactDrafted,
			domain.Version{T: kind, V: "1.0.1", St: "draft", MD: "# " + string(kind) + "\n", Source: domain.SourceManual})
	}
	p := backlogPreflight(t, h, backlogInputsPath)
	if !p.Ready {
		t.Fatalf("人写输入齐全应可锁定：%+v", p)
	}
	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": p.Token}, 201)

	// 执行流水线收敛时把 AD/AT 重算出新版本号，正文与锁定的一版逐字相同（见 wf 的「按上游最新版本重算」）。
	// 这不是人改了口径，不能让已确认的 Backlog 判成「输入已变化」——否则跑通一个工作项，
	// 别的已确认工作项就再也接不上（#162 执行 × #160 锁定快照）。
	for _, kind := range []domain.Artifact{domain.AD, domain.AT} {
		backlogFact(t, s.Log, "fee", store.FactArtifactDrafted,
			domain.Version{T: kind, V: "1.0.2", St: "accepted", MD: "# " + string(kind) + "\n", Source: domain.SourceManual})
	}
	got := backlogPreflight(t, h, backlogInputsPath)
	if len(got.Snapshots) != 1 || got.Snapshots[0].Freshness != "current" {
		t.Fatalf("正文相同的重算版本不应让快照过期：%+v", got.Snapshots)
	}

	// 正文真的变了才判输入变化，且只点名改动的那一类。
	backlogFact(t, s.Log, "fee", store.FactArtifactDrafted,
		domain.Version{T: domain.AT, V: "1.0.3", St: "draft", MD: "# 人工修订 AT\n", Source: domain.SourceManual})
	changed := backlogPreflight(t, h, backlogInputsPath)
	if len(changed.Snapshots) != 1 || changed.Snapshots[0].Freshness != "changed" ||
		!slices.Equal(changed.Snapshots[0].Changed, []string{"at"}) {
		t.Fatalf("正文变化应判为输入变化：%+v", changed.Snapshots)
	}
}

func TestBacklogSnapshotConcurrentLockAcrossServers(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	backlogReadyDrafts(t, h.st)
	other := store.New(dapr.New(h.ds.URL), "fake")
	second := NewServer(other, nil, NewSessions([]byte("test-key")), "").Handler()
	p := backlogPreflight(t, second, backlogInputsPath)
	body, _ := json.Marshal(map[string]string{"token": p.Token})

	handlers := []http.Handler{h.srv.Config.Handler, second}
	statuses := make([]int, len(handlers))
	var wg sync.WaitGroup
	for i, handler := range handlers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = prototypeReviewRequest(handler, "POST", backlogInputsPath, bytes.NewReader(body), "application/json", RolePA, nil).Code
		}()
	}
	wg.Wait()
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{200, 201}) || len(backlogPreflight(t, second, backlogInputsPath).Snapshots) != 1 {
		t.Fatalf("同一组版本只能锁一次：%v", statuses)
	}
}

func TestBacklogPreflightPrototypeEvidence(t *testing.T) {
	s, blobs, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	const html = "<h1>本地原型</h1>"
	digest := artifacts.DigestOf([]byte(html))
	for _, test := range []struct {
		name, project, content, digest, status, shown string
	}{
		{"wrong project", "p2", html, digest, "invalid", ""},
		{"invalid digest", "p1", html, "sha256:../../irrelevant", "invalid", ""},
		{"missing original", "p1", html, digest, "unknown", ""},
		{"non HTML original", "p1", "not HTML", "", "invalid", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			facts, err := s.Log.Load(t.Context(), "fee")
			if err != nil {
				t.Fatal(err)
			}
			if test.digest == "" {
				test.digest, _, err = blobs.Put([]byte(test.content))
				if err != nil {
					t.Fatal(err)
				}
				test.shown = test.digest
			}
			v := fmt.Sprintf("1.0.%d", len(facts)+1)
			meta := store.PrototypeImport{Digest: test.digest, FileName: "test.html", MediaType: "text/html",
				Size: int64(len(test.content)), ProjectID: test.project, DeliveryVersion: v}
			backlogFact(t, s.Log, "fee", store.FactArtifactDrafted, store.PrototypeDeliveryDraft{
				Version: domain.Version{T: domain.Proto, V: v, St: "draft", PrototypeImportSeq: len(facts) + 1}, Original: &meta,
			})
			backlogPreflight(t, h, backlogInputsPath).check(t, "proto", test.status, v, test.shown)
		})
	}
}

func TestBacklogSnapshotRejectsInputChangedDuringCommit(t *testing.T) {
	for _, changedLedger := range []string{unitsLog, "fee"} {
		t.Run(changedLedger, func(t *testing.T) {
			for _, partial := range []bool{false, true} {
				t.Run(fmt.Sprintf("partial=%t", partial), func(t *testing.T) {
					fake := newFake()
					var beforeTransaction func()
					wrapped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if strings.HasSuffix(r.URL.Path, "/transaction") && beforeTransaction != nil {
							change := beforeTransaction
							beforeTransaction = nil
							change()
						}
						fake.ServeHTTP(w, r)
					}))
					t.Cleanup(wrapped.Close)
					log := store.New(dapr.New(wrapped.URL), "fake")
					server := NewServer(log, nil, NewSessions([]byte("test-key")), "").Handler()
					registerUnit(t, log, "fee")
					backlogReadyDrafts(t, log)
					p := backlogPreflight(t, server, backlogInputsPath)
					fake.partialTransaction = partial
					beforeTransaction = func() {
						if changedLedger == unitsLog {
							backlogBRD(t, log, "p1", "v0.2", "accepted", "# 并发更新 BRD")
						} else {
							backlogDraft(t, log, "fee", domain.PRD, "1.0.2", "draft", "# 并发更新 PRD")
						}
					}
					backlogRequest(t, server, "POST", backlogInputsPath, RolePA, map[string]string{"token": p.Token}, 409)
					next := backlogPreflight(t, server, backlogInputsPath)
					if len(next.Snapshots) != 0 || !next.Ready || next.Token == p.Token {
						t.Fatalf("旧输入的锁定不应生效：%+v", next)
					}
					backlogRequest(t, server, "POST", backlogInputsPath, RolePA, map[string]string{"token": next.Token}, 201)
					if got := backlogPreflight(t, server, backlogInputsPath); len(got.Snapshots) != 1 || got.Snapshots[0].Freshness != "current" {
						t.Fatalf("刷新后应能锁定新快照：%+v", got)
					}
				})
			}
		})
	}
}

func TestBacklogSnapshotHalfCommitsCannotShareProof(t *testing.T) {
	fake := newFake()
	fake.partialTransaction = true
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/transaction") {
			arrived <- struct{}{}
			<-release
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(sidecar.Close)
	log := store.New(dapr.New(sidecar.URL), "fake")
	registerUnit(t, log, "fee")
	backlogReadyDrafts(t, log)
	server := NewServer(log, nil, NewSessions([]byte("test-key")), "")
	r := httptest.NewRequest("GET", backlogInputsPath, nil)
	r.SetPathValue("id", "p1")
	r.SetPathValue("unitID", "fee")
	scope, err := server.loadBacklogScope(r)
	if err != nil {
		t.Fatal(err)
	}
	_, pins, err := server.evaluateBacklogInputs(scope)
	if err != nil {
		t.Fatal(err)
	}
	appendLock := func(registrySeq int) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := log.Append(t.Context(), "fee", store.FactBacklogInputsLocked, "PA", pins, store.AppendCondition{
				AfterSeq: len(scope.unitFacts),
				Guard:    &store.AppendGuard{Ledger: unitsLog, AfterSeq: registrySeq, ProofType: store.FactBacklogInputsGuard},
			})
			done <- err
		}()
		return done
	}

	first := appendLock(len(scope.registryFacts))
	<-arrived
	// 无关项目的 BRD 改变登记账本的 CAS，五份输入保持一致。
	unrelated := backlogBRD(t, log, "p2", "v1", "draft", "# 其他项目")
	second := appendLock(unrelated.Seq)
	<-arrived
	release <- struct{}{}
	if err := <-first; err == nil {
		t.Fatal("第一笔只写入 PBC 一侧")
	}
	release <- struct{}{}
	if err := <-second; err == nil {
		t.Fatal("第二笔只写入登记账本一侧")
	}

	scope, err = server.loadBacklogScope(r)
	if err != nil {
		t.Fatal(err)
	}
	var proof store.AppendProof
	if err := json.Unmarshal(scope.registryFacts[len(scope.registryFacts)-1].Payload, &proof); err != nil {
		t.Fatal(err)
	}
	candidate := scope.unitFacts[len(scope.unitFacts)-1]
	fake.mu.Lock()
	var other store.Fact
	for _, raw := range fake.data {
		var record store.Fact
		if json.Unmarshal(raw, &record) == nil && record.Hash == proof.Hash {
			other = record
			break
		}
	}
	fake.mu.Unlock()
	if candidate.Seq != other.Seq || !bytes.Equal(candidate.Payload, other.Payload) ||
		candidate.Hash == other.Hash || candidate.OpID == "" || other.OpID == "" || candidate.OpID == other.OpID {
		t.Fatalf("两次尝试即使使用同样的 pins 和序号，也必须具有不同的凭据：%+v %+v", candidate, other)
	}
	if got, err := scope.snapshots(); err != nil || len(got) != 0 {
		t.Fatalf("两个半提交不能拼成成功快照：%+v %v", got, err)
	}
}

func TestBacklogSnapshotReconcilesAmbiguousTransaction(t *testing.T) {
	for _, committed := range []bool{true, false} {
		t.Run(fmt.Sprintf("committed=%t", committed), func(t *testing.T) {
			fake := newFake()
			var first sync.Once
			var log *store.Store
			sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var dropReply bool
				if strings.HasSuffix(r.URL.Path, "/transaction") {
					first.Do(func() {
						dropReply = true
						if committed {
							fake.ServeHTTP(httptest.NewRecorder(), r)
							backlogBRD(t, log, "p1", "v0.2", "accepted", "# 提交后更新")
						}
					})
				}
				if dropReply {
					http.Error(w, "response lost", http.StatusInternalServerError)
					return
				}
				fake.ServeHTTP(w, r)
			}))
			t.Cleanup(sidecar.Close)
			log = store.New(dapr.New(sidecar.URL), "fake")
			server := NewServer(log, nil, NewSessions([]byte("test-key")), "").Handler()
			registerUnit(t, log, "fee")
			backlogReadyDrafts(t, log)
			p := backlogPreflight(t, server, backlogInputsPath)
			body := map[string]string{"token": p.Token}
			if committed {
				backlogRequest(t, server, "POST", backlogInputsPath, RolePA, body, 201)
				got := backlogPreflight(t, server, backlogInputsPath)
				if len(got.Snapshots) != 1 || got.Snapshots[0].Freshness != "changed" {
					t.Fatalf("提交已成功，随后变更输入不能抹掉成功记录：%+v", got)
				}
			} else {
				backlogRequest(t, server, "POST", backlogInputsPath, RolePA, body, 503)
				if got := backlogPreflight(t, server, backlogInputsPath); len(got.Snapshots) != 0 {
					t.Fatalf("无法确认的写入不能显示为锁定：%+v", got)
				}
				backlogRequest(t, server, "POST", backlogInputsPath, RolePA, body, 201)
			}
		})
	}
}

func TestBacklogPreflightReregisteredUnitUsesProvenScope(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogReadyDrafts(t, s.Log)
	p := backlogPreflight(t, h, backlogInputsPath)
	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": p.Token}, 201)

	backlogFact(t, s.Log, unitsLog, store.FactUnitRemoved, map[string]string{"id": "fee"})
	backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, store.Unit{ID: "fee", Proj: "p1", Kind: "pbc"})
	p = backlogPreflight(t, h, backlogInputsPath)
	if !p.Ready || len(p.Snapshots) != 1 || p.Snapshots[0].Freshness != "changed" {
		t.Fatalf("同一项目复登保留原制品和历史，原登记的快照需要重新确认：%+v", p)
	}
	path := fmt.Sprintf("%s/%d/prd", backlogInputsPath, p.Snapshots[0].Seq)
	backlogRequest(t, h, "GET", path, RoleBA, nil, 200)

	// 模拟旧账本或竞态遗留的跨项目复登，项目登记有记录而 PBC 侧的来源边界可能未写成功。
	backlogFact(t, s.Log, unitsLog, store.FactUnitRemoved, map[string]string{"id": "fee"})
	reg := backlogFact(t, s.Log, unitsLog, store.FactUnitCreated, store.Unit{ID: "fee", Proj: "p2", Kind: "pbc"})
	backlogBRD(t, s.Log, "p2", "v0.1", "draft", "# 另一项目")
	path = "/api/projects/p2/units/fee/backlog-inputs"
	backlogRequest(t, h, "GET", backlogInputsPath, RoleBA, nil, 404)
	p = backlogPreflight(t, h, path)
	if p.Ready || len(p.Snapshots) != 0 {
		t.Fatalf("相同 PBC ID 不能把旧项目的快照带进来：%+v", p)
	}
	p.check(t, "prd", "unknown", "1.0.1", "")
	backlogFact(t, s.Log, "fee", store.FactUnitCreated, map[string]any{"name": "fee", "kind": "pbc", "registrySeq": reg.Seq})
	backlogPreflight(t, h, path).check(t, "prd", "invalid", "1.0.1", "")
	backlogDraft(t, s.Log, "fee", domain.PRD, "1.0.2", "draft", "迁入后新建的文档")
	backlogPreflight(t, h, path).check(t, "prd", "ready", "1.0.2", artifacts.DigestOf([]byte("迁入后新建的文档")))
}

func TestBacklogPreflightStructuredDetailedADReadyAndMacroSkeletonInvalid(t *testing.T) {
	s, _, h, _ := prototypeReviewFixture(t)
	backlogBRD(t, s.Log, "", "v0.1", "accepted", "# 项目需求\n")
	for _, kind := range []domain.Artifact{domain.PRD, domain.AT, domain.Proto} {
		backlogDraft(t, s.Log, "fee", kind, "1.0.1", "draft", "# "+string(kind)+"\n")
	}

	// 1) macro_skeleton 骨架版本（无 MD）必须被拦截为 invalid，提示先生成 PBC 详细 AD。
	backlogFact(t, s.Log, "fee", store.FactArtifactDrafted, domain.Version{
		T: domain.AD, V: "1.0.1", St: domain.StDraft, MD: "",
		Structured: &domain.ADContract{
			SchemaVersion: domain.ADContractSchemaVersion,
			StageScope:    domain.ADStageScopeMacroSkeleton,
			PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "计费域"}},
		},
	})
	skel := backlogPreflight(t, h, backlogInputsPath)
	if skel.Ready {
		t.Fatalf("macro_skeleton 不应允许锁定 Backlog 输入：%+v", skel)
	}
	skel.check(t, "ad", "invalid", "1.0.1", "")
	for _, row := range skel.Inputs {
		if row.Kind == "ad" && !strings.Contains(row.Reason, "宏观战略骨架") {
			t.Fatalf("macro_skeleton 拦截原因应提示先生成详细 AD，实得：%q", row.Reason)
		}
	}

	// 2) 存量结构化 pbc_detail AD（MD 为空但 Structured 完整）：应通过 EffectiveADMarkdown 兜底解阻为 ready，并支持锁定与回读原文。
	detail := &domain.ADContract{
		SchemaVersion: domain.ADContractSchemaVersion,
		StageScope:    domain.ADStageScopePBCDetail,
		PBCs:          []domain.ADPBC{{ID: "PBC-001", Name: "计费域", Responsibility: "计费核算"}},
		Tables: []domain.ADTable{{
			ID: "TBL-001", PBCID: "PBC-001", Name: "fee_bill",
			Columns: []domain.ADColumn{{Name: "id", Type: "BIGINT", PrimaryKey: true}},
		}},
		APIs: []domain.ADAPI{{
			ID: "API-001", ProviderPBCID: "PBC-001", Direction: "north_south", Name: "创建账单", Method: "POST", Path: "/api/fee/bills",
		}},
	}
	backlogFact(t, s.Log, "fee", store.FactArtifactDrafted, domain.Version{
		T: domain.AD, V: "1.0.2", St: domain.StDraft, By: "x-architect", MD: "",
		Structured: detail,
	})
	ready := backlogPreflight(t, h, backlogInputsPath)
	if !ready.Ready || ready.Token == "" {
		t.Fatalf("结构化详细 AD（即使存量 MD 为空）应解阻 Backlog 预检：%+v", ready)
	}
	var adRow struct{ Status, Version, Digest string }
	for _, row := range ready.Inputs {
		if row.Kind == "ad" {
			adRow.Status, adRow.Version, adRow.Digest = row.Status, row.Version, row.Digest
		}
	}
	if adRow.Status != "ready" || adRow.Version != "1.0.2" || !strings.HasPrefix(adRow.Digest, "sha256:") {
		t.Fatalf("AD 输入应为 ready 且带确定性 digest：%+v", adRow)
	}

	// 3) 锁定快照并回读 AD 原文：返回有效渲染后的 Markdown 且包含表与接口。
	backlogRequest(t, h, "POST", backlogInputsPath, RolePA, map[string]string{"token": ready.Token}, 201)
	locked := backlogPreflight(t, h, backlogInputsPath)
	if len(locked.Snapshots) != 1 || locked.Snapshots[0].Freshness != "current" {
		t.Fatalf("锁定快照失败：%+v", locked.Snapshots)
	}
	adContentResp := backlogRequest(t, h, "GET", fmt.Sprintf("%s/%d/ad", backlogInputsPath, locked.Snapshots[0].Seq), RoleBA, nil, 200)
	var got struct{ Text string }
	if err := json.Unmarshal(adContentResp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !domain.IsGeneratedADMarkdown(got.Text) || !strings.Contains(got.Text, "fee_bill") || !strings.Contains(got.Text, "/api/fee/bills") {
		t.Fatalf("锁定快照回读 AD 应返回渲染后的完整 Markdown，实得：\n%s", got.Text)
	}
}
