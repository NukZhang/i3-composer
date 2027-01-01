package bff

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) dispatchWebhookEvent(ctx context.Context, cfg store.GitWebhookConfig, ev scm.WebhookEvent) webhookDispatchResult {
	if s.webhookDispatcher != nil {
		return s.webhookDispatcher(ctx, cfg, ev)
	}
	return webhookDispatchResult{Status: "accepted"}
}

func (s *Server) gitWebhooks(ctx context.Context) (map[string]store.GitWebhookConfig, int, error) {
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return nil, 0, err
	}
	hooks, err := store.ProjectGitWebhooks(facts)
	return hooks, len(facts), err
}

type webhookResponse struct {
	store.GitWebhookConfig
	CallbackPath string `json:"callbackPath"`
	CallbackURL  string `json:"callbackUrl"`
	Secret       string `json:"secret,omitempty"`
}

func (s *Server) webhookResponse(r *http.Request, cfg store.GitWebhookConfig) webhookResponse {
	path := "/api/webhooks/git/" + cfg.Provider + "/" + cfg.ID
	base := s.appPublicURL(r.Context())
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return webhookResponse{GitWebhookConfig: cfg, CallbackPath: path, CallbackURL: base + path}
}

func (s *Server) listGitWebhooks(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	hooks, _, err := s.gitWebhooks(r.Context())
	if err != nil {
		return err
	}
	rows := make([]webhookResponse, 0, len(hooks))
	for _, cfg := range hooks {
		rows = append(rows, s.webhookResponse(r, cfg))
	}
	slices.SortFunc(rows, func(a, b webhookResponse) int { return strings.Compare(a.ID, b.ID) })
	writeJSON(w, 200, map[string]any{"webhooks": rows})
	return nil
}

func webhookRepo(raw string) string {
	return strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(raw), "/")), ".git")
}

func (s *Server) saveGitWebhook(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	var in struct {
		ID, Provider, ProjectID, UnitID, Repo, Secret string
		AutoCreateItems                               *bool
		Events                                        []string
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil || json.Unmarshal(body, &in) != nil {
		return errBadRequest
	}
	ctx := r.Context()
	var cfg store.GitWebhookConfig
	var conditions []store.AppendCondition
	var previous string
	status := http.StatusCreated
	if in.ID != "" {
		// 带 id 的 POST 只轮换密钥，不允许顺带替换仓库或平台。
		hooks, seq, err := s.gitWebhooks(ctx)
		if err != nil {
			return err
		}
		old, ok := hooks[in.ID]
		if !ok || old.Revoked {
			return errNotFound
		}
		if in.AutoCreateItems != nil && *in.AutoCreateItems != old.AutoCreateItems || in.Provider != "" && in.Provider != old.Provider ||
			in.Repo != "" && webhookRepo(in.Repo) != old.Repo ||
			in.ProjectID != "" && in.ProjectID != old.ProjectID ||
			in.UnitID != "" && in.UnitID != old.UnitID ||
			in.Events != nil && !slices.Equal(in.Events, old.Events) {
			return errBadRequest
		}
		cfg = old
		previous = cfg.SecretID
		cfg.SecretID = "wh_" + rand.Text()
		conditions = []store.AppendCondition{{AfterSeq: seq}}
		status = http.StatusOK
	} else {
		provider, err := gitcred.NormalizeProvider(in.Provider)
		if err != nil {
			return errBadRequest
		}
		repo := webhookRepo(in.Repo)
		if in.Repo != "" && (!strings.Contains(repo, "/") || strings.ContainsAny(repo, " \r\n\t:?#") || strings.Contains(repo, "//")) {
			return errBadRequest
		}
		all := []string{scm.WebhookKindPush, scm.WebhookKindReview, scm.WebhookKindIssue}
		if len(in.Events) == 0 {
			in.Events = all
		}
		for _, kind := range in.Events {
			if !slices.Contains(all, kind) {
				return errBadRequest
			}
		}
		id := "wh_" + rand.Text()
		cfg = store.GitWebhookConfig{ID: id, SecretID: id, Provider: provider, ProjectID: in.ProjectID, UnitID: in.UnitID, Repo: repo, Events: in.Events, AutoCreateItems: in.AutoCreateItems != nil && *in.AutoCreateItems}
	}
	secret := in.Secret
	if secret == "" {
		var b [32]byte
		rand.Read(b[:])
		secret = hex.EncodeToString(b[:])
	}
	if strings.TrimSpace(secret) != secret || strings.ContainsAny(secret, "\r\n") || len(secret) > 512 {
		return errBadRequest
	}
	// 防止把同一明文误填到会落账的绑定字段。
	for _, field := range []string{cfg.ProjectID, cfg.UnitID, cfg.Repo} {
		if strings.Contains(field, secret) {
			return errBadRequest
		}
	}
	cfg.SecretMask = gitcred.Mask(secret)
	cfg.At = time.Now().UTC().Format(time.RFC3339)
	cfg.By = c.Role.String()
	cs, err := s.gitCredentialStore()
	if err != nil || cs.Save(ctx, cfg.SecretID, gitcred.ProviderWebhookSecret, "", secret) != nil {
		http.Error(w, "密钥保存失败", 503)
		return nil
	}
	if _, err = s.Log.Append(ctx, integrationsLog, store.FactWebhookConfigured, cfg.By, cfg, conditions...); err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			s.removeWebhookSecret(ctx, cfg.SecretID)
		}
		return err
	}
	if previous != "" {
		s.removeWebhookSecret(ctx, previous)
	}
	out := s.webhookResponse(r, cfg)
	out.Secret = secret
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, out)
	return nil
}

// 先落账使旧引用失效，清理密文失败也不能撤销已生效的吊销。
func (s *Server) removeWebhookSecret(ctx context.Context, id string) {
	if err := s.Dapr.DeleteState(ctx, s.Log.StateStore(), "gitcred-"+id); err != nil {
		slog.Warn("Webhook 旧密文清理失败", "id", id)
	}
}

func (s *Server) revokeGitWebhook(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	ctx := r.Context()
	hooks, seq, err := s.gitWebhooks(ctx)
	if err != nil {
		return err
	}
	cfg, ok := hooks[r.PathValue("id")]
	if !ok || cfg.Revoked {
		return errNotFound
	}
	if _, err = s.Log.Append(ctx, integrationsLog, store.FactWebhookRevoked, c.Role.String(), map[string]string{"id": cfg.ID}, store.AppendCondition{AfterSeq: seq}); err != nil {
		return err
	}
	s.removeWebhookSecret(ctx, cfg.SecretID)
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleGitWebhook(w http.ResponseWriter, r *http.Request) {
	// 在读请求体和访问状态存储之前限制并发，防止慢请求耗尽内存。
	async := false
	select {
	case s.webhookSlots <- struct{}{}:
		defer func() {
			if !async {
				<-s.webhookSlots
			}
		}()
	default:
		http.Error(w, "busy", 429)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			http.Error(w, "too large", 413)
		} else {
			http.Error(w, "bad request", 400)
		}
		return
	}
	ctx := r.Context()
	unavailable := func() { http.Error(w, "webhook unavailable", 503) }
	hooks, _, err := s.gitWebhooks(ctx)
	if err != nil {
		unavailable()
		return
	}
	cfg, ok := hooks[r.PathValue("hookId")]
	if !ok || cfg.Revoked || cfg.Provider != r.PathValue("provider") {
		http.NotFound(w, r)
		return
	}
	if s.isUnitOrProjectDeleting(ctx, cfg.UnitID, cfg.ProjectID) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "目标项目或交付单元正在彻底删除中，忽略本次 Webhook 回调"})
		return
	}
	cs, err := s.gitCredentialStore()
	if err != nil {
		unavailable()
		return
	}
	sec, err := cs.Load(ctx, cfg.SecretID)
	if err != nil || sec.Provider != gitcred.ProviderWebhookSecret {
		unavailable()
		return
	}
	if scm.VerifyWebhookSignature(cfg.Provider, r.Header, raw, sec.Token, time.Now()) != nil {
		slog.Warn("Webhook 验签失败", "provider", cfg.Provider, "hookId", cfg.ID)
		http.Error(w, "unauthorized", 401)
		return
	}
	ev, err := scm.ParseWebhookEvent(cfg.Provider, r.Header, raw)
	if err != nil {
		http.Error(w, "invalid event", 400)
		return
	}
	if ev.Kind != scm.WebhookKindIgnored && cfg.Repo != "" && !strings.EqualFold(ev.Repo, cfg.Repo) {
		http.Error(w, "forbidden", 403)
		return
	}
	if ev.Kind == scm.WebhookKindIgnored || !slices.Contains(cfg.Events, ev.Kind) {
		writeJSON(w, 200, map[string]any{"ok": true, "ignored": true, "reason": "unsupported event"})
		return
	}
	sha := ev.HeadSHA
	if sha == "" {
		sha = ev.HeadCommitSHA
	}
	audit := store.GitWebhookDelivery{
		DeliveryID: ev.DeliveryID, Kind: ev.Kind, Repo: ev.Repo, Branch: ev.Branch, SHA: sha,
		ReviewNumber: ev.ReviewNumber, IssueNumber: ev.IssueNumber, Actor: ev.Actor, Status: "accepted",
	}
	// 部分平台会在载荷内回传密码，禁止将其借摘要字段带入账本。
	for _, v := range []string{audit.DeliveryID, audit.Repo, audit.Branch, audit.SHA, audit.ReviewNumber, audit.IssueNumber, audit.Actor} {
		if len(v) > 1024 || strings.Contains(v, sec.Token) {
			http.Error(w, "invalid summary", 400)
			return
		}
	}
	key := "git-webhook-dedup:" + cfg.ID + ":" + ev.DeliveryID
	err = s.Dapr.CreateState(ctx, s.Log.StateStore(), key, true)
	if errors.Is(err, dapr.ErrConflict) {
		writeJSON(w, 200, map[string]bool{"ok": true, "duplicate": true})
		return
	}
	if err != nil {
		unavailable()
		return
	}
	if _, err = s.Log.AppendOp(ctx, "webhooks:"+cfg.ID, ev.DeliveryID, store.FactWebhookReceived, "webhook", audit); err != nil {
		// 落账失败允许重试，AppendOp 以投递号兼容写入结果不确定的情况。
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if s.Dapr.DeleteState(cleanup, s.Log.StateStore(), key) != nil {
			slog.Warn("Webhook 去重键回收失败", "hookId", cfg.ID)
		}
		unavailable()
		return
	}
	result := s.dispatchWebhookEvent(ctx, cfg, ev)
	if result.run != nil {
		async = true
		go func() { defer func() { <-s.webhookSlots }(); result.run() }()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": result.Status})
}
