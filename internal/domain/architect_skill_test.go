package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// 系统架构师 Skill 的自守卫（Gitee #IL48ZS T9）。
//
// 三组断言：
//   - 技能里的版本三元组与代码常量一致（改一个数字就红）；
//   - references/stages.json 与 adDesignStageSpecs / ADDesignStageAllowedBlocks 逐字段一致；
//   - 技能目录的内容摘要与 ArchitectSkillDigest 一致（技能改了就必须换版本与摘要）。
//
// 另外扫描技能目录里的绝对路径与个人目录：技能要被单独拷走执行，出现
// 「/Users/…」这类路径就说明它依赖了这台机器。

// skillRoot 是技能目录（从 internal/domain 往上两层是仓库根）。
const skillRoot = "../../" + ArchitectSkillDir

// TestArchitectSkillVersionMatchesCode 是版本三元组的自守卫。
func TestArchitectSkillVersionMatchesCode(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(skillRoot, "VERSION"))
	if err != nil {
		t.Fatalf("读取技能 VERSION 失败：%v", err)
	}
	v := ParseArchitectSkillVersion(string(raw))
	if v.SkillVersion != ArchitectSkillVersion {
		t.Fatalf("技能版本不一致：VERSION=%q，代码常量=%q", v.SkillVersion, ArchitectSkillVersion)
	}
	if v.SpecVersion != ADDesignSpecVersion {
		t.Fatalf("规范版本不一致：VERSION=%q，ADDesignSpecVersion=%q", v.SpecVersion, ADDesignSpecVersion)
	}
	want := "2"
	if got := itoa(ADContractSchemaVersion); v.SchemaVersion != want {
		t.Fatalf("schema 版本不一致：VERSION=%q，ADContractSchemaVersion=%s", v.SchemaVersion, got)
	}
	if v.SchemaFile != "docs/ad-design-model-v2.schema.json" {
		t.Fatalf("schema 文件路径要写仓库相对路径：%q", v.SchemaFile)
	}
	// SKILL.md 里出现的版本三元组也必须与 VERSION 一致：两处各写一份，只改一处就会
	// 出现「文档说 1.0.1、VERSION 说 1.0.0」。
	skill, err := os.ReadFile(filepath.Join(skillRoot, "SKILL.md"))
	if err != nil {
		t.Fatalf("读取 SKILL.md 失败：%v", err)
	}
	for _, want := range []string{v.SkillVersion, ADDesignSpecVersion} {
		if !strings.Contains(string(skill), want) {
			t.Fatalf("SKILL.md 没有写出 %q：文档里的版本块与 VERSION 必须一致", want)
		}
	}
}

// TestArchitectSkillStagesMatchRegistry 盯住技能里的阶段表与代码登记表一致。
//
// 它比对的不是文案：阶段码、提示模板版本、输入/输出 Schema 标识、必产块、承接块、
// 允许块、修正轮上限，逐字段比。技能是「代码的说明」，说明写错了比没有说明更糟。
func TestArchitectSkillStagesMatchRegistry(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(skillRoot, "references", "stages.json"))
	if err != nil {
		t.Fatalf("读取 references/stages.json 失败：%v", err)
	}
	var doc struct {
		SpecVersion  string `json:"specVersion"`
		MaxFixRounds int    `json:"maxFixRounds"`
		Stages       []struct {
			Stage          string   `json:"stage"`
			Name           string   `json:"name"`
			NeedsModel     bool     `json:"needsModel"`
			PromptVersion  string   `json:"promptVersion"`
			InputSchema    string   `json:"inputSchema"`
			OutputSchema   string   `json:"outputSchema"`
			RequiredBlocks []string `json:"requiredBlocks"`
			CarriedBlocks  []string `json:"carriedBlocks"`
			AllowedBlocks  []string `json:"allowedBlocks"`
			MaxFixRounds   int      `json:"maxFixRounds"`
		} `json:"stages"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("stages.json 不是合法 JSON：%v", err)
	}
	if doc.SpecVersion != ADDesignSpecVersion {
		t.Fatalf("stages.json 的 specVersion=%q，应为 %q", doc.SpecVersion, ADDesignSpecVersion)
	}
	if doc.MaxFixRounds != ADDesignMaxFixRounds {
		t.Fatalf("stages.json 的 maxFixRounds=%d，应为 %d", doc.MaxFixRounds, ADDesignMaxFixRounds)
	}
	order := ADDesignStageOrder()
	if len(doc.Stages) != len(order) {
		t.Fatalf("技能写了 %d 个阶段，代码登记了 %d 个", len(doc.Stages), len(order))
	}
	for i, want := range order {
		spec, ok := ADDesignStageSpecOf(want)
		if !ok {
			t.Fatalf("代码里没有阶段 %s", want)
		}
		got := doc.Stages[i]
		if got.Stage != spec.Stage {
			t.Fatalf("第 %d 个阶段码：技能=%q 代码=%q", i, got.Stage, spec.Stage)
		}
		if got.Name != ADDesignStageName(spec.Stage) {
			t.Fatalf("阶段 %s 的中文名：技能=%q 代码=%q", spec.Stage, got.Name, ADDesignStageName(spec.Stage))
		}
		if got.NeedsModel != spec.NeedsModel {
			t.Fatalf("阶段 %s 的 needsModel：技能=%v 代码=%v", spec.Stage, got.NeedsModel, spec.NeedsModel)
		}
		if got.PromptVersion != spec.PromptVersion {
			t.Fatalf("阶段 %s 的提示模板版本：技能=%q 代码=%q", spec.Stage, got.PromptVersion, spec.PromptVersion)
		}
		if got.InputSchema != spec.InputSchema || got.OutputSchema != spec.OutputSchema {
			t.Fatalf("阶段 %s 的 Schema 标识：技能=%q/%q 代码=%q/%q", spec.Stage,
				got.InputSchema, got.OutputSchema, spec.InputSchema, spec.OutputSchema)
		}
		if strings.Join(got.RequiredBlocks, ",") != strings.Join(spec.RequiredBlocks, ",") {
			t.Fatalf("阶段 %s 的必产块：技能=%v 代码=%v", spec.Stage, got.RequiredBlocks, spec.RequiredBlocks)
		}
		if strings.Join(got.CarriedBlocks, ",") != strings.Join(spec.CarriedBlocks, ",") {
			t.Fatalf("阶段 %s 的承接块：技能=%v 代码=%v", spec.Stage, got.CarriedBlocks, spec.CarriedBlocks)
		}
		if strings.Join(got.AllowedBlocks, ",") != strings.Join(ADDesignStageAllowedBlocks(spec.Stage), ",") {
			t.Fatalf("阶段 %s 的允许块：技能=%v 代码=%v", spec.Stage, got.AllowedBlocks,
				ADDesignStageAllowedBlocks(spec.Stage))
		}
		if got.MaxFixRounds != spec.MaxFixRounds {
			t.Fatalf("阶段 %s 的修正轮上限：技能=%d 代码=%d", spec.Stage, got.MaxFixRounds, spec.MaxFixRounds)
		}
	}
}

// TestArchitectSkillDigestMatchesContent 盯住技能摘要：内容改了不换常量就红。
func TestArchitectSkillDigestMatchesContent(t *testing.T) {
	got, err := ComputeSkillDigest(skillRoot)
	if err != nil {
		t.Fatalf("计算技能摘要失败：%v", err)
	}
	if got != ArchitectSkillDigest {
		t.Fatalf("技能内容摘要与代码常量不一致：实际=%s 常量=%s\n"+
			"技能改了就要同步 ArchitectSkillDigest、VERSION 与 internal/seed/agents.json 里的提示词摘要", got, ArchitectSkillDigest)
	}
}

// TestArchitectSkillIsPortable 扫技能目录：不许出现绝对路径与个人目录。
//
// 技能要被拷到临时目录、在没有本仓库其它文件的机器上执行。出现 /Users/… 或
// /home/… 就说明它暗中依赖了某台机器；文档里引用仓库内文件一律用仓库相对路径。
func TestArchitectSkillIsPortable(t *testing.T) {
	banned := []string{"/Users/", "/home/", "/private/", "~/", "C:\\"}
	var files []string
	err := filepath.WalkDir(skillRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatalf("遍历技能目录失败：%v", err)
	}
	sort.Strings(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", f, err)
		}
		text := string(raw)
		for _, b := range banned {
			if strings.Contains(text, b) {
				t.Fatalf("%s 里出现绝对路径 %q：技能必须能单独拷走执行", strings.TrimPrefix(f, skillRoot+"/"), b)
			}
		}
	}
}

// TestArchitectSkillExampleChecksOut 把示例契约跑一遍本包的结构校验。
//
// 它不替代「按 schema 校验」（那是技能自带脚本的事），只保证示例不是一份会被自己的
// 规则判红的样例：示例红了，说明技能里的写法与代码口径已经分叉。
func TestArchitectSkillExampleChecksOut(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(skillRoot, "examples", "contract-min.json"))
	if err != nil {
		t.Fatalf("读取示例契约失败：%v", err)
	}
	var c ADContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("示例契约不是合法 JSON：%v", err)
	}
	if issues := BlockingDesignIssues(ValidateADDesignModel(c)); len(issues) != 0 {
		t.Fatalf("示例契约不该有结构阻断：%+v", issues)
	}
	if issues := BlockingDesignIssues(ValidateADDecisions(c)); len(issues) != 0 {
		t.Fatalf("示例契约的决策不该有阻断：%+v", issues)
	}
	// 四类决策在示例里都要有：示例是「最小可用输出」，缺一类就等于教人漏写。
	cov := ADDecisionCoverageOf(c)
	if !cov.Available {
		t.Fatal("示例契约应能判四类决策覆盖")
	}
	for _, k := range cov.Kinds {
		if k.Recorded == 0 {
			t.Fatalf("示例契约缺少 %s 决策：%+v", k.Kind, k)
		}
	}
	// 追溯闭合：每条需求都要有用例或验收场景覆盖。
	for _, i := range ValidateADDesignStage(ADDesignStageE, c) {
		if i.Code == CodeRequirementUncovered {
			t.Fatalf("示例契约的需求没有覆盖：%+v", i)
		}
	}
}

// TestArchitectSkillGinCodeExampleChecksOut 守卫 1.1.1 新增的 GinCode 规范文件、校验脚本与示例 profile。
func TestArchitectSkillGinCodeExampleChecksOut(t *testing.T) {
	for _, rel := range []string{
		filepath.Join("references", "gincode.md"),
		filepath.Join("scripts", "validate_gincode.py"),
		filepath.Join("examples", "gincode-profile.json"),
	} {
		if _, err := os.Stat(filepath.Join(skillRoot, rel)); err != nil {
			t.Fatalf("技能缺少 GinCode 文件 %s：%v", rel, err)
		}
	}
	contractRaw, err := os.ReadFile(filepath.Join(skillRoot, "examples", "contract-min.json"))
	if err != nil {
		t.Fatalf("读取示例契约失败：%v", err)
	}
	var c ADContract
	if err := json.Unmarshal(contractRaw, &c); err != nil {
		t.Fatalf("示例契约不是合法 JSON：%v", err)
	}
	profileRaw, err := os.ReadFile(filepath.Join(skillRoot, "examples", "gincode-profile.json"))
	if err != nil {
		t.Fatalf("读取示例 gincode-profile.json 失败：%v", err)
	}
	var p struct {
		SchemaVersion string `json:"schemaVersion"`
		Scope         string `json:"scope"`
		EBC           struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"ebc"`
		Limits struct {
			MaxPbcsPerProject   int `json:"maxPbcsPerProject"`
			MaxComponentsPerPbc int `json:"maxComponentsPerPbc"`
		} `json:"limits"`
		Counts struct {
			PBCs            int            `json:"pbcs"`
			ComponentsByPBC map[string]int `json:"componentsByPbc"`
		} `json:"counts"`
		Dimensions map[string]bool `json:"dimensions"`
		Status     string          `json:"status"`
	}
	if err := json.Unmarshal(profileRaw, &p); err != nil {
		t.Fatalf("示例 gincode-profile.json 不是合法 JSON：%v", err)
	}
	if p.SchemaVersion != "gincode-profile/v1" || p.Scope != "project" {
		t.Fatalf("示例 profile 版本或范围不符：%+v", p)
	}
	if p.EBC.ID == "" || p.EBC.Name == "" || p.EBC.Value == "" {
		t.Fatalf("示例 profile 缺少 EBC 标识：%+v", p.EBC)
	}
	if p.Limits.MaxPbcsPerProject != 5 || p.Limits.MaxComponentsPerPbc != 9 {
		t.Fatalf("示例 profile 规模上限不得篡改：%+v", p.Limits)
	}
	if p.Counts.PBCs != len(c.PBCs) {
		t.Fatalf("示例 profile PBC 计数=%d 与契约=%d 不一致", p.Counts.PBCs, len(c.PBCs))
	}
	for _, dim := range []string{"G", "i", "n", "C", "o", "d", "e"} {
		if !p.Dimensions[dim] {
			t.Fatalf("示例 profile 缺少 GinCode 维度 %s", dim)
		}
	}
}

// TestEveryIssueCodeHasNegativeCase 的自守卫会扫 internal/domain 的 Code* 常量；
// 本文件里的技能相关断言不新增 code，因此不需要在这里补负向用例。
