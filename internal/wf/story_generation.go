package wf

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func deliveryGenerationInput(unit UnitInfo, in Input, v *store.View, facts []store.Fact) (GenerationInput, error) {
	current := generationInput(unit, in, v)
	if in.OrdinaryStart == nil || !in.RunSpecStages || in.Mode != "fast" || documentChange(in.Type) || unit.Kind != string(domain.KindPBC) {
		return current, nil
	}
	seq := in.OrdinaryStart.AfterSeq
	if seq < 0 || seq > len(facts) {
		return current, fmt.Errorf("无法重放 Story 发起时的材料版本")
	}
	frozen, err := store.ProjectAsOf(in.PBC, facts, seq)
	if err != nil {
		return current, err
	}
	ad, _ := domain.LatestVersion(frozen.Versions, domain.AD)
	adText := ad.MD
	if strings.TrimSpace(adText) == "" {
		adText = current.ADText
	}
	decision := domain.ResolveUnitStack(domain.StackResolveInput{
		Profile:              unit.Profile,
		ADText:               adText,
		ADContract:           current.ADContract,
		ExistingFilePaths:    current.ExistingStackFiles,
		ExistingIsGoScaffold: current.ExistingIsGoScaffold,
	})
	if decision.Stack != domain.UnitStackJavaVue {
		return current, nil
	}
	// 仅在冻结材料确实触发托管 Story 清单/V4/V5 契约生成器时才组装 StoryGenerationInput；
	// 普通首次生成（无 i3-pbc-v4/v5/i3-java-list 契约块且无既有托管清单）直接走企业标准 Java V5 路径，
	// 彻底避免因未上传 HTML 原型而在 ValidateJavaListSources 被误阻断（#IL7NPK）。
	if !HasJavaStoryContractTrigger(unit, in.ItemID, frozen) {
		return current, nil
	}
	for _, t := range []domain.Artifact{domain.PRD, domain.AD, domain.Proto, domain.AT, domain.Backlog} {
		before, _ := domain.LatestVersion(frozen.Versions, t)
		after, _ := domain.LatestVersion(v.Versions, t)
		if before.MD != after.MD || before.PrototypeImportSeq != after.PrototypeImportSeq {
			return current, fmt.Errorf("Story 发起后 %s 材料已变化，请重新发起以固定新版本", t)
		}
	}
	if live, original := v.Items[in.ItemID], frozen.Items[in.ItemID]; live == nil || original == nil ||
		live.Title != original.Title || !slices.Equal(live.Accept, original.Accept) || !slices.Equal(live.Data, original.Data) {
		return current, fmt.Errorf("所选 Story 的输入在发起后变化，请重新发起")
	}
	input := JavaStoryGenerationInput(unit, in.ItemID, frozen)
	if !reflect.DeepEqual(current.ADContract, input.ADContract) {
		return current, fmt.Errorf("Story 发起后已确认的 AD 契约发生变化，请重新发起")
	}
	return input, nil
}

// HasJavaStoryContractTrigger 判断单元是否真正具备托管 Story 生成器（i3-pbc-v5 / i3-pbc-v4 /
// i3-java-list / 已有托管清单 / 历史 GZW 模板迁移 / 签名源直读）的触发条件（#IL7NPK）。
// 常规首次生成与 AI 自动整改在未命中此条件时不再强闯 JavaStoryCode，避免因缺少冻结 HTML 原型而误阻断。
func HasJavaStoryContractTrigger(unit UnitInfo, itemID string, v *store.View) bool {
	if v == nil {
		return false
	}
	codeVer, _ := domain.LatestVersion(v.Versions, domain.Code)
	if codegen.HasJavaStoryFiles(codeVer.Files) {
		return true
	}
	for _, earlier := range v.Versions[domain.Code] {
		if (earlier.Source == "生成" || earlier.Source == "重算") && codegen.IsLegacyJavaTemplate(earlier.Files) {
			return true
		}
	}
	atVer, _ := domain.LatestVersion(v.Versions, domain.AT)
	if strings.Contains(atVer.MD, "```i3-pbc-v5") ||
		strings.Contains(atVer.MD, "```i3-pbc-v4") ||
		strings.Contains(atVer.MD, codegen.JavaListFence) {
		return true
	}
	// 兼容无专用代码块但完整具备签名源阶段清单规则与上传 HTML 原型的既有验收场景（story_signed_source_test）。
	protoVer, hasProto := domain.LatestVersion(v.Versions, domain.Proto)
	if !hasProto || protoVer.PrototypeImportSeq <= 0 {
		return false
	}
	prdVer, hasPRD := domain.LatestVersion(v.Versions, domain.PRD)
	adVer, hasAD := domain.LatestVersion(v.Versions, domain.AD)
	if !hasPRD || !hasAD || prdVer.Source == "生成" || prdVer.Source == "重算" || atVer.Source == "生成" || atVer.Source == "重算" {
		return false
	}
	item := v.Items[itemID]
	if item == nil || len(item.Accept) == 0 {
		return false
	}
	backlogVer, _ := domain.LatestVersion(v.Versions, domain.Backlog)
	_, signed, err := codegen.JavaListPhaseRules(codegen.JavaListSources{
		Story:   itemID,
		Accept:  item.Accept,
		PRD:     prdVer.MD,
		AD:      adVer.MD,
		AT:      atVer.MD,
		Backlog: javaStoryBacklogExcerpt(backlogVer.MD, itemID),
	})
	return err == nil && signed
}

// JavaStoryGenerationInput reads business material and the code base from one
// ledger projection. Both first delivery and rework use the same view contract.
func JavaStoryGenerationInput(unit UnitInfo, itemID string, v *store.View) GenerationInput {
	in := generationInput(unit, Input{ItemID: itemID}, v)
	in.ProtoDigest, in.ProtoFileName = "", ""
	story := &StoryGenerationInput{ID: itemID, Versions: map[string]string{"ledgerSeq": strconv.Itoa(v.Seq)}}
	in.Story = story
	if item := v.Items[itemID]; item != nil {
		in.Title, in.Change, story.Data = item.Title, item.Type, slices.Clone(item.Data)
		encoded, _ := json.Marshal(struct {
			Title        string
			Accept, Data []string
		}{item.Title, item.Accept, item.Data})
		story.Versions["storyInput"] = fmt.Sprintf("%x", sha256.Sum256(encoded))
	}
	for _, t := range []domain.Artifact{domain.PRD, domain.AD, domain.Proto, domain.AT, domain.Backlog, domain.Code} {
		version, found := domain.LatestVersion(v.Versions, t)
		if !found {
			continue
		}
		story.Versions[string(t)] = version.V
		switch t {
		case domain.PRD:
			if version.Source != "生成" && version.Source != "重算" {
				story.PRD = version.MD
			}
		case domain.AT:
			if version.Source != "生成" && version.Source != "重算" {
				story.AT = version.MD
			}
		case domain.Backlog:
			story.Backlog = javaStoryBacklogExcerpt(version.MD, itemID)
		case domain.Code:
			story.BaseCode = version.Files
			if version.Source == "生成" && codegen.IsScaffoldRuntime(version.Files["main.go"]) {
				story.BaseCode = nil
			}
			for _, earlier := range v.Versions[domain.Code] {
				if (earlier.Source == "生成" || earlier.Source == "重算") && codegen.IsLegacyJavaTemplate(earlier.Files) {
					story.LegacyOrigin = earlier.Files
					break
				}
			}
		case domain.Proto:
			// 历史导入并不属于当前原型版本，不能代替该版本缺失的原件。
			for _, imp := range v.ProtoImports {
				if version.PrototypeImportSeq > 0 && imp.Seq == version.PrototypeImportSeq && imp.MediaType == "text/html" {
					in.ProtoDigest, in.ProtoFileName = imp.Digest, imp.FileName
					story.Versions["protoDigest"] = imp.Digest
					break
				}
			}
		}
	}
	for _, commit := range v.Commits {
		code, _ := domain.Find(v.Versions, domain.Code, commit.Tree[domain.Code])
		if (commit.Tag != "" || commit.Digest != "" || v.Builds[commit.No] != "") && codegen.IsLegacyJavaTemplate(code.Files) {
			story.LegacyDeployed = true
		}
	}
	return in
}

func javaStoryBacklogExcerpt(markdown, story string) string {
	var out []string
	for line := range strings.SplitSeq(markdown, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") {
			if len(out) > 0 {
				break
			}
			title := strings.Fields(strings.TrimLeft(trim, "# "))
			if len(title) > 0 && strings.Trim(title[0], "`[]:：") == story {
				out = append(out, line)
			}
		} else if len(out) > 0 {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func keepStoryCode(version domain.Version, input GenerationInput, change string) bool {
	if version.T != domain.Code || !codegen.HasJavaStoryFiles(version.Files) {
		return false
	}
	if documentChange(change) || input.Story == nil {
		return true
	}
	return codegen.JavaStoryPrepared(version.Files, input.Story.ID, input.Story.Versions)
}
