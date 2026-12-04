package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestRejectedUploadsLeaveOnlyScopedSecurityEvidence(t *testing.T) {
	s, repo, handler, _ := prototypeReviewFixture(t)
	backlogFact(t, s.Log, projectsLog, store.FactProjectCreated, map[string]string{"id": "p1", "name": "安全事件验收"})
	unitBefore := mustFacts(t, s, "fee")
	registryBefore := mustFacts(t, s, unitsLog)
	events := make(chan string, 8)
	s.mu.Lock()
	s.subs[events] = struct{}{}
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.subs, events)
		s.mu.Unlock()
	})
	const content = "private-body-marker"
	const file = "private-filename.exe"
	cases := []struct {
		url, target, rule string
		role              Role
		file              string
		data              []byte
		status            int
	}{
		{"/api/prototype-imports?pbc=fee", "prototype", "prototype-format", RolePA, file, []byte(content), http.StatusBadRequest},
		{"/api/artifacts/upload?pbc=fee&artifact=prd", "prd", "markdown-format", RolePA, file, []byte(content), http.StatusBadRequest},
		{"/api/projects/p1/brd/uploads", "brd", "markdown-upload", RoleBA, file, []byte(content), http.StatusBadRequest},
		{"/api/artifacts/upload?pbc=fee&artifact=prd", "prd", "size-limit", RolePA, "large.md", bytes.Repeat([]byte("x"), (1<<20)+1), http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		body, contentType := prototypeMultipart(t, tc.file, tc.data)
		resp := prototypeReviewRequest(handler, "POST", tc.url, body, contentType, tc.role, nil)
		reviewStatus(t, resp, tc.status)
		if raw := resp.Body.String(); strings.Contains(raw, content) || strings.Contains(raw, tc.file) {
			t.Fatalf("拒绝响应包含上传内容：%s", raw)
		}
	}
	body, contentType := prototypeMultipart(t, file, []byte(content))
	resp := prototypeReviewRequest(handler, "POST", cases[0].url, body, contentType, RoleDA, nil)
	reviewStatus(t, resp, http.StatusForbidden)

	const audit = "/api/facts?pbc=@security-uploads"
	reviewStatus(t, prototypeReviewRequest(handler, "GET", audit, nil, "", RolePA, nil), http.StatusForbidden)
	resp = prototypeReviewRequest(handler, "GET", audit, nil, "", RoleSA, nil)
	reviewStatus(t, resp, http.StatusOK)
	var got struct {
		Facts []struct {
			Type, Actor, At string
			Seq             int
			Payload         map[string]any
		}
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Facts) != len(cases) {
		t.Fatalf("需要 %d 条拒绝事件，仅允许有上传权限的请求写入：%s", len(cases), resp.Body)
	}
	for i, tc := range cases {
		f := got.Facts[len(got.Facts)-i-1]
		if f.Type != "security.upload.rejected" || f.Seq < 1 || f.At == "" ||
			f.Actor != tc.role.String() || f.Payload["projectId"] != "p1" ||
			f.Payload["target"] != tc.target || f.Payload["rule"] != tc.rule {
			t.Fatalf("无效拒绝证据：%+v", f)
		}
	}
	if raw := resp.Body.String(); strings.Contains(raw, content) || strings.Contains(raw, file) {
		t.Fatalf("拒绝审计泄漏上传内容：%s", raw)
	}
	if !reflect.DeepEqual(mustFacts(t, s, "fee"), unitBefore) ||
		!reflect.DeepEqual(mustFacts(t, s, unitsLog), registryBefore) {
		t.Fatal("拒绝事件不得推进单元和登记账本")
	}
	select {
	case message := <-events:
		t.Fatalf("公开工作台收到了安全审计事件：%s", message)
	default:
	}
	if files, err := repo.List(); err != nil || len(files) != 0 {
		t.Fatalf("拒绝上传不应保存原件：%v, %v", files, err)
	}
}

func TestUploadRejectionStatusSurvivesUnavailableAuditLedger(t *testing.T) {
	fixture := newFake()
	var auditReads atomic.Int32
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, uploadSecurityLedger) {
			auditReads.Add(1)
			http.Error(w, "synthetic internal storage detail", http.StatusServiceUnavailable)
			return
		}
		fixture.ServeHTTP(w, r)
	}))
	defer sidecar.Close()
	ledger := store.New(dapr.New(sidecar.URL), "fake")
	registerUnit(t, ledger, "fee")
	server := NewServer(ledger, nil, NewSessions([]byte("test-key")), "")
	handler := server.Handler()
	const upload = "/api/artifacts/upload?pbc=fee&artifact=prd"
	body, contentType := prototypeMultipart(t, "rejected.txt", []byte("正文"))
	resp := prototypeReviewRequest(handler, http.MethodPost, upload, body, contentType, RolePA, nil)
	if !strings.Contains(resp.Body.String(), "只接受 .md") || strings.Contains(resp.Body.String(), "synthetic internal storage detail") {
		t.Fatalf("拒绝响应应保留可处理的原原因：%s", resp.Body)
	}
	reviewStatus(t, resp, http.StatusBadRequest)
	body, contentType = prototypeMultipart(t, "large.md", bytes.Repeat([]byte("a"), (1<<20)+1))
	resp = prototypeReviewRequest(handler, http.MethodPost, upload, body, contentType, RolePA, nil)
	reviewStatus(t, resp, http.StatusRequestEntityTooLarge)
	if auditReads.Load() < 2 {
		t.Fatal("两次拒绝都应尝试写入审计")
	}
}
