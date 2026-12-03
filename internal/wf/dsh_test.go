package wf

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestCodingRequestRequiresLockedApprovedDocuments(t *testing.T) {
	docs := domain.SpecDocuments{Spec: "spec", Plan: "plan", DataModel: "model", Contracts: "contracts", Tasks: "tasks"}
	state := domain.SpecDelivery{Stage: domain.SpecRunning, Round: 2, Revision: 9, ApprovedRevision: 8,
		ApprovedBy: "DA", Docs: docs, Spec: domain.ServiceSpec{Entity: "物资主数据"}, Architecture: domain.GoLayeredV1}
	in := StepInput{Input: Input{ItemID: "US-1", PBC: "material", Title: "登记材料"}}
	if _, err := newCodingRequest(&store.View{}, in, state); err == nil {
		t.Fatal("没有锁定执行器与批准摘要时不允许生成")
	}
	state.Coding = &domain.CodingRun{Engine: domain.DSHCodingEngine, DesignSHA: docs.Digest()}
	req, err := newCodingRequest(&store.View{}, in, state)
	if err != nil || req.Docs != docs || req.Revision != 8 || req.ItemID != "US-1" {
		t.Fatalf("应原样发送批准快照：%+v %v", req, err)
	}
	state.Docs.Tasks = "changed"
	if _, err := newCodingRequest(&store.View{}, in, state); err == nil {
		t.Fatal("批准后修改任务必须阻断")
	}
	state.Docs = docs
	state.Stage = domain.SpecReturned
	if _, err := newCodingRequest(&store.View{}, in, state); err == nil {
		t.Fatal("退回不能发出开发请求")
	}
}
