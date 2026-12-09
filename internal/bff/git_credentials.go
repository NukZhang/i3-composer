package bff

import (
	"context"
	"crypto/rand"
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

func (s *Server) gitCredentialStore() (*gitcred.Store, error) {
	key, err := gitcred.KeyFromEnv()
	if err != nil {
		return nil, err
	}
	return gitcred.New(s.Log.Client(), s.Log.StateStore(), key), nil
}

// replayGitCredentials 把元数据事实还原成「id → 最新状态」。
type gitCredentialRecord struct {
	gitcred.Meta
	Revision string `json:"revision,omitempty"`
}

func replayGitCredentials(facts []store.Fact) map[string]gitCredentialRecord {
	out := map[string]gitCredentialRecord{}
	for _, f := range facts {
		switch f.Type {
		case store.FactGitCredentialAdded, store.FactGitCredentialRotated, store.FactGitCredentialRevoked:
			var m gitCredentialRecord
			if err := json.Unmarshal(f.Payload, &m); err != nil || m.ID == "" {
				continue
			}
			// 旧版可能已把迟到的轮换写在吊销之后，重放也必须保持终态。
			if prior := out[m.ID]; prior.Provider == gitcred.GiteeProvider && prior.Revoked {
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
	if err := c.requireSigned(); err != nil {
		return err
	}
	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return err
	}
	list := make([]gitcred.Meta, 0)
	for _, m := range replayGitCredentials(facts) {
		list = append(list, m.Meta)
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": list})
	return nil
}

func (s *Server) saveGitCredential(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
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
		// 已绑定的 ID 仍会被旧项目引用，跨提供方轮换可能把新令牌交给旧平台。
		if (old.Provider == gitcred.GiteeProvider || provider == gitcred.GiteeProvider) && old.Provider != provider {
			return fmt.Errorf("%w：Gitee 凭据不能跨提供方轮换，请新增凭据", errBadRequest)
		}
		typ = store.FactGitCredentialRotated
		status = http.StatusOK
	} else {
		id = newID("gc")
	}
	meta := gitCredentialRecord{Meta: gitcred.Meta{ID: id, Provider: provider, BaseURL: baseURL, Mask: gitcred.Mask(token),
		By: c.Role.String(), At: time.Now().UTC().Format(time.RFC3339)}}
	var condition []store.AppendCondition
	if provider == gitcred.GiteeProvider {
		meta.Revision = rand.Text()
		err = cs.StageGitee(r.Context(), id, token, meta.Revision)
		if typ == store.FactGitCredentialRotated {
			// 轮换只对校验过的账本生效。并发吊销落账后，迟到的轮换不能生效。
			condition = append(condition, store.AppendCondition{AfterSeq: len(facts)})
		}
	} else {
		err = cs.Save(r.Context(), id, provider, baseURL, token)
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil
	}
	if _, err := s.Log.Append(r.Context(), integrationsLog, typ, c.Role.String(), meta, condition...); err != nil {
		return err
	}
	writeJSON(w, status, meta.Meta)
	return nil
}

func (s *Server) revokeGitCredential(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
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
		writeJSON(w, http.StatusOK, meta.Meta)
		return nil
	}
	meta.Revoked = true
	meta.By = c.Role.String()
	meta.At = time.Now().UTC().Format(time.RFC3339)
	if _, err := s.Log.Append(r.Context(), integrationsLog, store.FactGitCredentialRevoked, c.Role.String(), meta); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, meta.Meta)
	return nil
}

func (s *Server) testGitCredential(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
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
	sec, err := cs.LoadRevision(r.Context(), id, meta.Revision)
	if errors.Is(err, gitcred.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "凭据密文不存在，请重新配置"})
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.verifyGitCredentialRead(r.Context(), meta, sec.Provider, sec.Revision); err != nil {
		if errors.Is(err, errBadRequest) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return nil
		}
		return err
	}
	if err := gitcred.TestConnection(r.Context(), gitCredHTTPClient, sec.Provider, sec.BaseURL, sec.Token); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) verifyGitCredentialRead(ctx context.Context, meta gitCredentialRecord, provider, revision string) error {
	if meta.Provider != gitcred.GiteeProvider && provider != gitcred.GiteeProvider {
		return nil
	}
	if provider != meta.Provider {
		return fmt.Errorf("%w：凭据提供方与密文记录不一致", errBadRequest)
	}
	// 读取密文期间也可能发生吊销。旧凭据两侧都没有修订标识，兼容首次轮换前的读取。
	facts, err := s.Log.Load(ctx, integrationsLog)
	if err != nil {
		return err
	}
	current := replayGitCredentials(facts)[meta.ID]
	if current.Revoked {
		return fmt.Errorf("%w：凭据已吊销", errBadRequest)
	}
	if current.Provider != provider || current.Revision != revision {
		return fmt.Errorf("%w：凭据修订未获账本确认，请重试轮换", errBadRequest)
	}
	return nil
}
