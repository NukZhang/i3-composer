package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是「流水线跑完要唤醒会话」（Gitee #IL4912）在 BFF 侧的接线。
//
// 为什么接在这里：单元账本上的终态事实由 workflow activity 写（i3-pipeline），
// 那条路径按分层不许碰 BFF 的会话队列；而活动写完事实后本来就会往 Dapr 发一条
// item.changed（internal/wf/activities.go 的 publish），BFF 早就订阅了这个主题
// （events.go 的 eventTopics + /api/events/item.changed）。于是「单元事实落链」到
// 「唤醒绑定了该单元的会话」之间不需要新造一套消息机制——复用这条既有的
// 发 → 总线 → 收 的桥，只在这里多做一步：把终态事实转成会话账本上的一条系统消息。
//
// 粒度只认两种终态：item.verified（机器五步跑完，停在等打 tag）与 item.blocked
// （受阻/失败）。中间的 item.step.done、item.waiting、test、build 不播报——
// 它们不要求模型下一步做任何事，每落一条就唤醒只会把会话变成刷屏、白烧模型额度。
//
// 播报对象只限「绑定了这个单元的所属项目」的会话：自由会话（没有项目绑定）不在
// 范围内，它们没有「这个项目里发生了什么」这层上下文。

// itemRunTerminal 描述一条值得播报的流水线终态。
type itemRunTerminal struct {
	// Kind 是会话系统消息的出处（store.SessionSystemItemRunVerified / Blocked）。
	Kind string
	// FactType 是它在单元账本上的事实类型。
	FactType string
}

// itemRunTerminals 是值得唤醒会话的终态集合。新增一项之前先问：
// 模型收到它之后是不是「下一步该动作」？不是就不该在这里。
var itemRunTerminals = map[string]itemRunTerminal{
	"verified": {Kind: store.SessionSystemItemRunVerified, FactType: store.FactItemVerified},
	"blocked":  {Kind: store.SessionSystemItemRunBlocked, FactType: store.FactItemBlocked},
	// failed 是 Dapr 侧实例终态失败补落的 item.run.failed（reconcile.go）：它没有经过
	// workflow 的 blocked 出口，但同样是「机器停了、人得知道」，归到受阻同一种播报里。
	"failed": {Kind: store.SessionSystemItemRunBlocked, FactType: store.FactItemRunFailed},
}

// wakeSessionsForItemRun 把一条 item.changed 终态事件转成会话系统消息并唤醒队列。
//
// 返回 error 只为「这次投递本身没处理完」——调用方（Dapr 事件入口）会据此让 sidecar
// 重投；同一份单元事实的 SourceID 不变，重投拿到的还是同一个幂等键，不会重复播报。
// 「找不到单元 / 没有绑定会话 / 已经播报过」都不是错误：安静停下即可。
func (s *Server) wakeSessionsForItemRun(ctx context.Context, data map[string]any) error {
	if s == nil || s.agentSessions == nil || !s.agentSessions.enabled() || data == nil {
		return nil
	}
	terminal, ok := itemRunTerminals[strings.ToLower(strings.TrimSpace(eventString(data, "kind")))]
	if !ok {
		return nil
	}
	unitID, itemID := eventString(data, "pbc"), eventString(data, "item")
	if unitID == "" || itemID == "" {
		return nil
	}
	source, fact, err := s.itemRunSource(ctx, unitID, itemID, terminal.FactType)
	if err != nil {
		return err
	}
	if source == "" {
		// 账本上找不到对得上的终态事实：判不了就不播报，绝不按事件正文编一条。
		slog.Warn("流水线终态事件在账本里找不到对应事实，不播报", "unit", unitID, "item", itemID, "kind", terminal.Kind)
		return nil
	}
	unit, found, err := s.lookupUnitProject(ctx, unitID)
	if err != nil {
		return err
	}
	if !found || strings.TrimSpace(unit.Proj) == "" {
		// 没有登记项目就无从判断「哪些会话关心这件事」：不猜。
		return nil
	}
	_, active, err := s.sessionProjectStatus(ctx, unit.Proj)
	if err != nil {
		return err
	}
	if !active {
		return nil
	}
	sessionIDs, err := s.indexedSessionsOfProject(ctx, unit.Proj)
	if err != nil {
		return err
	}
	text := itemRunSystemText(unit.Name, unit.ID, itemID, terminal, fact)
	// 一条会话写不进去不该挡住别条会话；但「写不进去」若是暂时性的（读账本失败、
	// 转录落盘失败），要交给调用方回 5xx 让 sidecar 重投——同一条事实的 SourceID
	// 不变，重投时已经写好的那些会话会安静停下，不会重复播报。
	var firstErr error
	for _, sessionID := range sessionIDs {
		if err := s.postItemRunSystemMessage(ctx, sessionID, unit.Proj, text, terminal.Kind, source, unit.ID, itemID); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// itemRunSource 找这条工作项最近一条匹配的终态事实，并给出稳定的来源标识。
//
// 来源标识取「账本名/序号/哈希」而不是事件正文：Dapr 重投、workflow 重放同一条
// activity 都不改变账本上那条事实，于是同一份终态拿到同一个标识，判重就落在它上面。
func (s *Server) itemRunSource(ctx context.Context, unitID, itemID, factType string) (string, store.Fact, error) {
	facts, err := s.Log.Load(ctx, unitID)
	if err != nil {
		return "", store.Fact{}, err
	}
	for i := len(facts) - 1; i >= 0; i-- {
		f := facts[i]
		if f.Type != factType || !factOfItem(f, itemID) {
			continue
		}
		return fmt.Sprintf("%s/%d/%s", unitID, f.Seq, f.Hash), f, nil
	}
	return "", store.Fact{}, nil
}

// eventString 只认字符串字段：事件正文来自总线，任何形状都可能出现，
// 缺字段或非字符串一律当成空——绝不让 nil 被格式化成 "<nil>" 之后冒充标识。
func eventString(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return strings.TrimSpace(value)
}

// factOfItem 判一条单元事实讲的是不是这条工作项。终态事实的 payload 都带 id。
func factOfItem(f store.Fact, itemID string) bool {
	var p struct {
		ID string `json:"id"`
	}
	if len(f.Payload) == 0 || json.Unmarshal(f.Payload, &p) != nil {
		return false
	}
	return p.ID == itemID
}

// indexedSessionsOfProject 列出绑定到这个项目、且此刻还能对话的会话。
//
// 一个项目可能绑了多条会话（每个协调者一条）：全部唤醒，因为「机器跑完了」这件事
// 每一条对话都该知道；每条会话自己按 SourceID 去重，不会因为多条会话而重复播报。
func (s *Server) indexedSessionsOfProject(ctx context.Context, projectID string) ([]string, error) {
	facts, err := s.Log.Load(ctx, store.SessionPilotIndex)
	if err != nil || len(facts) == 0 {
		return nil, err
	}
	ids, err := indexedAgentSessionIDs(facts)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		view, err := s.loadAgentSession(ctx, id)
		if err != nil || view.Session.ID == "" {
			continue
		}
		if view.Session.Binding == nil || view.Session.Binding.ProjectID != projectID {
			continue
		}
		if !s.sessionAllowsAgentTurn(ctx, view) {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

// postItemRunSystemMessage 给一条会话落一条终态播报并唤醒队列。
//
// 写入侧的闸与决策结论一致（项目已归档、执行器版本已变、会话消息已满时不落事实），
// 判重与上界在 store.PostItemRunSystemMessage 里：那里读得到投影，能一次判完。
//
// 返回 error 只表示「这次没写进去、但重试可能成」；「本来就不该播」（形状/归属/
// 已经播过/已达上界/没有可归因的角色）一律返回 nil，免得 sidecar 白重投。
func (s *Server) postItemRunSystemMessage(ctx context.Context, sessionID, projectID, text, kind, source, unitID, itemID string) error {
	view, err := s.loadAgentSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if view.Session.ID == "" || len(view.Messages)+len(view.Steers) >= maxSessionTurns {
		return nil
	}
	if s.agentSessions.enforcesDraftVersion() && view.Session.DraftVersion != s.agentSessions.projectVersion() {
		return nil
	}
	// 续跑那一轮必须由人来跑：流水线播报不是 Agent 的产物，不能借它绕过人的工具权限。
	// 最近没有真人发过言时（例如会话只有创建记录）就不播报——没有可归因的角色。
	turnRole := view.LastActor
	if !domain.HumanDecisionActor(turnRole) {
		return nil
	}
	body := []byte(text)
	if _, _, err := s.agentSessions.transcripts.PutVerified(body); err != nil {
		return err
	}
	// 消息标识由「会话 + 来源事实」派生，不用正文摘要：同一份事实重投时命中同一个 ID，
	// store 的判重与 AppendOp 的去重合起来保证只播报一次。
	messageID := "cue-" + strings.TrimPrefix(artifacts.DigestOf([]byte(sessionID+"\x00"+source)), "sha256:")[:40]
	message := store.SessionSystemMessage{
		SessionMessage: store.SessionMessage{
			ID:   messageID,
			Mode: "queue",
			Ref:  store.SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))},
		},
		Kind: kind, SourceID: source, UnitID: unitID, ItemID: itemID, TurnRole: turnRole,
	}
	_, err = s.Log.PostItemRunSystemMessage(ctx, sessionID, message)
	switch {
	case err == nil:
		// 队列按 state=queued 领取：唤醒它，别等下一次 tick。
		s.agentSessions.wake()
		s.notifyNativeSession(sessionID, projectID, store.FactSessionSystemPosted, map[string]any{
			"messageId": message.ID, "kind": kind, "sourceId": source,
		})
		return nil
	case errors.Is(err, store.ErrItemRunWakeDuplicate), errors.Is(err, store.ErrItemRunWakeLimit):
		// 已播报过 / 已达上界：都不是错误，安静停下。上界那条留一笔 warn，
		// 因为「连续播报被拦下」是代码缺陷或异常批量的信号，事后要查得到。
		if errors.Is(err, store.ErrItemRunWakeLimit) {
			slog.Warn("流水线终态播报达上界，停下等人", "session", sessionID, "source", source)
		}
		return nil
	case errors.Is(err, store.ErrDecisionScope), errors.Is(err, store.ErrDecisionInvalid):
		// 会话不存在或形状不合规：重投多少次都不会变，记一笔就停。
		slog.Warn("流水线终态播报被判无效", "session", sessionID, "source", source, "err", err)
		return nil
	default:
		return err
	}
}

// itemRunSystemText 拼出播报正文。
//
// 正文要回答三件事：哪条工作项跑完了、结果如何、下一步该做什么。
// 失败时把账本上的原因原文带上（沿用既有的错误摘要口径 compactSessionSummary），
// 只说「失败了」等于让人再去翻页面。
func itemRunSystemText(unitName, unitID, itemID string, terminal itemRunTerminal, fact store.Fact) string {
	subject := itemID
	if strings.TrimSpace(unitName) != "" && unitName != unitID {
		subject += "（单元 " + unitName + " · " + unitID + "）"
	} else {
		subject += "（单元 " + unitID + "）"
	}
	var b strings.Builder
	switch terminal.Kind {
	case store.SessionSystemItemRunVerified:
		var p struct {
			Version string `json:"version"`
		}
		_ = json.Unmarshal(fact.Payload, &p)
		b.WriteString("工作项 " + subject + " 的交付流水线已跑完：生成、收敛、提交、测试、构建五步都已完成")
		if p.Version != "" {
			b.WriteString("，可交付提交 " + p.Version)
		}
		b.WriteString("；当前停在「等打 tag」。")
		b.WriteString("\n下一步：先记录验收结论（有条件就跑一次验收判定）；通过就提请打 tag 进发布池，未通过就说明卡在哪一版、缺什么。")
	case store.SessionSystemItemRunBlocked:
		var p struct {
			Reason string `json:"reason"`
			By     string `json:"by"`
		}
		_ = json.Unmarshal(fact.Payload, &p)
		b.WriteString("工作项 " + subject + " 的交付流水线受阻，没有跑完。")
		if strings.TrimSpace(p.Reason) != "" {
			b.WriteString("\n失败原因（账本原文）：" + compactSessionSummary(p.Reason, 300))
		} else {
			b.WriteString("\n失败原因：账本里没有写原因，判不了。")
		}
		if strings.TrimSpace(p.By) != "" {
			b.WriteString("（记录人 " + p.By + "）")
		}
		b.WriteString("\n下一步：向用户解释失败原因，并给出整改或重跑的建议；需要重跑时仍按原规则提请 L2 拍板，不要自己启动。")
	}
	b.WriteString("\n" + itemRunContinuationHint)
	return b.String()
}

// itemRunContinuationHint 说清这条消息的来路：它是系统消息，不是用户发言。
const itemRunContinuationHint = "（系统消息：以上是流水线终态播报，不是用户发言。请据此继续推进；需要人拍板的仍按原规则提卡等人。）"
