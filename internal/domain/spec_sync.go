package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

const (
	SpecFeaturePath  = ".specify/feature.json"
	SpecManifestPath = ".specify/i3-sync-manifest.json"
)

type SpecFileBase struct {
	BaseSHA256      string `json:"baseSha256"`
	PlatformNoteSeq int    `json:"platformNoteSeq"`
	RepoCommitSHA   string `json:"repoCommitSha"`
	SyncedAt        string `json:"syncedAt"`
}
type SpecFeature struct {
	FeatureDir string                  `json:"featureDir"`
	Files      map[string]SpecFileBase `json:"files"`
}
type SpecSyncManifest struct {
	Items map[string]SpecFeature `json:"items"`
}
type SpecSyncFileStatus struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	BaseSHA     string `json:"baseSha"`
	PlatformSHA string `json:"platformSha"`
	RepoSHA     string `json:"repoSha"`
}
type SpecSyncDiff struct {
	Files    []SpecSyncFileStatus `json:"files"`
	Conflict bool                 `json:"-"`
}

func SpecAction(name string) string {
	switch name {
	case "spec.md":
		return "ai_specify"
	case "plan.md":
		return "ai_plan"
	case "tasks.md":
		return "repo_tasks_pull"
	}
	return ""
}

func SpecNames() []string { return []string{"spec.md", "plan.md", "tasks.md"} }

// 空摘要表示文件不存在。两边独立生成相同正文时也可安全推进基线。
func EvaluateSpecSync(base, platform, repo map[string]string) SpecSyncDiff {
	var d SpecSyncDiff
	for _, n := range SpecNames() {
		f := SpecSyncFileStatus{n, "unchanged", base[n], platform[n], repo[n]}
		switch {
		case platform[n] == repo[n]:
		case base[n] == repo[n]:
			f.State = "push_ready"
		case base[n] == platform[n]:
			f.State = "pull_ready"
		default:
			f.State = "conflict"
			d.Conflict = true
		}
		d.Files = append(d.Files, f)
	}
	return d
}

func SpecSHA(body string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body))) }

func SafeSpecID(raw string) string {
	s := strings.NewReplacer("\\", "-", "/", "-", "..", "-").Replace(strings.TrimSpace(raw))
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	return strings.Trim(s, ".- ")
}

// 已登记的目录属于对应工作项，不能把上一次打开的其他工作项当成本次目标。
func (m SpecSyncManifest) Directory(id, active string) (string, error) {
	safe := SafeSpecID(id)
	if safe == "" {
		return "", fmt.Errorf("非法工作项编号")
	}
	dir := m.Items[id].FeatureDir
	if dir == "" {
		dir = active
		for other, item := range m.Items {
			if other != id && item.FeatureDir == dir {
				dir = ""
				break
			}
		}
		if dir == "" {
			dir = "specs/" + safe
		}
	}
	leaf := strings.TrimPrefix(strings.TrimPrefix(dir, ".specify/"), "specs/")
	if (dir != "specs/"+leaf && dir != ".specify/specs/"+leaf) || leaf == "" || SafeSpecID(leaf) != leaf {
		return "", fmt.Errorf("非法规格目录")
	}
	for other, item := range m.Items {
		if other != id && item.FeatureDir == dir {
			return "", fmt.Errorf("规格目录已被其他工作项占用")
		}
	}
	return dir, nil
}

const specPrefix = "<!-- i3-spec-sync: "

func AttachSpecSyncHeader(body, id string, seq int) string {
	meta, _ := json.Marshal(map[string]any{"itemId": id, "platformNoteSeq": seq, "baseSha256": SpecSHA(body)})
	return specPrefix + string(meta) + " -->\n" + body
}

// 显式推送使用 Spec Kit 的 YAML 前置元数据，交付包保留不可见的 HTML 校验头。
// 只识别同步器自己的标记，用户正文自带的 YAML 必须原样保留。
func SpecMarkdown(body, id string, seq int) string {
	return "---\ni3-spec-sync: true\n---\n" + AttachSpecSyncHeader(body, id, seq)
}

func StripSpecSyncHeader(text string) string {
	for _, eol := range []string{"\n", "\r\n"} {
		text = strings.TrimPrefix(text, strings.Join([]string{"---", "i3-spec-sync: true", "---", ""}, eol))
	}
	line, body, ok := strings.Cut(text, "\n")
	meta, start := strings.CutPrefix(strings.TrimSuffix(line, "\r"), specPrefix)
	meta, end := strings.CutSuffix(meta, " -->")
	if ok && start && end && json.Valid([]byte(meta)) {
		return body
	}
	return text
}
