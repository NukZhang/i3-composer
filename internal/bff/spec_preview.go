package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

type specHeadView struct {
	store.SpecCommit
	Commit  string             `json:"commit"`
	Trace   []domain.SpecTrace `json:"trace,omitempty"`
	Blocked string             `json:"blocked,omitempty"`
}

func projectSpecHead(v *store.View) *specHeadView {
	if len(v.Commits) == 0 {
		return nil
	}
	head := v.Commits[0].No
	link, ok := v.SpecCommits[head]
	if !ok {
		base, known := v.SpecBase(head)
		if !known {
			return nil
		}
		link = v.SpecCommits[base.Commit]
		out := &specHeadView{SpecCommit: link, Commit: head, Trace: slices.Clone(base.Trace), Blocked: v.SpecTagBlock(base.Commit)}
		if v.Test == nil || v.Test.Commit != head || v.Test.Pass != v.Test.Total {
			out.Blocked = "当前提交尚缺通过的规格场景验证"
			return out
		}
		for i := range out.Trace {
			if slices.Contains(v.Test.Passed, out.Trace[i].Test) {
				out.Trace[i].Result = "通过"
			} else {
				out.Blocked = "当前提交缺少场景 " + out.Trace[i].ID + " 的通过证据"
			}
		}
		return out
	}
	if link.CodeChange != nil && link.CodeChange.Mode == domain.CodeRepair {
		if _, structured := v.SpecBase(head); !structured {
			return nil
		}
	}
	out := &specHeadView{SpecCommit: link, Commit: head, Blocked: v.SpecTagBlock(head)}
	if it := v.Items[link.ItemID]; it != nil && it.SpecDelivery != nil && it.SpecDelivery.Round == link.Round {
		out.Trace = it.SpecDelivery.Trace
	}
	return out
}

var specRecordID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// specPreview 仅执行验收提交已生成的两种业务操作。调用方不提供目标主机或任意路径。
func (s *Server) specPreview(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireSignedRole(r, c.Role, ActAcceptAT); err != nil {
		return err
	}
	id := r.PathValue("id")
	if err := s.requireRegisteredUnit(r.Context(), id); err != nil {
		return err
	}
	var in struct {
		Commit   string            `json:"commit"`
		Action   string            `json:"action"`
		Fields   map[string]string `json:"fields"`
		RecordID string            `json:"recordId"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return fmt.Errorf("%w：请输入验收操作和业务字段", errBadRequest)
	}
	method, path := http.MethodPost, "/records"
	var body io.Reader
	switch in.Action {
	case "register":
		if in.Fields == nil || in.RecordID != "" {
			return fmt.Errorf("%w：登记需要字段对象", errBadRequest)
		}
		data, err := json.Marshal(in.Fields)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	case "lookup":
		if !specRecordID.MatchString(in.RecordID) || in.Fields != nil {
			return fmt.Errorf("%w：查询需要有效的登记编号", errBadRequest)
		}
		method, path = http.MethodGet, "/records/"+in.RecordID
	default:
		return fmt.Errorf("%w：未知验收操作", errBadRequest)
	}
	if s.Pipe == nil {
		return fmt.Errorf("执行侧未接入，无法启动测试实例")
	}
	s.testRuntimeMu.Lock()
	defer s.testRuntimeMu.Unlock()

	v, err := s.load(r, id)
	if err != nil {
		return err
	}
	link := projectSpecHead(v)
	if link == nil || link.Blocked != "" || in.Commit != link.Commit {
		return fmt.Errorf("%w：请刷新并选择当前已验证的规格提交", errSpecConflict)
	}
	head := v.Commits[0]
	if head.Isolated {
		return fmt.Errorf("%w：此制品需要独立应用运行环境", errBadRequest)
	}
	if head.Digest == "" || !v.Binaries[head.No] {
		return fmt.Errorf("%w：当前提交缺少可运行的业务制品", errBadRequest)
	}
	const env = "test"
	run, ok := s.Pipe.Dep.Instance(id, env)
	if !ok || run.Commit != head.No || run.Digest != head.Digest {
		out, err := s.Pipe.Deploy(r.Context(), id, env, head.No, head.Digest, true, head.Execution)
		if err != nil {
			return err
		}
		run.URL = out.URL
	}
	result, status, err := executeSpecPreview(r.Context(), run.URL, method, path, body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"commit": head.No, "status": status, "result": result})
	return nil
}

var specPreviewHTTP = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

func executeSpecPreview(ctx context.Context, base, method, path string, body io.Reader) (json.RawMessage, int, error) {
	target, err := url.Parse(base)
	if err != nil || target.Scheme != "http" || !net.ParseIP(target.Hostname()).IsLoopback() {
		return nil, 0, fmt.Errorf("业务进程地址无效")
	}
	target.Path, target.RawPath, target.RawQuery = path, "", ""
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	reply, err := specPreviewHTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("业务进程未响应：%w", err)
	}
	defer reply.Body.Close()
	if !strings.HasPrefix(reply.Header.Get("Content-Type"), "application/json") {
		return nil, 0, fmt.Errorf("业务进程未返回 JSON")
	}
	buf, err := io.ReadAll(io.LimitReader(reply.Body, 512<<10))
	if err != nil || !json.Valid(buf) {
		return nil, 0, fmt.Errorf("业务进程返回了不完整的 JSON")
	}
	return json.RawMessage(buf), reply.StatusCode, nil
}
