package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本文件是 ISS-17 的影子作业账本：同一次任务在新旧两版规则下各跑一份，
// 影子那一份的结论只进对照，不参与交付结论。
//
// 为什么单独一本账（@shadow/<agentId>）而不是塞进 agents 账：
//   - 影子跑的次数会随任务量增长，而 agents 账是「定义 + 发布」的配置线；
//     把它撑大之后，每次发版都要重放一堆执行样本。
//   - 影子结论永远不能影响交付结论。分账之后，「只读对照」这条限制由账本边界
//     保证，而不是靠每个读取方自觉过滤——后者迟早会被新代码绕过（宪法 II）。
//
// 与 dispatch 账同一套边界：私有账本、按账本名直接读写、不进通用 /api/facts。
// 账本只追加，投影是纯函数；同样的输入重放出同样的对照结果。

const (
	// FactShadowRunRecorded 是一次影子执行的落账。一个任务可以有多份，
	// 一次通过率与返工次数都靠它算出来。
	FactShadowRunRecorded = "shadow.run.recorded"

	shadowLedgerPrefix = "@shadow/"
)

// shadowAgentID 限制账本名里的 Agent 标识，避免拼出越界的账本名。
var shadowAgentID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

var (
	// ErrShadowInvalid 是影子事实本身不合法（版本、结论、任务标识或时间）。
	ErrShadowInvalid = errors.New("store: 影子执行事实不合法")
	// ErrShadowConflict 是同一执行标识被用于不同内容。
	ErrShadowConflict = errors.New("store: 同一影子执行标识已用于其他结果")
)

// ShadowLedger 给出某个 Agent 的影子账本名。
func ShadowLedger(agentID string) string { return shadowLedgerPrefix + agentID }

// IsShadowLedger 判账本名是不是影子账本。通用读写入口据此拒绝访问。
func IsShadowLedger(name string) bool { return strings.HasPrefix(name, shadowLedgerPrefix) }

// ShadowRun 是一次影子执行在账本上的样子。字段全部来自事实：
// 结论、证据与起止时间都由执行方写入，读取方不补、不猜。
type ShadowRun struct {
	Seq        int    `json:"seq"`
	ID         string `json:"id"`
	AgentID    string `json:"agentId"`
	TaskID     string `json:"taskId"`
	Variant    string `json:"variant"`
	PublishSeq int    `json:"publishSeq,omitempty"`
	Version    string `json:"version,omitempty"`
	Digest     string `json:"digest,omitempty"`
	// SessionID 是这次影子执行使用的会话。人工干预次数从该会话的 L2 拍板里数，
	// 不在影子里另记一份「有人介入」——那会变成两套真相。
	SessionID  string `json:"sessionId,omitempty"`
	Outcome    string `json:"outcome"`
	Evidence   string `json:"evidence,omitempty"`
	Reason     string `json:"reason,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	By         string `json:"by,omitempty"`
	At         string `json:"at,omitempty"`
}

// ShadowView 是影子账本的投影。Runs 保持落链顺序，对照时按任务与版本再归并。
type ShadowView struct {
	Seq  int         `json:"seq"`
	Runs []ShadowRun `json:"runs"`
}

// ProjectShadow 重放某个 Agent 的影子账本。
//
// 投影再判一次，是因为账本可以被外部工具追加：判据不能只在写入端。
// 「声称通过但没有证据」在这里收敛成 Unknown——它可能被写进账本，
// 但不能被读成一次通过（宪法 II）。
func ProjectShadow(agentID string, facts []Fact) (*ShadowView, error) {
	view := &ShadowView{Runs: []ShadowRun{}}
	seen := make(map[string]ShadowRun, len(facts))
	for _, f := range facts {
		if f.Type != FactShadowRunRecorded {
			continue
		}
		var p ShadowRun
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.ID == "" || p.TaskID == "" || p.AgentID != agentID || !domain.ValidShadowVariant(p.Variant) ||
			!domain.ValidShadowOutcome(p.Outcome) {
			return nil, fmt.Errorf("%w：序号 %d", ErrShadowInvalid, f.Seq)
		}
		if previous, exists := seen[p.ID]; exists {
			// 同一执行标识只能有一条结论。内容相同视为重放，不同则账本自相矛盾。
			if !sameShadowRun(previous, p) {
				return nil, fmt.Errorf("%w：执行 %s 有两条不同结论", ErrShadowConflict, p.ID)
			}
			continue
		}
		p.Seq, p.At = f.Seq, f.At
		if p.Outcome == domain.ShadowPassed && strings.TrimSpace(p.Evidence) == "" {
			p.Outcome = domain.ShadowUnknown
			if p.Reason == "" {
				p.Reason = "声称通过但没有可核对的证据，按判不了记录"
			}
		}
		seen[p.ID] = p
		view.Runs = append(view.Runs, p)
	}
	view.Seq = len(facts)
	return view, nil
}

func sameShadowRun(a, b ShadowRun) bool {
	a.Seq, b.Seq, a.At, b.At = 0, 0, "", ""
	return a == b
}

// RecordShadowRun 追加一次影子执行结果。
//
// 只在影子账本上写；写之前过 domain 的结论校验，越权与非法取值都在追加之前拒绝，
// 账本一条不留。opID 用执行标识：同一份结果重发只落一条。
func (s *Store) RecordShadowRun(ctx context.Context, run ShadowRun, actor string) (Fact, error) {
	if !shadowAgentID.MatchString(run.AgentID) {
		return Fact{}, fmt.Errorf("%w：Agent 标识不合法", ErrShadowInvalid)
	}
	if run.ID == "" || run.TaskID == "" || !domain.ValidShadowVariant(run.Variant) ||
		!domain.ValidShadowOutcome(run.Outcome) || strings.TrimSpace(actor) == "" {
		return Fact{}, fmt.Errorf("%w：缺少执行标识、任务、版本或结论", ErrShadowInvalid)
	}
	for {
		facts, err := s.Load(ctx, ShadowLedger(run.AgentID))
		if err != nil {
			return Fact{}, err
		}
		view, err := ProjectShadow(run.AgentID, facts)
		if err != nil {
			return Fact{}, err
		}
		for _, existing := range view.Runs {
			if existing.ID != run.ID {
				continue
			}
			if sameShadowRun(existing, run) {
				return factBySeq(facts, existing.Seq), nil
			}
			return Fact{}, ErrShadowConflict
		}
		fact, err := s.AppendOp(ctx, ShadowLedger(run.AgentID), "shadow/"+run.ID, FactShadowRunRecorded, actor, run,
			AppendCondition{AfterSeq: len(facts)})
		if err != nil {
			if errors.Is(err, ErrSnapshotChanged) {
				continue
			}
			return Fact{}, err
		}
		return fact, nil
	}
}

func factBySeq(facts []Fact, seq int) Fact {
	for _, f := range facts {
		if f.Seq == seq {
			return f
		}
	}
	return Fact{}
}
