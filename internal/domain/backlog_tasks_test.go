package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestBacklogTaskParsesExplicitMetadataAndPreservesLegacyOwner(t *testing.T) {
	prd := backlogFixture("prd", 7, "## US-001 库存\n作为仓管员，我希望登记领料，以便追踪库存。\n"+
		"- Task: 核对库存 [id: us-001-t1] [type: 验证] [output: 验收记录] [responsible: manual] [owner: DA]\n"+
		"- Task: 汇总记录 [responsible: agent] [depends-on: us-001-t1, US-001-T1、US-009-T2]\n"+
		"- Task: 旧任务 [owner]\n  - Owner: UI team\n- Depends on: US-002\n"+
		"## US-002 统计\n作为仓管员，我希望汇总库存，以便核实库存总量。\n"+
		"### Tasks\n- 归档 [id: TASK-ARCHIVE] [type: 审核] [responsible: agent]\n")
	plan, err := GenerateBacklogPlan([]BacklogSource{prd})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(plan.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	var got []struct {
		ID, Title, Type, Output, Owner, ResponsibleType string
		IDDeclared                                      bool
		DependsOn                                       []string
		Sources                                         []BacklogSourceRef
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].ID != "US-001-T1" || !got[0].IDDeclared || got[0].Title != "核对库存" ||
		got[0].Type != "验证" || got[0].Output != "验收记录" || got[0].ResponsibleType != "manual" ||
		got[0].Owner != "DA" || got[0].Sources[0].StartLine != 3 || got[0].Sources[0].EndLine != 3 {
		t.Fatalf("首项元数据或原文定位错误：%+v", got)
	}
	if got[1].ResponsibleType != "agent" || !reflect.DeepEqual(got[1].DependsOn, []string{"US-001-T1", "US-009-T2"}) {
		t.Fatalf("依赖应保留跨 Story 和无法定位的引用：%+v", got[1])
	}
	if got[3].ID != "TASK-ARCHIVE" || !got[3].IDDeclared || got[3].Title != "归档" || got[3].Type != "审核" || got[3].ResponsibleType != "agent" {
		t.Fatalf("Tasks 小节里的无前缀任务未保留元数据：%+v", got[3])
	}
	if got[2].Title != "旧任务 [owner]" || got[2].Owner != "UI team" || got[2].ResponsibleType != "" ||
		got[2].Sources[0].EndLine != 6 || !reflect.DeepEqual(plan.Stories[0].DependsOn, []string{"US-002"}) {
		t.Fatalf("旧任务说明或 Story 依赖被改写：%+v / %+v", got[2], plan.Stories[0])
	}
}
