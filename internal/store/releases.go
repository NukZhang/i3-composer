package store

import (
	"encoding/json"
	"fmt"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 发布编排是项目级的动作（v3.2）：单元只做到「可以交付」并打 tag 进池，
// 上哪个环境、和谁一起上，由批次决定。
//
// 批次是发布的单位，不是单元：
//   - 一个批次锁住若干单元的 tag 与 digest，生成后不可改；
//   - 回滚只能整批回——只回一半会留下说不清的组合；
//   - 没打 tag 的单元进不来，也不会被「顺手带上」。

// ReleaseUnit 是批次里锁定的一个交付物。
type ReleaseUnit struct {
	Metrics        *domain.ManifestObservability `json:"metrics,omitempty"`
	DaprEnabled    bool                          `json:"daprEnabled,omitempty"`
	ArtifactKind   string                        `json:"artifactKind,omitempty"`
	DeployOrder    int                           `json:"deployOrder,omitempty"`
	ImageRef       string                        `json:"imageRef,omitempty"`
	ImageDigest    string                        `json:"imageDigest,omitempty"`
	ManifestDigest string                        `json:"manifestDigest,omitempty"`
	Execution      *domain.ExecutionPlan         `json:"execution,omitempty"`
	ID             string                        `json:"id"`
	Name           string                        `json:"name"`
	Kind           string                        `json:"kind"`
	AgentID        string                        `json:"agentId,omitempty"`
	Tag            string                        `json:"tag"`
	Commit         string                        `json:"commit"`
	Digest         string                        `json:"digest"`
	GitReview      *ReleaseGitReview             `json:"gitReview,omitempty"`
	Binary         bool                          `json:"binary"`
	URL            string                        `json:"url,omitempty"` // Agent 产物没有进程，就是空
	BrowserURL     string                        `json:"browserUrl,omitempty"`
	RuntimeID      string                        `json:"runtimeId,omitempty"`
	Status         string                        `json:"status"` // deployed | activated | rolledback
	// BatchIndex 是这条单元属于分批放量的第几批（从 0 起）。它不写在批次事实里，
	// 而是重放 progress 事实时填上：只有已发生的进度能回答「这一批上到第几批了」。
	// 老批次（包括早年那种「灰度但没真分批」的）没有它，保持 nil，页面据此照实说。
	BatchIndex *int `json:"-"`
}

// ReleaseGitReview 是写批次时从 Git 核对的合并证据。历史批次没有这部分仍可重放。
type ReleaseGitReview struct {
	Provider  string `json:"provider"`
	Repo      string `json:"repo"`
	Number    string `json:"number"`
	URL       string `json:"url"`
	Base      string `json:"base"`
	HeadSHA   string `json:"headSha"`
	State     string `json:"state"`
	CheckedAt string `json:"checkedAt"`
}

type ReleaseMigrationReceipt struct {
	BindingDigest           string   `json:"bindingDigest,omitempty"`
	Checked                 []string `json:"checked,omitempty"`
	RequiresSnapshotRestore bool     `json:"requiresSnapshotRestore,omitempty"`
	DestructiveUnits        []string `json:"destructiveUnits,omitempty"`
}

// RemoteRelease 保存可恢复的远端 SIT 发布证据（支持 GitLab CI 与直连 SSH 两种通道）。
type RemoteRelease struct {
	HelmNamespace          string                   `json:"helmNamespace,omitempty"`
	PublicPreviewURL       string                   `json:"publicPreviewUrl,omitempty"`
	InternalPreviewURL     string                   `json:"internalPreviewUrl,omitempty"`
	UnitPublicURLs         map[string]string        `json:"unitPublicUrls,omitempty"`
	UnitInternalURLs       map[string]string        `json:"unitInternalUrls,omitempty"`
	GatewayRouteIDs        []string                 `json:"gatewayRouteIds,omitempty"`
	GatewaySyncedAt        string                   `json:"gatewaySyncedAt,omitempty"`
	HelmRelease            string                   `json:"helmRelease,omitempty"`
	HelmRevision           int                      `json:"helmRevision,omitempty"`
	ComposeProject         string                   `json:"composeProject,omitempty"`
	RenderedManifestDigest string                   `json:"renderedManifestDigest,omitempty"`
	MigrationReceipt       *ReleaseMigrationReceipt `json:"migrationReceipt,omitempty"`
	SnapshotRefs           map[string]string        `json:"snapshotRefs,omitempty"`
	PreviousBatch          string                   `json:"previousBatch,omitempty"`
	EnvID                  string                   `json:"envId,omitempty"`
	DeployMode             string                   `json:"deployMode,omitempty"`
	UnitImages             map[string]string        `json:"unitImages,omitempty"`
	UnitURLs               map[string]string        `json:"unitUrls,omitempty"`
	UnitDigests            map[string]string        `json:"unitDigests,omitempty"`
	UnitStatuses           map[string]string        `json:"unitStatuses,omitempty"`
	Provider               string                   `json:"provider,omitempty"` // "" / "gitlab" = GitLab SIT；"ssh" = 直连 SSH Docker SIT
	ProjectID              int64                    `json:"projectId,omitempty"`
	Ref                    string                   `json:"ref"`
	PublicURL              string                   `json:"publicUrl"`
	CommitSHA              string                   `json:"commitSha,omitempty"`
	PipelineID             int64                    `json:"pipelineId,omitempty"`
	PipelineURL            string                   `json:"pipelineUrl,omitempty"`
	ImageDigest            string                   `json:"imageDigest,omitempty"`
	RollbackOf             string                   `json:"rollbackOf,omitempty"`
	RollbackImage          string                   `json:"rollbackImage,omitempty"`
	RollbackSource         string                   `json:"rollbackSource,omitempty"`
	VerificationPending    bool                     `json:"verificationPending,omitempty"`
}

type RemoteReleaseUpdate struct {
	HelmRelease            string                   `json:"helmRelease,omitempty"`
	HelmRevision           int                      `json:"helmRevision,omitempty"`
	ComposeProject         string                   `json:"composeProject,omitempty"`
	RenderedManifestDigest string                   `json:"renderedManifestDigest,omitempty"`
	MigrationReceipt       *ReleaseMigrationReceipt `json:"migrationReceipt,omitempty"`
	SnapshotRefs           map[string]string        `json:"snapshotRefs,omitempty"`
	PreviousBatch          string                   `json:"previousBatch,omitempty"`
	EnvID                  string                   `json:"envId,omitempty"`
	DeployMode             string                   `json:"deployMode,omitempty"`
	UnitImages             map[string]string        `json:"unitImages,omitempty"`
	UnitURLs               map[string]string        `json:"unitUrls,omitempty"`
	UnitDigests            map[string]string        `json:"unitDigests,omitempty"`
	UnitStatuses           map[string]string        `json:"unitStatuses,omitempty"`
	ID                     string                   `json:"id"`
	Proj                   string                   `json:"proj"`
	Phase                  string                   `json:"phase"`
	CommitSHA              string                   `json:"commitSha,omitempty"`
	PipelineID             int64                    `json:"pipelineId,omitempty"`
	PipelineURL            string                   `json:"pipelineUrl,omitempty"`
	ImageDigest            string                   `json:"imageDigest,omitempty"`
	Reason                 string                   `json:"reason,omitempty"`
}

// CanaryBatch 是分批放量里的一批：放哪些单元。
//
// 只记单元集合，不记「这一批占百分之几」——占比是派生的（这一批单元数 / 批次单元总数），
// 另存一个比例字段迟早会和单元集合对不上（例如后来补了一条进度事实）。
type CanaryBatch struct {
	Units []string `json:"units"`
}

// CanaryPlan 是分批放量的参数，与批次同一条事实落账。
//
// 它是「当时打算怎么放」的定格：批次回放时按它把单元归到第几批，
// 不看今天的配置、不读时钟——重放必须确定性。
type CanaryPlan struct {
	Batches []CanaryBatch `json:"batches"`
	// IntervalSeconds 是批间间隔：上一批过完健康门禁之后，等多久再起下一批。
	IntervalSeconds int `json:"intervalSeconds,omitempty"`
	// OnFailure 是失败策略：stop（停在已放量比例）/ continue（继续后批，整批最终 failed）。
	OnFailure string `json:"onFailure,omitempty"`
}

// CanaryOnFailure 是失败策略的两个取值。空值按 stop 处理：
// 不确定的时候停下来，比替人多放几批安全。
const (
	CanaryStop     = "stop"
	CanaryContinue = "continue"
)

// ReleaseBatch 是一个发布批次。
type ReleaseBatch struct {
	Remote *RemoteRelease `json:"remote,omitempty"`
	ID     string         `json:"id"`
	Proj   string         `json:"proj"`
	Env    string         `json:"env"`
	Mode   string         `json:"mode"` // full | gray（gray = 真分批放量，见 Canary；早期没有 Canary 的 gray 记录读出来照实显示为「未分批」）
	Units  []ReleaseUnit  `json:"units"`
	By     string         `json:"by"`
	At     string         `json:"at"`
	Status string         `json:"status"` // active | rolledback | failed
	// Canary 只在 mode=gray 且真的分批时才有。老批次（含早年「灰度但没分批」的记录）是 nil。
	Canary *CanaryPlan `json:"canary,omitempty"`
	// FailedBatches 是分批放量里没过的批次下标，由 release.batch.failed 事实点名后重放填上。
	// 批次事实本身不带它（落账时还不知道哪一批会失败）；老失败事实没有这个字段，重放出来是空。
	FailedBatches []int `json:"failedBatches,omitempty"`
	// Reason 只在 failed 时有：哪一步没成。失败批次也留在账上——
	// 以前它连记录都没有，账本于是留下「success、无批次引用、指向死进程」的部署事实（#41）。
	Reason     string `json:"reason,omitempty"`
	RollbackAt string `json:"rollbackAt,omitempty"`
	RollbackBy string `json:"rollbackBy,omitempty"`
	// SourceBatch 是晋级批次的来源批次（#IL2RJ0）：这一批的 tag 与 digest 锁的是来源批次锁过的东西，
	// 不是重新取 HEAD。老事实没有这个字段，重放出来就是空，行为不变。
	SourceBatch string `json:"sourceBatch,omitempty"`
}

// ReleasesView 是 releases 日志的投影。批次新的在前。
type ReleasesView struct {
	Seq     int            `json:"seq"`
	Batches []ReleaseBatch `json:"batches"`
}

// CanaryBatchState 是分批放量里某一批现在的状态。
//
// 全部从账本事实算：批次事实给出「本来打算怎么分批」，进度事实给出「这一批里哪些单元真起了进程」，
// 失败事实点出「哪一批没过」。都不看执行侧的活进程，也不读时钟。
type CanaryBatchState struct {
	Index int      `json:"index"`
	Units []string `json:"units"`
	// Status：failed（这一批没过）/ deployed（可执行单元都已上线）/ partial（起来了一部分）/
	// pending（还没走到）/ defined（这一批只有定义制品，没有进程可起）。
	Status   string `json:"status"`
	Deployed int    `json:"deployed"` // 这一批已落进度事实的可执行单元数
	Total    int    `json:"total"`    // 这一批的可执行单元数
}

// CanaryStatus 是分批放量的放量比例。
//
// 比例是算出来的，不是另存的字段：分母是可执行单元总数，分子是「已经整批成功」的那几批里的可执行单元数。
// 只算可执行单元，是因为定义制品没有进程——把没有进程的单元算进「已放量」，等于报一个不存在的百分比。
type CanaryStatus struct {
	Known    bool               `json:"known"`
	Reason   string             `json:"reason,omitempty"`
	Deployed int                `json:"deployed"`
	Total    int                `json:"total"`
	Percent  int                `json:"percent"`
	Batches  []CanaryBatchState `json:"batches"`
}

// CanaryStatus 重放一个批次的放量情况。
//
// 没有分批计划的老批次（早年那种「选了灰度但其实一次性全上」的记录）Known=false，
// 页面据此照实说「早年灰度未分批」，不冒充成分批过。
func (b ReleaseBatch) CanaryStatus() CanaryStatus {
	st := CanaryStatus{Batches: []CanaryBatchState{}}
	if b.Canary == nil || len(b.Canary.Batches) == 0 {
		st.Reason = "账本里没有分批计划：这是早年灰度，没有真正分批"
		return st
	}
	byID := make(map[string]ReleaseUnit, len(b.Units))
	for _, u := range b.Units {
		byID[u.ID] = u
	}
	failed := make(map[int]bool, len(b.FailedBatches))
	for _, i := range b.FailedBatches {
		failed[i] = true
	}
	for i, group := range b.Canary.Batches {
		bs := CanaryBatchState{Index: i, Units: append([]string{}, group.Units...), Status: "pending"}
		for _, id := range group.Units {
			u, ok := byID[id]
			if !ok || !u.Binary {
				continue
			}
			bs.Total++
			if u.BatchIndex != nil && *u.BatchIndex == i {
				bs.Deployed++
			}
		}
		switch {
		case failed[i]:
			bs.Status = "failed"
		case bs.Total == 0:
			// 只有定义制品的批次：它确实「上」了，但没有进程上线可言，单独标出来。
			bs.Status = "defined"
		case bs.Deployed == bs.Total:
			bs.Status = "deployed"
		case bs.Deployed > 0:
			// 一批里起来了几个就卡住了：比例照实算，状态说「起来了一部分」。
			bs.Status = "partial"
		}
		st.Batches = append(st.Batches, bs)
		st.Total += bs.Total
		// 分子按「这个单元真起了进程」算，不按「它所在的批标了 deployed」算：
		// 一批中途失败时，失败之前已经起来的单元确实在线上，报 0 会把「已放量」说成「一个都没上」。
		st.Deployed += bs.Deployed
	}
	if st.Total == 0 {
		// 整批都是定义制品：放量比例没有分母，判不了——不拿 0/0 编一个数字出来。
		st.Reason = "这一批没有可执行单元，起不了进程，放量比例判不了"
		return st
	}
	st.Known = true
	st.Percent = st.Deployed * 100 / st.Total
	return st
}

// ProjectReleases 重放 releases 日志。纯函数：不读时钟、不访问网络。
func ProjectReleases(facts []Fact) (*ReleasesView, error) {
	v := &ReleasesView{Seq: len(facts), Batches: []ReleaseBatch{}}
	for _, f := range facts {
		if err := applyReleasesFact(v, f); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func applyReleasesFact(v *ReleasesView, f Fact) error {
	switch f.Type {
	case FactReleaseBatch:
		var b ReleaseBatch
		if err := json.Unmarshal(f.Payload, &b); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if b.ID == "" || len(b.Units) == 0 {
			return nil
		}
		if b.Status == "" {
			b.Status = "active"
		}
		v.Batches = append([]ReleaseBatch{b}, v.Batches...)
	case FactReleaseProgress:
		// 只记「这一批已部署到第几个单元」，不改锁定清单：tag / digest 是发布时定的。
		// 必须带 unit：以前按「第一个还没有 URL 的单元」填，Agent 单元没有 URL、
		// 也不会收到 progress（它不部署），于是 PBC 的地址被填到了排在它前面的 Agent 名下——
		// 单元账本写着「上线了」，批次里那个 PBC 的 url 却是空，回滚时按 url 判空就跳过了它，
		// 进程留在机器上（#41 自测遇过）。progress 自己说清是哪个单元。
		var p struct {
			ID   string `json:"id"`
			Proj string `json:"proj"`
			Unit string `json:"unit"`
			URL  string `json:"url"`
			// RuntimeID 是这条进度对应的那一个进程。回滚按它认人：
			// 批次账本的写入顺序不代表进程身份，没有它就只能退回按 (pbc, env)
			// 停，回滚旧批次会误杀新批次刚起的进程（#41 自测遇过）。
			RuntimeID string `json:"runtimeId"`
			At        string `json:"at"`
			// BatchIndex 是分批放量的第几批（从 0 起）。老事实没有这个字段：
			// 指针保持 nil，重放出来「没有分批证据」，页面照实说，不冒充已分批。
			BatchIndex *int `json:"batchIndex"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		for i := range v.Batches {
			if v.Batches[i].Remote != nil || v.Batches[i].ID != p.ID || (p.Proj != "" && v.Batches[i].Proj != p.Proj) {
				continue
			}
			for j := range v.Batches[i].Units {
				u := &v.Batches[i].Units[j]
				// 新事实带 unit，按名字认；老事实（没有 unit）按「第一个还没有 URL 的」认，
				// 已有记录的重放结果不变。
				if p.Unit != "" && u.ID != p.Unit {
					continue
				}
				if p.Unit == "" && u.URL != "" {
					continue
				}
				if p.URL != "" {
					u.URL = p.URL
				}
				if p.RuntimeID != "" {
					u.RuntimeID = p.RuntimeID
				}
				if p.BatchIndex != nil {
					// 每个单元一份独立的值：批次里多个单元可能分在不同批。
					idx := *p.BatchIndex
					u.BatchIndex = &idx
				}
				u.Status = "deployed"
				break
			}
		}
	case FactReleaseGatewaySynced:
		var x ReleaseGatewaySynced
		if err := json.Unmarshal(f.Payload, &x); err != nil {
			return err
		}
		for i := range v.Batches {
			b := &v.Batches[i]
			if b.ID == x.ID && b.Proj == x.Proj && b.Remote != nil && len(x.RouteIDs) > 0 {
				r := b.Remote
				r.PublicPreviewURL, r.InternalPreviewURL = x.PublicPreviewURL, x.InternalPreviewURL
				r.UnitPublicURLs, r.UnitInternalURLs = x.UnitPublicURLs, x.UnitInternalURLs
				r.GatewayRouteIDs, r.GatewaySyncedAt = x.RouteIDs, f.At
				break
			}
		}
	case FactReleaseRemote, FactReleaseMigrationChecked, FactReleaseSnapshotCreated:
		var update RemoteReleaseUpdate
		if err := json.Unmarshal(f.Payload, &update); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if f.Type != FactReleaseRemote {
			update.Phase = ""
		}
		v.applyRemoteRelease(update)
	case FactReleaseFailed:
		var p struct {
			ID     string `json:"id"`
			Proj   string `json:"proj"`
			Reason string `json:"reason"`
			// BatchIndex 是分批放量里失败的那一批下标。老失败事实没有这个字段，
			// 读出来 FailedBatches 为空，行为不变。
			BatchIndex *int `json:"batchIndex"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		for i := range v.Batches {
			if (v.Batches[i].Remote == nil || (v.Batches[i].Remote.Joint() && v.Batches[i].Status == "pending")) && v.Batches[i].ID == p.ID && (p.Proj == "" || v.Batches[i].Proj == p.Proj) {
				v.Batches[i].Status = "failed"
				v.Batches[i].Reason = p.Reason
				if p.BatchIndex != nil {
					v.Batches[i].FailedBatches = append(v.Batches[i].FailedBatches, *p.BatchIndex)
				}
			}
		}
	case FactReleaseRollback:
		var p struct {
			ID   string `json:"id"`
			Proj string `json:"proj"`
			By   string `json:"by"`
			At   string `json:"at"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		for i := range v.Batches {
			if v.Batches[i].Remote == nil && v.Batches[i].ID == p.ID && (p.Proj == "" || v.Batches[i].Proj == p.Proj) {
				v.Batches[i].Status = "rolledback"
				v.Batches[i].RollbackAt = p.At
				v.Batches[i].RollbackBy = p.By
				// 回滚是整批的：批次里每个真正上线的单元都随之撤销。
				// 以前只改批次状态，单元行还写着 deployed、URL 还在，编排页读起来像「还在线上」（#29）。
				for j := range v.Batches[i].Units {
					if v.Batches[i].Units[j].Status == "deployed" {
						v.Batches[i].Units[j].Status = "rolledback"
					}
				}
			}
		}
	case FactProjectDeleted:
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.ID == "" {
			return nil
		}
		kept := make([]ReleaseBatch, 0, len(v.Batches))
		for _, b := range v.Batches {
			if b.Proj == p.ID {
				continue
			}
			kept = append(kept, b)
		}
		v.Batches = kept
	}
	return nil
}

func (r *RemoteRelease) Joint() bool {
	return r != nil && (r.DeployMode == "compose" || r.DeployMode == "helm")
}

func (v *ReleasesView) applyRemoteRelease(update RemoteReleaseUpdate) {
	for i := range v.Batches {
		batch := &v.Batches[i]
		remote := batch.Remote
		if batch.Proj != update.Proj || batch.ID != update.ID || remote == nil || len(batch.Units) == 0 {
			continue
		}
		// 首发直连 SSH SIT 批次没有上一可恢复镜像时，允许由 active 直接显式回滚并停止远端容器。
		if update.Phase == "rolledback" {
			if batch.Status == "active" && remote.Joint() && remote.PreviousBatch != "" {
				for j := range v.Batches {
					prev := &v.Batches[j]
					if prev.ID == remote.PreviousBatch && prev.Proj == batch.Proj && prev.Env == batch.Env && prev.Status == "superseded" && prev.Remote.Joint() && prev.Remote.DeployMode == remote.DeployMode {
						prev.Status = "active"
						for k := range prev.Units {
							prev.Units[k].Status = "deployed"
						}
					}
				}
			}
			if batch.Status == "active" && (remote.Provider == "ssh" || remote.Joint()) {
				batch.Status = "rolledback"
				for j := range batch.Units {
					batch.Units[j].Status = "rolledback"
				}
			}
			return
		}
		if batch.Status != "pending" {
			continue
		}
		if update.EnvID != "" {
			remote.EnvID = update.EnvID
		}
		if update.DeployMode != "" {
			remote.DeployMode = update.DeployMode
		}
		merge := func(dst *map[string]string, src map[string]string) {
			if len(src) == 0 {
				return
			}
			if *dst == nil {
				*dst = map[string]string{}
			}
			for id, v := range src {
				(*dst)[id] = v
			}
		}
		merge(&remote.SnapshotRefs, update.SnapshotRefs)
		if update.MigrationReceipt != nil {
			remote.MigrationReceipt = update.MigrationReceipt
		}
		if update.HelmRevision > 0 {
			remote.HelmRelease, remote.HelmRevision = update.HelmRelease, update.HelmRevision
		}
		if update.ComposeProject != "" {
			remote.ComposeProject = update.ComposeProject
		}
		if update.RenderedManifestDigest != "" {
			remote.RenderedManifestDigest = update.RenderedManifestDigest
		}
		merge(&remote.UnitURLs, update.UnitURLs)
		merge(&remote.UnitImages, update.UnitImages)
		merge(&remote.UnitDigests, update.UnitDigests)
		merge(&remote.UnitStatuses, update.UnitStatuses)
		for j := range batch.Units {
			u := &batch.Units[j]
			if status := remote.UnitStatuses[u.ID]; status != "" {
				u.Status = status
			}
			if url := remote.UnitURLs[u.ID]; url != "" {
				u.URL = url
			}
			// 创建时已有锁定的 OCI 清单摘要，不能被 SSH 返回的本机镜像 ID 覆盖。
			if u.ImageDigest == "" {
				u.ImageDigest = remote.UnitDigests[u.ID]
			}
			if u.ImageRef == "" {
				u.ImageRef = remote.UnitImages[u.ID]
			}
		}
		switch update.Phase {
		case "exported":
			remote.CommitSHA = update.CommitSHA
		case "running":
			remote.PipelineID, remote.PipelineURL = update.PipelineID, update.PipelineURL
		case "verify":
			remote.VerificationPending = true
		case "failed":
			remote.VerificationPending = false
			batch.Status, batch.Reason = "failed", update.Reason
		case "deployed":
			remote.VerificationPending = false
			remote.ImageDigest = update.ImageDigest
			batch.Status = "active"
			ids := map[string]bool{}
			for j := range batch.Units {
				u := &batch.Units[j]
				ids[u.ID] = true
				if remote.UnitStatuses[u.ID] == "" {
					u.Status = "deployed"
				}
				if len(batch.Units) == 1 && u.URL == "" {
					u.URL = remote.PublicURL
				}
			}
			for j := range v.Batches {
				prior := &v.Batches[j]
				if i == j || prior.Proj != batch.Proj || prior.Env != batch.Env || prior.Status != "active" {
					continue
				}
				if prior.Remote != nil && remote.EnvID != "" && prior.Remote.EnvID != "" && remote.EnvID != prior.Remote.EnvID {
					continue
				}
				for _, u := range prior.Units {
					if !ids[u.ID] && !(remote.Joint() && remote.PreviousBatch == prior.ID) {
						continue
					}
					prior.Status = "superseded"
					if remote.RollbackOf == prior.ID {
						prior.Status = "rolledback"
					}
					for k := range prior.Units {
						prior.Units[k].Status = prior.Status
					}
					break
				}
			}
		}
		return
	}
}
