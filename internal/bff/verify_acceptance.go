package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

type browserVerifyStatus struct {
	Commit  string `json:"commit"`
	Running bool   `json:"running"`
	Stage   string `json:"stage"`
}

// 状态只整体替换，已交给响应编码器的快照不再修改。
func (s *Server) browserStatus(id string) *browserVerifyStatus {
	s.browserVerifyMu.Lock()
	defer s.browserVerifyMu.Unlock()
	return s.browserVerifyStatus[id]
}

func (s *Server) browserView(r *http.Request, c reqCtx, act Act) (*store.View, error) {
	if err := c.requireSigned(); err != nil {
		return nil, err
	}
	if err := c.require(act); err != nil {
		return nil, err
	}
	u, v, err := s.loadArtifactUnitView(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if domain.ParseKind(u.Kind) != domain.KindPBC || len(v.Commits) == 0 {
		return nil, fmt.Errorf("%w：需要已提交的 PBC", errBadRequest)
	}
	return v, nil
}

func browserBody(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return errBadRequest
	}
	return nil
}

func (s *Server) startBrowserVerify(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.browserView(r, c, ActTest)
	if err != nil {
		return err
	}
	head := v.Commits[0]
	o := pipeline.BrowserOptions{RunVisual: true, RunE2E: true}
	if err = browserBody(w, r, &o); err != nil {
		return err
	}
	if head.Digest == "" || o.Commit != "" && o.Commit != head.No {
		return fmt.Errorf("%w：需要当前已构建的 HEAD", errBadRequest)
	}
	code, _ := domain.Find(v.Versions, domain.Code, head.Tree[domain.Code])
	job, err := pipeline.NewBrowserJob(head, v.HTMLDigest(), code.Files, o)
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	id := v.PBC
	s.browserVerifyMu.Lock()
	st := s.browserVerifyStatus[id]
	started := st == nil || !st.Running
	if started {
		st = &browserVerifyStatus{Commit: head.No, Running: true, Stage: "正在隔离沙箱启动候选 PBC…"}
		s.browserVerifyStatus[id] = st
	}
	s.browserVerifyMu.Unlock()
	if started {
		go s.runBrowserVerify(id, string(c.Role), job)
	}
	writeJSON(w, 202, map[string]any{"unit": id, "commit": st.Commit, "started": started, "status": st})
	return nil
}

func (s *Server) runBrowserVerify(id, actor string, j pipeline.BrowserJob) {
	run := s.browserRunner
	if run == nil {
		run = s.Pipe.VerifyBrowser
	}
	d, e := run(context.Background(), j)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stage := "浏览器验收完成"
	if d.Status == "error" || e.Status == "error" {
		stage = "浏览器验收执行异常"
	}
	if err := s.saveBrowserResults(ctx, id, actor, j, d, e); err != nil {
		stage = "浏览器验收结果未能落账"
	}
	s.browserVerifyMu.Lock()
	s.browserVerifyStatus[id] = &browserVerifyStatus{Commit: j.Head.No, Stage: stage}
	s.browserVerifyMu.Unlock()
	s.publish(id, "browser.verify.finished", map[string]any{"commit": j.Head.No})
}

// 双项共用一次 CAS。单独重跑时保留另一项已经取得的实测证据。
func (s *Server) saveBrowserResults(ctx context.Context, id, actor string, j pipeline.BrowserJob, d store.VisualDiffResult, e store.E2EVerifyResult) error {
	var facts []store.PendingFact
	if j.Visual {
		facts = append(facts, store.PendingFact{Type: store.FactVisualDiffRun, Payload: d})
	}
	if j.E2E {
		facts = append(facts, store.PendingFact{Type: store.FactAcceptanceE2ERun, Payload: e})
	}
	last := facts[len(facts)-1]
	for {
		if s.isUnitOrProjectDeleting(ctx, id, "") {
			return fmt.Errorf("%w：目标单元正在彻底删除清理中", errDeletingConflict)
		}
		v, err := s.loadCurrent(ctx, id)
		if err != nil {
			return err
		}
		_, err = s.Log.Append(ctx, id, last.Type, actor, last.Payload, store.AppendCondition{AfterSeq: v.Seq, Before: facts[:len(facts)-1]})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			return err
		}
	}
}

func (s *Server) getBrowserVerify(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.browserView(r, c, ActView)
	if err != nil {
		return err
	}
	commit := r.URL.Query().Get("commit")
	if commit == "" {
		commit = v.Commits[0].No
	}
	writeJSON(w, 200, map[string]any{"unit": v.PBC, "commit": commit, "status": s.browserStatus(v.PBC), "visual": v.VisualDiffsByCommit[commit], "e2e": v.E2EByCommit[commit], "unhandledDiffs": v.VisualUnhandledFor(commit)})
	return nil
}

func (s *Server) readBrowserVerifyImage(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.browserView(r, c, ActView)
	if err != nil {
		return err
	}
	digest := r.PathValue("digest")
	// 不能把全局制品仓库暴露成按任意摘要下载的接口。
	for _, d := range v.VisualDiffsByCommit {
		for _, p := range d.Pages {
			if digest == p.BaselineDigest || digest == p.ActualDigest || digest == p.DiffDigest {
				if s.Pipe == nil || s.Pipe.Store == nil {
					return errNotFound
				}
				b, err := s.Pipe.Store.Get(digest)
				if err != nil {
					return errNotFound
				}
				w.Header().Set("Content-Type", "image/png")
				w.Header().Set("Cache-Control", "private, no-store")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				_, err = w.Write(b)
				return err
			}
		}
	}
	return errNotFound
}

func (s *Server) waiveVisualDiff(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	v, err := s.browserView(r, c, ActAcceptProto)
	if err != nil {
		return err
	}
	var req store.VisualWaiver
	if err = browserBody(w, r, &req); err != nil {
		return err
	}
	req.Reason = logsafe.Text(strings.TrimSpace(req.Reason))
	n := v.VisualUnhandledFor(req.Commit)
	if req.Commit != v.Commits[0].No || n == nil || req.Reason == "" || len(req.Reason) > 2000 {
		return errBadRequest
	}
	for _, p := range v.VisualDiffsByCommit[req.Commit].Pages {
		if p.PageID != req.PageID || p.Passed || p.Waived {
			continue
		}
		_, err = s.Log.Append(r.Context(), v.PBC, store.FactVisualDiffWaived, string(c.Role), req, store.AppendCondition{AfterSeq: v.Seq})
		if errors.Is(err, store.ErrSnapshotChanged) {
			writeJSON(w, 409, map[string]string{"error": "比对证据已更新，请重新复核"})
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, 201, map[string]any{"unit": v.PBC, "commit": req.Commit, "unhandledDiffs": *n - 1})
		return nil
	}
	return fmt.Errorf("%w：页面没有待处理差异", errBadRequest)
}
