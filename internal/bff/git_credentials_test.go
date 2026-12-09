package bff

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func setSecretKey(t *testing.T) {
	t.Helper()
	t.Setenv("I3_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
}

type credentialResponse struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	BaseURL  string `json:"baseUrl"`
	Mask     string `json:"mask"`
	Revoked  bool   `json:"revoked"`
	Error    string `json:"error"`
	OK       bool   `json:"ok"`
}

func TestGitCredentialLifecycle(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()

	// 未签发会话不能管理凭据。
	if rec := archiveRequest(t, handler, "", http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"github","token":"ghp_secret"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("匿名新增凭据 = %d", rec.Code)
	}

	// 缺 provider / token 被拒。
	if rec := archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"svn","token":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad provider = %d", rec.Code)
	}
	if rec := archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"github","token":"  "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty token = %d", rec.Code)
	}

	const token = "ghp_secret_token_123456"
	rec := archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"github","token":"`+token+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), token) {
		t.Fatalf("response must not echo the token: %s", rec.Body.String())
	}
	var created credentialResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID == "" || created.Mask != "ghp_****3456" || created.Provider != "github" {
		t.Fatalf("created = %+v", created)
	}

	// 列表只回元数据，不回 token；PA 可读（建项目时选凭据），BA 不可读。
	rec = archiveRequest(t, handler, RolePA, http.MethodGet, "/api/integrations/git-credentials", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := archiveRequest(t, handler, "", http.MethodGet, "/api/integrations/git-credentials", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("匿名读取凭据 = %d", rec.Code)
	}

	// 账本事实里不含明文。
	facts, err := h.st.Load(t.Context(), integrationsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if strings.Contains(string(f.Payload), token) {
			t.Fatalf("token leaked into ledger fact: %s", f.Payload)
		}
	}

	// 轮换：同一 id 再写一次。
	rec = archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"id":"`+created.ID+`","provider":"github","token":"ghp_rotated_token_9999"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate = %d %s", rec.Code, rec.Body.String())
	}

	// 吊销后不能再轮换，测试返回失败。
	rec = archiveRequest(t, handler, RoleSA, http.MethodDelete, "/api/integrations/git-credentials/"+created.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", rec.Code, rec.Body.String())
	}
	var revoked credentialResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &revoked)
	if !revoked.Revoked {
		t.Fatalf("revoked = %+v", revoked)
	}
	rec = archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials/"+created.ID+"/test", "")
	var tested credentialResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &tested)
	if rec.Code != http.StatusOK || tested.OK || !strings.Contains(tested.Error, "吊销") {
		t.Fatalf("test after revoke = %d %s", rec.Code, rec.Body.String())
	}

	// 审计事实齐全：added / rotated / revoked。
	types := map[string]int{}
	facts, _ = h.st.Load(t.Context(), integrationsLog)
	for _, f := range facts {
		types[f.Type]++
	}
	if types[store.FactGitCredentialAdded] != 1 || types[store.FactGitCredentialRotated] != 1 || types[store.FactGitCredentialRevoked] != 1 {
		t.Fatalf("credential fact types = %+v", types)
	}
}

func TestGitCredentialWithoutKeyRefusesToSave(t *testing.T) {
	h := newHarness(t)
	t.Setenv("I3_SECRET_KEY", "")
	handler := NewServer(h.st, dapr.New(h.ds.URL), NewSessions([]byte("test-key")), "dapr").Handler()
	rec := archiveRequest(t, handler, RoleSA, http.MethodPost, "/api/integrations/git-credentials",
		`{"provider":"github","token":"ghp_secret"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing key = %d %s", rec.Code, rec.Body.String())
	}
	facts, _ := h.st.Load(t.Context(), integrationsLog)
	if len(facts) != 0 {
		t.Fatalf("nothing should be recorded without a key: %+v", facts)
	}
}

func TestGitCredentialTestConnection(t *testing.T) {
	for _, tc := range []struct{ provider, path, header, token string }{
		{"github", "/user", "Authorization", "Bearer rotated"},
		{"gitlab", "/api/v4/user", "Private-Token", "rotated"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			h := newHarness(t)
			setSecretKey(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(tc.header) != tc.token || r.URL.Path != tc.path {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			old := gitCredHTTPClient
			gitCredHTTPClient = srv.Client()
			defer func() { gitCredHTTPClient = old }()

			handler := h.bff.Handler()
			const route = "/api/integrations/git-credentials"
			input := `"provider":"` + tc.provider + `","baseUrl":"` + srv.URL + `"`
			rec := archiveRequest(t, handler, RoleSA, http.MethodPost, route, `{`+input+`,"token":"initial"}`)
			var created credentialResponse
			if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &created) != nil || created.ID == "" {
				t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
			}
			rec = archiveRequest(t, handler, RoleSA, http.MethodPost, route, `{"id":"`+created.ID+`",`+input+`,"token":"rotated"}`)
			if rec.Code != 200 {
				t.Fatalf("rotate = %d %s", rec.Code, rec.Body.String())
			}
			rec = archiveRequest(t, handler, RoleSA, http.MethodPost, route+"/"+created.ID+"/test", "")
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
				t.Fatalf("connection should succeed: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}
