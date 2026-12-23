package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 系统架构师 Skill 的版本与摘要（Gitee #IL48ZS T9）。
//
// 为什么要在 Go 里再实现一次摘要算法：运行事实要记「这次设计用的是哪一版技能」，
// 事实由 Go 侧写；技能目录里的 scripts/skill_digest.py 是无依赖的参考实现，供技能
// 被单独拷走后仍能自证版本。两边的算法写在 SKILL.md 第 2 节，实现必须一致——
// internal/domain/architect_skill_test.go 同时跑两边比对。
//
// 算法：
//  1. 递归收集目录下全部普通文件，跳过 __pycache__ 目录与 .DS_Store；
//  2. 相对路径用正斜杠，按字节序排序；
//  3. 依次写入「相对路径」+ NUL + 文件字节 + NUL；
//  4. 取 sha256 前 16 位十六进制，前缀 "sha256:"。

// ArchitectSkillDir 是技能在仓库里的位置（仓库相对路径）。
const ArchitectSkillDir = ".agents/skills/pbc-ddd-architect"

// ArchitectSkillVersion 是技能的内容版本。
//
// 它与 ADDesignSpecVersion / ADContractSchemaVersion 是三个不同的东西：技能版本回答
// 「这段工作法本身改过没有」，规范版本回答「设计的规则改过没有」，schema 版本回答
// 「契约的形状改过没有」。三者都记进运行事实，漏一个就复现不出当时的输入。
const ArchitectSkillVersion = "1.0.10"

// ArchitectSkillDigest 是技能目录的内容摘要（sha256 前 16 位）。
//
// 它有自守卫测试：技能目录内容一变而不改这个常量，测试红。改技能的流程是
// 「改内容 → 跑 python3 -I scripts/skill_digest.py . → 把结果抄到这里 → 同步
// internal/seed/agents.json 的提示词与 docs」。
const ArchitectSkillDigest = "sha256:cdea92ebb96ee819"

// ArchitectSkillSummary 是给运行事实与平台员工配置用的一句话版本标识。
func ArchitectSkillSummary() string {
	return fmt.Sprintf("%s %s %s（%s schema %d）",
		ArchitectSkillVersion, ArchitectSkillDigest, ADDesignSpecVersion, "ADContract", ADContractSchemaVersion)
}

// ComputeSkillDigest 按上面的算法算一个目录的内容摘要。
//
// 返回错误而不是空串：读不到技能目录时，调用方必须显式处理（记录不了版本就说明
// 「判不了」），不能把空摘要当成「技能没变过」。
func ComputeSkillDigest(root string) (string, error) {
	type entry struct {
		rel  string
		path string
	}
	var entries []entry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		if name == ".DS_Store" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		entries = append(entries, entry{rel: filepath.ToSlash(rel), path: path})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("遍历技能目录失败：%w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	h := sha256.New()
	for _, e := range entries {
		b, err := os.ReadFile(e.path)
		if err != nil {
			return "", fmt.Errorf("读取 %s 失败：%w", e.rel, err)
		}
		h.Write([]byte(e.rel))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))[:16], nil
}

// ArchitectSkillVersionTriple 是从技能 VERSION 文件读出的三元组与 schema 路径。
type ArchitectSkillVersionTriple struct {
	SkillVersion  string
	SpecVersion   string
	SchemaVersion string
	SchemaFile    string
	DigestAlgo    string
}

// ParseArchitectSkillVersion 解析技能目录里的 VERSION（key = value，忽略 # 注释）。
//
// 用最简单的格式而不是 JSON 或 TOML：技能要被拷到没有工具链的机器上执行，人能直接
// 打开读、改一行就能改版本，是它唯一的要求。
func ParseArchitectSkillVersion(text string) ArchitectSkillVersionTriple {
	var out ArchitectSkillVersionTriple
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "skillVersion":
			out.SkillVersion = v
		case "specVersion":
			out.SpecVersion = v
		case "schemaVersion":
			out.SchemaVersion = v
		case "schemaFile":
			out.SchemaFile = v
		case "digestAlgorithm":
			out.DigestAlgo = v
		}
	}
	return out
}
