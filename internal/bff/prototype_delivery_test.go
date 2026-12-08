package bff

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestDeliveryPrototypeRequiresSelectedPBCHTML(t *testing.T) {
	s, blobs, handler, _ := prototypeReviewFixture(t)
	if _, err := s.Log.Append(t.Context(), unitsLog, store.FactUnitCreated, "PA", store.Unit{
		ID: "agent-unit", Name: "Agent 单元", Kind: "agent",
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, query, file, content string
		role                       Role
		want                       int
	}{
		{"no-session", "?pbc=fee", "source.html", "<h1>原型</h1>", "", 403},
		{"missing-unit", "", "source.html", "<h1>原型</h1>", RolePA, 400},
		{"agent-unit", "?pbc=agent-unit", "source.html", "<h1>原型</h1>", RolePA, 400},
		{"incorrect-extension", "?pbc=fee", "source.zip", "<h1>原型</h1>", RolePA, 400},
		{"incorrect-content", "?pbc=fee", "source.html", "plain text", RolePA, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewStatus(t, uploadDeliveryPrototype(t, handler, tc.query, tc.file, tc.content, tc.role), tc.want)
		})
	}
	for _, unit := range []string{"fee", "agent-unit"} {
		facts, err := s.Log.Load(t.Context(), unit)
		if err != nil || len(facts) != 0 {
			t.Fatalf("无效交付上传写入了 %s 账本：%v %v", unit, facts, err)
		}
	}
	if list, err := blobs.List(); err != nil || len(list) != 0 {
		t.Fatalf("无效交付上传写入了文件：%v %v", list, err)
	}
}

func TestDeliveryPrototypeTracksArtifactAndPreview(t *testing.T) {
	s, blobs, handler, _ := prototypeReviewFixture(t)
	seedCommit(t, s.Log, "fee")
	legacy := uploadPrototypeFixture(t, handler, "?pbc=fee", "review.html", []byte("<h1>仅评审</h1>"), RolePA)
	reviewStatus(t, legacy, 201)
	var uploads []store.PrototypeImport
	for _, html := range []string{"<!doctype html><h1>第一版</h1>", "<!doctype html><h1>第二版</h1>"} {
		result := uploadDeliveryPrototype(t, handler, "?pbc=fee", "flow.HTML", html, RolePA)
		reviewStatus(t, result, 201)
		var meta store.PrototypeImport
		if err := json.Unmarshal(result.Body.Bytes(), &meta); err != nil {
			t.Fatal(err)
		}
		saved, err := blobs.Get(meta.Digest)
		if err != nil || string(saved) != html {
			t.Fatalf("原件无法读回：%v", err)
		}
		uploads = append(uploads, meta)
	}
	facts, err := s.Log.Load(t.Context(), "fee")
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	versions := view.Versions[domain.Proto]
	if len(versions) != 3 || len(view.ProtoImports) != 3 || versions[0].St != domain.StAccepted ||
		versions[1].St != domain.StSuperseded || versions[2].St != domain.StDraft {
		t.Fatalf("预期保留正式接受版本和两次上传，实际版本 %v，导入 %v", versions, view.ProtoImports)
	}
	for i, meta := range uploads {
		version := versions[i+1]
		if version.PrototypeImportSeq != meta.Seq || meta.DeliveryVersion != version.V ||
			version.V != "1.0."+strconv.Itoa(i+2) || version.Source != domain.SourceManualUpload ||
			len(version.DF) != 1 || version.DF[0].V != "1.0.1" || version.MD != "" {
			t.Fatalf("制品版本和原件关联错误：%+v，%+v", version, meta)
		}
		if fact := facts[meta.Seq-1]; fact.Type != store.FactArtifactDrafted || fact.At != meta.At ||
			meta.At != view.ProtoImports[i+1].At || meta.ProjectID != store.DefaultProject {
			t.Fatalf("原件与草稿没有按同一条事实回放：%+v，%v", meta, fact)
		}
		path := "/api/prototype-imports/" + strconv.Itoa(meta.Seq) + "/native?pbc="
		headers := map[string]string{"Sec-Fetch-Dest": "iframe", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "same-origin"}
		frame := prototypeReviewRequest(handler, "GET", path+"fee", &bytes.Buffer{}, "", RoleBA, headers)
		reviewStatus(t, frame, 200)
		if frame.Header().Get("Content-Disposition") != "inline; filename=flow.HTML" ||
			frame.Header().Get("Content-Security-Policy") != prototypeNativeCSP {
			t.Fatalf("交付原型未使用既有隔离预览：%v", frame.Header())
		}
		reviewStatus(t, prototypeReviewRequest(handler, "GET", path+"other", &bytes.Buffer{}, "", RoleBA, nil), 404)
	}
}

func uploadDeliveryPrototype(t *testing.T, handler http.Handler, query, name, html string, role Role) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := prototypeMultipart(t, name, []byte(html))
	return prototypeReviewRequest(handler, "POST", "/api/prototype-deliveries"+query, body, contentType, role, nil)
}
