package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestBackendRejectsMissingGrantBeforeAnyRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(200)
	}))
	defer server.Close()
	s := sampleScope()
	proxy := httptest.NewServer(newPilotProxy(server.URL, t.TempDir(), s, "fixture-ingress"))
	defer proxy.Close()
	client := newBackend(proxy.URL, s)
	if _, err := client.call(context.Background(), "GET", "/api/dispatches/"+canonicalSession(s).Dispatch+"/decisions", nil, nil); err == nil {
		t.Fatal("an unbound callback must be rejected")
	}
	if calls.Load() != 0 {
		t.Fatal("request reached BFF without a grant")
	}
}

func TestOutboundProjectionUsesOnlyWhitelistedFields(t *testing.T) {
	if renderEvent(sessionEvent{Type: "progress", Data: map[string]string{"text": "private"}}) != "" {
		t.Fatal("progress was delivered")
	}
	if renderEvent(sessionEvent{Type: "text", Data: map[string]string{"speaker": "human", "text": "private"}}) != "" {
		t.Fatal("input was echoed")
	}
	message := renderEvent(sessionEvent{Type: "tool", Data: map[string]string{"name": "fixture", "state": "completed", "raw": "private"}})
	if message != "工具 fixture · completed" {
		t.Fatal("translation must omit raw fields")
	}
}
