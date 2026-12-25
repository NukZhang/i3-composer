package bff

import (
	"strings"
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

	t.Run("uploaded markdown table AT satisfies US-10 without item accept", func(t *testing.T) {
		us10 := &store.Item{
			ID: "US-10", Title: "项目视图与评审管理", Type: "feature", Kind: "Story",
			Data: []string{"project_view"}, AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		}
		v := &store.View{
			Items: map[string]*store.Item{us10.ID: us10},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AT: {
					{
						T: domain.AT, V: "1.0.1", Source: domain.SourceManualUpload, File: "04-AT-项目视图与评审管理.md",
						MD: "# 04-AT-项目视图与评审管理\n\n" +
							"| 用例 ID | 标题 | 优先级 | 前置条件 | 操作步骤 | 预期结果 |\n" +
							"| --- | --- | --- | --- | --- | --- |\n" +
							"| TC-P2-10-01 | 按项目查看评审列表 | P0 | 已存在多个项目与评审单 | 切换项目下拉筛选项 | 仅展示目标项目评审记录 |\n",
					},
				},
			},
		}
		in := s.admitInput(v, us10)
		if res := domain.Admit(in); !res.Pass {
			t.Fatalf("上传标准 Markdown 表格 AT 后 US-10 准入应通过，实际 reasons=%+v", res.Reasons)
		}
	})

	t.Run("uploaded AT without GWT falls back to uploaded PRD", func(t *testing.T) {
		v := &store.View{
			Items: map[string]*store.Item{item.ID: item},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AT: {
					{T: domain.AT, V: "1.0.1", Source: domain.SourceManualUpload, MD: "# AT 概要\n测试范围待补充。"},
				},
				domain.PRD: {
					{T: domain.PRD, V: "1.0.1", Source: domain.SourceManualUpload, MD: "当评审管理员提交结论，则系统保存评审结果并返回编号"},
				},
			},
		}
		in := s.admitInput(v, item)
		if in.HumanAcceptFrom != "AT" || in.FallbackHumanAcceptFrom != "PRD" {
			t.Fatalf("同时存在人工 AT 与 PRD 时应传入回落口径，实际 %+v", in)
		}
		if res := domain.Admit(in); !res.Pass {
			t.Fatalf("AT 未命中时回落人工 PRD 应通过准入，实际 reasons=%+v", res.Reasons)
		}
	})

	t.Run("workbuddy draft AT stays blocked with clear hint until accepted", func(t *testing.T) {
		if domain.IsManualSource(domain.SourceWorkBuddy) {
			t.Fatalf("IsManualSource(SourceWorkBuddy) 必须保持 false")
		}
		draftView := &store.View{
			Items: map[string]*store.Item{item.ID: item},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AT: {
					{
						T: domain.AT, V: "1.0.1", Source: domain.SourceWorkBuddy, St: domain.StDraft,
						MD: "### AT-01 审核提交\n- Given：已登录\n- When：提交审核\n- Then：状态变更为待审核",
					},
				},
			},
		}
		in := s.admitInput(draftView, item)
		res := domain.Admit(in)
		if res.Pass {
			t.Fatalf("未接受的 WorkBuddy 草稿不应直接通过准入")
		}
		if len(res.Reasons) == 0 || !strings.Contains(res.Reasons[0].Missing, "WorkBuddy 导入草稿") {
			t.Fatalf("未接受 WorkBuddy 草稿拒绝理由应明确点名，实际 reasons=%+v", res.Reasons)
		}

		acceptedView := &store.View{
			Items: map[string]*store.Item{item.ID: item},
			Versions: map[domain.Artifact][]domain.Version{
				domain.AT: {
					{
						T: domain.AT, V: "1.0.1", Source: domain.SourceWorkBuddy, St: domain.StAccepted,
						MD: "### AT-01 审核提交\n- Given：已登录\n- When：提交审核\n- Then：状态变更为待审核",
					},
				},
			},
		}
		inAccepted := s.admitInput(acceptedView, item)
		if resAccepted := domain.Admit(inAccepted); !resAccepted.Pass {
			t.Fatalf("已接受的 WorkBuddy AT 应通过准入，实际 reasons=%+v", resAccepted.Reasons)
		}
	})
}
