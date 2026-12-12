package bff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// importBacklogMarkdown 接收构建页导入的本地 backlog.md：
//
// 1. 校验权限（ActBacklog）、显式单元与 Markdown 格式（UTF-8、<= 1 MiB、非二进制）。
// 2. 用领域纯函数解析 Story / Task / 人负责任务 / 点数 / 负责人 / 验收口径，阻断重复编号。
// 3. 落账 artifact.drafted（Backlog 制品新草稿版本），可选同步工作项投影：
//   - 新编号写 item.created；
//   - 仍处于 todo/idea 的已有编号仅在元信息变化时写 item.updated；
//   - 已进入执行或完成态的编号保持原状态不覆盖，保护既有交付历史。
func (s *Server) importBacklogMarkdown(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	if err := requireExplicitUnit(r); err != nil {
		return err
	}
	if _, err := s.registeredUnit(r.Context(), c.PBC); err != nil {
		return err
	}

	var in struct {
		File            string   `json:"file"`
		Text            string   `json:"text"`
		Note            string   `json:"note"`
		SyncProjection  *bool    `json:"syncProjection"`
		DefaultData     []string `json:"defaultData"`
		DefaultAcceptBy string   `json:"defaultAcceptBy"`
		DefaultComplyBy string   `json:"defaultComplyBy"`
	}
	// JSON 载荷留出 64 KiB 给文件名、备注与转义开销，正文仍严格限制在 1 MiB 内。
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, artifactFormLimit)).Decode(&in); err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if len(in.Text) > artifactUploadLimit {
		return fmt.Errorf("%w：Backlog 文件不能超过 1 MiB", errTooLarge)
	}

	fileName, err := normalizeBacklogFilename(in.File)
	if err != nil {
		return err
	}
	text, defaultNote, err := artifactTextFromUpload(domain.Backlog, fileName, []byte(in.Text))
	if err != nil {
		return err
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		note = strings.Replace(defaultNote, "手动上传", "手动导入", 1)
	}
	if runes := []rune(note); len(runes) > artifactNoteLimit {
		note = string(runes[:artifactNoteLimit])
	}

	report := domain.ParseBacklogMarkdown(text)
	if len(report.Errors) > 0 {
		return fmt.Errorf("%w：%s", errBadRequest, strings.Join(report.Errors, "；"))
	}

	v, err := s.load(r, c.PBC)
	if err != nil {
		return err
	}
	latest := func(x domain.Artifact) string { return domain.Latest(v.Versions, x) }
	nv, err := domain.NextVersion(latest(domain.Backlog))
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}

	by := s.seat(c)
	stamp := nowStamp()
	ver := domain.Version{
		T: domain.Backlog, V: nv, At: stamp, By: by,
		Source: domain.SourceManualImport, DF: domain.DeriveRefs(domain.Backlog, latest), St: domain.StDraft,
		MD: text, Note: note, File: fileName,
	}
	if _, err := s.Log.Append(r.Context(), c.PBC, store.FactArtifactDrafted, by, ver); err != nil {
		return err
	}
	s.publish(c.PBC, "artifact.drafted", map[string]any{
		"artifact": string(domain.Backlog), "version": nv, "file": fileName,
	})

	syncProjection := in.SyncProjection == nil || *in.SyncProjection
	defaultData := cleanTextList(in.DefaultData)
	defaultAcceptBy := strings.TrimSpace(in.DefaultAcceptBy)
	defaultComplyBy := strings.TrimSpace(in.DefaultComplyBy)

	var added, updated, kept, unchanged int
	if syncProjection && len(report.Items) > 0 {
		for _, parsed := range report.Items {
			// Story 未在正文里单列数据范围/责任人时，沿用本次导入表单提供的默认值，
			// 避免导入完所有 Story 后还要逐条手动补录才能发起构建。
			if parsed.Kind == "Story" {
				if len(parsed.Data) == 0 && len(defaultData) > 0 {
					parsed.Data = defaultData
				}
				if parsed.AcceptBy == "" && defaultAcceptBy != "" {
					parsed.AcceptBy = defaultAcceptBy
				}
				if parsed.ComplyBy == "" && defaultComplyBy != "" {
					parsed.ComplyBy = defaultComplyBy
				}
			}
			prev := v.Items[parsed.ID]
			if prev == nil {
				st := "todo"
				if parsed.Done {
					st = "done"
				}
				item := store.Item{
					ID:       parsed.ID,
					Title:    parsed.Title,
					PT:       parsed.PT,
					St:       st,
					Owner:    parsed.Owner,
					Kind:     parsed.Kind,
					PBC:      c.PBC,
					Parent:   parsed.Parent,
					Type:     "feature",
					Mode:     "fast",
					Env:      "test",
					Run:      "idea",
					Accept:    parsed.Accept,
					Data:      parsed.Data,
					DependsOn: parsed.DependsOn,
					AcceptBy:  parsed.AcceptBy,
					ComplyBy:  parsed.ComplyBy,
					By:       by,
					At:       stamp,
				}
				if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemCreated, by, store.ItemCreated{Item: item}); err != nil {
					return err
				}
				added++
				continue
			}

			// 已经进入执行或完成态的工作项保留原状态，不因为重新导入 backlog.md 而改写历史。
			if prev.St != "todo" || (prev.Run != "" && prev.Run != "idea") {
				kept++
				continue
			}

			if !backlogItemChanged(prev, parsed) {
				unchanged++
				continue
			}
			pt := parsed.PT
			owner := parsed.Owner
			parent := parsed.Parent
			patch := store.ItemUpdated{
				ID:        parsed.ID,
				Title:     parsed.Title,
				PT:        &pt,
				Owner:     &owner,
				Parent:    &parent,
				Accept:    parsed.Accept,
				Data:      parsed.Data,
				DependsOn: parsed.DependsOn,
				AcceptBy:  parsed.AcceptBy,
				ComplyBy:  parsed.ComplyBy,
			}
			if _, err := s.Log.Append(r.Context(), c.PBC, store.FactItemUpdated, by, patch); err != nil {
				return err
			}
			updated++
		}
		if added > 0 || updated > 0 {
			s.publish(c.PBC, "item.created", map[string]any{
				"source": "backlog.import", "version": nv, "added": added, "updated": updated,
			})
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"artifact":       domain.Backlog,
		"version":        nv,
		"pbc":            c.PBC,
		"file":           fileName,
		"by":             by,
		"at":             stamp,
		"source":         ver.Source,
		"note":           note,
		"lines":          report.Lines,
		"syncProjection": syncProjection,
		"summary": map[string]any{
			"stories":    report.Stories,
			"tasks":      report.Tasks,
			"looseTasks": report.LooseTasks,
			"totalPt":    report.TotalPT,
			"added":      added,
			"updated":    updated,
			"kept":       kept,
			"unchanged":  unchanged,
		},
		"warnings":      report.Warnings,
		"openQuestions": report.OpenQuestions,
	})
	return nil
}

func normalizeBacklogFilename(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "backlog.md", nil
	}
	name := path.Base(strings.ReplaceAll(trimmed, "\\", "/"))
	if name == "." || name == ".." || name == "/" || len(name) > 255 ||
		!utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fmt.Errorf("%w：文件名不合法", errBadRequest)
	}
	return name, nil
}

func backlogItemChanged(prev *store.Item, next domain.ParsedBacklogItem) bool {
	if prev.Title != next.Title || prev.PT != next.PT || prev.Owner != next.Owner || prev.Parent != next.Parent {
		return true
	}
	if len(next.Accept) > 0 && !slices.Equal(prev.Accept, next.Accept) {
		return true
	}
	if len(next.Data) > 0 && !slices.Equal(prev.Data, next.Data) {
		return true
	}
	if len(next.DependsOn) > 0 && !slices.Equal(prev.DependsOn, next.DependsOn) {
		return true
	}
	if next.AcceptBy != "" && prev.AcceptBy != next.AcceptBy {
		return true
	}
	if next.ComplyBy != "" && prev.ComplyBy != next.ComplyBy {
		return true
	}
	return false
}

func cleanTextList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}
