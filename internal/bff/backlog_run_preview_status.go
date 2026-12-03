package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/backlogui"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"golang.org/x/net/html"
)

type backlogPreviewStatus struct {
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
	Freshness       string `json:"freshness,omitempty"`
	FreshnessReason string `json:"freshnessReason,omitempty"`
}

const previewGatedReason = "目标环境的服务启动、健康和预览检查通过后才开放人工预览"

var backlogRuntimeForms = backlogui.Template("backlog-runtime-forms")

func legacyBacklogPreview(run *store.BacklogRun) bool {
	// 工作区记录和结构页部署之前的运行只留下锁定契约及容器证据。
	return run.Workspace == nil || run.Workspace.Generator == "go-backlog-workspace/v1"
}

func (s *Server) readBacklogPreviewStatus(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActView); err != nil {
		return err
	}
	scope, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	status := backlogPreviewStatus{Status: "blocked", Reason: previewGatedReason}
	if backlogPreviewReady(run) {
		if _, _, err := s.openBacklogPreview(r.Context(), run); err != nil {
			status.Status, status.Reason = "unavailable", err.Error()
		} else {
			status.Status, status.Reason = "ready", ""
			status.Freshness, status.FreshnessReason = s.backlogPreviewFreshness(scope, run)
		}
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

// openBacklogPreview 核对已锁定容器的实时健康和实际页面。只有历史模板缺少结构页时才沿用旧预览。
func (s *Server) openBacklogPreview(ctx context.Context, run *store.BacklogRun) (backlogui.Forms, bool, error) {
	if s.Pipe == nil {
		return backlogui.Forms{}, false, errors.New("当前环境无法核对预览容器")
	}
	health, err := s.executeBacklogRunPreview(ctx, run, http.MethodGet, "/healthz", "")
	if err != nil {
		return backlogui.Forms{}, false, errors.New("执行容器当前不可访问，请查看运行状态")
	}
	var proof struct {
		OK bool `json:"ok"`
	}
	if health.Status != http.StatusOK || json.Unmarshal([]byte(health.Body), &proof) != nil || !proof.OK {
		return backlogui.Forms{}, false, errors.New("执行容器健康检查未通过")
	}
	if legacyBacklogPreview(run) {
		return backlogui.ForRun(*run.Contract, false), true, nil
	}
	actual, err := s.executeBacklogRunPreview(ctx, run, http.MethodGet, "/_i3/structure", "")
	mediaType, _, _ := mime.ParseMediaType(actual.ContentType)
	if err != nil || actual.Status != http.StatusOK || mediaType != "text/html" {
		return backlogui.Forms{}, false, errors.New("锁定实例未返回可核对的运行界面")
	}
	forms, err := verifiedBacklogPreviewForms(actual.Body, *run.Contract)
	return forms, false, err
}

func verifiedBacklogPreviewForms(markup string, contract domain.BacklogRunContract) (backlogui.Forms, error) {
	forms := backlogui.ForRun(contract, true)
	var expected bytes.Buffer
	if err := backlogRuntimeForms.ExecuteTemplate(&expected, "forms", forms); err != nil {
		return backlogui.Forms{}, err
	}
	left, err := backlogPreviewFormsHTML(expected.String())
	if err != nil {
		return backlogui.Forms{}, err
	}
	right, err := backlogPreviewFormsHTML(markup)
	if err != nil || len(left) == 0 || !slices.Equal(left, right) {
		return backlogui.Forms{}, errors.New("锁定实例的表单与本轮契约不一致")
	}
	// 容器正文只作为证据，表单交给工作台同一模板生成，活动内容和未经核对的动作都不会带进预览。
	forms.ReadOnly = false
	return forms, nil
}

func backlogPreviewFormsHTML(markup string) ([]string, error) {
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return nil, err
	}
	var forms []string
	var walk func(*html.Node) error
	walk = func(node *html.Node) error {
		if skipBacklogUI(node) {
			return nil
		}
		if node.Type == html.ElementNode && node.Namespace == "" && node.Data == "form" {
			var output bytes.Buffer
			if err := html.Render(&output, node); err != nil {
				return err
			}
			forms = append(forms, output.String())
			return nil
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(doc); err != nil {
		return nil, err
	}
	return forms, nil
}

func (s *Server) backlogPreviewFreshness(scope backlogScope, run *store.BacklogRun) (string, string) {
	unknown := "判不了是否为当前版本，请核对输入与代码证据"
	if scope.unit.RegistrySeq != run.RegistrySeq {
		return store.BacklogInputsChanged, "单元登记已变化，此处继续展示原执行"
	}
	jobs, err := scope.generations()
	if err != nil {
		return store.BacklogInputsUnknown, unknown
	}
	for _, job := range jobs {
		if job.ID == run.GenerationID && job.Revision > run.ConfirmationSeq {
			return store.BacklogInputsChanged, "Backlog 已有后续修订，此处继续展示原执行"
		}
	}
	runs, err := scope.runs()
	if err != nil {
		return store.BacklogInputsUnknown, unknown
	}
	for _, newer := range runs {
		if newer.ID == run.ID {
			break
		}
		if newer.Environment != run.Environment || newer.Workspace == nil || run.Workspace == nil {
			continue
		}
		if newer.Workspace.Digest != run.Workspace.Digest {
			return store.BacklogInputsChanged, "此环境已有后续代码工作区，此处继续展示原执行"
		}
	}
	preflight, _, err := s.evaluateBacklogInputs(scope)
	if err != nil {
		return store.BacklogInputsUnknown, unknown
	}
	for _, snapshot := range preflight.Snapshots {
		if snapshot.Seq != run.SnapshotSeq || snapshot.Hash != run.SnapshotHash {
			continue
		}
		switch snapshot.Freshness {
		case store.BacklogInputsCurrent:
			return store.BacklogInputsCurrent, ""
		case store.BacklogInputsChanged:
			return store.BacklogInputsChanged, "锁定的输入已变化，此处继续展示原执行"
		}
	}
	return store.BacklogInputsUnknown, unknown
}
