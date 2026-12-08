package bff

import (
	"net/http"
	"slices"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestBRDConfirmationPinsLatestSavedVersion(t *testing.T) {
	h := newHarness(t)
	project := newBRDProject(t, h, "确认项目")
	other := newBRDProject(t, h, "隔离项目")
	seedUnitIn(t, h.st, "fee", project)
	handler := h.bff.Handler()
	current := "/api/brd?proj=" + project
	root := "/api/projects/" + project + "/brd/versions/"
	inputs := "/api/projects/" + project + "/units/fee/backlog-inputs"

	backlogRequest(t, handler, "POST", current, RoleBA, map[string]string{"text": "# 第一版"}, http.StatusCreated)
	backlogRequest(t, handler, "POST", current, RoleBA, map[string]string{"text": "# 第二版"}, http.StatusCreated)
	for _, kind := range []domain.Artifact{domain.PRD, domain.AD, domain.AT, domain.Proto} {
		backlogDraft(t, h.st, "fee", kind, "1.0.1", domain.StDraft, "# "+string(kind))
	}
	before := backlogPreflight(t, handler, inputs)
	before.check(t, "brd", "invalid", "v0.2", "")
	if before.Ready {
		t.Fatal("只有 BRD 待确认时仍须阻止锁定快照")
	}
	prior := len(brdFacts(t, h))
	for _, role := range []Role{"", RolePA, RoleDA} {
		backlogRequest(t, handler, "POST", root+"v0.2/confirm", role, map[string]string{"role": "BA"}, http.StatusForbidden)
	}
	backlogRequest(t, handler, "POST", root+"v0.1/confirm", RoleBA, nil, http.StatusConflict)
	backlogRequest(t, handler, "POST", root+"v0.2/confirm?proj="+other, RoleBA, nil, http.StatusBadRequest)
	backlogRequest(t, handler, "POST", "/api/projects/"+other+"/brd/versions/v0.2/confirm", RoleBA, nil, http.StatusNotFound)
	if got := len(brdFacts(t, h)); got != prior {
		t.Fatalf("无效请求不能写入项目账本：%d → %d", prior, got)
	}

	// 同时提交同一草稿，所有客户端均成功，但只有首个请求落一条确认事实。
	t.Run("concurrent", func(t *testing.T) {
		for i := range 4 {
			t.Run(string(rune('a'+i)), func(t *testing.T) {
				t.Parallel()
				backlogRequest(t, handler, "POST", root+"v0.2/confirm", RoleBA, nil, http.StatusOK)
			})
		}
	})
	facts := brdFacts(t, h)
	if len(facts) != prior+1 || facts[prior].Type != store.FactBRDConfirmed || facts[prior].Actor != "BA" {
		t.Fatalf("确认应只写一条 BA 事实：%+v", facts[prior:])
	}
	preflight := backlogPreflight(t, handler, inputs)
	preflight.check(t, "brd", "ready", "v0.2", artifacts.DigestOf([]byte("# 第二版")))
	if !preflight.Ready {
		t.Fatalf("BRD 确认后五份输入应可锁定：%+v", preflight)
	}
	row := preflight.Inputs[0]
	if row.Kind != "brd" || row.SourceSeq != facts[prior].Seq {
		t.Fatalf("新预检应引用确认事实：%+v", row)
	}
	scope, err := loadBacklogScopeFor(t.Context(), h.st, project, "fee")
	if err != nil {
		t.Fatal(err)
	}
	brd, err := store.ProjectBRD(scope.registryFacts, project)
	if err != nil {
		t.Fatal(err)
	}
	newPin := store.BacklogInputPin{Kind: "brd", Version: "v0.2", Format: "markdown",
		Digest: row.Digest, SourceSeq: row.SourceSeq, SourceHash: facts[prior].Hash}
	// 升级前可锁定未确认的保存事实。读取已锁快照时仍能按当时的原件核实。
	oldPin := newPin
	oldPin.SourceSeq, oldPin.SourceHash = facts[prior-1].Seq, facts[prior-1].Hash
	for _, pin := range []store.BacklogInputPin{oldPin, newPin} {
		if content, err := h.bff.backlogPinnedSource(scope, pin); err != nil || content != "# 第二版" {
			t.Fatalf("锁定原件无法核实：%+v %q %v", pin, content, err)
		}
	}
	if brd.V != "v0.2" || brd.ConfirmedVersion != brd.V || brd.Confirmed().ConfirmedBy != "BA" {
		t.Fatalf("版本应原地进入已确认态并保留确认人：%+v", brd)
	}

	backlogRequest(t, handler, "POST", current, RoleBA, map[string]string{"text": "# 第三版"}, http.StatusCreated)
	backlogPreflight(t, handler, inputs).check(t, "brd", "ready", "v0.2", row.Digest)
	backlogRequest(t, handler, "POST", root+"v0.3/confirm", RoleBA, nil, http.StatusOK)
	backlogRequest(t, handler, "POST", root+"v0.2/confirm", RoleBA, nil, http.StatusOK)
	backlogPreflight(t, handler, inputs).check(t, "brd", "ready", "v0.3", artifacts.DigestOf([]byte("# 第三版")))
	confirmed := slices.DeleteFunc(brdFacts(t, h), func(f store.Fact) bool { return f.Type != store.FactBRDConfirmed })
	if len(confirmed) != 2 {
		t.Fatalf("每个版本只有一次确认，重试旧版本不会重设下游输入：%+v", confirmed)
	}
}
