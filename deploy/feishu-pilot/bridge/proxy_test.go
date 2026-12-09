package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPilotProxyAuthorizesOnlyReviewedLeaseAndSession(t *testing.T) {
	s, dir := sampleScope(), t.TempDir()
	now := time.Now()
	approved := grant{Scope: s, Issued: now.Add(-time.Second), Expires: now.Add(time.Minute), Cookie: "UEE." + strings.Repeat("a", 64)}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cookie, err := r.Cookie("i3_sess")
		if err != nil || cookie.Value != approved.Cookie || r.Header.Get("X-I3-Session-Role") != "PA" ||
			r.Header.Get("X-I3-Session-Principal") != s.Principal || r.Header.Get("X-I3-Session-Key") != strings.Repeat("x", 32) {
			t.Error("BFF identity was not fixed by the pilot proxy")
		}
		w.Header().Set("Set-Cookie", "sample=private")
		_, _ = w.Write([]byte(`{"decisions":[]}`))
	}))
	defer upstream.Close()
	proxy := httptest.NewServer(newPilotProxy(upstream.URL, dir, s, strings.Repeat("x", 32)))
	defer proxy.Close()
	client := newBackend(proxy.URL, s)
	path := "/api/dispatches/" + canonicalSession(s).Dispatch + "/decisions"
	write := func(g grant) {
		t.Helper()
		raw, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "grant.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus := func(target string, want int) {
		t.Helper()
		status, _ := client.call(context.Background(), "GET", target, nil, nil)
		if status != want {
			t.Fatalf("status = %d, want %d", status, want)
		}
	}
	write(approved)
	assertStatus(path, 200)
	proof, err := http.NewRequest(http.MethodGet, proxy.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	proof.Header.Set(scopeHeader, s.digest())
	result, err := http.DefaultClient.Do(proof)
	if err != nil {
		t.Fatal(err)
	}
	result.Body.Close()
	if result.StatusCode != http.StatusOK || len(result.Cookies()) != 0 {
		t.Fatal("upstream identity headers must remain within the proxy")
	}
	assertStatus("/api/dispatches/super-other/decisions", 403)
	assertStatus("/api/state", 403)
	wrong := approved
	wrong.Cookie = "QkE." + strings.Repeat("a", 64)
	write(wrong)
	assertStatus(path, 403)
	wrong = approved
	wrong.Scope.Principal = "other-approved-fixture"
	write(wrong)
	assertStatus(path, 403)
	expired := approved
	expired.Issued, expired.Expires = now.Add(-2*time.Minute), now.Add(-time.Second)
	write(expired)
	assertStatus(path, 403)
	if err := os.Remove(filepath.Join(dir, "grant.json")); err != nil {
		t.Fatal(err)
	}
	assertStatus(path, 403)
	if calls.Load() != 2 {
		t.Fatalf("upstream calls = %d, want 2", calls.Load())
	}
}

func TestPreflightChecksNativeProjectWithoutDisclosingGoals(t *testing.T) {
	s, dir := sampleScope(), t.TempDir()
	approved := grant{Scope: s, Issued: time.Now().Add(-time.Second), Expires: time.Now().Add(time.Minute), Cookie: "UEE." + strings.Repeat("a", 64)}
	raw, err := json.Marshal(approved)
	if err != nil || os.WriteFile(filepath.Join(dir, "grant.json"), raw, 0600) != nil {
		t.Fatal("test grant unavailable")
	}
	for _, test := range []struct {
		name, ingress, body string
		upstream, expected  int
	}{
		{"empty project", "approved", `{"goals":[],"units":[{"name":"private fixture"}]}`, 200, 204},
		{"missing projection", "approved", `{"goals":null}`, 200, 502},
		{"credentials refused", "wrong", `{"message":"private fixture"}`, 403, 403},
		{"project unavailable", "approved", `{"message":"private fixture"}`, 503, 502},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				cookie, err := r.Cookie("i3_sess")
				if r.Method != "GET" || r.RequestURI != "/api/projects/"+s.Project+"/goals" || err != nil ||
					cookie.Value != approved.Cookie || r.Header.Get("X-I3-Session-Principal") != s.Principal ||
					r.Header.Get("X-I3-Session-Role") != s.Role || r.Header.Get("X-I3-Session-Key") != test.ingress {
					t.Error("preflight did not use the authorized project's native GET")
				}
				w.WriteHeader(test.upstream)
				_, _ = w.Write([]byte(test.body))
			}))
			defer upstream.Close()
			proxy := newPilotProxy(upstream.URL, dir, s, test.ingress)
			req := httptest.NewRequest("GET", "/preflight", nil)
			req.Header.Set(scopeHeader, s.digest())
			result := httptest.NewRecorder()
			proxy.ServeHTTP(result, req)
			if result.Code != test.expected || result.Body.Len() != 0 {
				t.Fatalf("preflight status=%d body length=%d", result.Code, result.Body.Len())
			}
		})
	}
}
