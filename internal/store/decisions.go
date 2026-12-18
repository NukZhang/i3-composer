package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本文件是 ISS-10 的拍板事实：decision.requested / decision.resolved / decision.expired。
//
// 为什么落在会话账本里，而不是新开一本账：Decision 挂在 SessionBinding 上
// （DispatchID 由绑定派生），与转录、消息共用同一条哈希链与同一个 CAS 游标。
// 另开一本账就得再造一套跨账一致性，而拍板的唯一写入者就是会话本身。
//
// 事实与投影的分工：
//   - 写入前判据全部走 domain.DecisionRequest.Validate / AcceptResolve / AcceptExpire，
//     违规一律在追加之前返回错误，账本里一条不留（与既有越权处理一致）。
//   - 投影仍再判一次。账本可被外部工具追加，重放必须能识别「不该存在的事实」，
//     而不是把它读成一个结论（宪法 II：判不了就说判不了，不许猜）。
//
// 时间语义：requested/resolved/expired 的时间都取事实自己的 at；
// 到期需要「现在」，但投影是纯函数、不能用进程时钟，所以到期由服务端显式调用
// ExpireDecisions(now) 落一条 decision.expired 事实，重放只认这条事实。

const (
	FactDecisionRequested = "decision.requested"
	FactDecisionResolved  = "decision.resolved"
	FactDecisionExpired   = "decision.expired"

	// DecisionClockActor 是到期继续的落账 actor。它不是工作台角色，
	// 因此永远不会和「人拍板」混淆：账本上一眼能看出这条结论是时钟给的，
	// 投影里的 AcceptExpire 也据此拒绝把它记成人工结论。
	DecisionClockActor = "i3-clock"
)

var (
	// ErrDecisionInvalid 是请求本身不合法（字段缺失、级别不对、时限越界）。
	ErrDecisionInvalid = errors.New("拍板请求不合法")
	// ErrDecisionEvidenceRequired 是「L2 没有证据」：请求在写入前就被拒，不落事实。
	ErrDecisionEvidenceRequired = errors.New("L2 拍板请求必须带证据")
	// ErrDecisionScope 是「这条决策不属于当前派发」，同样在写入前拒绝。
	ErrDecisionScope = errors.New("决策不属于这个派发")
	// ErrDecisionConflict 是同一 id 被用于不同内容。
	ErrDecisionConflict = errors.New("同一决策标识已用于其他请求")
	// ErrDecisionNotFound 表示会话账本里没有这条决策。
	ErrDecisionNotFound = errors.New("决策不存在")
	// ErrDecisionClosed 表示这条决策已经不在等待状态。
	ErrDecisionClosed = errors.New("决策已不在等待状态")
	// ErrDecisionResolveForbidden 是「这次拍板不合法」：非 L2、非真人角色、结论取值不对或没写理由。
	ErrDecisionResolveForbidden = errors.New("决策不接受这次拍板")
	// ErrDecisionOptionInvalid 是「这次拍板选的选项不合法」（Gitee #IL41ZX）：
	// 有选项却没选、选了卡上没有的键，或没有选项的卡却带了键。它发生在追加之前，
	// 账本一条不留；与越权分开，是因为它该回 400 而不是 403。
	// 直接复用 domain 的哨兵：规则的唯一出处是 domain.AcceptOption，store 不再另造一个同义错误。
	ErrDecisionOptionInvalid = domain.ErrDecisionOption
	// ErrDecisionExpireForbidden 是「这次到期处置不合法」：L2 超时不得自动继续。
	ErrDecisionExpireForbidden = errors.New("决策不接受这次到期处置")
	// ErrSessionAutoContinueClosed 表示「这一圈续跑会让模型读到自己产出的输入」（Gitee #IL46CL）。
	// 判据见 domain.DecisionRecord.AutoContinueClosed：只挡自动结论，人工结论照常续跑。
	// 它发生在追加之前，账本一条不留。
	ErrSessionAutoContinueClosed = errors.New("自动结论不再叠加续跑：这一轮的输入本身就是系统派生的，再续就是自己喂自己")
)

type decisionRequestPayload struct {
	ID             string                    `json:"id"`
	DispatchID     string                    `json:"dispatchId"`
	Level          string                    `json:"level"`
	Question       string                    `json:"question"`
	Evidence       []domain.DecisionEvidence `json:"evidence,omitempty"`
	TimeoutMinutes int                       `json:"timeoutMinutes,omitempty"`
	// Options 只在有选项时出现（Gitee #IL41ZX）：老账本没有这一项，重放后重序列化
	// 不能多出 "options":null，否则同一份旧事实的字节表示会变。
	Options       []domain.DecisionOption `json:"options,omitempty"`
	ActionKind    string                  `json:"actionKind,omitempty"`
	ActionPayload json.RawMessage         `json:"actionPayload,omitempty"`
	Meta          map[string]any          `json:"meta,omitempty"`
}

type decisionResolvePayload struct {
	ID         string `json:"id"`
	Resolution string `json:"resolution"`
	Reason     string `json:"reason"`
	// OptionKey 是这次拍板选中的选项；老账本里的结论事实没有这一项。
	OptionKey string `json:"optionKey,omitempty"`
}

type decisionExpirePayload struct {
	ID     string `json:"id"`
	Policy string `json:"policy"`
}

// FindDecision 在会话投影里按 id 找一条决策。
func (v *SessionView) FindDecision(id string) *domain.DecisionRecord {
	for i := range v.Decisions {
		if v.Decisions[i].ID == id {
			return &v.Decisions[i]
		}
	}
	return nil
}

func decisionError(f Fact) error {
	return fmt.Errorf("决策事实无效，序号 %d", f.Seq)
}

// projectDecision 把三类决策事实叠到会话投影上。
//
// L0 在请求那一刻就是已决：它没有人、没有等待、也不产生待办。
// 「L0 自动通过但不产生待办」因此不是接口层的过滤，而是投影的天然结果。
func (v *SessionView) sessionDispatchID() string {
	if v.Session.Binding != nil && v.Session.Binding.DispatchID != "" {
		return v.Session.Binding.DispatchID
	}
	if v.Session.ID != "" {
		return "super-" + v.Session.ID
	}
	return ""
}

func (v *SessionView) projectDecision(f Fact) error {
	dispatchID := v.sessionDispatchID()
	if dispatchID == "" {
		return decisionError(f)
	}
	switch f.Type {
	case FactDecisionRequested:
		var p decisionRequestPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil || v.FindDecision(p.ID) != nil ||
			p.DispatchID != dispatchID || f.Actor == "" {
			return decisionError(f)
		}
		req := domain.DecisionRequest{ID: p.ID, Level: p.Level, Question: p.Question,
			Evidence: p.Evidence, TimeoutMinutes: p.TimeoutMinutes, Options: p.Options,
			ActionKind: p.ActionKind, ActionPayload: p.ActionPayload, Meta: p.Meta}
		if err := req.Validate(); err != nil {
			return decisionError(f)
		}
		record := domain.DecisionRecord{
			Seq: f.Seq, ID: p.ID, DispatchID: p.DispatchID, Level: p.Level, Question: p.Question,
			Evidence: p.Evidence, State: domain.DecisionWaiting, RequestedAt: f.At,
			RequestedBy: f.Actor, TimeoutMinutes: p.TimeoutMinutes, Options: p.Options,
			ActionKind: p.ActionKind, ActionPayload: p.ActionPayload, Meta: p.Meta,
			// 提出时正在执行的那条排队消息若由决策结论派生，这张卡属于「续跑轮里提出来的」：
			// 它若最终拿到的是自动结论（L0 出生即已决 / L1 到期继续），不再叠加续跑（Gitee #IL41ZH、#IL46CL）。
			// 判据取投影里的消息出处，不猜正文；人拍板不受这一项限制。
			AutoContinue: v.ActiveMessageIsSystem(),
		}
		if p.Level == domain.DecisionLevelAuto {
			record.State, record.Resolution, record.ResolvedAt = domain.DecisionResolved, domain.DecisionResolutionAuto, f.At
			record.Auto = true
		}
		v.Decisions = append(v.Decisions, record)
		v.appendDecisionEvent(f, record)
	case FactDecisionResolved:
		var p decisionResolvePayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return decisionError(f)
		}
		record := v.FindDecision(p.ID)
		if record == nil {
			return decisionError(f)
		}
		// by 只能取事实的 actor（服务端会话写入）。这里再判一次，是为了让手写进账本的
		// 「superagent 拍板」在读的时候就被识别成无效事实，而不是被读成一个通过的结论。
		// 选项同理再判一次：事实里带的 optionKey 若不在这张卡上，重放必须报错而不是记成已决。
		if err := record.AcceptResolve(p.Resolution, f.Actor, p.Reason, p.OptionKey); err != nil {
			return decisionError(f)
		}
		record.State, record.Resolution, record.Reason = domain.DecisionResolved, p.Resolution, p.Reason
		record.By, record.ResolvedAt, record.OptionKey = f.Actor, f.At, p.OptionKey
		v.appendDecisionEvent(f, *record)
	case FactDecisionExpired:
		var p decisionExpirePayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return decisionError(f)
		}
		record := v.FindDecision(p.ID)
		if record == nil {
			return decisionError(f)
		}
		if err := record.AcceptExpire(p.Policy, f.Actor); err != nil {
			return decisionError(f)
		}
		record.State, record.Resolution, record.ExpiredPolicy = domain.DecisionExpired, domain.DecisionResolutionContinued, p.Policy
		record.ResolvedAt, record.Auto = f.At, true
		v.appendDecisionEvent(f, *record)
	default:
		return decisionError(f)
	}
	return nil
}

// appendDecisionEvent 让对话事件流也能看到拍板。事件只带 id、级别与状态，
// 不带问题与证据正文：正文在决策列表接口里按需读，事件流只说明「时间线上发生了什么」。
func (v *SessionView) appendDecisionEvent(f Fact, record domain.DecisionRecord) {
	// 事件状态沿用会话证据词汇（requested / resolved）：等待中记为 requested，
	// 已决（含 L1 到期继续）记为 resolved。expired 不另造一个事件词——
	// 事件流回答的是「时间线上发生了什么」，具体结论在决策列表里读。
	state := "resolved"
	if record.State == domain.DecisionWaiting {
		state = "requested"
	}
	e := v.event(f, "decision", "")
	e.Evidence = SessionEvidence{ID: record.ID, Level: record.Level, State: state}
	e.ActionKind = record.ActionKind
	e.ActionPayload = record.ActionPayload
	e.Meta = record.Meta
	v.Events = append(v.Events, e)
}

// RequestDecision 追加一条拍板请求。
//
// 先判后写：domain.Validate 不过（含 L2 无证据）就返回错误，账本不追加。
// OpID 用 "decision/<id>"：同一次重试（HTTP 重发或 activity 重放）只落一条；
// 同 id 但内容不同则返回冲突，不静默覆盖。
func (s *Store) RequestDecision(ctx context.Context, sessionID, actor string, req domain.DecisionRequest) (Fact, error) {
	if err := req.Validate(); err != nil {
		if domain.RequiresEvidence(req.Level) && len(req.Evidence) == 0 {
			return Fact{}, fmt.Errorf("%w：%v", ErrDecisionEvidenceRequired, err)
		}
		return Fact{}, fmt.Errorf("%w：%v", ErrDecisionInvalid, err)
	}
	if actor == "" {
		return Fact{}, fmt.Errorf("%w：缺少写入主体", ErrDecisionInvalid)
	}
	for ctx.Err() == nil {
		view, err := s.projectSessionLedger(ctx, sessionID)
		if err != nil {
			return Fact{}, err
		}
		dispatchID := view.sessionDispatchID()
		if dispatchID == "" {
			return Fact{}, fmt.Errorf("%w：会话不存在", ErrDecisionScope)
		}
		if existing := view.FindDecision(req.ID); existing != nil {
			// 同 id 同内容的重试复用那条事实（HTTP 重发或 activity 重放），不再追加；
			// 内容不同则冲突，不静默覆盖——同 id 两套问题会让审计对不上人。
			if !submittedAs(existing, req) {
				return Fact{}, ErrDecisionConflict
			}
		}
		payload := decisionRequestPayload{
			ID: req.ID, DispatchID: dispatchID, Level: req.Level,
			Question: req.Question, Evidence: req.Evidence, TimeoutMinutes: req.TimeoutMinutes,
			Options:   req.Options,
			ActionKind: req.ActionKind, ActionPayload: req.ActionPayload, Meta: req.Meta,
		}
		f, err := s.AppendOp(ctx, SessionLedger(sessionID), "decision/"+req.ID, FactDecisionRequested, actor, payload,
			AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			// AppendOp 对同 OpID 的去重会把「先落链的那条」原样返回。并发两个写入者
			// 用同一个 id、不同内容时，不做这一次比对就会把别人的问题当成自己的成功回执。
			var stored decisionRequestPayload
			if json.Unmarshal(f.Payload, &stored) != nil || !reflect.DeepEqual(stored, payload) {
				return Fact{}, ErrDecisionConflict
			}
			return f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return Fact{}, err
		}
	}
	return Fact{}, ctx.Err()
}

// submittedAs 判「账本里已有的这条决策，是不是同一个请求写下的」。
// 只在内容完全一致时复用，任何一处不同都按冲突处理。
func submittedAs(record *domain.DecisionRecord, req domain.DecisionRequest) bool {
	return record.Level == req.Level && record.Question == req.Question &&
		record.TimeoutMinutes == req.TimeoutMinutes && sameDecisionEvidence(record.Evidence, req.Evidence) &&
		sameDecisionOptions(record.Options, req.Options) &&
		record.ActionKind == req.ActionKind && string(record.ActionPayload) == string(req.ActionPayload) &&
		reflect.DeepEqual(record.Meta, req.Meta)
}

// sameDecisionOptions 判两次请求的选项是否一致。可选项会影响人看到几个按钮与走哪条执行分支，
// 所以它和问题正文一样属于「同一 id 的请求内容」：改了选项就是另一张卡，按冲突处理。
func sameDecisionOptions(a, b []domain.DecisionOption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameDecisionEvidence(a, b []domain.DecisionEvidence) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ResolveDecision 追加一条人工拍板结论。
//
// 唯一写入者是 BFF：它把服务端会话里的角色作为 actor 传进来。store 不信任调用者，
// 再按 AcceptResolve 判一次——非 L2、非真人 actor、结论取值不对或缺理由都拒绝。
// 这一层判据是「SuperAgent 无 resolve 权限」的最后一道闸：Agent 的 actor 是
// superagent / i3-pipeline 这类，不在真人角色名单里，写不进来。
//
// 「这个会话能不能拍这条决策」由调用方按绑定判（BFF 的 authorizeBoundSession）；
// 这里只判决策本身的资格。两处判据分开，是因为前者依赖部署配置（哪些主体是作者），
// 后者是领域规则（谁能被读成拍板人）。
//
// optionKey 是这次拍板选中的选项（Gitee #IL41ZX）：有选项的卡必须命中其中一项，
// 没有选项的卡必须留空。判据在 domain.DecisionRecord.AcceptOption，投影重放时再判一次。
func (s *Store) ResolveDecision(ctx context.Context, sessionID, decisionID, resolution, actor, reason, optionKey string) (Fact, error) {
	for ctx.Err() == nil {
		view, err := s.projectSessionLedger(ctx, sessionID)
		if err != nil {
			return Fact{}, err
		}
		record := view.FindDecision(decisionID)
		if record == nil {
			return Fact{}, ErrDecisionNotFound
		}
		if record.State != domain.DecisionWaiting {
			return Fact{}, ErrDecisionClosed
		}
		if err := record.AcceptResolve(resolution, actor, reason, optionKey); err != nil {
			// 选错键是参数问题，不是权限问题：单独一个哨兵给 BFF 映射 400。
			if errors.Is(err, domain.ErrDecisionOption) {
				return Fact{}, err
			}
			return Fact{}, fmt.Errorf("%w：%v", ErrDecisionResolveForbidden, err)
		}
		payload := decisionResolvePayload{ID: decisionID, Resolution: resolution, Reason: reason, OptionKey: optionKey}
		f, err := s.AppendOp(ctx, SessionLedger(sessionID), "decision/"+decisionID+"/resolve", FactDecisionResolved, actor, payload,
			AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			// 与请求口同一条理由：AppendOp 的同 OpID 去重会把先落链的那条原样返回。
			// 「已决」本身就是唯一结论，所以这里只核对内容，不放行任何改判。
			var stored decisionResolvePayload
			if json.Unmarshal(f.Payload, &stored) != nil || stored != payload {
				return Fact{}, ErrDecisionConflict
			}
			return f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return Fact{}, err
		}
	}
	return Fact{}, ctx.Err()
}

// ExpireDecisions 给到期的 L1 决策落 decision.expired。
//
// 到期由调用方给 now（服务端定时器或测试夹具），投影只认事实，不认进程时钟。
// L2 即使给了时限也不会在这里产生任何事实：超时保持等待，是本轮最关键的语义。
// 返回落链的事实条数；一条都不落时返回 0，调用方据此判断「有没有变化」。
func (s *Store) ExpireDecisions(ctx context.Context, sessionID string, now time.Time) (int, error) {
	ids, err := s.ExpireDueDecisions(ctx, sessionID, now)
	return len(ids), err
}

// ExpireDueDecisions 与 ExpireDecisions 同一套判据，只是把「这一次到期了哪几条」也交回去。
//
// 为什么需要这个出口（Gitee #IL41ZH）：到期继续要触发一轮自动续跑，而续跑只能针对
// 「这一趟真的到期」的那些。若按「账本里所有已到期、还没播报过的决策」去找，升级后
// 第一次调度就会把历史上早已到期的 L1 全部当成新结论，给一批早就没人等的会话凭空排队。
func (s *Store) ExpireDueDecisions(ctx context.Context, sessionID string, now time.Time) ([]string, error) {
	expired := make([]string, 0, 1)
	for ctx.Err() == nil {
		view, err := s.projectSessionLedger(ctx, sessionID)
		if err != nil {
			return expired, err
		}
		var due *domain.DecisionRecord
		for i := range view.Decisions {
			if view.Decisions[i].Due(now) {
				due = &view.Decisions[i]
				break
			}
		}
		if due == nil {
			return expired, nil
		}
		payload := decisionExpirePayload{ID: due.ID, Policy: domain.DecisionExpiryPolicyAutoContinue}
		_, err = s.AppendOp(ctx, SessionLedger(sessionID), "decision/"+due.ID+"/expire", FactDecisionExpired, DecisionClockActor, payload,
			AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			expired = append(expired, due.ID)
			continue
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return expired, err
		}
	}
	return expired, ctx.Err()
}

// PostDecisionSystemMessage 把一次决策结论的「系统消息」追加进会话账本（Gitee #IL41ZH）。
//
// 这条消息不是人发的：落账主体固定为 SessionSystemActor，投影记为 speaker=system，
// 队列照常把它当一条排队消息领走，于是模型能接着往下走，而不是等人再催一句。
//
// 三条判据都在追加之前：
//  1. 决策必须已经有结论，且结论方向、拍板人与消息内容一致（投影重放时再判一次）；
//  2. 同一条决策只播报一次——已经落过就返回冲突（ErrDecisionConflict），不重复喂给模型；
//  3. 不让自己喂自己：只有「自动结论（L0 自动 / L1 到期继续）本身出自系统派生轮」时才停，
//     人工结论永远可以续（Gitee #IL46CL）。判据只看投影字段（Auto / AutoContinue），不猜正文。
func (s *Store) PostDecisionSystemMessage(ctx context.Context, sessionID string, message SessionSystemMessage) (Fact, error) {
	if !IsSystemSessionMessageKind(message.Kind) || message.ID == "" || message.Mode != "queue" ||
		message.Ref.Bytes <= 0 || message.DecisionID == "" {
		return Fact{}, fmt.Errorf("%w：系统消息必须写明出处、决策与正文引用", ErrDecisionInvalid)
	}
	for ctx.Err() == nil {
		view, err := s.projectSessionLedger(ctx, sessionID)
		if err != nil {
			return Fact{}, err
		}
		record := view.FindDecision(message.DecisionID)
		if record == nil {
			return Fact{}, ErrDecisionNotFound
		}
		// 自动结论若也是系统派生轮里提出来的，再续一圈就是自己喂自己：正常停下等人。
		// 人拍板不在此列——人能点，链路天然有界（Gitee #IL46CL）。
		if record.AutoContinueClosed() {
			return Fact{}, ErrSessionAutoContinueClosed
		}
		if !view.systemMessageAnswersDecision(message) {
			return Fact{}, fmt.Errorf("%w：系统消息与账本里的决策结论对不上", ErrDecisionInvalid)
		}
		if existing := view.FindSystemMessageFor(message.DecisionID); existing != nil {
			return Fact{}, ErrDecisionConflict
		}
		f, err := s.AppendOp(ctx, SessionLedger(sessionID), "decision/"+message.DecisionID+"/system",
			FactSessionSystemPosted, SessionSystemActor, message, AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return Fact{}, err
		}
	}
	return Fact{}, ctx.Err()
}

// projectSessionLedger 读一次私有会话账本并重放。私有账本不经 BFF 的路由，
// 所以这里按账本名直接读，仍遵守「读是快照、写靠 AfterSeq」的同一条规矩。
func (s *Store) projectSessionLedger(ctx context.Context, sessionID string) (SessionView, error) {
	facts, err := s.Load(ctx, SessionLedger(sessionID))
	if err != nil {
		return SessionView{}, err
	}
	return ProjectSession(sessionID, facts)
}
