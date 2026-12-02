package bff

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

type specDeliveryResponse struct {
	Eligible bool                  `json:"eligible"`
	Current  *domain.SpecDelivery  `json:"current"`
	History  []domain.SpecDelivery `json:"history"`
	Base     specCodeBase          `json:"base"`
	BaseSpec *domain.ServiceSpec   `json:"baseSpec,omitempty"`
	Repair   *repairCodeView       `json:"repair,omitempty"`
}

type specDeliveryRequest struct {
	Action   string              `json:"action"`
	Revision *int                `json:"revision"`
	Spec     *domain.ServiceSpec `json:"spec,omitempty"`
	Stack    string              `json:"stack,omitempty"`
	Storage  string              `json:"storage,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Base     *specCodeBase       `json:"base,omitempty"`
	CodeMode string              `json:"codeMode,omitempty"`
}

func explicitSpecScope(r *http.Request) error {
	values := r.URL.Query()["pbc"]
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return fmt.Errorf("%w：规格交付需要明确指定一个 ?pbc=<单元 id>", errBadRequest)
	}
	return nil
}

func (s *Server) getSpecDelivery(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := explicitSpecScope(r); err != nil {
		return err
	}
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	unit, err := s.registeredUnit(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	facts, v, err := s.specSnapshot(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	if it := v.Items[c.ItemID]; it != nil && it.SpecDelivery != nil && s.reconcileRun(r.Context(), c.PBC, v, c.ItemID, it) {
		facts, v, err = s.specSnapshot(r.Context(), c.PBC)
		if err != nil {
			return err
		}
	}
	return writeSpecDelivery(w, unit, facts, v, c.ItemID)
}

func (s *Server) postSpecDelivery(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := explicitSpecScope(r); err != nil {
		return err
	}
	var in specDeliveryRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return fmt.Errorf("%w：请求需要一个 JSON 对象", errBadRequest)
	}
	var act Act
	switch in.Action {
	case "save":
		act = ActBacklog
	case "approve", "return", "revise", "reopen", "patch", "stack", "refresh-design":
		act = ActBuild
	default:
		return fmt.Errorf("%w：未知规格交付操作 %q", errBadRequest, in.Action)
	}
	if err := s.requireSignedRole(r, c.Role, act); err != nil {
		return err
	}
	in.Reason, in.Storage = strings.TrimSpace(in.Reason), strings.TrimSpace(in.Storage)
	if in.Revision == nil || *in.Revision < 0 {
		return fmt.Errorf("%w：需要提供当前规格版本", errBadRequest)
	}
	if (in.Action == "save") != (in.Spec != nil) || (in.Action == "revise") != (in.Storage != "") {
		return fmt.Errorf("%w：保存需要规格，重出方案需要选择存储", errBadRequest)
	}
	if (in.Action != "stack" && in.Stack != "") ||
		(in.Action == "stack" && in.Stack != domain.SpecGoExecutor && in.Stack != domain.SpecTypeScriptExecutor) {
		return fmt.Errorf("%w：选择技术栈时需要指定 Go 或 TypeScript", errBadRequest)
	}
	if (in.Base != nil && in.Action != "approve" && in.Action != "patch") || (in.CodeMode != "" && in.Action != "approve") {
		return fmt.Errorf("%w：只有确认方案与修复补丁可以选择代码基线", errBadRequest)
	}
	if in.Action == "return" && in.Reason == "" {
		return fmt.Errorf("%w：需要填写退回理由", errBadRequest)
	}
	if in.Spec != nil {
		spec := normalizeSpec(*in.Spec)
		in.Spec = &spec
	}
	out, wake, err := s.applySpecDecision(r.Context(), c, in)
	if err != nil {
		return err
	}
	if wake {
		s.wakeSpecWorkflow(r.Context(), *out.Current)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) applySpecDecision(ctx context.Context, c reqCtx, in specDeliveryRequest) (specDeliveryResponse, bool, error) {
	var out specDeliveryResponse
	// 与本进程的旧流程发起及单元作废串行化。跨进程决定由单元账本 CAS 仲裁。
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()
	unit, err := s.registeredUnit(ctx, c.PBC)
	if err != nil {
		return out, false, err
	}
	facts, v, err := s.specSnapshot(ctx, c.PBC)
	if err != nil {
		return out, false, err
	}
	it := v.Items[c.ItemID]
	if it == nil {
		return out, false, fmt.Errorf("%w：%s", errNotFound, c.ItemID)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return out, false, err
	}
	// 同一旧版本的不同决定有不同幂等键，仍必须通过同一次 CAS。
	opID := fmt.Sprintf("spec-delivery/%s/%s/%x", it.ID, c.Role, sha256.Sum256(raw))
	if store.HasOp(facts, opID) {
		out, err := specDeliveryDTO(unit, facts, v, it.ID)
		return out, false, err
	}
	next, err := s.nextSpecDecision(unit, v, it, in)
	if err != nil {
		return out, false, err
	}
	payload := store.SpecDeliveryFact{ID: it.ID, Action: in.Action, State: next}
	fact, err := s.Log.AppendOp(ctx, c.PBC, opID, store.FactSpecDelivery, c.Role.String(), payload,
		store.AppendCondition{AfterSeq: v.Seq})
	if err != nil {
		return out, false, err
	}
	if fact.Seq == v.Seq+1 {
		it.SpecDelivery = &next
		facts = append(facts, fact)
	} else {
		// AppendOp 可以返回其他请求先写入的同一决定，响应取完整新投影。
		facts, v, err = s.specSnapshot(ctx, c.PBC)
		if err != nil {
			return out, false, err
		}
	}
	out, err = specDeliveryDTO(unit, facts, v, it.ID)
	wake := err == nil && out.Current != nil && out.Current.Instance != "" && out.Current.Round == next.Round
	return out, wake, err
}

func (s *Server) nextSpecDecision(unit store.Unit, v *store.View, it *store.Item, in specDeliveryRequest) (domain.SpecDelivery, error) {
	if in.Action == "patch" {
		return prepareRepairPatch(unit, v, it, in)
	}
	var next domain.SpecDelivery
	if it.SpecDelivery == nil {
		if in.Action != "save" || *in.Revision != 0 || !specEligible(unit, v, it) {
			return next, fmt.Errorf("%w：该工作项无法启用规格交付", errSpecConflict)
		}
		next = domain.SpecDelivery{Round: 1, Stage: domain.SpecDraft}
		if len(v.Commits) != 0 && v.Commits[0].Execution != nil {
			next.Stack = domain.SpecTypeScriptExecutor
		}
	} else {
		next = *it.SpecDelivery
		if next.Revision != *in.Revision {
			return next, fmt.Errorf("%w：规格版本已更新，请刷新", errSpecConflict)
		}
		if it.Tag != "" || it.Run == "tagged" || it.Run == "published" || specCommitTagged(v, next.Commit) {
			return next, fmt.Errorf("%w：已打 tag 的规格轮次已锁定", errSpecConflict)
		}
		if it.Run == "failed" && in.Action != "reopen" {
			return next, fmt.Errorf("%w：执行失败后需先重开轮次", errSpecConflict)
		}
		if next.CodeChange != nil && next.CodeChange.Mode == domain.CodeRepair {
			return next, fmt.Errorf("%w：请从修复补丁入口更新本轮实现", errSpecConflict)
		}
	}
	next.Revision++
	switch in.Action {
	case "save":
		switch next.Stage {
		case domain.SpecDraft, domain.SpecClarification, domain.SpecReview, domain.SpecReturned:
			if next.Stage == domain.SpecReturned && reflect.DeepEqual(normalizeSpec(next.Spec), *in.Spec) {
				return next, fmt.Errorf("%w：请先调整退回的业务规格", errSpecConflict)
			}
			next.Spec = *in.Spec
			updated, err := prepareSpecCandidate(next, it)
			if err != nil || in.Reason == "" {
				return updated, err
			}
			if updated.Reason == "" {
				updated.Reason = in.Reason
			} else {
				updated.Reason += "\nBA 说明 " + in.Reason
			}
			return updated, nil
		}
	case "stack":
		if next.Stage == domain.SpecReview {
			next.Stack = in.Stack
			if err := checkSpecStack(v, next.Stack); err != nil {
				return next, err
			}
			return prepareSpecCandidate(next, it)
		}
	case "refresh-design":
		if next.Stage == domain.SpecReview && !next.Docs.CompleteDesign() {
			return prepareSpecCandidate(next, it)
		}
	case "approve":
		if next.Stage == domain.SpecReview {
			if err := s.checkSpecAdmission(v, it, next.Spec); err != nil {
				return next, err
			}
			if !next.Docs.CompleteDesign() {
				return next, fmt.Errorf("%w：请先补齐本轮设计文档，再确认方案", errSpecConflict)
			}
			next.Stage, next.ApprovedBy, next.Reason = domain.SpecApproved, RoleDA.String(), ""
			next, err := approveSpecCode(v, next, in)
			if err == nil && s.SpecCoding && next.Architecture == domain.GoLayeredV1 &&
				(next.CodeChange == nil || next.CodeChange.Mode == domain.CodeIncrement) {
				next.Coding = &domain.CodingRun{Engine: domain.DSHCodingEngine, DesignSHA: next.Docs.Digest()}
			}
			return next, err
		}
	case "return":
		if next.Stage == domain.SpecReview {
			next.Stage, next.Reason = domain.SpecReturned, in.Reason
			return next, nil
		}
	case "revise":
		if next.Stage == domain.SpecReturned {
			if next.Storage != in.Storage {
				next.Storage, next.Reason = in.Storage, ""
			}
			return prepareSpecCandidate(next, it)
		}
	case "reopen":
		if next.Stage == domain.SpecVerified || next.Stage == domain.SpecBlocked || it.Run == "failed" {
			if specUnitBusy(v, it.ID) || (next.Commit != "" && len(v.Commits) != 0 && v.Commits[0].No != next.Commit) {
				return next, fmt.Errorf("%w：已有其他交付占用当前基线", errSpecConflict)
			}
			next = domain.SpecDelivery{Round: next.Round + 1, Revision: next.Revision, Stage: domain.SpecDraft,
				Spec: next.Spec, Storage: next.Storage, Stack: next.Stack}
			return prepareSpecCandidate(next, it)
		}
	}
	return next, fmt.Errorf("%w：%s 阶段无法执行 %s", errSpecConflict, next.Stage, in.Action)
}

func prepareSpecCandidate(state domain.SpecDelivery, it *store.Item) (domain.SpecDelivery, error) {
	updated, err := domain.PrepareSpecDelivery(state, it.Title, it.Accept)
	if err != nil {
		return updated, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	switch {
	case state.Stage == domain.SpecDraft:
		// 模板可在发起前预览，只有工作流可以打开正式澄清或方案审批。
		updated.Stage = domain.SpecDraft
	case state.Stage == domain.SpecReturned && state.Storage != "" && state.Storage != domain.SpecFileStorage:
		// Prepare 先检查缺少的业务输入。新增业务问题不能解除 DA 的存储阻断。
		updated.Stage = domain.SpecReturned
		if updated.Reason == "" {
			updated.Reason, _, _ = strings.Cut(state.Reason, "\n")
			if updated.Reason == "" {
				updated.Reason = fmt.Sprintf("首版不支持存储 %q，请由 DA 修改存储选择", state.Storage)
			}
		}
	}
	return updated, nil
}

func normalizeSpec(spec domain.ServiceSpec) domain.ServiceSpec {
	// 表单会发送空数组和空对象，旧账本也会以 null 表示相同的空值。
	spec.Fields = append([]domain.SpecField(nil), spec.Fields...)
	for i := range spec.Fields {
		if len(spec.Fields[i].Values) == 0 {
			spec.Fields[i].Values = nil
		}
	}
	spec.Scenarios = append([]domain.SpecScenario(nil), spec.Scenarios...)
	for i := range spec.Scenarios {
		if len(spec.Scenarios[i].Input) == 0 {
			spec.Scenarios[i].Input = nil
		}
	}
	return spec
}

func (s *Server) checkSpecAdmission(v *store.View, it *store.Item, spec domain.ServiceSpec) error {
	if adm := domain.Admit(s.admitInput(v, it)); !adm.Pass {
		return fmt.Errorf("%w：%s 入口准入没过\n%s", errBadRequest, it.ID, strings.Join(admissionReasons(adm), "\n"))
	}
	declared := make(map[string]bool, len(it.Data))
	for _, entry := range it.Data {
		// 匹配点分路径的最后一段，避免把 full_name 当作 name。
		field := strings.TrimSpace(entry)
		declared[field[strings.LastIndex(field, ".")+1:]] = true
	}
	var missing []string
	for _, field := range spec.Fields {
		if !declared[field.Name] {
			missing = append(missing, field.Name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w：工作项数据范围未声明字段 %s", errBadRequest, strings.Join(missing, "、"))
	}
	return nil
}

func specEligible(unit store.Unit, v *store.View, it *store.Item) bool {
	if it.SpecDelivery != nil {
		return true
	}
	if unit.Kind != string(domain.KindPBC) || unit.Profile != "" || it.Kind != "Story" ||
		(it.Type != "feature" && it.Type != "new") || it.Repair != nil ||
		(it.Run != "" && it.Run != "idea") || it.Tag != "" || specUnitBusy(v, it.ID) {
		return false
	}
	if len(v.Commits) == 0 {
		return len(v.Tags) == 0
	}
	head := v.Commits[0]
	_, known := v.SpecBase(head.No)
	return known && head.Tag != ""
}

func specUnitBusy(v *store.View, id string) bool {
	for _, item := range v.Items {
		if item.ID == id {
			continue
		}
		if item.Run == "running" || item.Run == "waiting" {
			return true
		}
		other := item.SpecDelivery
		if other != nil && other.CodeChange != nil && other.CodeChange.Mode == domain.CodeRepair &&
			other.Stage == domain.SpecDraft && !v.RepairFailureCurrent(item) {
			continue
		}
		if other != nil && item.Run != "failed" &&
			other.Stage != domain.SpecVerified && other.Stage != domain.SpecBlocked {
			return true
		}
	}
	return false
}

func specCommitTagged(v *store.View, commit string) bool {
	for _, c := range v.Commits {
		if c.No == commit && c.Tag != "" {
			return true
		}
	}
	return false
}

func (s *Server) specSnapshot(ctx context.Context, pbc string) ([]store.Fact, *store.View, error) {
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return nil, nil, err
	}
	v, err := store.Project(pbc, facts)
	return facts, v, err
}

func specDeliveryDTO(unit store.Unit, facts []store.Fact, v *store.View, id string) (specDeliveryResponse, error) {
	it := v.Items[id]
	if it == nil {
		return specDeliveryResponse{}, fmt.Errorf("%w：%s", errNotFound, id)
	}
	history, err := store.SpecDeliveryHistory(facts, id)
	if history == nil {
		history = []domain.SpecDelivery{}
	}
	out := specDeliveryResponse{Eligible: specEligible(unit, v, it), Current: it.SpecDelivery, History: history,
		Base: codeBaseView(v), Repair: repairCodeContext(v, it)}
	if out.Eligible && out.Current == nil {
		if prior, ok := v.SpecBase(out.Base.Commit); ok {
			out.BaseSpec = &prior.Spec
		}
	}
	return out, err
}

func writeSpecDelivery(w http.ResponseWriter, unit store.Unit, facts []store.Fact, v *store.View, id string) error {
	out, err := specDeliveryDTO(unit, facts, v, id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) wakeSpecWorkflow(ctx context.Context, state domain.SpecDelivery) {
	if s.Dapr == nil || state.Instance == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.Dapr.RaiseEvent(ctx, s.Comp, state.Instance, wf.SpecWakeEvent,
		map[string]int{"round": state.Round, "revision": state.Revision}); err != nil {
		// 决定已落账，工作流的持久化定时器会重新读取，HTTP 仍返回成功。
		slog.Warn("规格交付唤醒失败，等待账本复查", "instance", state.Instance, "err", err)
	}
}

func (s *Server) specInstanceID(pbc, id string, state *domain.SpecDelivery) string {
	if state.Instance != "" {
		return state.Instance
	}
	// 草稿在活动真正认领前可以改版，新版本需要自己的 Dapr 实例号。
	return s.instanceID(pbc + "_" + id + "_spec_" + strconv.Itoa(state.Round) + "_" + strconv.Itoa(state.Revision))
}

func (s *Server) startSpecDelivery(w http.ResponseWriter, r *http.Request, c reqCtx, in wf.Input, state *domain.SpecDelivery, adm domain.AdmitResult) error {
	inst := s.specInstanceID(c.PBC, in.ItemID, state)
	in.SpecStart = &wf.SpecStart{Round: state.Round, Revision: state.Revision, By: c.Role.String(), Waivers: adm.Waivers, Instance: inst}
	if err := s.Dapr.StartWorkflow(r.Context(), s.Comp, wf.SpecWorkflowName(s.wfName()), inst, in); err != nil {
		return err
	}
	// 由新工作流按轮次核实输入并原子记录准入和启动，BFF 只确认 Dapr 接单。
	writeJSON(w, http.StatusAccepted, map[string]any{"id": c.ItemID, "instance": inst})
	return nil
}

var errSpecConflict = errors.New("规格交付冲突")
