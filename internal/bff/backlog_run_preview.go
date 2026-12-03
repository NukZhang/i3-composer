package bff

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"slices"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
)

var backlogRecordID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type backlogRunPreviewView struct {
	ID               string
	Environment      string
	Fields           []domain.SpecField
	Register, Lookup bool
	Error            string
	Status           int
	Output           string
}

var backlogRunPreview = template.Must(template.New("backlog-preview").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Backlog 人工预览</title></head><body>
<main>
<h1>Backlog 人工预览</h1>
<p>执行 {{.ID}}，目标环境 {{.Environment}}</p>
{{if .Error}}<p role="alert">{{.Error}}</p>{{else}}
{{if .Register}}<form method="post">
<h2>登记记录</h2>
{{range .Fields}}<p><label>{{.Label}} <input name="field_{{.Name}}" maxlength="2048"></label></p>{{end}}
<button name="action" value="register">登记</button>
</form>{{end}}
{{if .Lookup}}<form method="post">
<h2>查询记录</h2>
<p><label>记录编号 <input name="recordId" maxlength="128" required></label></p>
<button name="action" value="lookup">查询</button>
</form>{{end}}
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
	_, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if run.Status != "passed" || run.Contract == nil || run.Result == nil || !run.Result.PreviewReady {
		return backlogRunConflict(w, "目标环境的服务启动、健康和预览检查通过后才开放人工预览")
	}
	if s.Pipe == nil {
		return backlogRunConflict(w, "当前环境无法核对预览容器")
	}
	view := backlogRunPreviewView{ID: run.ID, Environment: run.Environment, Fields: run.Contract.Spec.Fields}
	for _, story := range run.Contract.Stories {
		view.Register = view.Register || slices.Contains(story.Actions, "register")
		view.Lookup = view.Lookup || slices.Contains(story.Actions, "lookup")
	}
	method, path, body := http.MethodGet, "/healthz", ""
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 48<<10)
		if err := r.ParseForm(); err != nil {
			return fmt.Errorf("%w：预览表单无效", errBadRequest)
		}
		switch action := r.PostForm.Get("action"); {
		case action == "register" && view.Register:
			fields := make(map[string]string, len(view.Fields))
			for _, field := range view.Fields {
				if value := r.PostForm.Get("field_" + field.Name); value != "" {
					fields[field.Name] = value
				}
			}
			bytes, err := json.Marshal(fields)
			if err != nil {
				return err
			}
			method, path, body = http.MethodPost, "/records", string(bytes)
		case action == "lookup" && view.Lookup && backlogRecordID.MatchString(r.PostForm.Get("recordId")):
			path = "/records/" + r.PostForm.Get("recordId")
		default:
			return fmt.Errorf("%w：当前预览不支持该操作，或记录编号无效", errBadRequest)
		}
	}
	evidence := pipeline.BacklogImageRun{ImageDigest: run.Result.ImageDigest, ContainerID: run.Result.ContainerID, PreviewURL: run.PreviewTarget}
	response, err := s.Pipe.ExecuteBacklogPreview(r.Context(), run.ID, run.Environment, evidence, run.Result.BinaryDigest,
		pipeline.BacklogPreviewRequest{Method: method, Path: path, Body: body})
	status := http.StatusOK
	if err != nil {
		view.Error, status = "执行容器当前不可访问，请查看运行状态", http.StatusServiceUnavailable
	} else {
		if r.Method == http.MethodGet && response.Status != http.StatusOK {
			view.Error, status = "执行容器健康检查未通过", http.StatusServiceUnavailable
		} else if r.Method == http.MethodPost {
			view.Status, view.Output = response.Status, response.Body
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return backlogRunPreview.Execute(w, view)
}
