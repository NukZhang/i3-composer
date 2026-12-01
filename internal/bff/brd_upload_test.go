package bff

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

const testBRDMax = 1 << 20

func newBRDProject(t *testing.T, h *harness, name string) string {
	t.Helper()
	resp, out := h.do(t, http.MethodPost, "/api/projects", map[string]string{"name": name}, RolePA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project: %d %v", resp.StatusCode, out)
	}
	return out["id"].(string)
}

func brdUploadBody(t *testing.T, filename string, contents []byte, extra bool) (*bytes.Buffer, string) {
	t.Helper()
	body := new(bytes.Buffer)
	form := multipart.NewWriter(body)
	part, err := form.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(contents); err != nil {
		t.Fatal(err)
	}
	if extra {
		if err := form.WriteField("proj", "p1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return body, form.FormDataContentType()
}

func brdRawRequest(t *testing.T, h *harness, method, path, mediaType string, body io.Reader, role Role) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, h.srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if mediaType != "" {
		req.Header.Set("Content-Type", mediaType)
	}
	if role != "" {
		rec := httptest.NewRecorder()
		NewSessions([]byte("test-key")).Issue(rec, role)
		req.AddCookie(rec.Result().Cookies()[0])
	}
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, data
}

func brdFacts(t *testing.T, h *harness) []store.Fact {
	t.Helper()
	facts, err := h.st.Load(t.Context(), unitsLog)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

func TestProjectBRDMarkdownUploadRoundTrip(t *testing.T) {
	h := newHarness(t)
	project := newBRDProject(t, h, "上传项目")
	other := newBRDProject(t, h, "隔离项目")
	original := []byte("\ufeff# 中文需求\r\n\r\n尾部空白  \r\n")
	const uploadedText = "# 中文需求\r\n\r\n尾部空白  \r\n"
	root := "/api/projects/" + project + "/brd"
	body, contentType := brdUploadBody(t, "需求说明.MARKDOWN", original, false)
	code, _, result := brdRawRequest(t, h, http.MethodPost, root+"/uploads", contentType, body, RoleBA)
	if code != http.StatusCreated || !bytes.Contains(result, []byte(`"v":"v0.1"`)) {
		t.Fatalf("upload: %d %s", code, result)
	}
	path := "/api/brd?proj=" + project
	resp, latest := h.do(t, http.MethodGet, path, nil, RolePA)
	if resp.StatusCode != 200 || latest["text"] != uploadedText || latest["by"] != "BA" {
		t.Fatalf("editor projection: %d %v", resp.StatusCode, latest)
	}
	resp, saved := h.do(t, http.MethodPost, path, map[string]string{"text": "# 编辑后的需求", "note": "  手填说明  ", "by": "PA"}, RoleBA)
	if resp.StatusCode != 201 || saved["v"] != "v0.2" {
		t.Fatalf("editor save: %d %v", resp.StatusCode, saved)
	}
	_, latest = h.do(t, http.MethodGet, path, nil, RolePA)
	versions := latest["versions"].([]any)
	oldSummary := versions[0].(map[string]any)
	if len(versions) != 2 || versions[1].(map[string]any)["note"] != "  手填说明  " || oldSummary["text"] != nil || oldSummary["file"] != "需求说明.MARKDOWN" || oldSummary["st"] != "superseded" {
		t.Fatalf("version summaries: %v", versions)
	}
	history := root + "/versions/v0.1"
	resp, old := h.do(t, http.MethodGet, history, nil, RoleDA)
	if resp.StatusCode != 200 || old["text"] != uploadedText || old["by"] != "BA" || old["st"] != "superseded" {
		t.Fatalf("history: %d %v", resp.StatusCode, old)
	}
	code, headers, raw := brdRawRequest(t, h, http.MethodGet, history+"/original", "", nil, RolePA)
	disposition, params, err := mime.ParseMediaType(headers.Get("Content-Disposition"))
	if code != 200 || !bytes.Equal(raw, original) || err != nil || disposition != "attachment" || params["filename"] != "需求说明.MARKDOWN" {
		t.Fatalf("original: %d %v %q", code, headers, raw)
	}
	for _, missing := range []string{
		root + "/versions/v0.2/original",
		root + "/versions/v9.0",
		"/api/projects/" + other + "/brd/versions/v0.1",
		"/api/projects/" + other + "/brd/versions/v0.1/original",
	} {
		if code, _, raw := brdRawRequest(t, h, http.MethodGet, missing, "", nil, RolePA); code != 404 {
			t.Errorf("read %s: %d %s", missing, code, raw)
		}
	}
	facts := brdFacts(t, h)
	if len(facts) != 2 {
		t.Fatalf("expected exactly two facts, got %d", len(facts))
	}
	for _, fact := range facts {
		var payload map[string]any
		if err := json.Unmarshal(fact.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if fact.Type != store.FactBRDSaved || fact.Actor != "BA" || payload["proj"] != project || payload["by"] != "BA" {
			t.Fatalf("project or actor mismatch: %+v", fact)
		}
		if fact.Seq == facts[0].Seq && (payload["text"] != nil || payload["textBase64"] == nil) {
			t.Fatalf("upload should store a single representation, got %v", payload)
		}
	}
	resp, ledger := h.do(t, http.MethodGet, "/api/facts?pbc=units", nil, RolePA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fact summaries: %d %v", resp.StatusCode, ledger)
	}
	for _, entry := range ledger["facts"].([]any) {
		payload := entry.(map[string]any)["payload"].(map[string]any)
		if payload["text"] != nil || payload["textBase64"] != nil {
			t.Fatalf("fact summary contains document data: %v", payload)
		}
	}
}

func TestProjectBRDMarkdownRejectsWithoutWritingFacts(t *testing.T) {
	h := newHarness(t)
	root := "/api/projects/" + newBRDProject(t, h, "拒绝验证") + "/brd"
	for _, tc := range []struct {
		name, path, file, text string
		role                   Role
		extra                  bool
		status                 int
	}{
		{"no session", root, "brd.md", "# ok", "", false, 403},
		{"another role", root, "brd.md", "# ok", RolePA, false, 403},
		{"invalid session role", root, "brd.md", "# ok", Role("wrong"), false, 403},
		{"unknown project", "/api/projects/missing/brd", "brd.md", "# ok", RoleBA, false, 404},
		{"foreign owner field", root, "brd.md", "# ok", RoleBA, true, 400},
		{"extension", root, "brd.docx", "# ok", RoleBA, false, 400},
		{"invalid UTF-8", root, "brd.md", "# \xff", RoleBA, false, 400},
		{"binary NUL", root, "brd.md", "data\x00", RoleBA, false, 400},
		{"empty BOM", root, "brd.md", "\ufeff \r\n", RoleBA, false, 400},
		{"too many bytes", root, "brd.md", "\ufeff" + strings.Repeat("a", testBRDMax-2), RoleBA, false, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, mediaType := brdUploadBody(t, tc.file, []byte(tc.text), tc.extra)
			code, _, data := brdRawRequest(t, h, http.MethodPost, tc.path+"/uploads", mediaType, body, tc.role)
			if code != tc.status {
				t.Errorf("upload: %d, want %d: %s", code, tc.status, data)
			}
		})
	}
	if facts := brdFacts(t, h); len(facts) != 0 {
		t.Fatalf("rejected upload added %d facts", len(facts))
	}
}

func TestProjectBRDMarkdownUploadAndEditorByteLimit(t *testing.T) {
	fake := newFake()
	daprServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1.0/state/") && r.ContentLength >= 4<<20 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(daprServer.Close)
	client := dapr.New(daprServer.URL)
	log := store.New(client, "fake")
	server := httptest.NewServer(NewServer(log, client, NewSessions([]byte("test-key")), "dapr").Handler())
	t.Cleanup(server.Close)
	h := &harness{srv: server, st: log}
	project := newBRDProject(t, h, "正文上限")
	path := "/api/brd?proj=" + project
	// JSON 转义把每个 < 展开成六个字节，不能按线上的长度判正文超限。
	const prefix = "\ufeff# "
	original := prefix + strings.Repeat("<", testBRDMax-len(prefix))
	body, mediaType := brdUploadBody(t, "limit.md", []byte(original), false)
	code, _, data := brdRawRequest(t, h, http.MethodPost, "/api/projects/"+project+"/brd/uploads", mediaType, body, RoleBA)
	if code != 201 {
		t.Fatalf("exactly 1 MiB upload: %d %.200s", code, data)
	}
	saved := strings.TrimPrefix(original, "\ufeff") + "改"
	if len(saved) != testBRDMax {
		t.Fatalf("invalid test fixture size: %d", len(saved))
	}
	resp, out := h.do(t, http.MethodPost, path, map[string]string{"text": saved}, RoleBA)
	if resp.StatusCode != 201 || out["v"] != "v0.2" {
		t.Fatalf("exactly 1 MiB editor save: %d %v", resp.StatusCode, out)
	}
	_, latest := h.do(t, http.MethodGet, path, nil, RoleBA)
	if latest["text"] != saved {
		t.Fatal("large editor draft changed during ledger replay")
	}
	for _, tc := range []struct {
		path, body string
		role       Role
		status     int
	}{
		{"/api/brd?proj=missing", `{"text":"# wrong project"}`, RoleBA, 404},
		{path, `{"text":"# wrong role","role":"BA"}`, RoleDA, 403},
		{path, `{"text":"# anonymous"}`, "", 403},
		{path, `{"text":"# wrong cookie"}`, Role("wrong"), 403},
		{path, "{\"text\":\"\xff\"}", RoleBA, 400},
		{path, `{"text":"\ufeff  "}`, RoleBA, 400},
		{path, `{"text":"# ok"} {}`, RoleBA, 400},
		{path, `{"text":"# ok"}` + strings.Repeat(" ", 7<<20), RoleBA, 413},
		{path, `{"text":"` + saved + "x\"}", RoleBA, 413},
	} {
		if code, _, got := brdRawRequest(t, h, http.MethodPost, tc.path, "application/json", strings.NewReader(tc.body), tc.role); code != tc.status {
			t.Errorf("editor save %s: got %d, want %d: %.200s", tc.path, code, tc.status, got)
		}
	}
	facts := brdFacts(t, h)
	if len(facts) != 2 {
		t.Fatalf("rejected editor saves wrote facts: got %d total", len(facts))
	}
	for _, f := range facts {
		if len(f.Payload) >= 4<<20 {
			t.Fatalf("fact %d is too large for the default Dapr HTTP limit: %d bytes", f.Seq, len(f.Payload))
		}
	}
}

func TestProjectBRDVersionReadsLegacySeed(t *testing.T) {
	h := newHarness(t)
	_, err := h.st.Append(t.Context(), unitsLog, store.FactBRDSaved, "seed", map[string]string{
		"v": "v1.0", "st": "accepted", "text": "# 旧账本", "by": "seed",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, old := h.do(t, http.MethodGet, "/api/projects/p1/brd/versions/v1.0", nil, RolePA)
	if resp.StatusCode != 200 || old["text"] != "# 旧账本" || old["by"] != "seed" || old["file"] != nil {
		t.Fatalf("legacy version: %d %v", resp.StatusCode, old)
	}
	_, legacy := h.do(t, http.MethodGet, "/api/brd", nil, RolePA)
	if legacy["text"] != "# 旧账本" || legacy["versions"].([]any)[0].(map[string]any)["text"] != nil {
		t.Fatalf("legacy contract: %v", legacy)
	}
}
