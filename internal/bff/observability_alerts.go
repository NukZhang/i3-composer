package bff

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/observability"
	"github.com/zhangkun/i3-composer/internal/store"
)

var alertID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func (s *Server) observabilityAlerts(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	facts, err := s.obsFacts(r, c)
	if err != nil {
		return err
	}
	ctx := r.Context()
	proj := r.PathValue("id")
	v := store.ProjectAlerts(facts)[proj]
	if v == nil {
		v = &store.AlertView{}
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		return listAlerts(w, r, v)
	}
	decode := func(dst any) bool {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		d.DisallowUnknownFields()
		return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
	}
	var payload any
	var typ string
	cond := store.AppendCondition{AfterSeq: len(facts)}
	switch {
	case strings.HasSuffix(r.Pattern, "/seed-heating"):
		var body struct {
			Env        string
			ChannelIDs []string
		}
		if !decode(&body) || !validChannels(v, body.ChannelIDs) {
			return errBadRequest
		}
		rules := observability.HeatingRules(obsProfile(facts, proj, body.Env), body.ChannelIDs)
		for i, rule := range rules {
			if !observability.ValidRule(rule) {
				return errBadRequest
			}
			if old, ok := v.Rules[rule.ID]; ok {
				if old.Env != body.Env {
					rule.ID += "-" + body.Env
				} else {
					rules[i] = old
					continue
				}
				if old, ok := v.Rules[rule.ID]; ok {
					rules[i] = old
					continue
				}
			}
			rules[i] = rule
			cond.Before = append(cond.Before, store.PendingFact{Type: store.FactAlertRuleSaved, Payload: rule})
		}
		if n := len(cond.Before); n > 0 {
			last := cond.Before[n-1]
			cond.Before = cond.Before[:n-1]
			if _, err = s.Log.Append(ctx, store.ObservabilityLog, last.Type, c.Role.String(), last.Payload, cond); err != nil {
				return err
			}
			s.publish(store.ObservabilityLog, last.Type, nil)
		}
		writeJSON(w, 200, map[string]any{"rules": rules})
		return nil
	case strings.Contains(r.Pattern, "/alert-channels"):
		id := r.PathValue("channelId")
		if id != "" {
			ch, ok := v.Channels[id]
			if !ok {
				return errNotFound
			}
			if r.Method == "POST" {
				e := store.AlertEvent{Proj: proj, Name: "通知通道测试", State: "test"}
				receipt, err := s.deliverAlert(ctx, ch, e, c.Role.String())
				if err != nil {
					return err
				}
				writeJSON(w, 200, receipt)
				return nil
			}
			typ, payload = store.FactAlertChannelDeleted, ch
		} else {
			var body struct {
				ID, Name, Provider string
				Enabled            bool
				observability.Webhook
			}
			if !decode(&body) || !body.Valid() || strings.TrimSpace(body.Name) == "" || !slices.Contains([]string{"feishu", "wecom", "dingtalk"}, body.Provider) {
				return errBadRequest
			}
			if body.ID == "" {
				body.ID = rand.Text()
			}
			if !alertID.MatchString(body.ID) || strings.Contains(body.Name, body.URL) || body.Secret != "" && strings.Contains(body.Name, body.Secret) {
				return errBadRequest
			}
			if _, ok := v.Channels[body.ID]; ok {
				return errBadRequest
			}
			raw, _ := json.Marshal(body.Webhook)
			cred, err := s.storeObsSecret(ctx, "", string(raw))
			if err != nil {
				return err
			}
			typ = store.FactAlertChannelSaved
			payload = store.AlertChannel{Proj: proj, ID: body.ID, Name: body.Name, Provider: body.Provider, Enabled: body.Enabled, CredentialID: cred, CredentialMask: "****"}
		}
	default:
		id := r.PathValue("ruleId")
		old, exists := v.Rules[id]
		if id != "" && !exists {
			return errNotFound
		}
		if r.Method == "DELETE" {
			typ, payload = store.FactAlertRuleDeleted, old
			break
		}
		var rule store.AlertRule
		if !decode(&rule) {
			return errBadRequest
		}
		rule.Proj = proj
		if id != "" {
			rule.ID = id
			if old.Env != rule.Env {
				return errBadRequest
			}
		} else {
			if rule.ID == "" {
				rule.ID = rand.Text()
			}
			if _, ok := v.Rules[rule.ID]; ok {
				return errBadRequest
			}
		}
		if !observability.ValidRule(rule) || !validChannels(v, rule.ChannelIDs) {
			return errBadRequest
		}
		typ, payload = store.FactAlertRuleSaved, rule
	}
	if _, err = s.Log.Append(ctx, store.ObservabilityLog, typ, c.Role.String(), payload, cond); err != nil {
		return err
	}
	s.publish(store.ObservabilityLog, typ, nil)
	writeJSON(w, 200, payload)
	return nil
}

func validChannels(v *store.AlertView, ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		if _, ok := v.Channels[id]; !ok || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func listAlerts(w http.ResponseWriter, r *http.Request, v *store.AlertView) error {
	q := r.URL.Query()
	env := q.Get("env")
	switch {
	case strings.HasSuffix(r.Pattern, "/alert-channels"):
		rows := []store.AlertChannel{}
		for _, id := range slices.Sorted(maps.Keys(v.Channels)) {
			rows = append(rows, v.Channels[id])
		}
		writeJSON(w, 200, map[string]any{"channels": rows})
	case strings.HasSuffix(r.Pattern, "/alert-rules"):
		rows := []store.AlertRule{}
		for _, id := range slices.Sorted(maps.Keys(v.Rules)) {
			rule := v.Rules[id]
			if env == "" || rule.Env == env {
				rows = append(rows, rule)
			}
		}
		writeJSON(w, 200, map[string]any{"rules": rows})
	default:
		limit := 50
		if raw := q.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return errBadRequest
			}
			limit = min(n, 200)
		}
		rows := []store.AlertEvent{}
		switch q.Get("state") {
		case "firing":
			for _, id := range slices.Sorted(maps.Keys(v.Active)) {
				e := v.Active[id]
				if env == "" || e.Env == env {
					rows = append(rows, e)
				}
			}
		case "", "all":
			for i := len(v.History) - 1; i >= 0; i-- {
				e := v.History[i]
				if env == "" || e.Env == env {
					rows = append(rows, e)
				}
			}
		default:
			return errBadRequest
		}
		writeJSON(w, 200, map[string]any{"alerts": rows[:min(len(rows), limit)]})
	}
	return nil
}

func (s *Server) deliverAlert(ctx context.Context, ch store.AlertChannel, e store.AlertEvent, actor string) (store.AlertEvent, error) {
	var hook observability.Webhook
	raw, tokenErr := s.obsToken(ctx, domain.ObsEndpoint{CredentialID: ch.CredentialID})
	title := map[string]string{"firing": "告警", "resolved": "恢复", "test": "测试"}[e.State] + " " + e.Severity
	content := fmt.Sprintf("%s / %s · %s", e.Proj, e.Env, e.Name)
	if e.Value != nil {
		content += fmt.Sprintf("\n当前值 %g", *e.Value)
	}
	ok := tokenErr == nil && json.Unmarshal([]byte(raw), &hook) == nil && hook.Send(ctx, ch.Provider, title, content)
	e.ChannelID = ch.ID
	e.At = time.Now().UTC().Format(time.RFC3339Nano)
	e.Delivered = &ok
	e.Type = store.FactAlertDeliveryRecorded
	_, err := s.Log.Append(ctx, store.ObservabilityLog, e.Type, actor, e)
	if err == nil {
		s.publish(store.ObservabilityLog, e.Type, nil)
	}
	return e, err
}

func (s *Server) RunObservabilityAlerts(ctx context.Context) {
	if os.Getenv("I3_ALERT_ENGINE_ENABLED") == "0" {
		return
	}
	d, err := time.ParseDuration(os.Getenv("I3_ALERT_EVAL_INTERVAL"))
	if err != nil || d <= 0 {
		d = 30 * time.Second
	}
	ticker := time.NewTicker(d)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.evalAlerts(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Warn("告警评估未完成，将在下一周期重新读取账本")
			}
		}
	}
}

func (s *Server) evalAlerts(ctx context.Context, now time.Time) error {
	s.alertEngineMu.Lock()
	defer s.alertEngineMu.Unlock()
	facts, err := s.Log.Load(ctx, store.ObservabilityLog)
	if err != nil {
		return err
	}
	seq := len(facts)
	next := map[int]observability.Timer{}
	views := store.ProjectAlerts(facts)
	profiles := store.ProjectObservability(facts)
	for _, proj := range slices.Sorted(maps.Keys(views)) {
		v := views[proj]
		health := map[string]observability.ProjectObservabilityHealth{}
		for _, id := range slices.Sorted(maps.Keys(v.Rules)) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rule := v.Rules[id]
			if !rule.Enabled {
				continue
			}
			rev := v.Revision[id]
			timer := s.alertTimers[rev]
			event, active := v.Active[id]
			if active {
				timer.LastNotifiedAt, _ = time.Parse(time.RFC3339Nano, event.At)
			}
			p := normalizedProfile(profiles[proj][rule.Env], proj, rule.Env)
			var val *float64
			// health_layer 采用 0 正常、1 警告、2 严重；未知不参与数值比较。
			if rule.Source == "health_layer" {
				h, ok := health[rule.Env]
				if !ok {
					h = s.aggregateHealth(ctx, p, v)
					health[rule.Env] = h
				}
				for _, l := range h.Layers {
					if l.Layer == rule.Expr && l.Known {
						n := map[string]float64{"ok": 0, "warn": 1, "critical": 2}[l.Status]
						val = &n
					}
				}
			} else {
				for _, row := range s.obsClient(ctx, p.Prometheus).Query(ctx, rule.Expr) {
					val = &row.Value
					if observability.Matches(rule, row.Value) {
						break
					}
				}
			}
			state, notify := timer.Step(now, rule, active, val)
			next[rev] = timer
			if !notify {
				continue
			}
			typ := store.FactAlertEventTriggered
			if state == "resolved" {
				typ = store.FactAlertEventResolved
			}
			e := store.AlertEvent{Proj: proj, Env: rule.Env, RuleID: id, Name: rule.Name, Severity: rule.Severity, State: state, At: now.UTC().Format(time.RFC3339Nano), Value: val, Type: typ}
			// 先赢得序号 CAS 再推送，防止并发巡检、规则变更造成重复或过期通知。
			if _, err = s.Log.Append(ctx, store.ObservabilityLog, typ, "alert-engine", e, store.AppendCondition{AfterSeq: seq}); err != nil {
				return err
			}
			seq++
			s.publish(store.ObservabilityLog, typ, nil)
			timer.LastNotifiedAt = now
			next[rev] = timer
			for _, cid := range rule.ChannelIDs {
				ch := v.Channels[cid]
				if !ch.Enabled {
					continue
				}
				if _, err = s.deliverAlert(ctx, ch, e, "alert-engine"); err != nil {
					return err
				}
				seq++
			}
		}
	}
	s.alertTimers = next
	return nil
}
