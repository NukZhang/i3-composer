package bff

import (
	"context"
	"fmt"
	"net/http"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件是「各环境在跑什么」与「晋级」的读接口与写接口（Gitee #IL2RJ0）。
//
// 数据全部来自账本：批次（release.batch.created 及其 progress / rollback / remote 事实）
// 决定「这个环境发了哪一批、锁了哪几个 tag 与 digest」；部署事实（deploy.succeeded）
// 只是同一件事落在单元账本上的那一份。健康是执行侧的事实（进程在不在、远端 /healthz 通不通），
// 它不在账本里，所以缺证据时只能写 unknown（「判不了」），不能拿账本当进程真相（#29）。

// releaseEnvUnitView 是一个环境里正在跑（或最近一批要跑）的单元。
type releaseEnvUnitView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
	Commit string `json:"commit"`
	URL    string `json:"url,omitempty"`
}

// releaseEnvRow 是一个环境一行。
type releaseEnvRow struct {
	Env string `json:"env"`
	// Target 是这个环境走哪条落地通道：gitlab / ssh / local；空 = 没有目标（发不了）。
	Target string               `json:"target"`
	Units  []releaseEnvUnitView `json:"units"`
	// BatchID / At / Status 来自这个环境最近一条批次事实；没有批次时 BatchID 为空、Status 为空。
	BatchID string `json:"batchId,omitempty"`
	At      string `json:"at,omitempty"`
	Status  string `json:"status,omitempty"`
	// Health 只取 ok / dead / unknown：ok 要有执行侧的存活证据，缺证据一律 unknown。
	Health string `json:"health"`
	Reason string `json:"reason,omitempty"`
	// SourceBatch 是这一批的晋级来源（没有就是空）。
	SourceBatch string `json:"sourceBatch,omitempty"`
	// CanaryStatus 只在这个环境最近一批是 gray 时出现（#IL2RJ2）：
	// 已放量 N/M 是从进度事实算出来的，老 gray 记录没有分批证据时 known=false + reason。
	CanaryStatus *store.CanaryStatus `json:"canaryStatus,omitempty"`
}

// releaseEnvsView 是 GET /api/projects/{id}/release-envs 的返回。
type releaseEnvsView struct {
	Proj string                  `json:"proj"`
	Envs []releaseEnvRow         `json:"envs"`
	Diff []domain.ReleaseEnvDiff `json:"diff"`
}

// releaseTarget 判断某个环境走哪条落地通道。与 release / advance 选通道是同一个判据：
// 页面显示的「目标」必须就是真正会发出去的那条路。
func (s *Server) releaseTarget(env string, units []store.ReleaseUnit) string {
	if s.gitLabSIT.includes(env, units) {
		return "gitlab"
	}
	if t := s.sshTarget(env); t != nil && t.includes(env, units) {
		return "ssh"
	}
	if s.Pipe != nil {
		return "local"
	}
	return ""
}

// releaseEnvs 按环境汇总「在跑什么」并给出环境差异。
func (s *Server) releaseEnvs(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	proj := r.PathValue("id")
	if err := s.requireProject(r.Context(), proj); err != nil {
		return err
	}
	byID, err := s.projectUnits(r.Context(), proj)
	if err != nil {
		return err
	}
	rv, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}

	// 每个环境取最近一条批次（Batches 新的在前，见 ProjectReleases）。
	latest := map[string]*store.ReleaseBatch{}
	for i := range rv.Batches {
		b := &rv.Batches[i]
		if b.Proj != proj {
			continue
		}
		if _, ok := latest[b.Env]; !ok {
			latest[b.Env] = b
		}
	}

	out := releaseEnvsView{Proj: proj, Envs: make([]releaseEnvRow, 0, len(ReleaseEnvs)), Diff: []domain.ReleaseEnvDiff{}}
	tags := make([]domain.ReleaseEnvTag, 0, len(ReleaseEnvs))
	history := map[string][]string{}
	for _, env := range ReleaseEnvs {
		b := latest[env]
		row := releaseEnvRow{Env: env, Units: []releaseEnvUnitView{}, Health: "unknown"}
		if b == nil {
			row.Target = s.releaseTarget(env, nil)
			row.Reason = "账本里这个环境没有发布批次"
			out.Envs = append(out.Envs, row)
			continue
		}
		row.Target = s.releaseTarget(env, b.Units)
		row.BatchID, row.At, row.Status, row.SourceBatch = b.ID, b.At, b.Status, b.SourceBatch
		if b.Mode == "gray" && b.Canary != nil {
			st := b.CanaryStatus()
			row.CanaryStatus = &st
		}
		for _, u := range b.Units {
			row.Units = append(row.Units, releaseEnvUnitView{
				ID: u.ID, Name: u.Name, Tag: u.Tag, Digest: u.Digest, Commit: u.Commit, URL: u.URL,
			})
		}
		row.Health, row.Reason = s.releaseEnvHealth(r, *b, byID)
		if b.Status == "active" {
			// 差异只比「真在跑」的版本：回滚或失败的环境没有在跑的单元，拿去比会把
			// 「这一档刚撤下来」说成「落后几个 tag」。
			for _, u := range b.Units {
				if u.Tag == "" {
					continue
				}
				tags = append(tags, domain.ReleaseEnvTag{Env: env, Unit: u.ID, Tag: u.Tag, Digest: u.Digest})
			}
		}
		out.Envs = append(out.Envs, row)
	}

	// tag 先后取单元自己的账本：Commits 新的在前，与 domain.DiffReleaseEnvs 的口径一致。
	for _, u := range byID {
		v, err := s.load(r, u.ID)
		if err != nil {
			return err
		}
		list := make([]string, 0, len(v.Commits))
		for _, cm := range v.Commits {
			if cm.Tag != "" {
				list = append(list, cm.Tag)
			}
		}
		history[u.ID] = list
	}
	out.Diff = domain.DiffReleaseEnvs(tags, history, ReleaseEnvs)
	writeJSON(w, http.StatusOK, out)
	return nil
}

// releaseEnvHealth 判断某一批现在通不通。
//
// 复用 releaseBatchView：它已经算过「这个批次的业务入口现在通不通」（远端探活、
// 本机按 RuntimeID 核对进程），这里只把结论归成 ok / dead / unknown 三种，
// 不再另写一套存活判断。
func (s *Server) releaseEnvHealth(r *http.Request, batch store.ReleaseBatch, byID map[string]store.Unit) (string, string) {
	switch batch.Status {
	case "active":
	case "pending":
		return "unknown", "这一批还没部署完成，现在判不了"
	default:
		// rolledback / failed / superseded：账本说它已经不是这个环境在跑的那一版了。
		return "unknown", "最近一批已" + releaseStatusText(batch.Status) + "，没有在跑的版本可核对"
	}
	view := s.releaseBatchView(r, batch, byID)
	alive, dead, unknown := 0, 0, 0
	reason := ""
	for _, u := range view.Units {
		switch {
		case u.BrowserReason != "" && batch.Remote != nil:
			dead++
			if reason == "" {
				reason = u.BrowserReason
			}
		case batch.Remote != nil && u.BrowserURL != "":
			alive++
		case batch.Remote != nil:
			dead++
		case !u.Binary:
			// 只有定义制品的单元没有独立进程，健康这件事没有证据可核。
			unknown++
			if reason == "" {
				reason = "只有定义制品，没有独立进程可核对"
			}
		case s.Pipe == nil:
			unknown++
			if reason == "" {
				reason = "执行侧未接入，查不到进程"
			}
		case u.HealthURL != "":
			alive++
		case u.Status == "rolledback" || u.Status == "lost":
			dead++
			if reason == "" {
				reason = "这一批的进程已不在运行"
			}
		default:
			dead++
			if reason == "" {
				reason = "进程查不到"
			}
		}
	}
	switch {
	case len(view.Units) == 0:
		return "unknown", "这一批没有单元，判不了"
	case dead > 0:
		return "dead", reason
	case unknown > 0:
		return "unknown", reason
	case alive > 0:
		return "ok", ""
	default:
		return "unknown", "账本里这个环境没有部署事实"
	}
}

func releaseStatusText(status string) string {
	switch status {
	case "rolledback":
		return "回滚"
	case "failed":
		return "失败"
	case "superseded":
		return "被替换"
	case "pending":
		return "部署中"
	default:
		return status
	}
}

// ---------- 项目存在性与单元登记 ----------

func (s *Server) requireProject(ctx context.Context, proj string) error {
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return err
	}
	for _, p := range pv.Projects {
		if p.ID == proj {
			return nil
		}
	}
	return fmt.Errorf("%w：项目 %s 不存在", errNotFound, proj)
}

func (s *Server) projectUnits(ctx context.Context, proj string) (map[string]store.Unit, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]store.Unit{}
	for _, u := range uv.Units {
		if u.Proj == proj {
			byID[u.ID] = u
		}
	}
	return byID, nil
}
