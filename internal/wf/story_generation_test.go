package wf_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestIL2GM8FrozenStoryAndReviewGate(t *testing.T) {
	for _, scenario := range []string{"material-changed", "wrong-template", "real-java-tests-review-rejected"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario != "material-changed" && os.Getenv("IL2GM8_OUTPUT") == "" {
				t.Skip("在隔离离线 JDK21/Maven/Vite 容器运行真实 Java 用例")
			}
			if scenario != "material-changed" && !pipeline.JavaVueToolchainReady() {
				t.Fatalf("离线 Java/Vue 工具链缺失：%v", pipeline.JavaVueToolchainMissing())
			}
			log, pipe, in, cleanup := setupSpecStageFixture(t, "fast")
			defer cleanup()
			pipe.Store = artifacts.New(filepath.Join(t.TempDir(), "blobs"))
			in.Unit = &wf.UnitInfo{ID: in.PBC, Kind: "pbc"}
			appendFact := func(event string, value any) store.Fact {
				t.Helper()
				f, err := log.Append(t.Context(), in.PBC, event, "fixture", value)
				if err != nil {
					t.Fatal(err)
				}
				return f
			}
			read := func() *store.View {
				t.Helper()
				facts, err := log.Load(t.Context(), in.PBC)
				if err != nil {
					t.Fatal(err)
				}
				view, err := store.Project(in.PBC, facts)
				if err != nil {
					t.Fatal(err)
				}
				return view
			}
			digest, _, err := pipe.Store.Put([]byte("<!doctype html><h1>标本清单</h1><table><tr><th>编号</th><th>名称</th></tr></table>"))
			if err != nil {
				t.Fatal(err)
			}
			proto := appendFact(store.FactPrototypeImported, store.PrototypeImport{Digest: digest, MediaType: "text/html", FileName: "fixture.html", DeliveryVersion: "1.0.1"})
			for _, version := range []domain.Version{
				{T: domain.PRD, V: "1.0.2", MD: "GET /api/specimens 查询 specimen 持久表。"},
				{T: domain.Proto, V: "1.0.1", PrototypeImportSeq: proto.Seq},
				{T: domain.AD, V: "1.0.2", MD: "Java 21 Spring Boot 3 Vue 3 MySQL。Java 根包：qa.synthetic.pbc。"},
				{T: domain.AT, V: "1.0.2", MD: "### AT-01 按会话筛选\n- Given 有标本\n- When 按权限查询\n- Then 返回授权清单\n\n```i3-java-list\n" + `{"story":"US-05","title":"标本清单","route":"/api/specimens","table":"specimen","key":"id","columns":[{"name":"id","label":"编号","type":"text"},{"name":"name","label":"名称","type":"text"},{"name":"scope_id","label":"","type":"text"}],"roles":{"reader":"scope_id"},"rows":[{"id":"S1","name":"标本一","scope_id":"A"}],"cases":[{"ac":1,"role":"reader","scope":"A","status":200,"ids":["S1"]},{"ac":1,"role":"reader","scope":"B","status":200,"ids":[]},{"ac":1,"role":"","scope":"","status":403,"ids":[]}]}` + "\n```"},
			} {
				if scenario == "wrong-template" && version.T == domain.AT {
					version.MD = strings.NewReplacer("/api/specimens", "/api/v1/invest/records", `"table":"specimen"`, `"table":"inv_record"`).Replace(version.MD)
				}
				version.St, version.Source = domain.StAccepted, domain.SourceManualUpload
				appendFact(store.FactArtifactDrafted, version)
			}
			appendFact(store.FactItemUpdated, store.ItemUpdated{ID: in.ItemID, Title: "标本清单", Data: []string{"specimen.id", "specimen.name", "specimen.scope_id"}, Accept: []string{"有权限的用户按会话读取标本，允许空清单，拒绝未授权请求"}})
			in.OrdinaryStart.AfterSeq = read().Seq
			runner := &fakeSpecKitRunner{reviewOut: wf.SpecKitOutput{Kind: "ai", Model: "offline-review-fixture", Text: "## 1. 评审结论\n结论：需修改（离线评审夹具）"}}
			acts := &wf.Activities{D: wf.Deps{Log: log, Exec: pipe, SpecKit: runner}}
			step := func(n int) wf.StepInput { return wf.StepInput{Input: in, Step: n, OpID: fmt.Sprintf("il2gm8/%d", n)} }
			if result, err := acts.SpecSpecify(t.Context(), step(0)); err != nil || !result.OK {
				t.Fatalf("预约失败 %+v %v", result, err)
			}
			if scenario == "material-changed" {
				appendFact(store.FactArtifactDrafted, domain.Version{T: domain.AT, V: "1.0.3", MD: "更晚的验收", St: domain.StDraft, Source: domain.SourceManual})
				result, err := acts.GenArtifacts(t.Context(), step(0))
				if err != nil || result.OK || !strings.Contains(result.Detail, "材料已变化") || len(read().Versions[domain.Code]) != 0 {
					t.Fatalf("发起后的验收变化必须拦截源码：%+v %v", result, err)
				}
				return
			}
			if scenario == "wrong-template" {
				result, err := acts.GenArtifacts(t.Context(), step(0))
				if err != nil || result.OK || !strings.Contains(result.Detail, "清单表 inv_record 不在所选 Story 数据范围中") {
					t.Fatalf("应说明冻结材料缺项 %+v %v", result, err)
				}
				blocked := step(0)
				blocked.OpID += "/blocked"
				if _, err := acts.Blocked(t.Context(), wf.BlockInput{StepInput: blocked, Reason: result.Detail, By: "i3-pipeline"}); err != nil {
					t.Fatal(err)
				}
				v := read()
				item := v.Items[in.ItemID]
				if item.Run != "blocked" || item.Blocked != result.Detail || v.Test != nil || len(v.Builds)+len(v.Tags)+len(v.Versions[domain.Code]) != 0 {
					t.Fatal("错模板阻断未正确投影")
				}
				t.Logf("工作项受阻 %s，源码、测试、构建和 tag 均为空", result.Detail)
				return
			}
			for i, execute := range []func(context.Context, wf.StepInput) (wf.StepResult, error){acts.GenArtifacts, acts.Converge, acts.Commit, acts.Test} {
				result, err := execute(t.Context(), step(i))
				if err != nil || !result.OK {
					t.Fatalf("步骤 %d 失败：%+v %v", i, result, err)
				}
			}
			result, err := acts.SpecReview(t.Context(), step(4))
			if err != nil || result.OK || !strings.Contains(result.Detail, "离线评审夹具") {
				t.Fatalf("评审挡板未拦截：%+v %v", result, err)
			}
			blockStep := step(4)
			blockStep.OpID += "/blocked"
			if _, err := acts.Blocked(t.Context(), wf.BlockInput{StepInput: blockStep, Reason: result.Detail, By: "ai-reviewer"}); err != nil {
				t.Fatal(err)
			}
			v := read()
			if v.Test == nil || v.Test.Pass != 3 || len(v.Test.Passed) != 3 || v.Items[in.ItemID].Run != "blocked" || len(v.Builds) != 0 || len(v.Tags) != 0 {
				t.Fatalf("评审阻断事实不完整：test=%+v item=%+v", v.Test, v.Items[in.ItemID])
			}
			t.Logf("真实测试 %d/%d；使用替身评审结论；受阻事实已落链，构建数和 tag 数均为零", v.Test.Pass, v.Test.Total)
		})
	}
}
