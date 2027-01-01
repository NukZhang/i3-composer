package bff

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 单元制品的「接受」入口（Gitee #IL41ZO / #IL3GBL B5）。
//
// 在这之前账本上 `artifact.accepted` 只有一条写入路径：提交树（commit.created 的
// 「提交即接受」）。AI 草稿（Source=AI 生成）与人工草稿在网页上都没有「以这一版为当前版」
// 的显式动作，于是 AI 生成永远停在 draft，进不了准入。
//
// 这里补的是那一个显式动作，也是对话工作台 accept_artifact 工具唯一复用的业务实现：
//   - 权限与保存草稿同一张表（actFor：PRD→prd、AD→acceptProto、AT→acceptAT），
//     且必须是签名会话；越权在落账之前返回，账本不多一条事实。
//   - 只接受「草稿」：已接受的同号版本按幂等处理，被取代（superseded）的版本明确拒绝
//     并点名当前最新版；不拿旧版本悄悄顶替当前口径。
//   - 前置按制品依赖判：AD 与 AT 均需已接受的 PRD（两段式 AD 流程允许先补齐并接受
//     PRD 与 AT，再基于 PRD/AT 生成 PBC 详细 AD，不再要求接受 AT 前先有已接受的 AD）。
//     AT 接受同时校验解析质量（AnalyzeATTemplate），阻断 0 条可用用例或解析阻断草稿。
//     判据与 AI 生成、准入同源（acceptedArtifact），不另立一套。
//   - 接受不改来源：AI 草稿被接受后 Source 仍是「AI 生成」，它只是「当前版」，
//     并没有变成人写下的口径（domain.IsManualSource 仍为 false）。
const artifactAcceptBodyLimit = 8 << 10

// artifactAcceptReasonLimit 限制接受理由的长度：它进版本的 Note，
// 版本线列表要把 Note 整段读出来给人看，太长会把一版压成一段墙。
const artifactAcceptReasonLimit = 240

// acceptArtifactKind 是对外开放的接受范围。BRD 走项目的 brd/versions/{v}/confirm，
// 代码随提交进入，都不在这里。
func acceptArtifactKind(t domain.Artifact) bool {
	switch t {
	case domain.PRD, domain.AD, domain.AT:
		return true
	}
	return false
}

func acceptArtifactKindList() string {
	return strings.Join([]string{string(domain.PRD), string(domain.AD), string(domain.AT)}, " / ")
}

// artifactAcceptCheck 是「这一版现在能不能接受」的判定结果。
//
// 它被 HTTP 处理器与 Super Agent 工具共用：两处各写一份判据，迟早会出现
// 「页面能接受、对话里不能」这种同一件事两种说法。
type artifactAcceptCheck struct {
	// Version 是命中的那一版；Found=false 时为零值。
	Version domain.Version
	Found   bool
	// Accepted 表示这一版已经是当前接受版本（幂等，不需要再落事实）。
	Accepted bool
	// Blocked 是拒绝原因；空串表示可以接受。
	Blocked string
}

// checkArtifactAccept 只读判定，不写任何东西。
func checkArtifactAccept(v *store.View, t domain.Artifact, version string) artifactAcceptCheck {
	version = strings.TrimSpace(version)
	ver, ok := domain.Find(v.Versions, t, version)
	if !ok {
		return artifactAcceptCheck{Blocked: fmt.Sprintf("%s 没有版本 %s", artifactAction(t), version)}
	}
	out := artifactAcceptCheck{Version: ver, Found: true}
	switch ver.St {
	case domain.StAccepted:
		out.Accepted = true
		return out
	case domain.StDraft:
	default:
		latest := domain.Latest(v.Versions, t)
		out.Blocked = fmt.Sprintf("%s %s 已被更新的版本取代（当前最新 %s），请重新选择要接受的版本", artifactAction(t), version, latest)
		return out
	}
	if t == domain.AD && strings.TrimSpace(ver.MD) == "" && ver.Structured != nil && ver.Structured.IsMacroSkeleton() {
		out.Blocked = fmt.Sprintf("AD %s 仅为阶段一宏观战略骨架，请先生成 PBC 详细 AD 再接受", version)
		return out
	}
	if strings.TrimSpace(ver.MD) == "" && len(ver.Files) == 0 && !(t == domain.AD && ver.Structured != nil && !ver.Structured.IsMacroSkeleton()) {
		out.Blocked = fmt.Sprintf("%s %s 没有正文，先把内容补齐再接受", artifactAction(t), version)
		return out
	}
	// 前置按依赖序判：先把「缺哪一版」说清，再让人去补，而不是只说一句条件不满足。
	// 两段式 AD 流程中，AT 只需已有已接受的 PRD 即可接受（不再强制要求先有已接受的 AD），
	// 下游 AD 授权、构建与打 tag 仍保留各自原有门禁。
	var need []string
	if t == domain.AD || t == domain.AT {
		if _, ok := acceptedArtifact(v, domain.PRD, ""); !ok {
			need = append(need, "已接受的 PRD")
		}
	}
	if len(need) > 0 {
		out.Blocked = fmt.Sprintf("接受 %s %s 之前需要先有 %s；当前 %s", artifactAction(t), version,
			strings.Join(need, " 与 "), acceptedSummary(v, t))
		return out
	}
	// AT 接受前执行确定性格式解析校验，阻断 0 条可用用例或解析错误草稿成为当前生效版。
	if t == domain.AT && strings.TrimSpace(ver.MD) != "" {
		rep := domain.AnalyzeATTemplate(ver.MD, ver.File)
		if !rep.Ready || rep.Counts.Checks == 0 {
			reason := strings.TrimSpace(rep.Summary)
			for _, iss := range rep.Issues {
				if iss.Severity == domain.ADSeverityBlock && strings.TrimSpace(iss.Text) != "" {
					reason = strings.TrimSpace(iss.Text)
					break
				}
			}
			if reason == "" {
				reason = "未识别出可用验收用例"
			}
			out.Blocked = fmt.Sprintf("AT %s 格式解析未通过，不能接受：%s", version, reason)
		}
	}
	return out
}

// acceptedSummary 写清上游目前是什么状态，供拒绝原因原样转述。
func acceptedSummary(v *store.View, t domain.Artifact) string {
	part := func(x domain.Artifact) string {
		if ver, ok := acceptedArtifact(v, x, ""); ok {
			return fmt.Sprintf("%s %s 已接受", artifactAction(x), ver)
		}
		return fmt.Sprintf("%s 还没有已接受版本", artifactAction(x))
	}
	switch t {
	case domain.AD, domain.AT:
		return part(domain.PRD)
	}
	return ""
}

// acceptNote 记下这次接受「接受的是哪一版、原本是谁写的」。
//
// 来源不进 Note 就被 Source 字段盖住了：AI 草稿被人接受之后，账本上只看 St=accepted
// 会以为是人工口径。Note 是给人读的那一句，Source 仍然是机器判定的那一项。
func acceptNote(ver domain.Version, reason string) string {
	note := "接受 " + string(ver.T) + " " + ver.V
	if ver.Source == domain.SourceAIDraft {
		note += "（AI 生成草稿，接受后仍不是人工口径）"
	} else if ver.Source != "" {
		note += "（来源 " + ver.Source + "）"
	}
	if r := strings.TrimSpace(reason); r != "" {
		note += "：" + r
	}
	return note
}

// acceptArtifact 处理 POST /api/artifacts/accept?pbc=<单元>[&proj=<项目>]。
func (s *Server) acceptArtifact(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	var in struct {
		Artifact string `json:"artifact"`
		Version  string `json:"version"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, artifactAcceptBodyLimit)).Decode(&in); err != nil {
		return fmt.Errorf("%w：请求体应为 JSON 对象（artifact / version / reason）：%v", errBadRequest, err)
	}
	t := domain.Artifact(strings.ToLower(strings.TrimSpace(in.Artifact)))
	if !acceptArtifactKind(t) {
		return fmt.Errorf("%w：接受制品只支持 %s", errBadRequest, acceptArtifactKindList())
	}
	if err := c.require(actFor(t)); err != nil {
		return err
	}
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	unit, err := s.registeredUnit(r.Context(), c.PBC)
	if err != nil {
		return err
	}
	if proj := strings.TrimSpace(r.URL.Query().Get("proj")); proj != "" && proj != unit.Proj {
		return fmt.Errorf("%w：单元 %s 属于项目 %s，不属于 %s", errBadRequest, unit.ID, unit.Proj, proj)
	}
	version := strings.TrimSpace(in.Version)
	if version == "" {
		return fmt.Errorf("%w：需要给出要接受的版本（version），不接受「默认最新」", errBadRequest)
	}
	in.Reason = strings.TrimSpace(in.Reason)
	// 理由进版本的 Note，版本线列表会整段读出来给人看：超长直接拒绝并说明上限，
	// 不静默截断——截断之后人写下的那句话就变了。
	if r := []rune(in.Reason); len(r) > artifactAcceptReasonLimit {
		return fmt.Errorf("%w：接受理由不能超过 %d 字（收到 %d 字）", errBadRequest, artifactAcceptReasonLimit, len(r))
	}

	// 读完 → 判 → 落链走同一个游标重试：期间有人保存了新版本，这次接受就作废重判。
	for range 6 {
		facts, err := s.Log.Load(r.Context(), c.PBC)
		if err != nil {
			return err
		}
		v, err := store.Project(c.PBC, facts)
		if err != nil {
			return err
		}
		check := checkArtifactAccept(v, t, version)
		if !check.Found {
			return fmt.Errorf("%w：%s", errNotFound, check.Blocked)
		}
		if check.Blocked != "" {
			return fmt.Errorf("%w：%s", errBadRequest, check.Blocked)
		}
		if check.Accepted {
			// 幂等：重复接受同一版只回原结论，不追加第二条事实。
			writeJSON(w, http.StatusOK, artifactAcceptResponse(check.Version, true))
			return nil
		}
		accepted := check.Version
		accepted.St = domain.StAccepted
		accepted.At = nowStamp()
		accepted.By = c.Role.String()
		accepted.Note = acceptNote(check.Version, in.Reason)
		if t == domain.AD && strings.TrimSpace(accepted.MD) == "" && accepted.Structured != nil && !accepted.Structured.IsMacroSkeleton() {
			accepted.MD = domain.EffectiveADMarkdown(accepted, domain.ADMarkdownMeta{
				ProjectID: unit.Proj,
				UnitID:    unit.ID,
				UnitName:  unit.Name,
				Version:   accepted.V,
				By:        accepted.By,
				At:        accepted.At,
			})
		}
		if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactAccepted, c.Role.String(), accepted,
			store.AppendCondition{AfterSeq: len(facts)}); err != nil {
			if errors.Is(err, store.ErrSnapshotChanged) {
				continue
			}
			return err
		}
		s.publish(c.PBC, "artifact.accepted", map[string]any{"artifact": string(t), "version": accepted.V})
		s.TriggerDefaultGitLabDocSync(c.PBC, c.Role.String(), fmt.Sprintf("同步已接受 %s %s", artifactAction(t), accepted.V))
		writeJSON(w, http.StatusOK, artifactAcceptResponse(accepted, false))
		return nil
	}
	return store.ErrAppendBusy
}

// artifactAcceptResponse 是接受接口与工具共用的回执形状。
func artifactAcceptResponse(ver domain.Version, already bool) map[string]any {
	return map[string]any{
		"artifact":   ver.T,
		"version":    ver.V,
		"st":         ver.St,
		"source":     ver.Source,
		"by":         ver.By,
		"at":         ver.At,
		"already":    already,
		"aiDraft":    ver.Source == domain.SourceAIDraft,
		"humanInput": domain.IsManualSource(ver.Source),
	}
}
