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
	if !codegen.IsJavaVueStack(ad.MD) && !codegen.IsJavaVueStack(current.ADText) {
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
