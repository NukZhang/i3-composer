package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本文件是「流水线跑完了要告诉模型」（Gitee #IL4912）在账本侧的落点。
//
// 背景：IL41ZH 只把「人拍板」接成了自动续跑；机器五步跑完（item.verified）、
// 或跑失败受阻（item.blocked）时，会话侧一条消息都没有，人得盯着页面等完再自己补一句。
// 这里补上另一半：由服务端可信生产者（BFF 的 item.changed 订阅者）把单元账本上的
// 终态事实转成一条排队消息，队列照常领走，模型接着记录验收或解释失败。
//
// 三条边界，与决策结论的系统消息（PostDecisionSystemMessage）同一套骨架、不同判据：
//  1. 出处白名单只认两种终态；来源事实标识（SourceID）必须写明、形状合法，
//     且同一来源只播报一次——Workflow 重放同一条 item.verified 时 SourceID 不变；
//  2. 续跑角色必须是人工作台角色：系统播报不得把自己升级成 Agent 身份去调工具；
//  3. 连续播报有上界：从最近一次人的输入算起，超过 maxItemRunWakesPerChain 就停下，
//     免得一条代码缺陷把会话变成刷屏。

// FindItemRunMessageFor 找「已经为这条来源事实播报过的系统消息」。
// 判重只看 SourceID：同一份事实被 Dapr 重投、或 Workflow 重放同一条 activity 时，
// 定位到的仍是同一条事实，于是仍是同一个 SourceID。
func (v SessionView) FindItemRunMessageFor(sourceID string) *SessionMessageRecord {
	if sourceID == "" {
		return nil
	}
	for i := range v.Messages {
		message := &v.Messages[i]
		if message.IsSystem() && message.SourceID == sourceID {
			return message
		}
	}
	return nil
}

// ItemRunWakesSinceHumanInput 数出「最近一次人的输入之后」已经为这条工作项播报了几条终态。
//
// 人的输入有两种：人发的排队消息，以及人拍板后落下的决策结论（L1 到期继续不算，
// 那是时钟给的）。中间只要夹着一条这样的输入，计数就归零——人每点一次就是一份新输入，
// 链路天然有界；只有「一串播报之间完全没有人的动作」才可能是自己喂自己。
//
// 只数同一条工作项的播报：一次批准之后，一个批次里接着跑完好几条不同的 Story 是正常的
// 机器工作量，不能拿它去撞上界（见 MaxItemRunWakesPerItem）。
func (v SessionView) ItemRunWakesSinceHumanInput(itemID string) int {
	count := 0
	for _, message := range v.Messages {
		if !message.IsSystem() {
			count = 0
			continue
		}
		if sessionItemRunKinds[message.Kind] {
			if message.ItemID == itemID {
				count++
			}
			continue
		}
		if record := v.FindDecision(message.DecisionID); record != nil && record.By != "" {
			count = 0
		}
	}
	return count
}

// systemMessageAnswersItemRun 判这条系统消息是不是「一条真实流水线终态的如实转述」。
//
// 与决策类判据分开的理由见 sessionItemRunKinds 上的注释：终态事实对不上任何决策，
// 但同样必须挡住「账本被外部工具追加一条就来唤醒会话」这条路。
// 这里的判据不证明事实本身存在（那要读单元账本，只有 BFF 做得到），只证明这条消息
// 的形状是一条流水线播报：来源标识、单元、工作项都在，并且没有冒充成决策结论。
func (v *SessionView) systemMessageAnswersItemRun(message SessionSystemMessage) bool {
	if !sessionItemRunKinds[message.Kind] {
		return false
	}
	if !sessionSourceKey.MatchString(message.SourceID) || !sessionEvidenceKey.MatchString(message.UnitID) ||
		!sessionEvidenceKey.MatchString(message.ItemID) {
		return false
	}
	// 流水线播报不是决策：它不能带决策编号，也不能带拍板人——带了就说明写入方在冒充结论。
	if message.DecisionID != "" || len(message.DecisionIDs) > 0 || message.By != "" || message.Level != "" {
		return false
	}
	// 续跑的那一轮必须由人来跑：流水线播报不是 Agent 的产物，不能借它绕过人的工具权限。
	return message.TurnRole != "" && domain.HumanDecisionActor(message.TurnRole)
}

// PostItemRunSystemMessage 把一条「流水线终态」作为系统消息追加进会话账本（Gitee #IL4912）。
//
// 写入前的三道闸只回答「这条消息会不会被队列领走、该不该播」：
// 形状与出处不对不落事实；同一来源已播报过安静停下（ErrItemRunWakeDuplicate）；
// 连续播报达上界也停下（ErrItemRunWakeLimit），并让调用方记一笔——不是错误，是止损。
func (s *Store) PostItemRunSystemMessage(ctx context.Context, sessionID string, message SessionSystemMessage) (Fact, error) {
	if !sessionItemRunKinds[message.Kind] || message.ID == "" || message.Mode != "queue" ||
		message.Ref.Bytes <= 0 || message.SourceID == "" || message.UnitID == "" || message.ItemID == "" {
		return Fact{}, fmt.Errorf("%w：流水线播报必须写明来源事实、单元与工作项", ErrDecisionInvalid)
	}
	// 幂等键由来源事实派生：同一份事实重投、重放拿到的都是它。
	opID := "item-run/" + trimDigest(artifacts.DigestOf([]byte(message.SourceID)))
	for ctx.Err() == nil {
		view, err := s.projectSessionLedger(ctx, sessionID)
		if err != nil {
			return Fact{}, err
		}
		if view.Session.ID == "" {
			return Fact{}, ErrDecisionScope
		}
		if !view.systemMessageAnswersItemRun(message) {
			return Fact{}, fmt.Errorf("%w：流水线播报的形状不合规", ErrDecisionInvalid)
		}
		if view.FindItemRunMessageFor(message.SourceID) != nil {
			return Fact{}, ErrItemRunWakeDuplicate
		}
		if view.ItemRunWakesSinceHumanInput(message.ItemID) >= MaxItemRunWakesPerItem {
			return Fact{}, ErrItemRunWakeLimit
		}
		f, err := s.AppendOp(ctx, SessionLedger(sessionID), opID, FactSessionSystemPosted,
			SessionSystemActor, message, AppendCondition{AfterSeq: view.Seq})
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			return Fact{}, err
		}
	}
	return Fact{}, ctx.Err()
}

// trimDigest 取摘要的十六进制部分，用作幂等键的一段。
func trimDigest(digest string) string {
	const prefix = "sha256:"
	if len(digest) > len(prefix) && digest[:len(prefix)] == prefix {
		return digest[len(prefix):]
	}
	return digest
}
