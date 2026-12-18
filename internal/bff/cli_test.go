package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/cli"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本组用例核对 ISS-15（Gitee #IL1BYU）：薄 CLI 打的是既有接口、走的是同一条鉴权链。
//
// 为什么把 CLI 的用例挂在 bff 包里：只有这里能起真实的 Handler —— 路由、会话签名、
// reqCtx 权限判定、账本追加都在里面。用一个「长得像 BFF」的假服务端测命令行，
// 测的只是命令行自己的假设；而这一轮要证明的恰恰是「权限与页面一致」。
//
// 会话来源也走真实路径：CLI 不带 Cookie 时就是访客（guestActs），
// 带 --role 时用 POST /api/role 让服务端现签 —— 命令行从不自己算签名。

// cliServer 把 BFF 的 Handler 挂到 httptest 上，返回 CLI 要用的 base 地址。
func cliServer(t *testing.T, s *Server) string {
	t.Helper()
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

// runCLI 调一次命令行，返回退出码与两路输出。
func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	// 测试里不用环境变量，全部显式传参：读到开发机的 I3_* 会让结果随机器漂移。
	code := cli.Run(args, func(string) string { return "" }, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// cliBacklog 造一份已确认的 Backlog，供 start 走真实的 run-plan / runs 接口。
func cliBacklog(t *testing.T) (*Server, string, store.BacklogGeneration) {
	t.Helper()
	s, _, handler, fake := prototypeReviewFixture(t)
	// handler 必须换成新服务器的：editableBacklog 把 StartBacklog 挂在新服务器上，
	// 仍打旧服务器的 handler 会得到「Backlog 生成服务尚未连接」。
	s, handler = signedReviewServer(t, s, fake)
	job := editableBacklog(t, s, handler)
	confirmBacklog(t, s, handler, job.ID)
	return s, cliServer(t, s), job
}

// TestCLIStartRunCreatesReservation 核对 `i3 run start` 的 happy path：
// 先读 run-plan 拿确认版本，再发 POST …/runs；成功时账本里有一条预约事实。
func TestCLIStartRunCreatesReservation(t *testing.T) {
	s, base, job := cliBacklog(t)
	unitBefore := len(mustFacts(t, s, "fee"))

	code, stdout, stderr := runCLI(t, "start",
		"--base", base, "--role", "PA",
		"--project", "p1", "--unit", "fee", "--generation", job.ID,
		"--environment", "test")
	if code != 0 {
		t.Fatalf("发起执行应成功：exit=%d stderr=%s", code, stderr)
	}
	// 澄清阶段不是失败：服务端在等补交契约，命令行照实说，不伪造「已排队」。
	if !strings.Contains(stdout, "run=") || !strings.Contains(stdout, "status=clarification") {
		t.Fatalf("输出没有交代运行 id 与状态：%s", stdout)
	}
	facts := mustFacts(t, s, "fee")
	if len(facts) != unitBefore+1 || facts[unitBefore].Type != store.FactBacklogRunRequested ||
		facts[unitBefore].Actor != "PA" {
		t.Fatalf("发起执行没有落成一条 PA 的预约事实：%+v", facts[unitBefore:])
	}
}

// TestCLIStartRunRejectsUnknownEnvironment 核对命令行先按服务端同一判据挡一次：
// 生产环境不在本流程里，参数就该在发请求之前被拒（exit=2）。
func TestCLIStartRunRejectsUnknownEnvironment(t *testing.T) {
	_, base, job := cliBacklog(t)
	code, _, stderr := runCLI(t, "start", "--base", base, "--role", "PA",
		"--project", "p1", "--unit", "fee", "--generation", job.ID, "--environment", "prod")
	if code != 2 || !strings.Contains(stderr, "dev") {
		t.Fatalf("非法环境应在本地被拒：exit=%d stderr=%s", code, stderr)
	}
}

// TestCLIWatchReadsLiveProjection 核对 `i3 run watch` 消费的是 ISS-07 的在跑投影：
// 刚发起的澄清阶段执行会出现在 jobs 里，且执行者未知时如实写「判不了」。
func TestCLIWatchReadsLiveProjection(t *testing.T) {
	_, base, job := cliBacklog(t)
	code, stdout, stderr := runCLI(t, "start", "--base", base, "--role", "PA",
		"--project", "p1", "--unit", "fee", "--generation", job.ID)
	if code != 0 {
		t.Fatalf("准备在跑作业失败：exit=%d stderr=%s", code, stderr)
	}
	runID := strings.TrimSpace(strings.TrimPrefix(strings.SplitN(stdout, " ", 2)[0], "run="))
	if runID == "" {
		t.Fatalf("没拿到运行 id：%s", stdout)
	}

	code, watchOut, stderr := runCLI(t, "watch", "--base", base, "--role", "BA", "--project", "p1")
	if code != 0 {
		t.Fatalf("读取在跑投影应成功：exit=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(watchOut, runID) || !strings.Contains(watchOut, "backlog_run") {
		t.Fatalf("在跑投影里没有刚发起的作业：%s", watchOut)
	}
	// 澄清阶段的执行还没有 executor 事实：投影标 executorKnown=false，命令行不冒充执行者。
	if !strings.Contains(watchOut, "判不了") {
		t.Fatalf("执行者未知时应显示「判不了」：%s", watchOut)
	}
}

// TestCLIFactsListsLedger 核对 `i3 run facts` 读的是既有账本事实投影。
func TestCLIFactsListsLedger(t *testing.T) {
	s, base, _ := cliBacklog(t)
	code, stdout, stderr := runCLI(t, "facts", "--base", base, "--role", "PA", "--unit", "fee", "--limit", "3")
	if code != 0 {
		t.Fatalf("读取账本事实应成功：exit=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "pbc=fee") || !strings.Contains(stdout, "SEQ") {
		t.Fatalf("输出没有交代账本名与表头：%s", stdout)
	}
	// 只要有一条真实事实就行：这轮确认 Backlog 本身就会追加事实。
	facts := mustFacts(t, s, "fee")
	if len(facts) == 0 {
		t.Fatal("夹具没有事实可比对")
	}
	if !strings.Contains(stdout, facts[len(facts)-1].Type) {
		t.Fatalf("最近一条事实 %s 没有出现在输出里：%s", facts[len(facts)-1].Type, stdout)
	}
}

// TestCLIFactsIsReadOnly 核对命令行读事实不追加任何东西：账本在命令前后一致。
func TestCLIFactsIsReadOnly(t *testing.T) {
	s, base, _ := cliBacklog(t)
	before := mustFacts(t, s, "fee")
	if code, _, stderr := runCLI(t, "facts", "--base", base, "--role", "DA", "--unit", "fee"); code != 0 {
		t.Fatalf("读取账本事实应成功：exit=%d stderr=%s", code, stderr)
	}
	if after := mustFacts(t, s, "fee"); len(after) != len(before) {
		t.Fatalf("只读的事实现投影改写了账本：%d → %d", len(before), len(after))
	}
}

// TestCLIDecidePermissionMatchesPage 用相同接口核对直接连接与可信网关两条路径。
func TestCLIDecidePermissionMatchesPage(t *testing.T) {
	s, _, goal := decisionFixture(t)
	base := cliServer(t, s)
	dispatch := goal.Binding.DispatchID
	path := decisionPath(goal, "")
	evidence := `[{"kind":"review","id":"pr-15","digest":"` + artifacts.DigestOf([]byte("pr-15")) + `"}]`
	reply := sessionFixtureRequest(s, http.MethodPost, path,
		`{"id":"D-CLI","level":"L2","question":"能不能打 tag","evidence":`+evidence+`}`,
		RolePA, RolePA, testSessionPrincipal, testSessionIngress)
	requireSessionResponse(t, reply, http.StatusCreated)
	before := decisionFacts(t, s, goal.ID)
	resolveArgs := func(base string, auth ...string) []string {
		args := append([]string{"decide", "--base", base}, auth...)
		return append(args, "--dispatch", dispatch, "--decision", "D-CLI",
			"--resolution", "approved", "--reason", "CLI 核对影响面")
	}

	for _, auth := range [][]string{nil, {"--role", "PA"}} {
		code, _, stderr := runCLI(t, resolveArgs(base, auth...)...)
		if code != 1 || !strings.Contains(stderr, "403") {
			t.Fatalf("缺少可信主体时拍板应 403：exit=%d stderr=%s", code, stderr)
		}
	}
	if got := decisionFacts(t, s, goal.ID); len(got) != len(before) {
		t.Fatalf("越权拍板落进了账本：%d → %d", len(before), len(got))
	}

	// 合成网关在转发时注入受信身份，命令行仍只使用原有的会话参数。
	handler := s.Handler()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(sessionKeyHeader, testSessionIngress)
		r.Header.Set(sessionPrincipalHeader, testSessionPrincipal)
		r.Header.Set(sessionRoleHeader, RoleSA.String())
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(gateway.Close)
	code, stdout, stderr := runCLI(t, resolveArgs(gateway.URL, "--role", "SA")...)
	if code != 0 {
		t.Fatalf("签名会话拍板应成功：exit=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "state=resolved") || !strings.Contains(stdout, "by=SA") {
		t.Fatalf("回执没有交代结论与拍板人：%s", stdout)
	}
	facts := decisionFacts(t, s, goal.ID)
	// 续跑上线后（Gitee #IL41ZH）一次拍板会追加两条事实：结论与随后的系统消息。
	if len(facts) != len(before)+2 || facts[len(before)].Type != store.FactDecisionResolved ||
		facts[len(before)].Actor != "SA" || facts[len(facts)-1].Type != store.FactSessionSystemPosted {
		t.Fatalf("拍板应追加结论与续跑消息：%+v", facts[len(before):])
	}
	last := lastDecisionFact(t, s, goal.ID, store.FactDecisionResolved)
	var payload struct {
		ID         string `json:"id"`
		Resolution string `json:"resolution"`
	}
	if err := json.Unmarshal(last.Payload, &payload); err != nil || payload.ID != "D-CLI" || payload.Resolution != "approved" {
		t.Fatalf("拍板事实内容不符：%s", last.Payload)
	}
}
