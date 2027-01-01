package gitcred

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

type fakeState struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (f *fakeState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/v1.0/state/statestore/")
	switch r.Method {
	case http.MethodGet:
		if b, ok := f.data[key]; ok {
			w.Header().Set("ETag", `"1"`)
			_, _ = w.Write(b)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		var items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&items)
		for _, it := range items {
			f.data[it.Key] = it.Value
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func testStore(t *testing.T) (*Store, *fakeState) {
	t.Helper()
	fs := &fakeState{data: map[string][]byte{}}
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return New(dapr.New(srv.URL), "statestore", key), fs
}

func TestKeyFromEnvAcceptsBase64HexAndRaw(t *testing.T) {
	raw := strings.Repeat("k", 32)
	for name, value := range map[string]string{
		"raw":    raw,
		"hex":    hex.EncodeToString([]byte(raw)),
		"base64": base64.StdEncoding.EncodeToString([]byte(raw)),
	} {
		t.Setenv("I3_SECRET_KEY", value)
		key, err := KeyFromEnv()
		if err != nil || len(key) != 32 {
			t.Fatalf("%s: %v len=%d", name, err, len(key))
		}
	}
	t.Setenv("I3_SECRET_KEY", "")
	if _, err := KeyFromEnv(); err != ErrNoKey {
		t.Fatalf("missing key should be ErrNoKey, got %v", err)
	}
	t.Setenv("I3_SECRET_KEY", "too-short")
	if _, err := KeyFromEnv(); err == nil {
		t.Fatal("short key must be rejected")
	}
}

func TestSaveEncryptsAndLoadDecrypts(t *testing.T) {
	store, fs := testStore(t)
	ctx := context.Background()
	if err := store.Save(ctx, "gc1", "github", "https://api.github.com", "ghp_secret_token_123456"); err != nil {
		t.Fatal(err)
	}
	// 状态存储里不该出现明文。
	for _, raw := range fs.data {
		if strings.Contains(string(raw), "ghp_secret_token_123456") {
			t.Fatalf("plaintext token leaked into state store: %s", raw)
		}
	}
	sec, err := store.Load(ctx, "gc1")
	if err != nil {
		t.Fatal(err)
	}
	if sec.Provider != "github" || sec.Token != "ghp_secret_token_123456" {
		t.Fatalf("loaded = %+v", sec)
	}
	// 轮换：同 id 覆盖，读到的是新 token（要带 etag 做 CAS，不能退化成首写冲突）。
	if err := store.Save(ctx, "gc1", "github", "https://api.github.com", "ghp_rotated_000000"); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	sec, err = store.Load(ctx, "gc1")
	if err != nil || sec.Token != "ghp_rotated_000000" {
		t.Fatalf("rotated load = %+v %v", sec, err)
	}
	if _, err := store.Load(ctx, "missing"); err != ErrNotFound {
		t.Fatalf("missing credential should be ErrNotFound, got %v", err)
	}
}

func TestAPIBaseAndMask(t *testing.T) {
	if base, err := APIBase("github", ""); err != nil || base != "https://api.github.com" {
		t.Fatalf("github default = %q %v", base, err)
	}
	if base, err := APIBase("gitlab", "https://gitlab.example.com/"); err != nil || base != "https://gitlab.example.com/api/v4" {
		t.Fatalf("gitlab base = %q %v", base, err)
	}
	if _, err := APIBase("gitlab", ""); err == nil {
		t.Fatal("gitlab without baseURL must fail")
	}
	if _, err := NormalizeProvider("svn"); err == nil {
		t.Fatal("unsupported provider must fail")
	}
	if got := Mask("ghp_abcdefghijklmnop"); got != "ghp_****mnop" {
		t.Fatalf("mask = %q", got)
	}
	if got := Mask("short"); got != "****" {
		t.Fatalf("short mask = %q", got)
	}
}

func TestTestConnection(t *testing.T) {
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	status = http.StatusOK
	if err := TestConnection(context.Background(), srv.Client(), "github", srv.URL, "t"); err != nil {
		t.Fatalf("ok test: %v", err)
	}
	status = http.StatusUnauthorized
	if err := TestConnection(context.Background(), srv.Client(), "github", srv.URL, "t"); err == nil || !strings.Contains(err.Error(), "无权限") {
		t.Fatalf("401 should report permission error, got %v", err)
	}
	status = http.StatusNotFound
	if err := TestConnection(context.Background(), srv.Client(), "github", srv.URL, "t"); err == nil {
		t.Fatal("404 should fail")
	}
}

func TestWebhookSecret(t *testing.T) {
	if _, err := NormalizeProvider(ProviderWebhookSecret); err == nil {
		t.Fatal("不能用于 Git 访问")
	}
	s, f := testStore(t)
	const token = "webhook-test-plaintext"
	if err := s.Save(t.Context(), "wh_test", ProviderWebhookSecret, "", token); err != nil {
		t.Fatal(err)
	}
	rec, err := s.Load(t.Context(), "wh_test")
	if err != nil || rec.Token != token || rec.Provider != ProviderWebhookSecret || strings.Contains(string(f.data["gitcred-wh_test"]), token) {
		t.Fatal("密文往返失败", err)
	}
}
