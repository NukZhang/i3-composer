package bff

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/store"
)

// Git 访问凭据（#230）：给「新建项目绑定仓库、边改边提交」提供可配置、
// 可轮换、可吊销的 token，并把密文加密存进状态存储，账本只留元数据。

const integrationsLog = "integrations"

// gitCredHTTPClient 可在测试里替换，用来打 httptest 假服务。
var gitCredHTTPClient = &http.Client{Timeout: 10 * time.Second}

// requireGitCredentialAdmin 判定谁能管理平台级 Git 凭据：平台配置（SA，ActConfig）。
// 新增/轮换/吊销/测试都是平台级配置动作（#235）。
func requireGitCredentialAdmin(role Role) error {
	if role.Can(ActConfig) {
		return nil
	}
	return ErrForbidden
}

// requireGitCredentialRead 允许读凭据列表的角色：平台配置（SA）与管理侧，
// 以及 PA（建项目 / 绑定仓库时要从中选一把）。只读，不含明文（#235）。
func requireGitCredentialRead(role Role) error {
	if role.Can(ActConfig) || role.Can(ActPbc) {
		return nil
	}
	return ErrForbidden
}

func (s *Server) gitCredentialStore() (*gitcred.Store, error) {
	key, err := gitcred.KeyFromEnv()
	if err != nil {
		return nil, err
	}
	return gitcred.New(s.Log.Client(), s.Log.StateStore(), key), nil
}

// replayGitCredentials 把元数据事实还原成「id → 最新状态」。
func replayGitCredentials(facts []store.Fact) map[string]gitcred.Meta {
	out := map[string]gitcred.Meta{}
	for _, f := range facts {
		switch f.Type {
		case store.FactGitCredentialAdded, store.FactGitCredentialRotated, store.FactGitCredentialRevoked:
			var m gitcred.Meta
			if err := json.Unmarshal(f.Payload, &m); err != nil || m.ID == "" {
				continue
			}
			if f.Type == store.FactGitCredentialRevoked {
				m.Revoked = true
			}
			out[m.ID] = m
		}
	}
	return out
}

func (s *Server) gitCredentials(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireGitCredentialRead(c.Role); err != nil {
		return err
	}
	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return err
	}
	list := make([]gitcred.Meta, 0)
	for _, m := range replayGitCredentials(facts) {
		list = append(list, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": list})
	return nil
}

func (s *Server) saveGitCredential(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireGitCredentialAdmin(c.Role); err != nil {
		return err
	}
	var in struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
		BaseURL  string `json:"baseUrl"`
		Token    string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	provider, err := gitcred.NormalizeProvider(in.Provider)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	token := strings.TrimSpace(in.Token)
	if token == "" || len([]rune(token)) > 512 {
		return fmt.Errorf("%w：token 必填且不超过 512 字符", errBadRequest)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if _, err := gitcred.APIBase(provider, baseURL); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	cs, err := s.gitCredentialStore()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil
	}

	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return err
	}
	existing := replayGitCredentials(facts)
	id := strings.TrimSpace(in.ID)
	typ := store.FactGitCredentialAdded
	status := http.StatusCreated
	if id != "" {
		old, ok := existing[id]
		if !ok {
			return fmt.Errorf("%w：凭据 %s 不存在", errNotFound, id)
		}
		if old.Revoked {
			return fmt.Errorf("%w：凭据 %s 已吊销，不能轮换", errBadRequest, id)
		}
		typ = store.FactGitCredentialRotated
		status = http.StatusOK
	} else {
		id = newID("gc")
	}
	if err := cs.Save(r.Context(), id, provider, baseURL, token); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil
	}
	meta := gitcred.Meta{ID: id, Provider: provider, BaseURL: baseURL, Mask: gitcred.Mask(token),
		By: c.Role.String(), At: time.Now().UTC().Format(time.RFC3339)}
	if _, err := s.Log.Append(r.Context(), integrationsLog, typ, c.Role.String(), meta); err != nil {
		return err
	}
	writeJSON(w, status, meta)
	return nil
}

func (s *Server) revokeGitCredential(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireGitCredentialAdmin(c.Role); err != nil {
		return err
	}
	id := r.PathValue("id")
	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return err
	}
	existing := replayGitCredentials(facts)
	meta, ok := existing[id]
	if !ok {
		return fmt.Errorf("%w：凭据 %s 不存在", errNotFound, id)
	}
	if meta.Revoked {
		writeJSON(w, http.StatusOK, meta)
		return nil
	}
	meta.Revoked = true
	meta.By = c.Role.String()
	meta.At = time.Now().UTC().Format(time.RFC3339)
	if _, err := s.Log.Append(r.Context(), integrationsLog, store.FactGitCredentialRevoked, c.Role.String(), meta); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, meta)
	return nil
}

func (s *Server) testGitCredential(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := requireGitCredentialAdmin(c.Role); err != nil {
		return err
	}
	id := r.PathValue("id")
	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return err
	}
	meta, ok := replayGitCredentials(facts)[id]
	if !ok {
		return fmt.Errorf("%w：凭据 %s 不存在", errNotFound, id)
	}
	if meta.Revoked {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "凭据已吊销"})
		return nil
	}
	cs, err := s.gitCredentialStore()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil
	}
	sec, err := cs.Load(r.Context(), id)
	if errors.Is(err, gitcred.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "凭据密文不存在，请重新配置"})
		return nil
	}
	if err != nil {
		return err
	}
	if err := gitcred.TestConnection(r.Context(), gitCredHTTPClient, sec.Provider, sec.BaseURL, sec.Token); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
