package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是 Dapr pub/sub 的「接收端」。
//
// 以前只有发：workflow 把 tag.created 发进 Redis stream，谁都不消费，
// 消息就只是堆积着。现在补上收：
//
//   - GET  /dapr/subscribe        声明订阅哪些主题、由哪个路由收
//   - POST /api/events/{topic}    Dapr 把 CloudEvent 投递到这里
//
// 收到的事件会落一条 event.received 事实（记在本实例隔离的 events 日志里），
// 并推给 SSE 订阅者。于是「事件外发」这件事有了闭环：
// 事实 → 总线 → 消费 → 事实 → 页面。

// EventTopic 是一个订阅：主题名 + 收它的路由 + 落到哪个账本。
type EventTopic struct {
	Topic string
	Route string
	// PBC 是这条事件归属的交付单元；空表示全局事件。
	PBC string
}

// eventTopics 是 BFF 订阅的全部主题。
//
// 主题名是契约：发端（workflow / handler）与收端共用同一份定义。
var eventTopics = []EventTopic{
	{Topic: "tag.created", Route: "/api/events/tag.created"},
	{Topic: "item.changed", Route: "/api/events/item.changed"},
	{Topic: "agent.changed", Route: "/api/events/agent.changed"},
}

// eventsLog 是事件收件账本的基础名。事件不是业务事实，单独一条日志，
// 免得和交付单元的事实混在一起。
//
// 隔离与读界约定（Gitee #IL3GBJ）：
//   - 多实例共用同一 Redis 时，pubsub 主题是全实例共享的；收端先按 data.ledger 与
//     CloudEvent.source 过滤他实例事件，再落到按本实例 app-id 隔离的 events:<app-id> 账本；
//   - 未配置 app-id（如单测或无 sidecar 环境）时回落到默认 "events"，兼容既有行为；
//   - 读路径（eventsFor / receivedEvents）只从 head 倒序读取有限尾部窗口，绝不整本拉回。
const (
	eventsLog             = "events"
	stateEventsLimit      = 20  // /api/state 右栏实际展示的事件条数上限
	stateEventsMaxScan    = 128 // eventsFor 倒序扫描上限，保证数千条事件时冷读仍 O(1)
	receivedEventsDefault = 100 // GET /api/events 默认返回最近条数
	receivedEventsMax     = 500 // GET /api/events 单次查询最大条数
)

// isEventsLedger 判断账本名是不是事件收件账本（默认 events 或按实例隔离的 events:<scope>）。
func isEventsLedger(name string) bool {
	return name == eventsLog || strings.HasPrefix(name, eventsLog+":")
}

// eventsLedger 返回本实例使用的事件收件账本名。
// 有 sidecar app-id 时按实例切分到 events:<scope>，即使两实例同用空 LEDGER_PREFIX
// 也不会共用同一条 events 游标或产生跨实例 CAS 竞争；未配置时保持 "events"。
func (s *Server) eventsLedger() string {
	scope := sanitizeEventScope(s.AppID())
	if scope == "" {
		return eventsLog
	}
	return eventsLog + ":" + scope
}

func sanitizeEventScope(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// eventBelongsToInstance 判断一条外部投递的 CloudEvent 是否属于本实例（Gitee #IL3GBJ）。
//
// 判定顺序：
//  1. 若事件 data 显式携带 ledger 字段（新版发端一律带出），必须与本实例 s.Log.Prefix() 一致；
//  2. 若本实例已识别自身 sidecar app-id 且事件带 CloudEvent.source，source 必须与本实例一致；
//  3. 两者均缺失（老版本或本地直打接口单测）时放行，保持向后兼容。
func (s *Server) eventBelongsToInstance(source string, data map[string]any) (bool, string) {
	myLedger := ""
	if s.Log != nil {
		myLedger = strings.TrimSpace(s.Log.Prefix())
	}
	if data != nil {
		if rawLedger, exists := data["ledger"]; exists && rawLedger != nil {
			if strings.TrimSpace(fmt.Sprint(rawLedger)) != myLedger {
				return false, "ledger mismatch"
			}
		}
	}
	if myApp := strings.TrimSpace(s.AppID()); myApp != "" {
		if src := strings.TrimSpace(source); src != "" && !strings.EqualFold(src, myApp) {
			return false, "source mismatch"
		}
	}
	return true, ""
}

// storedEventBelongsToInstance 在读路径对历史事件记录做兜底实例过滤，
// 防止升级前遗留在共享 events 账本里的他实例事件混入本实例视图。
func (s *Server) storedEventBelongsToInstance(source string, ledger *string) bool {
	myLedger := ""
	if s.Log != nil {
		myLedger = strings.TrimSpace(s.Log.Prefix())
	}
	if ledger != nil && strings.TrimSpace(*ledger) != myLedger {
		return false
	}
	if myApp := strings.TrimSpace(s.AppID()); myApp != "" {
		if src := strings.TrimSpace(source); src != "" && !strings.EqualFold(src, myApp) {
			return false
		}
	}
	return true
}

// daprSubscribe 是 Dapr 的订阅声明端点。
//
// Dapr sidecar 启动后会来问这个端点：我要订阅哪些主题、投递到哪。
// 返回空数组就是不订阅。
func (s *Server) daprSubscribe(w http.ResponseWriter, r *http.Request) {
	type sub struct {
		Pubsubname string `json:"pubsubname"`
		Topic      string `json:"topic"`
		Route      string `json:"route"`
	}
	out := make([]sub, 0, len(eventTopics))
	for _, t := range eventTopics {
		out = append(out, sub{Pubsubname: "pubsub", Topic: t.Topic, Route: t.Route})
	}
	writeJSON(w, http.StatusOK, out)
}

// receiveEvent 收一个 CloudEvent。
//
// 它做三件事：核对实例归属、把本实例事件落到隔离的 events 账本、推 SSE 并回答 Dapr「收到了」。
// 属于其他实例的事件直接返回 200（ignored=true）让 Dapr 正常 ACK，不落本实例账本也不重投；
// 投递失败返回 5xx——Dapr 会重投，吞掉就等于丢事件。
func (s *Server) receiveEvent(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	topic := r.PathValue("topic")
	// 只收声明过的主题。这个路由是 Dapr 的回调口，不对路径做校验的话，
	// 任何 topic 字符串都能往账本里写一条「收到的事件」。
	if _, ok := eventTopicOf(topic); !ok {
		return fmt.Errorf("%w：未订阅的主题 %s", errNotFound, topic)
	}
	var body struct {
		ID      string          `json:"id"`
		Source  string          `json:"source"`
		Type    string          `json:"type"`
		Subject string          `json:"subject"`
		Time    string          `json:"time"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		return fmt.Errorf("%w：事件体不合法：%v", errBadRequest, err)
	}
	var data map[string]any
	if len(body.Data) > 0 {
		_ = json.Unmarshal(body.Data, &data)
	}
	if ok, reason := s.eventBelongsToInstance(body.Source, data); !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"received": true,
			"ignored":  true,
			"reason":   reason,
			"topic":    topic,
		})
		return nil
	}
	pbc := ""
	if data != nil {
		if v, ok := data["pbc"].(string); ok {
			pbc = v
		}
	}
	rec := map[string]any{
		"topic":   topic,
		"eventId": body.ID,
		"source":  body.Source,
		"subject": body.Subject,
		"at":      time.Now().Format("01-02 15:04:05"),
		"pbc":     pbc,
		"ledger":  strings.TrimSpace(s.Log.Prefix()),
		"data":    data,
	}
	if _, err := s.Log.Append(r.Context(), s.eventsLedger(), store.FactEventReceived, "dapr", rec); err != nil {
		return err
	}
	// 收到的事件也要能推到页面：推给归属单元（没有就推给所有订阅者）。
	s.publish(pbc, "event.received", rec)
	if topic == "item.changed" && data != nil && strings.EqualFold(fmt.Sprint(data["kind"]), "blocked") {
		if itemID, ok := data["item"].(string); ok && strings.TrimSpace(itemID) != "" {
			s.publish(pbc, "item.blocked", map[string]any{
				"id":     strings.TrimSpace(itemID),
				"reason": data["reason"],
				"step":   data["step"],
			})
		}
	}
	// 流水线终态要唤醒绑定了这个单元的会话（Gitee #IL4912）：这条订阅本来就是
	// 「单元事实落链」的既有出口，在这里转成会话系统消息，不再另造一套消息机制。
	// 失败要回 5xx 让 sidecar 重投：同一份事实的 SourceID 不变，重投不会重复播报。
	if topic == "item.changed" && data != nil {
		if err := s.wakeSessionsForItemRun(r.Context(), data); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"received": true, "topic": topic})
	return nil
}

// receivedEvents 列出本实例最近收到的事件（页面上的「事件流」）。
// 默认只读最近 receivedEventsDefault 条，支持 ?limit=N（上限 receivedEventsMax），
// 避免历史事件积累到数千条后冷读整本账拖慢接口（Gitee #IL3GBJ）。
func (s *Server) receivedEvents(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	limit := receivedEventsDefault
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > receivedEventsMax {
		limit = receivedEventsMax
	}
	facts, err := s.Log.LoadRecent(r.Context(), s.eventsLedger(), limit)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(facts))
	for i := len(facts) - 1; i >= 0; i-- {
		f := facts[i]
		if f.Type != store.FactEventReceived {
			continue
		}
		var p map[string]any
		_ = json.Unmarshal(f.Payload, &p)
		if p != nil {
			src, _ := p["source"].(string)
			var ledgerPtr *string
			if rawLedger, exists := p["ledger"]; exists && rawLedger != nil {
				lv := fmt.Sprint(rawLedger)
				ledgerPtr = &lv
			}
			if !s.storedEventBelongsToInstance(src, ledgerPtr) {
				continue
			}
		}
		out = append(out, map[string]any{
			"seq": f.Seq, "at": f.At, "actor": f.Actor, "payload": p,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
	return nil
}

// eventsFor 取某个交付单元最近收到的事件（最多 stateEventsLimit 条）。
//
// 按 head 倒序有界遍历本实例的事件账本：凑满 stateEventsLimit 条或扫描达到
// stateEventsMaxScan 条立即停止，不再整本加载 events 账本（Gitee #IL3GBJ）。
func (s *Server) eventsFor(ctx context.Context, pbc string) []store.EventRecord {
	out := make([]store.EventRecord, 0, 8)
	err := s.Log.WalkRecent(ctx, s.eventsLedger(), stateEventsMaxScan, func(f store.Fact) bool {
		if f.Type != store.FactEventReceived {
			return true
		}
		var p struct {
			Topic   string         `json:"topic"`
			EventID string         `json:"eventId"`
			Source  string         `json:"source"`
			Ledger  *string        `json:"ledger"`
			At      string         `json:"at"`
			PBC     string         `json:"pbc"`
			Data    map[string]any `json:"data"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return true
		}
		if !s.storedEventBelongsToInstance(p.Source, p.Ledger) {
			return true
		}
		if pbc != "" && p.PBC != "" && p.PBC != pbc {
			return true
		}
		out = append(out, store.EventRecord{
			Topic: p.Topic, EventID: p.EventID, At: p.At, PBC: p.PBC, Data: p.Data,
		})
		return len(out) < stateEventsLimit
	})
	if err != nil {
		return nil
	}
	return out
}

// eventTopicOf 找一个主题的定义。
func eventTopicOf(topic string) (EventTopic, bool) {
	for _, t := range eventTopics {
		if strings.EqualFold(t.Topic, topic) {
			return t, true
		}
	}
	return EventTopic{}, false
}
