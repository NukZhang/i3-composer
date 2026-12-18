package bff

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 制品接受入口（Gitee #IL41ZO / #IL3GBL B5）：
// POST /api/artifacts/accept 是对话软工具 accept_artifact 批准之后真正落账的地方，
// 也是交付工作台上「把这一版设为当前版」的唯一入口。判据是账本事实与接口返回。

const artifactAcceptPath = "/api/artifacts/accept?pbc=fee"

func acceptRequest(t *testing.T, s *Server, body map[string]any, role Role, path string) *httptest.ResponseRecorder {
	t.Helper()
	return signedRequest(t, s, http.MethodPost, path, role, body)
}

func TestArtifactAcceptLandsFactAndIsIdempotent(t *testing.T) {
	s, _, _ := deliveryFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, Source: domain.SourceManual, MD: "# PRD\n"})

	got := acceptRequest(t, s, map[string]any{"artifact": "PRD", "version": "1.0.1", "reason": "与业务确认"}, RoleBA, artifactAcceptPath)
	if got.Code != http.StatusOK {
		t.Fatalf("接受草稿应成功：%d %s", got.Code, got.Body)
	}
	if n := countFacts(t, s, "fee", store.FactArtifactAccepted); n != 1 {
		t.Fatalf("接受应落一条 artifact.accepted：%d", n)
	}
	ver, _ := domain.LatestVersion(unitView(t, s, "fee").Versions, domain.PRD)
	if ver.St != domain.StAccepted || ver.By != "BA" {
		t.Fatalf("接受之后版本应为 accepted 且归因到会话角色：%+v", ver)
	}

	// 重复接受同一版：只回原结论，不追加第二条事实。
	again := acceptRequest(t, s, map[string]any{"artifact": "PRD", "version": "1.0.1"}, RoleBA, artifactAcceptPath)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), `"already":true`) {
		t.Fatalf("重复接受应幂等：%d %s", again.Code, again.Body)
	}
	if n := countFacts(t, s, "fee", store.FactArtifactAccepted); n != 1 {
		t.Fatalf("重复接受不得追加事实：%d", n)
	}
}

func TestArtifactAcceptRefusedWithoutActAndLandsNothing(t *testing.T) {
	s, _, _ := deliveryFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.AD, V: "1.0.1", St: domain.StDraft, MD: "# AD\n"})

	before := len(mustFacts(t, s, "fee"))
	got := acceptRequest(t, s, map[string]any{"artifact": "AD", "version": "1.0.1"}, "", artifactAcceptPath)
	if got.Code != http.StatusForbidden {
		t.Fatalf("未签名会话接受 AD 应 403，实际 %d %s", got.Code, got.Body)
	}
	if len(mustFacts(t, s, "fee")) != before {
		t.Fatal("越权请求不得落任何事实")
	}
}

func TestArtifactAcceptRequiresExplicitUnitAndVersion(t *testing.T) {
	s, _, _ := deliveryFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, MD: "# PRD\n"})
	before := len(mustFacts(t, s, "fee"))

	// 没带 ?pbc=：不许落进默认单元。
	if got := acceptRequest(t, s, map[string]any{"artifact": "PRD", "version": "1.0.1"}, RoleBA, "/api/artifacts/accept"); got.Code != http.StatusBadRequest {
		t.Fatalf("缺单元应 400，实际 %d %s", got.Code, got.Body)
	}
	// 没给版本：不接受「默认最新」。
	if got := acceptRequest(t, s, map[string]any{"artifact": "PRD"}, RoleBA, artifactAcceptPath); got.Code != http.StatusBadRequest ||
		!strings.Contains(got.Body.String(), "version") {
		t.Fatalf("缺版本应 400 并点名 version，实际 %d %s", got.Code, got.Body)
	}
	// 项目对不上：不把别的项目的单元当成自己的。
	if got := acceptRequest(t, s, map[string]any{"artifact": "PRD", "version": "1.0.1"}, RoleBA,
		artifactAcceptPath+"&proj=p2"); got.Code != http.StatusBadRequest {
		t.Fatalf("项目不一致应 400，实际 %d %s", got.Code, got.Body)
	}
	if len(mustFacts(t, s, "fee")) != before {
		t.Fatal("被拒的请求不得落任何事实")
	}
}

func TestArtifactAcceptBlockedByUpstreamAndStaleDraft(t *testing.T) {
	s, _, _ := deliveryFixture(t)
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.1", St: domain.StDraft, MD: "# PRD\n"})
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.AT, V: "1.0.1", St: domain.StDraft, MD: "# AT\n"})
	before := len(mustFacts(t, s, "fee"))

	// 没有已接受的 PRD / AD 就想接受 AT：点名缺哪两版上游。
	if got := acceptRequest(t, s, map[string]any{"artifact": "AT", "version": "1.0.1"}, RoleBA, artifactAcceptPath); got.Code != http.StatusBadRequest ||
		!strings.Contains(got.Body.String(), "PRD") || !strings.Contains(got.Body.String(), "AD") {
		t.Fatalf("上游未接受时应点名缺 PRD 与 AD，实际 %d %s", got.Code, got.Body)
	}
	// 被新版本取代的草稿：点名当前最新版，不拿旧版顶替当前口径。
	appendArtifactVersion(t, s, "fee", domain.Version{T: domain.PRD, V: "1.0.2", St: domain.StDraft, MD: "# PRD v2\n"})
	if got := acceptRequest(t, s, map[string]any{"artifact": "PRD", "version": "1.0.1"}, RoleBA, artifactAcceptPath); got.Code != http.StatusBadRequest ||
		!strings.Contains(got.Body.String(), "取代") {
		t.Fatalf("被取代的草稿应 400 并说明原因，实际 %d %s", got.Code, got.Body)
	}
	if len(mustFacts(t, s, "fee")) != before+1 {
		t.Fatalf("被拒的请求不得落账（账本只应多出测试追加的一版）：%d", len(mustFacts(t, s, "fee")))
	}
}
