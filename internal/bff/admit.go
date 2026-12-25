package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// admitInput 把账本投影翻译成准入的判据。
//
// 这一层刻意薄：domain.Admit 不碰 IO，能不能判对，全看这里把哪些事实
// 递了进去。所以每条判据都要指明来源——
//
//	验收口径 ← 工作项自己写的 accept[]；没有才退到单元里「手动编辑」的 AT / PRD
//	数据范围 ← 工作项自己写的 data[]
//	责任人   ← 工作项自己写的 acceptBy / complyBy
//	范围边界 ← 有没有 task 挂在它下面
//	上下文   ← parent，或单元有没有 Backlog 制品
//
// 机器生成的 PRD / AT 不算人的验收口径：它们的正文是 codegen 照着标题套的模板，
// 拿它当门槛证据，等于「准入自己给自己发合格证」。
func (s *Server) admitInput(v *store.View, it *store.Item) domain.AdmitInput {
	in := domain.AdmitInput{
		ID: it.ID, Title: it.Title, Type: it.Type, Kind: it.Kind, Parent: it.Parent,
		Accept: it.Accept, Data: it.Data,
		AcceptBy: it.AcceptBy, ComplyBy: it.ComplyBy,
	}

	// 有没有拆到 task：这个单元的 items 在 v.Items 里。
	for _, x := range v.Items {
		if x.Parent == it.ID {
			in.HasTaskBreakdown = true
			break
		}
	}
	in.HasBacklog = domain.Latest(v.Versions, domain.Backlog) != ""

	// 人写下或已显式接受的外部导入验收口径：AT 优先，其次 PRD；
	// 在线编辑、文件上传、手动导入，以及经人接受确认（St=accepted）的 WorkBuddy 导入版本均有效；
	// 未接受的 WorkBuddy 草稿不直接放行，留进 ExternalDraftPending 在拒绝时点名提醒。
	if it.Repair == nil {
		atMD, hasAT := admitAcceptText(v.Versions, domain.AT)
		prdMD, hasPRD := admitAcceptText(v.Versions, domain.PRD)
		if hasAT {
			in.HumanAcceptText, in.HumanAcceptFrom = atMD, "AT"
			if hasPRD {
				in.FallbackHumanAcceptText, in.FallbackHumanAcceptFrom = prdMD, "PRD"
			}
		} else if hasPRD {
			in.HumanAcceptText, in.HumanAcceptFrom = prdMD, "PRD"
		}
	}

	// AD 只用来核「声明的表与设计对不对得上」；哪一版都行，最新的最接近现状。
	if vs := v.Versions[domain.AD]; len(vs) > 0 {
		in.ADText = strings.TrimSpace(vs[len(vs)-1].MD)
	}

	// AI 生成但未确认的 PRD / AD / AT：它们不是人工口径（IsManualSource 为 false），
	// 准入本来就不会采用；这里只把「有这类草稿」带给 domain，拒绝时点名是哪一份
	// （Gitee #IL2RJF）。按依赖序给，先 PRD 再 AD 再 AT。
	in.AIDraftPending = aiDraftPending(v.Versions)
	in.ExternalDraftPending = externalDraftPending(v.Versions)
	return in
}

// aiDraftPending 列出单元里「AI 生成、还是草稿」的 PRD / AD / AT。
//
// 只认最新一版：更早的 AI 草稿已经被新版本取代，提它只会让人困惑。
func aiDraftPending(versions map[domain.Artifact][]domain.Version) []domain.Artifact {
	var out []domain.Artifact
	for _, t := range []domain.Artifact{domain.PRD, domain.AD, domain.AT} {
		cur, ok := domain.LatestVersion(versions, t)
		if !ok || cur.Source != domain.SourceAIDraft || cur.St != domain.StDraft {
			continue
		}
		out = append(out, t)
	}
	return out
}

// externalDraftPending 列出单元里「WorkBuddy 外部导入、仍停留在草稿」的 PRD / AT。
func externalDraftPending(versions map[domain.Artifact][]domain.Version) []domain.Artifact {
	var out []domain.Artifact
	for _, t := range []domain.Artifact{domain.PRD, domain.AT} {
		cur, ok := domain.LatestVersion(versions, t)
		if !ok || cur.Source != domain.SourceWorkBuddy || cur.St != domain.StDraft {
			continue
		}
		out = append(out, t)
	}
	return out
}

// admitAcceptText 取可供准入核验的最新有效验收口径：
// 1. 人工维护版本（domain.IsManualSource）；
// 2. WorkBuddy 导入且已经人显式接受（St == domain.StAccepted）的版本。
// 保持 domain.IsManualSource(SourceWorkBuddy) == false 不变，未确认的外部草稿绝不绕过准入。
func admitAcceptText(versions map[domain.Artifact][]domain.Version, t domain.Artifact) (string, bool) {
	vs := versions[t]
	for i := len(vs) - 1; i >= 0; i-- {
		v := vs[i]
		if domain.IsManualSource(v.Source) || (v.Source == domain.SourceWorkBuddy && v.St == domain.StAccepted) {
			if md := strings.TrimSpace(v.MD); md != "" {
				return md, true
			}
		}
	}
	return "", false
}

// manualText 取指定制品「人工维护」的最新一版正文。
//
// 判据为 domain.IsManualSource（覆盖手动编辑、手动上传、手动导入）；生成与重算的版本
// 都是模板产物，不能拿来证明人的意图。
func manualText(versions map[domain.Artifact][]domain.Version, t domain.Artifact) (string, bool) {
	vs := versions[t]
	for i := len(vs) - 1; i >= 0; i-- {
		if domain.IsManualSource(vs[i].Source) {
			if md := strings.TrimSpace(vs[i].MD); md != "" {
				return md, true
			}
		}
	}
	return "", false
}

// admitInputs 是 POST /api/items/{id}/inputs：补准入输入。
//
// 准入拒绝之后，账本必须留一条「补哪」可走的路，否则提示是空的。
// 能补的只有三项硬项的输入（验收口径 / 数据范围 / 责任人）——
// 范围边界和上下文齐备不在这里补，它们靠 project 的拆解与制品，
// 补一个字段并不能让它们成真。
//
// 权限挂在 ActBacklog（BA）：这些是需求本身的内容，不是交付动作。
func (s *Server) admitInputs(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	var in struct {
		Accept   []string `json:"accept"`
		Data     []string `json:"data"`
		AcceptBy string   `json:"acceptBy"`
		ComplyBy string   `json:"complyBy"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Accept, in.Data = cleanInputs(in.Accept), cleanInputs(in.Data)
	in.AcceptBy = strings.TrimSpace(in.AcceptBy)
	in.ComplyBy = strings.TrimSpace(in.ComplyBy)
	if len(in.Accept) == 0 && len(in.Data) == 0 && in.AcceptBy == "" && in.ComplyBy == "" {
		return fmt.Errorf("%w：没给任何要补的输入（accept / data / acceptBy / complyBy）", errBadRequest)
	}
	if _, err := s.applyItemInputs(r, c, in.Accept, in.Data, in.AcceptBy, in.ComplyBy); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": c.ItemID})
	return nil
}

// cleanInputs 去掉空白项并去重（保序）。同一张表写两遍不是两项声明。
func cleanInputs(xs []string) []string {
	out := make([]string, 0, len(xs))
	seen := map[string]bool{}
	for _, x := range xs {
		x = strings.TrimSpace(x)
		if x == "" || seen[x] {
			continue
		}
		seen[x] = true
		out = append(out, x)
	}
	return out
}

func admissionReasons(adm domain.AdmitResult) []string {
	reasons := make([]string, 0, len(adm.Reasons))
	for _, reason := range adm.Reasons {
		reasons = append(reasons, fmt.Sprintf("%s：%s；找 %s；%s", reason.Label, reason.Missing, reason.Ask, reason.Fix))
	}
	return reasons
}
