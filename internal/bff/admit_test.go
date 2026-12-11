package bff

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestManualTextAcceptsUploadedAndImportedArtifacts(t *testing.T) {
	versions := map[domain.Artifact][]domain.Version{
		domain.AT: {
			{T: domain.AT, V: "1.0.1", Source: domain.SourceManualUpload, MD: "当提交评审单，则状态变为待审"},
			{T: domain.AT, V: "1.0.2", Source: "生成", MD: "> 模板占位，非本单元口径。"},
		},
		domain.PRD: {
			{T: domain.PRD, V: "1.0.1", Source: domain.SourceManualUpload, MD: "当创建项目，则分配唯一项目编号"},
		},
		domain.Backlog: {
			{T: domain.Backlog, V: "1.0.1", Source: domain.SourceManualImport, MD: "## US-01 评审列表"},
		},
	}

	if md, ok := manualText(versions, domain.AT); !ok || md != "当提交评审单，则状态变为待审" {
		t.Fatalf("manualText 应识别手动上传的 AT 并跳过生成占位，实际 ok=%v md=%q", ok, md)
	}
	if md, ok := manualText(versions, domain.PRD); !ok || md != "当创建项目，则分配唯一项目编号" {
		t.Fatalf("manualText 应识别手动上传的 PRD，实际 ok=%v md=%q", ok, md)
	}
	if md, ok := manualText(versions, domain.Backlog); !ok || md != "## US-01 评审列表" {
		t.Fatalf("manualText 应识别手动导入的 Backlog，实际 ok=%v md=%q", ok, md)
	}

	generatedOnly := map[domain.Artifact][]domain.Version{
		domain.AT: {
			{T: domain.AT, V: "1.0.1", Source: "生成", MD: "当占位触发，则不应算作人工口径"},
			{T: domain.AT, V: "1.0.2", Source: "重算", MD: "当重算触发，则不应算作人工口径"},
		},
	}
	if md, ok := manualText(generatedOnly, domain.AT); ok || md != "" {
		t.Fatalf("机器生成/重算的制品不能被当作人工口径，实际 ok=%v md=%q", ok, md)
	}
}

func TestAdmitInputRecognizesUploadedATAndPRD(t *testing.T) {
	s := &Server{}
	item := &store.Item{
		ID:       "US-01",
		Title:    "项目评审列表",
		Type:     "feature",
		Kind:     "Story",
		Data:     []string{"review_record"},
		AcceptBy: "BA 业务",
		ComplyBy: "SA 系统",
	}

	t.Run("uploaded AT satisfies admission", func(t *testing.T) {
		v := &store.View{
			Items: map[string]*store.Item{item.ID: item},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AT: {
					{T: domain.AT, V: "1.0.1", Source: domain.SourceManualUpload, MD: "当评审管理员提交评审单，则系统保存记录并返回编号"},
				},
				domain.Backlog: {
					{T: domain.Backlog, V: "1.0.1", Source: domain.SourceManualImport, MD: "## US-01 项目评审列表"},
				},
			},
		}
		in := s.admitInput(v, item)
		if in.HumanAcceptFrom != "AT" || in.HumanAcceptText == "" {
			t.Fatalf("上传的 AT 应作为人工验收口径，实际 %+v", in)
		}
		if res := domain.Admit(in); !res.Pass {
			t.Fatalf("上传有效 AT 后准入应通过，实际 reasons=%+v", res.Reasons)
		}
	})

	t.Run("uploaded PRD satisfies admission when AT absent", func(t *testing.T) {
		v := &store.View{
			Items: map[string]*store.Item{item.ID: item},
			Versions: map[domain.Artifact][]domain.Version{
				domain.PRD: {
					{T: domain.PRD, V: "1.0.1", Source: domain.SourceManualUpload, MD: "当评审管理员查询列表，则按状态筛选返回分页结果"},
				},
			},
		}
		in := s.admitInput(v, item)
		if in.HumanAcceptFrom != "PRD" || in.HumanAcceptText == "" {
			t.Fatalf("无 AT 时上传的 PRD 应作为人工验收口径，实际 %+v", in)
		}
		if res := domain.Admit(in); !res.Pass {
			t.Fatalf("上传有效 PRD 后准入应通过，实际 reasons=%+v", res.Reasons)
		}
	})
}
