package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

const backlogBRDKind = "brd"

var backlogInputKinds = store.BacklogInputKinds()
var backlogDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type backlogScope struct {
	unit                     store.Unit
	registryFacts, unitFacts []store.Fact
	// registryLedger 是凭据上写的账本名：必须和 registryFacts 实际读到的那本账一致，
	// 否则登记在根账本、凭据按本账名字写，预约就核对不上（见 store.RegistryFacts）。
	registryLedger string
	sourceBoundary int
}

type backlogSnapshotSummary struct {
	store.BacklogSnapshot
	Freshness string   `json:"freshness"`
	Changed   []string `json:"changed,omitempty"`
}

type backlogPreflightView struct {
	ProjectID string                   `json:"projectId"`
	UnitID    string                   `json:"unitId"`
	Ready     bool                     `json:"ready"`
	Token     string                   `json:"token,omitempty"`
	Inputs    []store.BacklogInput     `json:"inputs"`
	Snapshots []backlogSnapshotSummary `json:"snapshots"`
}

func (s *Server) loadBacklogScope(r *http.Request) (backlogScope, error) {
	return loadBacklogScopeFor(r.Context(), s.Log, r.PathValue("id"), r.PathValue("unitID"))
}

func loadBacklogScopeFor(ctx context.Context, log *store.Store, project, id string) (backlogScope, error) {
	registry, ledger, err := log.RegistryFacts(ctx, unitsLog)
	if err != nil {
		return backlogScope{}, err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return backlogScope{}, err
	}
	i := slices.IndexFunc(units.Units, func(unit store.Unit) bool {
		return unit.ID == id && unit.Proj == project && unit.Kind == domain.KindPBC.String()
	})
	if i < 0 {
		return backlogScope{}, fmt.Errorf("%w：所选项目下没有 PBC %s", errNotFound, id)
	}
	facts := registry
	if id != unitsLog {
		facts, err = log.Load(ctx, id)
		if err != nil {
			return backlogScope{}, err
		}
	}
	scope := backlogScope{registryFacts: registry, unitFacts: facts, registryLedger: ledger}
	if err := scope.useRegistration(units.Units[i]); err != nil {
		return backlogScope{}, err
	}
	return scope, nil
}

// registryGuardLedger 给出凭据要落的那本账的名字：登记读到的是主账本上的 units，
// 凭据就落在主账本上，名字交给主账本解析（隔离实例里不带前缀）。
func (scope backlogScope) registryGuardLedger(s *Server) string {
	return s.sharedLog().Ledger(scope.registryLedger)
}

func (scope *backlogScope) useRegistration(unit store.Unit) error {
	scope.unit = unit
	boundary, err := store.BacklogSourceBoundary(unit, scope.unitFacts)
	scope.sourceBoundary = boundary
	return err
}

func (s *Server) backlogInputs(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	view, _, err := s.evaluateBacklogInputs(scope)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, view)
	return nil
}

func (s *Server) evaluateBacklogInputs(scope backlogScope) (backlogPreflightView, store.BacklogSnapshotPins, error) {
	unit := scope.unit
	preflight := backlogPreflightView{ProjectID: unit.Proj, UnitID: unit.ID, Ready: true, Snapshots: []backlogSnapshotSummary{}}
	pins := store.BacklogSnapshotPins{ProjectID: unit.Proj, UnitID: unit.ID, RegistrySeq: unit.RegistrySeq}
	brd, err := store.ProjectBRD(scope.registryFacts, unit.Proj)
	if err != nil {
		return preflight, pins, err
	}
	confirmed := brd.Confirmed()
	pbc, err := store.Project(unit.ID, scope.unitFacts)
	if err != nil {
		return preflight, pins, err
	}
	for _, kind := range backlogInputKinds {
		row, _ := s.backlogInput(scope, confirmed, pbc, kind)
		if kind == backlogBRDKind && confirmed == nil && brd.Latest() != nil {
			row.Version = brd.V
			row.Status, row.Reason = store.BacklogInputInvalid, "BRD 尚未提交确认，请在 BRD 页面提交"
		}
		preflight.Inputs = append(preflight.Inputs, row)
		pins.Pins = append(pins.Pins, row.BacklogInputPin)
		preflight.Ready = preflight.Ready && row.Status == store.BacklogInputReady
	}
	if preflight.Ready {
		payload, err := json.Marshal(pins)
		if err != nil {
			return preflight, pins, err
		}
		preflight.Token = artifacts.DigestOf(payload)
	}

	history, err := scope.snapshots()
	if err != nil {
		return preflight, pins, err
	}
	for _, snapshot := range history {
		freshness, changed := store.CompareBacklogInputs(snapshot.BacklogSnapshotPins, unit, preflight.Inputs)
		preflight.Snapshots = append(preflight.Snapshots, backlogSnapshotSummary{snapshot, freshness, changed})
	}
	return preflight, pins, nil
}

func (scope backlogScope) snapshots() ([]store.BacklogSnapshot, error) {
	return store.ProjectBacklogSnapshots(scope.unit, scope.registryLedger, scope.registryFacts, scope.unitFacts)
}

func (s *Server) backlogGenerationInput(scope backlogScope, job store.BacklogGeneration) (store.BacklogSnapshot, string, error) {
	preflight, _, err := s.evaluateBacklogInputs(scope)
	if err != nil {
		return store.BacklogSnapshot{}, "", err
	}
	for _, snapshot := range preflight.Snapshots {
		if snapshot.Seq != job.SnapshotSeq || snapshot.Hash != job.SnapshotHash {
			continue
		}
		switch snapshot.Freshness {
		case store.BacklogInputsCurrent:
			return snapshot.BacklogSnapshot, "", nil
		case store.BacklogInputsChanged:
			return snapshot.BacklogSnapshot, "输入已变化，请重新锁定输入、生成草稿并确认 Backlog", nil
		}
	}
	return store.BacklogSnapshot{}, "判不了：无法核对锁定快照与当前输入，请检查前置条件", nil
}

func (s *Server) lockBacklogInputs(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if !backlogDigestPattern.MatchString(in.Token) {
		return fmt.Errorf("%w：请先打开前置检查，核对当前五类输入", errBadRequest)
	}

	for range 6 {
		scope, err := s.loadBacklogScope(r)
		if err != nil {
			// 隔离实例里登记在另一本账本上，读到「不存在」多半是本实例的登记刚写进去，
			// 不是真没有这个 PBC：下一页就是幂等复用，据实回 409 并让人重试。
			if errors.Is(err, errNotFound) && s.Log.Prefix() != "" {
				writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "retryable": true})
				return nil
			}
			return err
		}
		preflight, pins, err := s.evaluateBacklogInputs(scope)
		if err != nil {
			return err
		}
		if in.Token != preflight.Token {
			message := "输入版本已变化，请重新核对前置检查"
			if !preflight.Ready {
				message = "前置检查有未就绪输入，补齐后才能锁定"
			}
			writeJSON(w, http.StatusConflict, map[string]any{"error": message, "preflight": preflight})
			return nil
		}
		// 幂等复用只在「同一份 pin」时生效：内容相同但版本被重算过（pin 的版本号/来源序号变了）
		// 仍要落一张新快照，才能对应到一次新的生成，而不是把旧的生成原样返回。
		if len(preflight.Snapshots) > 0 && preflight.Snapshots[0].Freshness == store.BacklogInputsCurrent &&
			slices.Equal(preflight.Snapshots[0].Pins, pins.Pins) {
			writeJSON(w, http.StatusOK, preflight.Snapshots[0].BacklogSnapshot)
			return nil
		}
		fact, err := s.Log.Append(r.Context(), scope.unit.ID, store.FactBacklogInputsLocked, c.Role.String(), pins,
			store.AppendCondition{
				AfterSeq: len(scope.unitFacts),
				Guard: &store.AppendGuard{
					// 凭据落在单元登记实际读到的那本账上（见 registryGuardLedger）：
					// 名字不能自己拼前缀，那样拼出来的是本实例前缀下的一本空账。
					Ledger:    scope.registryGuardLedger(s),
					AfterSeq:  len(scope.registryFacts),
					ProofType: store.FactBacklogInputsGuard,
				},
			})
		if errors.Is(err, store.ErrSnapshotChanged) {
			continue
		}
		if errors.Is(err, store.ErrGuardCommitUnknown) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "暂时无法确认快照是否已锁定，请刷新前置检查", "retryable": true,
			})
			return nil
		}
		if errors.Is(err, store.ErrAppendBusy) {
			// 两边账本都被别的事实推了一把，重试也写不进：如实说「稍后重试」，
			// 不要把内部提示（写入没有成功）直接抛给页面。
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "账本正在被其他操作更新，请重新核对前置检查后重试", "retryable": true,
			})
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, store.BacklogSnapshot{
			BacklogSnapshotPins: pins, Seq: fact.Seq, By: fact.Actor, At: fact.At, Hash: fact.Hash,
		})
		return nil
	}
	return store.ErrAppendBusy
}

func (s *Server) readBacklogSnapshotInput(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	kind := r.PathValue("kind")
	seq, err := strconv.Atoi(r.PathValue("snapshotSeq"))
	if err != nil || seq < 1 || !slices.Contains(backlogInputKinds, kind) {
		return fmt.Errorf("%w：需要快照序号和输入类别", errBadRequest)
	}
	scope, err := s.loadBacklogScope(r)
	if err != nil {
		return err
	}
	history, err := scope.snapshots()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(history, func(snapshot store.BacklogSnapshot) bool { return snapshot.Seq == seq })
	if i < 0 {
		return fmt.Errorf("%w：此 PBC 没有该输入快照", errNotFound)
	}
	snapshot := history[i]
	pins := snapshot.Pins
	i = slices.IndexFunc(pins, func(pin store.BacklogInputPin) bool { return pin.Kind == kind })
	if i < 0 {
		return fmt.Errorf("%w：此快照没有该类输入", errNotFound)
	}
	pin := pins[i]
	if scope.unit.RegistrySeq != snapshot.RegistrySeq {
		// 历史只读入口按锁定时的归属核对原件，后来复登不改写原快照。
		units, err := store.ProjectUnits(store.UpTo(scope.registryFacts, snapshot.RegistrySeq))
		if err != nil {
			return err
		}
		i := slices.IndexFunc(units.Units, func(unit store.Unit) bool {
			return unit.ID == snapshot.UnitID && unit.Proj == snapshot.ProjectID && unit.RegistrySeq == snapshot.RegistrySeq
		})
		if i < 0 {
			return fmt.Errorf("%w：找不到锁定时的 PBC 登记", errNotFound)
		}
		if err := scope.useRegistration(units.Units[i]); err != nil {
			return err
		}
	}

	content, err := s.backlogPinnedSource(scope, pin)
	if err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return nil
		}
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		store.BacklogInputPin
		Text string `json:"text"`
	}{pin, content})
	return nil
}

func (s *Server) backlogPinnedSource(scope backlogScope, pin store.BacklogInputPin) (string, error) {
	return s.readBacklogPin(scope, pin, nil)
}

func (s *Server) backlogGenerationSource(scope backlogScope, pin store.BacklogInputPin) (domain.BacklogSource, error) {
	src := domain.BacklogSource{Kind: pin.Kind, Version: pin.Version, Format: pin.Format, Digest: pin.Digest, SourceSeq: pin.SourceSeq}
	text, err := s.readBacklogPin(scope, pin, &src)
	src.Text = text
	return src, err
}

func (s *Server) readBacklogPin(scope backlogScope, pin store.BacklogInputPin, src *domain.BacklogSource) (string, error) {
	var version *store.BRDVersion
	var pbc *store.View
	var err error
	if pin.Kind == backlogBRDKind {
		facts := store.UpTo(scope.registryFacts, pin.SourceSeq)
		brd, projectErr := store.ProjectBRD(facts, scope.unit.Proj)
		if projectErr != nil {
			return "", projectErr
		}
		version = brd.Confirmed()
		// 升级前的快照直接锁定保存事实，仍按当时的版本重放原件。
		if len(facts) > 0 && facts[len(facts)-1].Type == store.FactBRDSaved {
			version = brd.Latest()
		}
	} else {
		pbc, err = store.ProjectAsOf(scope.unit.ID, scope.unitFacts, pin.SourceSeq)
	}
	if err != nil {
		return "", err
	}
	row, content := s.backlogInput(scope, version, pbc, pin.Kind)
	if row.Status != store.BacklogInputReady || row.BacklogInputPin != pin {
		reason := row.Reason
		if reason == "" {
			reason = "原件与锁定的来源或哈希不一致"
		}
		return "", fmt.Errorf("%w：无法核实快照原件：%s", store.ErrSnapshotChanged, reason)
	}
	// 仅在原件校验完成后附加内存上下文，不参与快照摘要。
	if src != nil {
		if pin.Kind == string(domain.AD) {
			if v, ok := domain.LatestVersion(pbc.Versions, domain.AD); ok && v.Structured != nil && !v.Structured.IsMacroSkeleton() {
				src.StructuredAD = v.Structured
			}
		}
		if pin.Kind == string(domain.Proto) && pin.Format == "html" {
			v, _ := domain.LatestVersion(pbc.Versions, domain.Proto)
			for _, meta := range pbc.ProtoImports {
				if meta.Seq == v.PrototypeImportSeq {
					src.ProtoSummary = domain.BuildPBCProtoSummaryFromHTML(meta.FileName, []byte(content), 4500)
					break
				}
			}
		}
	}
	return content, nil
}

func (s *Server) backlogInput(scope backlogScope, brd *store.BRDVersion, pbc *store.View, kind string) (store.BacklogInput, string) {
	row := store.BacklogInput{BacklogInputPin: store.BacklogInputPin{Kind: kind}, Location: "plan"}
	var source store.Fact
	var state, content string
	var protoRef int
	var macroSkeletonAD bool
	switch kind {
	case backlogBRDKind:
		row.Location = "brd"
		if brd != nil {
			// 新快照锁定确认事实。旧的 accepted 保存事实本身就是确认凭据。
			seq := brd.Seq
			if brd.ConfirmedSeq > 0 {
				seq = brd.ConfirmedSeq
			}
			source = scope.registryFacts[seq-1]
			row.Version, state, content = brd.V, brd.St, brd.Text
		}
	default:
		if kind == string(domain.Proto) {
			row.Location = "proto"
		}
		t := domain.Artifact(kind)
		if ver, ok := domain.LatestVersion(pbc.Versions, t); ok {
			source = scope.unitFacts[pbc.LatestArtifactFactSeq(t)-1]
			row.Version, state, content, protoRef = ver.V, ver.St, ver.MD, ver.PrototypeImportSeq
			if t == domain.AD && strings.TrimSpace(content) == "" && ver.Structured != nil {
				if ver.Structured.IsMacroSkeleton() {
					macroSkeletonAD = true
				} else {
					content = domain.EffectiveADMarkdown(ver, domain.ADMarkdownMeta{
						ProjectID: scope.unit.Proj,
						UnitID:    scope.unit.ID,
						UnitName:  scope.unit.Name,
					})
				}
			}
		}
	}
	if source.Seq == 0 {
		row.Status, row.Reason = store.BacklogInputMissing, "还没有保存该输入"
		return row, ""
	}
	row.SourceSeq, row.SourceHash = source.Seq, source.Hash
	if kind != backlogBRDKind {
		switch {
		case source.PBC != scope.unit.ID || (scope.sourceBoundary > 0 && source.Seq < scope.sourceBoundary):
			row.Status, row.Reason = store.BacklogInputInvalid, "版本来源不属于当前项目的 PBC"
			return row, ""
		case scope.unit.ScopeStartSeq > 0 && scope.sourceBoundary == 0:
			row.Status, row.Reason = store.BacklogInputUnknown, "判不了：PBC 账本缺少当前归属的登记凭据"
			return row, ""
		}
	}
	if kind == string(domain.Proto) && protoRef != 0 {
		content = s.validateBacklogPrototype(&row, pbc, scope, protoRef)
	} else {
		row.Format = "markdown"
		if content != "" {
			row.Digest = artifacts.DigestOf([]byte(content))
		}
		row.Status = store.BacklogInputReady
		if macroSkeletonAD {
			row.Status, row.Reason = store.BacklogInputInvalid, "当前 AD 仅为阶段一宏观战略骨架，请先生成 PBC 详细 AD"
		} else if !validBacklogMarkdown(content) {
			row.Status, row.Reason = store.BacklogInputInvalid, "正文为空或含有不支持的字符，需要有效的 UTF-8 Markdown"
		}
	}
	switch {
	case state == "parsing":
		row.Status, row.Reason = store.BacklogInputParsing, "最新版本仍在解析，请等待解析完成"
	case state == domain.StSuperseded || state == "invalid":
		row.Status, row.Reason = store.BacklogInputInvalid, "最新版本已失效，请保存有效的新版本"
	case row.Version == "":
		row.Status, row.Reason = store.BacklogInputInvalid, "来源记录没有版本号"
	case state != domain.StDraft && state != domain.StAccepted && state != "" && row.Status == store.BacklogInputReady:
		row.Status, row.Reason = store.BacklogInputUnknown, "判不了：账本未提供可识别的版本状态"
	}
	return row, content
}

func validBacklogMarkdown(content string) bool {
	if !utf8.ValidString(content) || strings.TrimSpace(strings.TrimPrefix(content, "\ufeff")) == "" {
		return false
	}
	return !strings.ContainsFunc(content, func(r rune) bool {
		return unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n'
	})
}

func (s *Server) validateBacklogPrototype(row *store.BacklogInput, pbc *store.View, scope backlogScope, seq int) string {
	row.Format = "html"
	row.Status = store.BacklogInputInvalid
	if seq < 1 || seq > row.SourceSeq {
		row.Reason = "原型原件引用与版本顺序不一致"
		return ""
	}
	i := slices.IndexFunc(pbc.ProtoImports, func(meta store.PrototypeImport) bool { return meta.Seq == seq })
	if i < 0 {
		row.Status, row.Reason = store.BacklogInputUnknown, "判不了：账本缺少原型原件记录"
		return ""
	}
	meta := pbc.ProtoImports[i]
	// 收敛会引用原上传事实，后续版本号可以不同，原件归属仍须能核对。
	switch {
	case seq < scope.sourceBoundary || meta.ProjectID != scope.unit.Proj || meta.DeliveryVersion == "":
		row.Reason = "原型原件不属于当前项目的 PBC 交付版本"
	case meta.MediaType != "text/html" || !strings.EqualFold(path.Ext(meta.FileName), ".html") || !backlogDigestPattern.MatchString(meta.Digest):
		row.Reason = "原型原件格式或内容哈希记录无效"
	case meta.Size < 1 || meta.Size > prototypeFileLimit:
		row.Reason = "原型原件大小记录无效"
	case s.Pipe == nil || s.Pipe.Store == nil:
		row.Status, row.Reason = store.BacklogInputUnknown, "判不了：原型原件仓库不可用"
	default:
		data, err := s.Pipe.Store.Get(meta.Digest)
		if errors.Is(err, artifacts.ErrDigestMismatch) {
			row.Reason = "原型原件内容与记录的哈希不一致"
			return ""
		}
		if err != nil {
			row.Status, row.Reason = store.BacklogInputUnknown, "判不了：无法读取原型原件"
			return ""
		}
		row.Digest = meta.Digest
		if int64(len(data)) != meta.Size || !validPrototypeHTML(data) {
			row.Reason = "原型原件大小不符或不是有效的 UTF-8 HTML"
			return ""
		}
		row.Status = store.BacklogInputReady
		return string(data)
	}
	return ""
}
