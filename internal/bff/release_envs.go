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
	PublicPreviewURL   string `json:"publicPreviewUrl,omitempty"`
	InternalPreviewURL string `json:"internalPreviewUrl,omitempty"`
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Tag                string `json:"tag"`
	Digest             string `json:"digest"`
	Commit             string `json:"commit"`
	URL                string `json:"url,omitempty"`
	Binary             bool   `json:"binary"`
	LedgerStatus       string `json:"ledgerStatus,omitempty"`
	RuntimeStatus      string `json:"runtimeStatus,omitempty"`
	Reason             string `json:"reason,omitempty"`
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
	// RuntimeStatus 是读时对账后的执行侧状态（running / missing / defined / unknown / inactive），
	// 与账本原始 Status 区分开：应用重启后账本仍记 active，但 RuntimeStatus 为 missing（Gitee #IL3GBO B15）。
	RuntimeStatus string `json:"runtimeStatus,omitempty"`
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

	targets, err := s.resolveProjectReleaseEnvs(r.Context(), proj)
	if err != nil {
		return err
	}
	out := releaseEnvsView{Proj: proj, Envs: make([]releaseEnvRow, 0, len(targets.names)), Diff: []domain.ReleaseEnvDiff{}}
	tags := make([]domain.ReleaseEnvTag, 0, len(targets.names))
	history := map[string][]string{}
	for _, env := range targets.names {
		b := latest[env]
		row := releaseEnvRow{Env: env, Units: []releaseEnvUnitView{}, Health: "unknown"}
		cfg, _ := targets.lookup(env)
		row.Target = cfg.DeployMode
		if cfg.ID == "" {
			var locked []store.ReleaseUnit
			if b != nil {
				locked = b.Units
			}
			row.Target = s.releaseTarget(env, locked)
		}
		if b == nil {
			row.Reason = "账本里这个环境没有发布批次"
			out.Envs = append(out.Envs, row)
			continue
		}

		row.BatchID, row.At, row.Status, row.SourceBatch = b.ID, b.At, b.Status, b.SourceBatch
		if b.Mode == "gray" && b.Canary != nil {
			st := b.CanaryStatus()
			row.CanaryStatus = &st
		}
		batchView := s.releaseBatchView(r, *b, byID)
		for _, u := range batchView.Units {
			row.Units = append(row.Units, releaseEnvUnitView{
				ID: u.ID, Name: u.Name, Tag: u.Tag, Digest: u.Digest, Commit: u.Commit, URL: u.URL,
				Binary: u.Binary, LedgerStatus: u.Status, RuntimeStatus: u.RuntimeStatus, Reason: u.RuntimeReason,
			})
		}
		row.Health, row.RuntimeStatus, row.Reason = releaseEnvHealthFromView(*b, batchView, s.Pipe != nil)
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
	out.Diff = domain.DiffReleaseEnvs(tags, history, targets.names)
	writeJSON(w, http.StatusOK, out)
	return nil
}

// releaseEnvHealth 判断某一批现在通不通。
//
// 复用 releaseBatchView：它已经算过「这个批次的业务入口现在通不通」（远端探活、
// 本机按 RuntimeID 核对进程与读时对账），这里只把结论归成 (health, runtimeStatus, reason)，
// 不再另写一套存活判断。
func (s *Server) releaseEnvHealth(r *http.Request, batch store.ReleaseBatch, byID map[string]store.Unit) (string, string) {
	view := s.releaseBatchView(r, batch, byID)
	health, _, reason := releaseEnvHealthFromView(batch, view, s.Pipe != nil)
	return health, reason
}

// releaseEnvHealthFromView 从已经读时对账过的 releaseBatchView 归并环境健康与运行态。
//
// 关键区分（Gitee #IL3GBO）：
//   - 纯定义单元（!u.Binary，如 Agent）按宪法 III 本就无独立进程，不归入「缺证据 unknown」去把同批健康的 PBC 拉成判不了；
//     混合批次（PBC 全部在线 + Agent 纯定义）判 ok 并注明另含纯定义单元；整批只有纯定义单元时才判 unknown 并写明原因。
//   - 本机部署进程重启后不在运行：判 dead + runtimeStatus="missing"，带出「进程已不在：…」原因，不留在 success。
func releaseEnvHealthFromView(batch store.ReleaseBatch, view releaseBatchView, hasPipe bool) (health, runtimeStatus, reason string) {
	switch batch.Status {
	case "active":
	case "pending":
		return "unknown", "unknown", "这一批还没部署完成，现在判不了"
	default:
		// rolledback / failed / superseded：账本说它已经不是这个环境在跑的那一版了。
		return "unknown", "inactive", "最近一批已" + releaseStatusText(batch.Status) + "，没有在跑的版本可核对"
	}
	alive, dead, unknown, defined := 0, 0, 0, 0
	for _, u := range view.Units {
		switch {
		case batch.Remote != nil && u.RuntimeStatus == "unknown":
			unknown++
			reason = u.RuntimeReason
		case u.BrowserReason != "" && batch.Remote != nil:
			dead++
			if reason == "" {
				reason = u.BrowserReason
			}
		case batch.Remote != nil && u.BrowserURL != "":
			alive++
		case batch.Remote != nil:
			dead++
			if reason == "" {
				reason = "远端地址未通过本批提交的健康检查"
			}
		case !u.Binary:
			// 纯定义制品（如 Agent）按设计没有独立进程，单独计数，不与「执行侧未接入」混淆。
			defined++
		case !hasPipe:
			unknown++
			if reason == "" {
				reason = "执行侧未接入，查不到进程"
			}
		case u.HealthURL != "":
			alive++
		default:
			dead++
			if reason == "" {
				if u.RuntimeReason != "" {
					reason = u.RuntimeReason
				} else {
					reason = "进程已不在：当前服务未托管该部署进程，请重新发布"
				}
			}
		}
	}
	switch {
	case len(view.Units) == 0:
		return "unknown", "unknown", "这一批没有单元，判不了"
	case dead > 0:
		return "dead", "missing", reason
	case unknown > 0:
		return "unknown", "unknown", reason
	case alive > 0 && defined > 0:
		return "ok", "running", fmt.Sprintf("可执行单元均在线（%d 个）；另含 %d 个纯定义单元无独立进程", alive, defined)
	case alive > 0:
		return "ok", "running", ""
	case defined > 0:
		return "unknown", "defined", fmt.Sprintf("本批仅含 %d 个纯定义单元（Agent），无独立进程可探活", defined)
	default:
		return "unknown", "unknown", "账本里这个环境没有部署事实"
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
