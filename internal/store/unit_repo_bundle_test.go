package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestBuildUnitRepoFilesIncludesDocsPrototypeAndSource(t *testing.T) {
	v := &View{
		PBC:  "pbc-demo",
		Name: "智慧监管平台",
		Versions: map[domain.Artifact][]domain.Version{
			domain.PRD:     {{T: domain.PRD, V: "1.0.1", MD: "# PRD 正文"}},
			domain.AD:      {{T: domain.AD, V: "1.0.1", MD: "# AD 架构设计"}},
			domain.AT:      {{T: domain.AT, V: "1.0.2", MD: "# AT 验收用例"}},
			domain.Backlog: {{T: domain.Backlog, V: "1.0.1", MD: "# Backlog"}},
			domain.Proto:   {{T: domain.Proto, V: "1.0.1", MD: "# 原型说明", PrototypeImportSeq: 9}},
			domain.Code: {{
				T: domain.Code,
				V: "1.0.8",
				Files: map[string]string{
					"backend/pom.xml":       "<project/>",
					"frontend/index.html":   "<html>ok</html>",
					"../outside-should-drop": "nope",
				},
			}},
		},
		Commits: []domain.Commit{{No: "1.0.8", Tag: "v1.0.3", Tree: domain.Tree{domain.Code: "1.0.8"}}},
		ProtoImports: []PrototypeImport{{
			Seq:       9,
			FileName:  "prototype.html",
			MediaType: "text/html",
			Digest:    "sha256:abc",
			Size:      22,
		}},
	}
	files := BuildUnitRepoFiles(UnitRepoBundleInput{
		ProjectName: "国资监管平台",
		Unit:        Unit{ID: "pbc-demo", Name: "智慧监管平台", Code: "PBC-DEMO", Proj: "pb34f"},
		BRD:         &BRDView{V: "v0.3", Text: "# BRD 需求说明书"},
		View:        v,
		ReadPrototype: func(meta PrototypeImport) ([]byte, error) {
			return []byte("<!doctype html><h1>原型</h1>"), nil
		},
	})
	for _, want := range []string{
		"README.md",
		"docs/brd.md",
		"docs/prd.md",
		"docs/ad.md",
		"docs/at.md",
		"docs/backlog.md",
		"prototype/proto.md",
		"prototype/prototype.html",
		"backend/pom.xml",
		"frontend/index.html",
	} {
		if files[want] == "" {
			t.Fatalf("missing expected repo file %q in %v", want, files)
		}
	}
	if _, bad := files["../outside-should-drop"]; bad {
		t.Fatal("path traversal file must not be included")
	}
}

func TestProjectUnitsReplaysUnitRepoBound(t *testing.T) {
	facts := []Fact{
		{Seq: 1, Type: FactUnitCreated, Payload: mustJSON(Unit{ID: "svc", Name: "服务单元", Kind: "pbc", Proj: "p1"})},
		{Seq: 2, Type: FactUnitRepoBound, Payload: mustJSON(map[string]any{
			"id": "svc",
			"repo": UnitRepoBinding{
				Provider: "gitlab",
				BaseURL:  "http://49.233.223.86:8929",
				Repo:     "i3-products/svc",
				WebURL:   "http://49.233.223.86:8929/i3-products/svc",
				Branch:   "main",
				Managed:  true,
			},
		})},
	}
	uv, err := ProjectUnits(facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(uv.Units) != 1 || uv.Units[0].Repo == nil || uv.Units[0].Repo.Repo != "i3-products/svc" || !uv.Units[0].Repo.Managed {
		t.Fatalf("unexpected units projection: %+v", uv.Units)
	}
}
