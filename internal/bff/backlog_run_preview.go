package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"slices"

	"github.com/zhangkun/i3-composer/internal/backlogui"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

var backlogRecordID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type backlogRunPreviewView struct {
	ID, Environment, ContainerID string
	Workspace, Commit, Image     string
	HealthOK, Legacy             bool
	Freshness, FreshnessReason   string
	Pending, ManualFailed        int
	ManualURL                    string
	backlogui.Forms
	Error  string
	Status int
	Output string
}

var backlogRunPreview = template.Must(backlogui.Template("backlog-preview").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Backlog 人工预览</title></head><body>
<main>
<h1>Backlog 人工预览</h1>
<p>执行 {{.ID}}，目标环境 {{.Environment}}</p>
<dl>
<dt>实例</dt><dd><code>{{.ContainerID}}</code></dd>
<dt>代码工作区</dt><dd><code>{{if .Workspace}}{{.Workspace}}{{else}}判不了{{end}}</code></dd>
<dt>提交</dt><dd><code>{{.Commit}}</code></dd>
<dt>镜像</dt><dd><code>{{.Image}}</code></dd>
<dt>实时健康</dt><dd>{{if .HealthOK}}健康检查通过{{else}}当前无法核对{{end}}</dd>
</dl>
{{if eq .Freshness "changed"}}<p role="status"><strong>版本已过期</strong>。{{.FreshnessReason}}</p>
{{else if eq .Freshness "unknown"}}<p role="status">{{.FreshnessReason}}</p>{{end}}
{{if .Legacy}}<p>历史模板未提供结构页。此预览沿用锁定契约，业务操作仍连接原执行容器。</p>{{end}}
{{if .Pending}}<p role="status">待人工验证 {{.Pending}} 项，尚未业务验收完成。</p>{{end}}
{{if .ManualFailed}}<p role="status">人工验证未通过 {{.ManualFailed}} 项。</p>{{end}}
{{if .ManualURL}}<p><a href="{{.ManualURL}}">打开人工验证用例</a></p>{{end}}
{{if .Error}}<p role="alert">{{.Error}}</p>{{else}}
{{template "forms" .Forms}}
{{if .Status}}<h2>服务返回 HTTP {{.Status}}</h2><pre>{{.Output}}</pre>{{end}}
{{end}}
</main>
</body></html>`))

func (s *Server) previewBacklogRunService(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if r.Method == http.MethodPost {
		if err := s.requireSignedRole(r, c.Role, ActView); err != nil {
			return err
		}
	} else if err := Require(c.Role, ActView); err != nil {
		return err
	}
	scope, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if !backlogPreviewReady(run) {
		return backlogRunConflict(w, previewGatedReason)
	}
	if s.Pipe == nil {
		return backlogRunConflict(w, "当前环境无法核对预览容器")
	}
	view := backlogRunPreviewView{
		ID: run.ID, Environment: run.Environment, ContainerID: run.Result.ContainerID,
		Commit: run.Result.Commit, Image: run.Result.ImageDigest,
	}
	if run.Workspace != nil {
		view.Workspace = run.Workspace.Digest
	}
	if len(run.ManualTestIDs) > 0 {
		view.ManualURL = backlogRunVerificationURL(run)
		manual := summarizeBacklogManual(run)
		view.Pending, view.ManualFailed = manual.Pending, manual.Failed
	}

	view.Freshness, view.FreshnessReason = s.backlogPreviewFreshness(scope, run)
	if r.Method == http.MethodPost && view.Freshness != store.BacklogInputsCurrent {
		if err := readBacklogPreviewForm(w, r); err != nil {
			return err
		}
		// 旧轮只允许在已运行实例查询原记录，登记会修改该实例。
		if r.PostForm.Get("action") != "lookup" {
			return backlogRunConflict(w, view.FreshnessReason)
		}
	}
	status := http.StatusOK
	forms, legacy, err := s.openBacklogPreview(r.Context(), run)
	if err != nil {
		view.Error, status = err.Error(), http.StatusServiceUnavailable
	} else {
		if view.Freshness != store.BacklogInputsCurrent {
			forms.Register = false
		}
		view.HealthOK, view.Forms, view.Legacy = true, forms, legacy
		if r.Method == http.MethodPost {
			if err := readBacklogPreviewForm(w, r); err != nil {
				return err
			}
			if r.PostForm.Get("action") == "register" {
				// 健康和结构探测可能耗时。写入原容器前重新读取当前输入，而查询保留原轮证据。
				latest, err := s.loadBacklogScope(r)
				if err != nil {
					return err
				}
				if state := s.backlogRunEvidence(latest, nil).validity(run); state.Status != store.BacklogInputsCurrent {
					return backlogRunConflict(w, state.Reason)
				}
			}
			response, err := s.submitBacklogPreviewForm(w, r, run, forms)
			if errors.Is(err, errBadRequest) {
				return err
			}
			if err != nil {
				view.HealthOK = false
				view.Error, status = "执行容器当前不可访问，请查看运行状态", http.StatusServiceUnavailable
			} else {
				view.Status, view.Output = response.Status, response.Body
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return backlogRunPreview.Execute(w, view)
}

func readBacklogPreviewForm(w http.ResponseWriter, r *http.Request) error {
	if r.PostForm != nil {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, 48<<10)
	if err := r.ParseForm(); err != nil {
		return fmt.Errorf("%w：预览表单无效", errBadRequest)
	}
	return nil
}

func (s *Server) submitBacklogPreviewForm(w http.ResponseWriter, r *http.Request, run *store.BacklogRun, forms backlogui.Forms) (pipeline.BacklogPreviewResponse, error) {
	if err := readBacklogPreviewForm(w, r); err != nil {
		return pipeline.BacklogPreviewResponse{}, err
	}
	method, path, body := http.MethodGet, "", ""
	switch action := r.PostForm.Get("action"); {
	case action == "register" && forms.Register:
		fields := make(map[string]string, len(forms.Fields))
		for _, field := range forms.Fields {
			if value := r.PostForm.Get("field_" + field.Name); value != "" {
				fields[field.Name] = value
			}
		}
		data, err := json.Marshal(fields)
		if err != nil {
			return pipeline.BacklogPreviewResponse{}, err
		}
		method, path, body = http.MethodPost, "/records", string(data)
	case action == "lookup" && forms.Lookup && backlogRecordID.MatchString(r.PostForm.Get("recordId")):
		path = "/records/" + r.PostForm.Get("recordId")
	default:
		return pipeline.BacklogPreviewResponse{}, fmt.Errorf("%w：当前预览不支持该操作，或记录编号无效", errBadRequest)
	}
	return s.executeBacklogRunPreview(r.Context(), run, method, path, body)
}

func backlogPreviewReady(run *store.BacklogRun) bool {
	if run.Status != "passed" || run.Contract == nil || run.Result == nil || !run.Result.PreviewReady {
		return false
	}
	if report := run.TestReport; report != nil {
		if !report.Successful() || run.Workspace == nil || report.WorkspaceDigest != run.Workspace.Digest ||
			report.GenerationID != run.GenerationID || report.ConfirmationSeq != run.ConfirmationSeq {
			return false
		}
	} else if !legacyBacklogPreview(run) {
		return false
	}
	for _, id := range run.AutomaticTestIDs {
		if !slices.Contains(run.Result.PassedTestIDs, id) {
			return false
		}
	}
	return true
}

func (s *Server) executeBacklogRunPreview(ctx context.Context, run *store.BacklogRun, method, path, body string) (pipeline.BacklogPreviewResponse, error) {
	evidence := pipeline.BacklogImageRun{ImageDigest: run.Result.ImageDigest, ContainerID: run.Result.ContainerID, PreviewURL: run.PreviewTarget}
	return s.Pipe.ExecuteBacklogPreview(ctx, run.ID, run.Environment, evidence, run.Result.BinaryDigest,
		pipeline.BacklogPreviewRequest{Method: method, Path: path, Body: body})
}
