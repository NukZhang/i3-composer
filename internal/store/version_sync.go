package store

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 版本视图的同步快照（Gitee #IL2RJH）。
//
// 里程碑与 issue 的归属只在「人点同步」时读一次，读到的整份结果落一条事实。
// 为什么存全量快照而不是逐条增量：
//   - 版本视图要的是「现在每一版有多少、哪些卡着」，增量合并要先重放每一条变更，
//     还要处理 issue 换里程碑这种「先删后加」的路径，收益不抵复杂度；
//   - 快照带 ReadAt，页面能如实说「数据来自哪次读取」；
//   - 同步失败不落事实——失败的读取不能在账本上冒充一次「同步过」。
//
// 事实落在共享账本（与 releases 同一条线）：版本是平台级资产，不属于某个项目。
const (
	FactVersionSynced = "version.synced"
	VersionLedger     = "versions"
)

// versionSyncFact 是落账载荷：一次读取的完整结果 + 归属键。
type versionSyncFact struct {
	domain.VersionSnapshot
	Seq int `json:"-"`
}

// LatestVersionSnapshot 取某个仓库最近一次同步的快照。
//
// provider/repo 按规范化后的归属键比较（大小写、首尾斜杠不影响结论）：
// 同一仓库在 binding 里写成 owner/repo 与 /owner/repo/ 是同一回事。
// 没有任何快照时返回 nil，调用方据此说「未接入同步 / 判不了」，不造空数据。
func LatestVersionSnapshot(facts []Fact, provider, repo string) *domain.VersionSnapshot {
	key := domain.VersionRepoKey(provider, repo)
	var latest *domain.VersionSnapshot
	for _, f := range facts {
		if f.Type != FactVersionSynced {
			continue
		}
		var snap domain.VersionSnapshot
		if err := json.Unmarshal(f.Payload, &snap); err != nil {
			// 载荷坏了不是「没有数据」，是账本坏了。投影的其它分支同样直接报错，
			// 但这里签名不带 error：调用方宁可显示判不了，也不能把损坏读成空快照。
			continue
		}
		if domain.VersionRepoKey(snap.Provider, snap.Repo) != key {
			continue
		}
		candidate := snap
		if latest == nil || candidate.ReadAt >= latest.ReadAt {
			latest = &candidate
		}
	}
	if latest == nil {
		return nil
	}
	// 顺序确定：平台返回顺序不同不影响同一份快照的投影结果。
	sort.SliceStable(latest.Milestones, func(i, j int) bool {
		return latest.Milestones[i].Title < latest.Milestones[j].Title
	})
	sort.SliceStable(latest.Issues, func(i, j int) bool {
		return latest.Issues[i].Number < latest.Issues[j].Number
	})
	return latest
}

// ProjectVersionSync 重放整个同步账本，返回每个仓库最近一次的读取时间。
//
// 版本页要回答「这份数据是哪次读的、哪个仓库」：没有它就只能拿项目绑定去猜，
// 而绑定可能刚换过。
type VersionSyncIndex struct {
	// Latest 的键是 domain.VersionRepoKey(provider, repo)。
	Latest map[string]domain.VersionSnapshot
}

func ProjectVersionSync(facts []Fact) (*VersionSyncIndex, error) {
	index := &VersionSyncIndex{Latest: map[string]domain.VersionSnapshot{}}
	for _, f := range facts {
		if f.Type != FactVersionSynced {
			continue
		}
		var snap domain.VersionSnapshot
		if err := json.Unmarshal(f.Payload, &snap); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		key := domain.VersionRepoKey(snap.Provider, snap.Repo)
		if current, ok := index.Latest[key]; ok && current.ReadAt > snap.ReadAt {
			continue
		}
		index.Latest[key] = snap
	}
	return index, nil
}
