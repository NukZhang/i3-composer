package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 契约层单测：只证明「给定假服务，分类与原文是否正确」。
// 真实 WorkBuddy 需要它自己的鉴权（本机 MCP 代理探测 401），不在这里假装联调。

func fakeDoc(t *testing.T, status int, body string, delay time.Duration, auth *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth != nil {
			*auth = append(*auth, r.Header.Get("Authorization"))
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchSuccessAndAuthHeader(t *testing.T) {
	var auth []string
	srv := fakeDoc(t, 200, `{"id":"brd-1","version":"7","updatedAt":"2026-12-15T10:00:00Z","markdown":"# 需求"}`, 0, &auth)
	cli := Client{BaseURL: srv.URL, Token: "secret-token", PullPath: "/docs/{id}"}
	doc, err := cli.Fetch(context.Background(), "brd-1")
	if err != nil {
		t.Fatal(err)
	}
	if doc.ID != "brd-1" || doc.Version != "7" || doc.Markdown != "# 需求" {
		t.Fatalf("doc = %+v", doc)
	}
	if len(auth) != 1 || auth[0] != "Bearer secret-token" {
		t.Fatalf("凭据应只走 Authorization 头：%v", auth)
	}
}

func TestFetchErrorKinds(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		kind   string
		match  string
	}{
		{"401", 401, `{"message":"bad token"}`, KindUnauthorized, "401"},
		{"403", 403, `{"message":"forbidden"}`, KindForbidden, "403"},
		{"404", 404, `{"message":"missing"}`, KindNotFound, "404"},
		{"500", 500, `boom`, KindStatus, "500"},
		{"非 UTF-8", 200, string([]byte{0xff, 0xfe}), KindNotUTF8, "UTF-8"},
		{"非法 JSON", 200, `{"id":`, KindInvalidJSON, "JSON"},
		{"缺版本号", 200, `{"id":"brd-1","markdown":"# x"}`, KindBadContract, "version"},
		{"id 不一致", 200, `{"id":"other","version":"1","markdown":"# x"}`, KindBadContract, "不一致"},
		{"空正文", 200, `{"id":"brd-1","version":"1","markdown":"  \n"}`, KindEmpty, "为空"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := fakeDoc(t, tc.status, tc.body, 0, nil)
			cli := Client{BaseURL: srv.URL, PullPath: "/docs/{id}"}
			_, err := cli.Fetch(context.Background(), "brd-1")
			var fe *Error
			if err == nil || !asError(err, &fe) {
				t.Fatalf("%s 应返回分类错误：%v", tc.name, err)
			}
			if fe.Kind != tc.kind || !strings.Contains(fe.Detail, tc.match) {
				t.Fatalf("%s kind=%s detail=%s", tc.name, fe.Kind, fe.Detail)
			}
		})
	}
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

func TestFetchTimeout(t *testing.T) {
	srv := fakeDoc(t, 200, `{"id":"brd-1","version":"1","markdown":"# x"}`, 300*time.Millisecond, nil)
	cli := Client{BaseURL: srv.URL, PullPath: "/docs/{id}", HTTP: &http.Client{Timeout: 50 * time.Millisecond}}
	_, err := cli.Fetch(context.Background(), "brd-1")
	var fe *Error
	if err == nil || !asError(err, &fe) || fe.Kind != KindTimeout {
		t.Fatalf("超时应分类为 timeout：%v", err)
	}
}

func TestFetchRejectsBadBaseURLAndEmptyID(t *testing.T) {
	if _, err := (Client{BaseURL: "ftp://x", PullPath: "/d/{id}"}).Fetch(context.Background(), "a"); err == nil {
		t.Fatal("非 http(s) 地址应拒绝")
	}
	if _, err := (Client{BaseURL: "http://127.0.0.1:1", PullPath: "/d/{id}"}).Fetch(context.Background(), "  "); err == nil {
		t.Fatal("空文档标识应拒绝")
	}
}

func TestCheckDistinguishesReachableButUnauthorized(t *testing.T) {
	// 401：服务可达，但凭据没过。文案必须说「可达」，否则人会去换地址。
	srv := fakeDoc(t, 401, `{"message":"auth required"}`, 0, nil)
	err := (Client{BaseURL: srv.URL, TestPath: "/healthz"}).Check(context.Background())
	var fe *Error
	if err == nil || !asError(err, &fe) || fe.Kind != KindUnauthorized || !strings.Contains(fe.Detail, "服务可达") {
		t.Fatalf("401 = %v", err)
	}
	// 200 视为连通。
	ok := fakeDoc(t, 200, `ok`, 0, nil)
	if err := (Client{BaseURL: ok.URL, TestPath: "/healthz"}).Check(context.Background()); err != nil {
		t.Fatalf("200 应视为连通：%v", err)
	}
}

func TestDefaultPathsAndEnvOverride(t *testing.T) {
	if DefaultPullPath != "/api/v1/documents/{id}" || !strings.Contains(DefaultPullPath, "{id}") {
		t.Fatalf("契约路径常量 = %s", DefaultPullPath)
	}
	t.Setenv(EnvPullPath, "/custom/{id}")
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path)
		_, _ = w.Write([]byte(`{"id":"a","version":"1","markdown":"# x"}`))
	}))
	t.Cleanup(srv.Close)
	if _, err := (Client{BaseURL: srv.URL}).Fetch(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "/custom/a" {
		t.Fatalf("环境变量覆盖路径 = %v", got)
	}
	// 连接器自己的路径优先于环境变量。
	if _, err := (Client{BaseURL: srv.URL, PullPath: "/own/{id}"}).Fetch(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if got[len(got)-1] != "/own/a" {
		t.Fatalf("登记路径应优先：%v", got)
	}
}

func TestNormalizeTypeAndCapabilities(t *testing.T) {
	if typ, err := NormalizeType(" WorkBuddy "); err != nil || typ != TypeWorkBuddy {
		t.Fatalf("workbuddy = %v %v", typ, err)
	}
	if typ, _ := NormalizeType(""); typ != TypeHTTP {
		t.Fatalf("空类型应按通用 HTTP：%v", typ)
	}
	if _, err := NormalizeType("sap"); err == nil {
		t.Fatal("未知类型应拒绝")
	}
	caps, err := NormalizeCapabilities([]string{"brd.read", " brd.read ", "issues.read"})
	if err != nil || len(caps) != 2 || caps[0] != CapabilityBRDRead {
		t.Fatalf("能力归一化 = %v %v", caps, err)
	}
	if _, err := NormalizeCapabilities([]string{"root"}); err == nil {
		t.Fatal("未知能力应拒绝")
	}
}

func TestDocumentJSONShapeIsContract(t *testing.T) {
	// 契约形状写进测试：字段名一改，这里先红，而不是等外部接入方报错。
	raw, _ := json.Marshal(Document{ID: "i", Version: "v", UpdatedAt: "u", Markdown: "m"})
	for _, field := range []string{`"id"`, `"version"`, `"updatedAt"`, `"markdown"`} {
		if !strings.Contains(string(raw), field) {
			t.Fatalf("契约缺字段 %s：%s", field, raw)
		}
	}
}