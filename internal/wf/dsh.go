package wf

import (
	"context"
	"fmt"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type CodingRequest struct {
	PBC       string               `json:"pbc"`
	ItemID    string               `json:"itemId"`
	Title     string               `json:"title"`
	Round     int                  `json:"round"`
	Revision  int                  `json:"revision"`
	DesignSHA string               `json:"designSha"`
	Docs      domain.SpecDocuments `json:"docs"`
	Spec      domain.ServiceSpec   `json:"spec"`
	Baseline  map[string]string    `json:"baseline,omitempty"`
}

type CodingResult struct {
	Files   map[string]string `json:"files"`
	Model   string            `json:"model"`
	Version string            `json:"version"`
	Session string            `json:"session"`
	Sandbox string            `json:"sandbox"`
}

// CodingExecutor 与普通交付执行器分开。账本已经锁定 DSH 的轮次不会退回模板或宿主执行。
type CodingExecutor interface {
	Implement(context.Context, CodingRequest) (CodingResult, error)
	Test(context.Context, map[string]string) (TestOut, error)
	Build(context.Context, map[string]string) (BuildOut, error)
}

func usesDSH(state *domain.SpecDelivery) bool {
	return state != nil && state.Coding != nil && state.Coding.Engine == domain.DSHCodingEngine
}

func newCodingRequest(v *store.View, in StepInput, state domain.SpecDelivery) (CodingRequest, error) {
	if !usesDSH(&state) || state.Stage != domain.SpecRunning || state.ApprovedBy == "" || state.ApprovedRevision <= 0 || state.ApprovedRevision >= state.Revision ||
		state.Architecture != domain.GoLayeredV1 || !state.Docs.CompleteDesign() || state.Coding.DesignSHA != state.Docs.Digest() {
		return CodingRequest{}, fmt.Errorf("缺少一致的 DSH 规格批准凭据")
	}
	req := CodingRequest{PBC: in.PBC, ItemID: in.ItemID, Title: in.Title, Round: state.Round,
		Revision: state.ApprovedRevision, DesignSHA: state.Coding.DesignSHA, Docs: state.Docs, Spec: state.Spec}
	if change := state.CodeChange; change != nil {
		version := change.Code
		if change.Draft != "" {
			version = change.Draft
		}
		code, ok := domain.Find(v.Versions, domain.Code, version)
		if !ok || len(code.Files) == 0 {
			return CodingRequest{}, fmt.Errorf("缺少审批锁定的基线代码 %s", version)
		}
		req.Baseline = code.Files
	}
	return req, nil
}

func (a *Activities) implementation(ctx context.Context, v *store.View, in StepInput, approved domain.SpecDelivery) (map[string]string, *domain.CodingRun, error) {
	if !usesDSH(&approved) {
		files, err := a.specCode(v, approved)
		return files, nil, err
	}
	if a.D.Coding == nil {
		return nil, nil, fmt.Errorf("本轮的 DSH 隔离执行器未配置")
	}
	req, err := newCodingRequest(v, in, approved)
	if err != nil {
		return nil, nil, err
	}
	result, err := a.D.Coding.Implement(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if len(result.Files) == 0 || result.Session == "" || result.Model == "" || result.Version == "" || result.Sandbox == "" {
		return nil, nil, fmt.Errorf("DSH 缺少本轮源码或执行证据")
	}
	run := *approved.Coding
	run.Model, run.Version, run.Session, run.Sandbox = result.Model, result.Version, result.Session, result.Sandbox
	return result.Files, &run, nil
}
