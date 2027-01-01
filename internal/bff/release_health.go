package bff

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/store"
)

type releaseUnitView struct {
	PublicPreviewURL   string `json:"publicPreviewUrl,omitempty"`
	InternalPreviewURL string `json:"internalPreviewUrl,omitempty"`

	store.ReleaseUnit
	HealthURL     string `json:"healthUrl,omitempty"`
	BrowserURL    string `json:"browserUrl,omitempty"`
	BrowserReason string `json:"browserReason,omitempty"`
	// RuntimeStatus 与 RuntimeReason 是读时对账后的执行侧现状（Gitee #IL3GBO B15）：
	// running / missing / defined / unknown / rolledback，不改写账本原状态。
	RuntimeStatus string `json:"runtimeStatus,omitempty"`
	RuntimeReason string `json:"runtimeReason,omitempty"`
}

type releaseBatchView struct {
	store.ReleaseBatch
	Units []releaseUnitView `json:"units"`
	// CanaryStatus 是分批放量的放量比例与逐批状态（#IL2RJ2）。全量批次没有这一项。
	//
	// 字段名与批次事实里的 canary（分批计划）分开：两个都叫 canary 会让读 JSON 的人
	// 分不清哪份是「当时打算怎么放」、哪份是「现在放到哪」。
	// 它在服务端算而不是页面算：比例与每批状态都来自同一次账本重放，
	// 页面各自再算一遍迟早和事实对不上。缺证据时 known=false + reason，
	// 页面照实说「判不了」，不编一个百分比。
	CanaryStatus *store.CanaryStatus `json:"canaryStatus,omitempty"`
	// CurrentForEnv 与 SupersededBy 是读时判定的「环境当前生效批次」标记（Gitee #IL3GBO B14）：
	// 账本里的历史 active 批次保持不可变（status 仍为 active），但只有同一环境最新且仍为 active
	// 的批次才标 CurrentForEnv=true；更早的 active 批次由 SupersededBy 指明后续替代批次。
	CurrentForEnv bool   `json:"currentForEnv"`
	SupersededBy  string `json:"supersededBy,omitempty"`
}

// markCurrentEnvBatches 在批次列表（新的在前）上读时标注每个环境当前正在生效的批次。
//
// 仅同一环境最新一条已落地（非 pending）且 status=="active" 的批次标 CurrentForEnv=true；
// 更早的 active 批次保持账本 status=="active" 不变，但 CurrentForEnv=false 且 SupersededBy 指向
// 该环境更新的已落地批次（优先取最新 active 批次，若更新批次已回滚/失败则指向该最新批次），
// 避免页面把历史批次误读成当前线上版本，也避免远端 pending 批次尚未完成时误撤旧 active 标记。
func markCurrentEnvBatches(batches []releaseBatchView) {
	latestSettledIdx := map[string]int{}
	latestActiveID := map[string]string{}
	for i := range batches {
		env := batches[i].Env
		if batches[i].Status != "pending" {
			if _, ok := latestSettledIdx[env]; !ok {
				latestSettledIdx[env] = i
			}
		}
		if batches[i].Status == "active" && latestActiveID[env] == "" {
			latestActiveID[env] = batches[i].ID
			// 联合回滚明确恢复上一批。普通回滚没有恢复证据，仍不提升历史 active。
			top := batches[latestSettledIdx[env]]
			if top.Status == "rolledback" && top.Remote.Joint() && top.Remote.PreviousBatch == batches[i].ID && batches[i].Remote.Joint() {
				latestSettledIdx[env] = i
			}
		}
	}
	for i := range batches {
		b := &batches[i]
		b.CurrentForEnv = false
		b.SupersededBy = ""
		topIdx, hasSettled := latestSettledIdx[b.Env]
		if b.Status == "active" {
			if hasSettled && i == topIdx {
				b.CurrentForEnv = true
			} else if act := latestActiveID[b.Env]; act != "" && act != b.ID {
				b.SupersededBy = act
			} else if hasSettled {
				b.SupersededBy = batches[topIdx].ID
			}
		} else if b.Status == "superseded" {
			if act := latestActiveID[b.Env]; act != "" && act != b.ID {
				b.SupersededBy = act
			}
		}
	}
}

// localProcessMissingReason 读时对账：解释为什么本机部署的进程当前不在运行（Gitee #IL3GBO B15）。
//
// 区分「已回滚」「上线复核丢失」「同环境已被新部署替换」「当前服务未托管（如应用重启回收或进程退出）」，
// 不依赖追加账本事实，从而守住事实账本不可变与重放确定性。
func (s *Server) localProcessMissingReason(unitID, env, commit, digest, deployURL, runtimeID, ledgerStatus string) string {
	switch ledgerStatus {
	case "rolledback":
		return "该批次已回滚，进程已停止"
	case "lost":
		return "进程已不在：批次上线复核时进程已退出"
	}
	if s.Pipe == nil || s.Pipe.Dep == nil {
		return "执行侧未接入，查不到进程"
	}
	if inst, ok := s.Pipe.Dep.Instance(unitID, env); ok {
		sameURL := deployURL == "" || inst.URL == deployURL
		sameRuntime := runtimeID == "" || inst.RuntimeID == runtimeID
		sameCommit := commit == "" || inst.Commit == commit
		sameDigest := digest == "" || inst.Digest == digest
		if !sameURL || !sameRuntime || !sameCommit || !sameDigest {
			return "进程已不在：同环境已被新部署替换，旧进程已停止"
		}
	}
	return "进程已不在：当前服务未托管该部署进程（可能因应用重启后回收或进程已退出），请重新发布"
}

func (s *Server) releaseBatchView(r *http.Request, batch store.ReleaseBatch, units map[string]store.Unit) releaseBatchView {
	view := releaseBatchView{
		ReleaseBatch:  batch,
		Units:         make([]releaseUnitView, 0, len(batch.Units)),
		CurrentForEnv: batch.Status == "active",
	}
	// 只在账本里真的有分批计划时才给这一项：早年那种「选了灰度但一次性全上」的记录
	// 不该被打扮成「分批 · 判不了」——页面要能直接说「早年灰度未分批」（#IL2RJ2）。
	if batch.Mode == "gray" && batch.Canary != nil {
		st := batch.CanaryStatus()
		view.CanaryStatus = &st
	}
	for _, unit := range batch.Units {
		entry := releaseUnitView{ReleaseUnit: unit}
		if batch.Remote != nil {
			entry.BrowserURL = ""
			if batch.Status == "pending" {
				entry.RuntimeStatus = "pending"
			}
			if pub, internal, link := gatewayPreview(batch, unit.ID); link != "" {
				entry.PublicPreviewURL, entry.InternalPreviewURL, entry.BrowserURL = pub, internal, link
				entry.RuntimeStatus = "unknown"
				entry.RuntimeReason = "网关路由已同步，尚未实时探测业务进程"
				view.Units = append(view.Units, entry)
				continue
			}
			publicURL := remoteUnitURL(batch, unit.ID)
			if batch.Remote.Provider == "ssh" {
				// 远端目标按批次所属环境取：同一个单元的 SIT 与 UAT 是两台服务器（#IL2RJ0）。
				var t *sshSITTarget
				if targets, err := s.resolveProjectReleaseEnvs(r.Context(), batch.Proj); err == nil {
					if cfg, ok := targets.lookup(batch.Env); ok {
						t, _ = s.projectSSH(withReleaseTarget(r, cfg).Context(), batch.Env, false)
					}
				}
				if t != nil && t.matchesURL(batch, unit.ID) && batch.Status == "active" && sshSITHealthy(r.Context(), t.probeURLForBatch(batch, unit.ID), unit.ID, unit.Commit) {
					entry.BrowserURL = publicURL
					entry.RuntimeStatus = "running"
				} else if batch.Status == "active" {
					entry.BrowserReason = "远端 " + batch.Env + " 地址未通过本批提交的健康检查"
					entry.RuntimeStatus = "missing"
					entry.RuntimeReason = entry.BrowserReason
				} else if batch.Status == "rolledback" {
					entry.RuntimeStatus = "rolledback"
				}
			} else if (batch.Remote.DeployMode == "compose" || batch.Remote.DeployMode == "helm" || s.gitLabSIT.matches(batch)) && batch.Status == "active" && publicURL != "" && remoteSITHealthy(r.Context(), strings.TrimRight(publicURL, "/"), unit.ID, unit.Commit) {
				entry.BrowserURL = publicURL
				entry.RuntimeStatus = "running"
			} else if batch.Status == "active" {
				entry.BrowserReason = "远端地址未通过本批提交的健康检查"
				entry.RuntimeStatus = "missing"
				entry.RuntimeReason = entry.BrowserReason
			} else if batch.Status == "rolledback" {
				entry.RuntimeStatus = "rolledback"
			}
			view.Units = append(view.Units, entry)
			continue
		}
		instance, _, alive := s.releaseUnitRuntime(batch, unit)
		path := "/api/projects/" + url.PathEscape(batch.Proj) + "/releases/" +
			url.PathEscape(batch.ID) + "/units/" + url.PathEscape(unit.ID)
		if alive {
			entry.HealthURL = path + "/health"
		}
		switch {
		case !unit.Binary:
			entry.RuntimeStatus = "defined"
			entry.RuntimeReason = "纯定义制品（Agent），无独立进程"
		case batch.Status == "rolledback" || unit.Status == "rolledback":
			entry.RuntimeStatus = "rolledback"
			entry.RuntimeReason = "该批次已回滚，进程已停止"
		case batch.Status == "pending":
			entry.RuntimeStatus = "pending"
		case batch.Status != "active":
			if unit.URL == "" {
				entry.RuntimeStatus = "inactive"
			} else if _, live := s.releaseUnitLiveInstance(batch, unit); live {
				entry.RuntimeStatus = "running"
			} else {
				entry.RuntimeStatus = "missing"
				entry.RuntimeReason = s.localProcessMissingReason(unit.ID, batch.Env, unit.Commit, unit.Digest, unit.URL, unit.RuntimeID, unit.Status)
			}
		case s.Pipe == nil || s.Pipe.Dep == nil:
			entry.RuntimeStatus = "unknown"
			entry.RuntimeReason = "执行侧未接入，查不到进程"
		case alive:
			entry.RuntimeStatus = "running"
		default:
			entry.RuntimeStatus = "missing"
			entry.RuntimeReason = s.localProcessMissingReason(unit.ID, batch.Env, unit.Commit, unit.Digest, unit.URL, unit.RuntimeID, unit.Status)
		}
		if batch.Status == "active" && batch.Env == "SIT" && isGenericPBC(units[unit.ID]) {
			// 入口属于当前部署进程和批次，不能把历史 URL 当成仍能访问的应用。
			_, local := workbenchRuntimePort(r)
			switch {
			case !alive || unit.Status != "deployed":
				entry.BrowserReason = "该批次的业务进程未运行或已替换"
			case !instance.BrowserReady:
				entry.BrowserReason = "该批次未使用部署器分配的地址，业务入口不可用"
			case !local:
				entry.BrowserReason = "请从本机工作台地址打开业务页面"
			default:
				entry.BrowserURL = path + "/open"
			}
		} else {
			entry.BrowserURL = unit.BrowserURL
		}
		view.Units = append(view.Units, entry)
	}
	return view
}

func (s *Server) releaseUnitInstance(batch store.ReleaseBatch, unit store.ReleaseUnit) (deployer.Instance, bool) {
	if batch.Status != "active" || !unit.Binary || unit.URL == "" || unit.RuntimeID == "" || s.Pipe == nil || s.Pipe.Dep == nil {
		return deployer.Instance{}, false
	}
	return s.releaseUnitLiveInstance(batch, unit)
}

// releaseUnitLiveInstance 只认「这条批次冻结的那个进程还在跑」，不看批次状态。
//
// 回滚要用它：分批放量中途失败时批次已经是 failed，但已放量那几批的进程特意留着
// （那正是「停在已放量比例」），整批回滚必须能按 RuntimeID 认人把它收掉（#IL2RJ2）。
// 健康入口不用它——那里「批次不是 active 就不给入口」的语义不变。
func (s *Server) releaseUnitLiveInstance(batch store.ReleaseBatch, unit store.ReleaseUnit) (deployer.Instance, bool) {
	if !unit.Binary || unit.URL == "" || unit.RuntimeID == "" || s.Pipe == nil || s.Pipe.Dep == nil {
		return deployer.Instance{}, false
	}
	instance, ok := s.Pipe.Dep.Instance(unit.ID, batch.Env)
	// 实例启动与批次落链可能交错，因此以冻结的实例标识为准。
	if !ok || instance.Commit != unit.Commit || instance.Digest != unit.Digest || instance.URL != unit.URL ||
		unit.RuntimeID != instance.RuntimeID {
		return deployer.Instance{}, false
	}
	return instance, true
}

func (s *Server) releaseUnitRuntime(batch store.ReleaseBatch, unit store.ReleaseUnit) (deployer.Instance, string, bool) {
	instance, ok := s.releaseUnitInstance(batch, unit)
	if !ok {
		return deployer.Instance{}, "", false
	}
	endpoint := releaseHealthEndpoint(instance.URL)
	return instance, endpoint, endpoint != ""
}

func releaseHealthEndpoint(address string) string {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "http" || target.User != nil || !net.ParseIP(target.Hostname()).IsLoopback() ||
		target.Port() == "" || (target.Path != "" && target.Path != "/") || target.RawQuery != "" || target.Fragment != "" {
		return ""
	}
	target.Path, target.RawPath = "/healthz", ""
	return target.String()
}

func (s *Server) releaseUnitHealth(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	w.Header().Set("Cache-Control", "no-store")
	if err := c.require(ActView); err != nil {
		return err
	}
	releases, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	for _, batch := range releases.Batches {
		if batch.Proj != r.PathValue("id") || batch.ID != r.PathValue("batchID") {
			continue
		}
		for _, unit := range batch.Units {
			if unit.ID == r.PathValue("unitID") {
				return s.verifyReleaseUnit(w, r, batch, unit)
			}
		}
		break
	}
	return fmt.Errorf("%w：批次不包含该单元", errNotFound)
}

func (s *Server) verifyReleaseUnit(w http.ResponseWriter, r *http.Request, batch store.ReleaseBatch, unit store.ReleaseUnit) error {
	instance, endpoint, ok := s.releaseUnitRuntime(batch, unit)
	if !ok {
		return fmt.Errorf("%w：该批次的 PBC 进程未运行或已替换", errNotFound)
	}
	probe, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(probe)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "PBC 健康检查无响应"})
		return nil
	}
	defer response.Body.Close()
	var health struct {
		OK     bool   `json:"ok"`
		Unit   string `json:"unit"`
		Commit string `json:"commit"`
	}
	if response.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&health) != nil ||
		!health.OK || health.Unit != unit.ID || (health.Commit != "" && health.Commit != unit.Commit) {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "PBC 健康检查未通过或返回的单元、版本不匹配"})
		return nil
	}
	if current, _, alive := s.releaseUnitRuntime(batch, unit); !alive || current.RuntimeID != instance.RuntimeID {
		return fmt.Errorf("%w：该批次的 PBC 进程已停止或替换", errNotFound)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "project": batch.Proj, "batch": batch.ID, "environment": batch.Env,
		"unit": unit.ID, "commit": unit.Commit, "tag": unit.Tag, "digest": unit.Digest,
	})
	return nil
}
