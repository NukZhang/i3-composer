package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
)

// 本组用例核对 Gitee #IL4912 的账本侧语义：流水线终态落成会话系统消息、来源可判重、
// 上界会拦。判据只看事实类型、投影字段与 SourceID，不按正文措辞断言。

// itemRunCueFixture 造一条形状合法的流水线终态播报（不落链）。
func itemRunCueFixture(sourceID, itemID string) SessionSystemMessage {
	body := []byte("工作项 " + itemID + " 已跑完")
	message := SessionSystemMessage{
		SessionMessage: SessionMessage{ID: "cue-" + trimDigest(artifacts.DigestOf([]byte(sourceID)))[:16], Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}},
		Kind: SessionSystemItemRunVerified, SourceID: sourceID, UnitID: "fee", ItemID: itemID, TurnRole: "PA",
	}
	return message
}

// TestItemRunSystemMessageIsQueued 核对「终态播报入队、来源与工作项可读、speaker=system」。
func TestItemRunSystemMessageIsQueued(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	message := itemRunCueFixture("fee/12/sha256:"+strings.Repeat("a", 64), "US-01")
	if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, message); err != nil {
		t.Fatal(err)
	}
	view := sessionDecisionView(t, s, sessionID)
	stored := view.FindMessage(message.ID)
	if stored == nil || stored.State != "queued" || stored.Actor != SessionSystemActor {
		t.Fatalf("终态播报应以 queued、系统主体入账：%+v", stored)
	}
	if !stored.IsSystem() || stored.Kind != SessionSystemItemRunVerified || stored.ItemID != "US-01" ||
		stored.SourceID != message.SourceID || stored.DecisionID != "" {
		t.Fatalf("终态播报的出处字段不符：%+v", stored)
	}
	var sawSystem bool
	for _, event := range view.Events {
		if event.MessageID == message.ID && event.Kind == "text" && event.Speaker == "system" {
			sawSystem = true
		}
	}
	if !sawSystem {
		t.Fatalf("事件流里的终态播报应记为 text/system：%+v", view.Events)
	}
}

// TestItemRunSystemMessageRejectsImpostors 核对「账本被外部工具追加一条也不能冒充」。
func TestItemRunSystemMessageRejectsImpostors(t *testing.T) {
	base := itemRunCueFixture("fee/12/sha256:"+strings.Repeat("a", 64), "US-01")
	for _, tt := range []struct {
		name  string
		actor string
		edit  func(*SessionSystemMessage)
	}{
		{"冒充真人落账", "PA", func(*SessionSystemMessage) {}},
		{"缺来源事实", SessionSystemActor, func(m *SessionSystemMessage) { m.SourceID = "" }},
		{"缺工作项", SessionSystemActor, func(m *SessionSystemMessage) { m.ItemID = "" }},
		{"来源形状不合法", SessionSystemActor, func(m *SessionSystemMessage) { m.SourceID = "fee 12" }},
		{"夹带决策编号", SessionSystemActor, func(m *SessionSystemMessage) { m.DecisionID = "DEC-X" }},
		{"夹带拍板人", SessionSystemActor, func(m *SessionSystemMessage) { m.By = "PA" }},
		{"续跑角色不是工作台角色", SessionSystemActor, func(m *SessionSystemMessage) { m.TurnRole = "superagent" }},
		{"出处不在白名单", SessionSystemActor, func(m *SessionSystemMessage) { m.Kind = "item.run.whatever" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, sessionID, _ := seedBoundSession(t, "p1")
			message := base
			tt.edit(&message)
			// 直接写一条带终态字段的事实：投影必须判它无效。
			payload := map[string]any{
				"messageId": "cue-x", "mode": "queue",
				"ref":      map[string]any{"digest": message.Ref.Digest, "bytes": message.Ref.Bytes},
				"kind":     message.Kind,
				"sourceId": message.SourceID, "unitId": message.UnitID, "itemId": message.ItemID,
				"turnRole": message.TurnRole,
			}
			if message.DecisionID != "" {
				payload["decisionId"] = message.DecisionID
			}
			if message.By != "" {
				payload["by"] = message.By
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionSystemPosted, tt.actor, json.RawMessage(raw)); err != nil {
				t.Fatal(err)
			}
			facts, err := s.Load(t.Context(), SessionLedger(sessionID))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ProjectSession(sessionID, facts); err == nil {
				t.Fatal("投影接受了不该存在的流水线播报")
			}
		})
	}
}

// TestItemRunSystemMessageOnlyOncePerSource 核对「同一来源事实只播报一次」：
// Workflow 重放同一条 item.verified 时，写入侧安静停下、账本不多一条。
func TestItemRunSystemMessageOnlyOncePerSource(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	message := itemRunCueFixture("fee/12/sha256:"+strings.Repeat("b", 64), "US-01")
	if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, message); err != nil {
		t.Fatal(err)
	}
	before := sessionDecisionView(t, s, sessionID).Seq
	if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, message); !errors.Is(err, ErrItemRunWakeDuplicate) {
		t.Fatalf("同一来源应只播报一次：%v", err)
	}
	if after := sessionDecisionView(t, s, sessionID).Seq; after != before {
		t.Fatalf("重复播报不该追加事实：%d → %d", before, after)
	}
}

// TestItemRunSystemMessageStopsAtLimit 核对上界：同一条工作项在没有任何人的输入时
// 连到第 MaxItemRunWakesPerItem+1 条就停下；人发一句话之后计数归零、又能播报。
func TestItemRunSystemMessageStopsAtLimit(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	for i := 0; i < MaxItemRunWakesPerItem; i++ {
		message := itemRunCueFixture("fee/"+string(rune('a'+i))+"/"+strings.Repeat("c", 64), "US-01")
		if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, message); err != nil {
			t.Fatalf("第 %d 条播报不应被拦：%v", i+1, err)
		}
	}
	over := itemRunCueFixture("fee/over/sha256:"+strings.Repeat("d", 64), "US-01")
	if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, over); !errors.Is(err, ErrItemRunWakeLimit) {
		t.Fatalf("连续播报达上界应停下：%v", err)
	}
	// 另一条工作项不受这条工作项的计数影响：批次里跑完多条 Story 是正常工作量。
	other := itemRunCueFixture("fee/other/sha256:"+strings.Repeat("e", 64), "US-02")
	if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, other); err != nil {
		t.Fatalf("别的工作项不该被这条的上界拦住：%v", err)
	}
	// 人发一句话：计数归零，下一条同工作项的播报又能进。
	body := []byte("接着看 US-01")
	if _, err := s.Append(t.Context(), SessionLedger(sessionID), FactSessionMessagePosted, "PA",
		SessionMessage{ID: "m-1", Mode: "queue",
			Ref: SessionTranscriptRef{Digest: artifacts.DigestOf(body), Bytes: int64(len(body))}}); err != nil {
		t.Fatal(err)
	}
	next := itemRunCueFixture("fee/next/sha256:"+strings.Repeat("f", 64), "US-01")
	if _, err := s.PostItemRunSystemMessage(t.Context(), sessionID, next); err != nil {
		t.Fatalf("人发过言之后应重新可以播报：%v", err)
	}
}

// TestItemRunSystemMessageKeepsOldLedgerReplay 核对「老账本重放不变」：
// 只有决策结论、没有终态播报的账本，投影里没有终态事实，重新序列化也不多出终态字段。
func TestItemRunSystemMessageKeepsOldLedgerReplay(t *testing.T) {
	s, sessionID, _ := seedBoundSession(t, "p1")
	if _, err := s.RequestDecision(t.Context(), sessionID, "PA", domain.DecisionRequest{
		ID: "D-1", Level: domain.DecisionLevelApprove, Question: "能不能打 tag", Evidence: evidenceFixture("diff-1"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveDecision(t.Context(), sessionID, "D-1", domain.DecisionApproved, "BA", "差异已核对", ""); err != nil {
		t.Fatal(err)
	}
	recordSystemCue(t, s, sessionID, "cue-1", SessionSystemMessage{
		Kind: SessionSystemDecisionApproved, DecisionID: "D-1", Level: domain.DecisionLevelApprove,
		By: "BA", TurnRole: "BA",
	})
	view := sessionDecisionView(t, s, sessionID)
	for _, message := range view.Messages {
		if message.SourceID != "" || message.ItemID != "" || sessionItemRunKinds[message.Kind] {
			t.Fatalf("老账本不应读出终态播报字段：%+v", message)
		}
	}
	if view.ItemRunWakesSinceHumanInput("US-01") != 0 {
		t.Fatal("老账本不应有任何终态播报计数")
	}
	// 字节不变：决策类系统消息重新序列化不能多出 sourceId / itemId。
	encoded, err := json.Marshal(SessionSystemMessage{
		Kind: SessionSystemDecisionApproved, DecisionID: "D-1", Level: domain.DecisionLevelApprove,
		By: "BA", TurnRole: "BA",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "sourceId") || strings.Contains(string(encoded), "itemId") {
		t.Fatalf("老账本重放后多出了终态字段：%s", encoded)
	}
}

// TestOldSessionLedgerReplaysUnchanged 用仓库里那份真实的老账本（#IL4912 自测证据，
// 139 条事实、12 条决策结论系统消息、没有流水线终态）核对「老账本重放结果与字节都不变」：
//   - 投影能整本重放，系统消息仍是 12 条，且全部没有终态字段；
//   - 每一条系统消息事实读进来再序列化，与账本里的 payload 逐字节相同
//     （新增的 sourceId / itemId 带 omitempty，旧事实不会凭空多出字段）。
func TestOldSessionLedgerReplaysUnchanged(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "selftest-conv-e2e-rerun", "ledger",
		"session-WNUY56DMZOVWLTX6AYMDN4PLSS.json"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("仓库里没有这份老账本，跳过")
	}
	if err != nil {
		t.Fatal(err)
	}
	var ledger []struct {
		Type    string          `json:"type"`
		Actor   string          `json:"actor"`
		At      string          `json:"at"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		t.Fatal(err)
	}
	facts := make([]Fact, 0, len(ledger))
	systemFacts := 0
	for i, row := range ledger {
		facts = append(facts, Fact{Seq: i + 1, Type: row.Type, Actor: row.Actor, At: row.At, Payload: row.Payload})
		if row.Type != FactSessionSystemPosted {
			continue
		}
		systemFacts++
		var message SessionSystemMessage
		if err := json.Unmarshal(row.Payload, &message); err != nil {
			t.Fatalf("第 %d 条系统消息无法解析：%v", i+1, err)
		}
		if message.SourceID != "" || message.ItemID != "" {
			t.Fatalf("老账本不应读出终态字段：%+v", message)
		}
		again, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(canonicalBytes(t, again), canonicalBytes(t, row.Payload)) {
			t.Fatalf("老账本的系统消息重新序列化后字节变了：\n旧 %s\n新 %s", row.Payload, again)
		}
	}
	if systemFacts != 12 {
		t.Fatalf("这份老账本应有 12 条决策结论系统消息，实际 %d", systemFacts)
	}
	view, err := ProjectSession("WNUY56DMZOVWLTX6AYMDN4PLSS", facts)
	if err != nil {
		t.Fatalf("老账本重放失败：%v", err)
	}
	if view.ItemRunWakesSinceHumanInput("US-01") != 0 {
		t.Fatal("老账本不应有任何终态播报")
	}
	for _, message := range view.Messages {
		if sessionItemRunKinds[message.Kind] {
			t.Fatalf("老账本不应读出流水线终态播报：%+v", message)
		}
	}
}

// canonicalBytes 把 JSON 按键排序后重新编码，用来比较「字段集合相同」。
func canonicalBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("JSON 无法解析：%v", err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
