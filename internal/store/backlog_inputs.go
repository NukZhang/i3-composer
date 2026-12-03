package store

import (
	"encoding/json"
	"fmt"
	"slices"
)

const (
	FactBacklogInputsLocked = "backlog.inputs.locked"
	FactBacklogInputsGuard  = "backlog.inputs.guard"

	// FactBacklogConflictAnswered 是一次集中答复：答复人、时间、文字。
	// 它不改写输入版本线——原上传文件保持原样，答案是账本里的另一条事实（#159）。
	FactBacklogConflictAnswered = "backlog.conflict.answered"

	BacklogInputReady   = "ready"
	BacklogInputMissing = "missing"
	BacklogInputInvalid = "invalid"
	BacklogInputParsing = "parsing"
	BacklogInputUnknown = "unknown"

	BacklogInputsCurrent = "current"
	BacklogInputsChanged = "changed"
	BacklogInputsUnknown = "unknown"
)

type BacklogInputPin struct {
	Kind       string `json:"kind"`
	Version    string `json:"version,omitempty"`
	Digest     string `json:"digest,omitempty"`
	Format     string `json:"format,omitempty"`
	SourceSeq  int    `json:"sourceSeq,omitempty"`
	SourceHash string `json:"sourceHash,omitempty"`
}

type BacklogInput struct {
	BacklogInputPin
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	Location string `json:"location"`
}

type BacklogSnapshotPins struct {
	ProjectID   string            `json:"projectId"`
	UnitID      string            `json:"unitId"`
	RegistrySeq int               `json:"registrySeq"`
	Pins        []BacklogInputPin `json:"pins"`
}

type BacklogSnapshot struct {
	BacklogSnapshotPins
	Seq  int    `json:"seq"`
	By   string `json:"by"`
	At   string `json:"at"`
	Hash string `json:"hash"`
}

// BacklogSourceBoundary 只认单元账本内与新项目登记对应的事实。
func BacklogSourceBoundary(unit Unit, facts []Fact) (int, error) {
	if unit.ScopeStartSeq == 0 {
		return 0, nil
	}
	for _, fact := range facts {
		if fact.Type != FactUnitCreated || fact.PBC != unit.ID {
			continue
		}
		var registration struct {
			RegistrySeq int `json:"registrySeq"`
		}
		if err := json.Unmarshal(fact.Payload, &registration); err != nil {
			return 0, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
		if registration.RegistrySeq == unit.ScopeStartSeq {
			return fact.Seq, nil
		}
	}
	return 0, nil
}

// ProjectBacklogSnapshots 用两条链的凭据确认一次跨账本锁定。旧 Redis 组件若只提交
// 其中一个 CAS，单边事实仍可审计，但不能作为后续生成或发起执行的输入。
func ProjectBacklogSnapshots(unit Unit, registryLog string, registryFacts, unitFacts []Fact) ([]BacklogSnapshot, error) {
	guards, err := backlogAppendProofs(unit.ID, registryLog, FactBacklogInputsGuard, registryFacts, unitFacts)
	if err != nil {
		return nil, err
	}
	history := []BacklogSnapshot{}
	for _, fact := range slices.Backward(unitFacts) {
		if fact.Type != FactBacklogInputsLocked ||
			(registryLog != unit.ID && !hasBacklogGuard(guards, fact)) {
			continue
		}
		var pins BacklogSnapshotPins
		if err := json.Unmarshal(fact.Payload, &pins); err != nil {
			return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
		}
		if pins.ProjectID == unit.Proj && pins.UnitID == unit.ID {
			history = append(history, BacklogSnapshot{BacklogSnapshotPins: pins, Seq: fact.Seq, By: fact.Actor, At: fact.At, Hash: fact.Hash})
		}
	}
	return history, nil
}

// backlogAppendProofs 收集凭据指向的「哪条预约、哪个内容」。
//
// 凭据里的 Ledger 记的是预约事实所在账本的名字，而这本账在两边叫法不同：
// 预约与凭据平时分写两本账（Ledger 是单元号），登记链与单元链重合时凭据写的是
// 那本账自己的名字（units、或带前缀的账本名），单元链自己却仍以单元号被读到。
// 名字对不上不代表凭据不属于这条链——凭据的序号与哈希就是预约事实的序号与哈希，
// 两条链各自是一条 SHA-256 事实链，跨链撞出同一对序号与哈希实际上不可能。
// 所以判据只看「预约事实有没有被某条凭据指向」，不再按名字筛；
// 名字仍保留在凭据里，供审计时看出它落的是哪本账。
func backlogAppendProofs(unit, registryLog, kind string, registryFacts, unitFacts []Fact) (map[AppendProof]bool, error) {
	guards := map[AppendProof]bool{}
	// 凭据与预约可能落在同一本账上（隔离实例里登记、预约、凭据都在主账本上）：
	// 凭据挂在预约后面，直接参与重放时先遇到预约、还没有凭据，预约就会被当成
	// 「没有凭据的半提交」跳过，Backlog 整个显示成「不挂在生成记录上」（#161 验收）。
	// 所以只要两本账是同一本，就先预扫一遍凭据，再重放。
	if registryLog == unit {
		for _, fact := range unitFacts {
			if fact.Type == kind {
				addBacklogAppendProof(guards, fact)
			}
		}
	} else {
		for _, fact := range registryFacts {
			if fact.Type == kind {
				addBacklogAppendProof(guards, fact)
			}
		}
	}
	return guards, nil
}

// addBacklogAppendProof 把一条凭据事实收进「已凭过的写入」：只认序号与哈希。
func addBacklogAppendProof(guards map[AppendProof]bool, fact Fact) {
	var proof AppendProof
	if err := json.Unmarshal(fact.Payload, &proof); err != nil {
		return
	}
	guards[AppendProof{Seq: proof.Seq, Hash: proof.Hash}] = true
}

// hasBacklogGuard 判预约事实有没有对应的凭据。只比序号与哈希：
// 凭据上的账本名随两侧是不是同一本账而变，见 backlogAppendProofs。
func hasBacklogGuard(guards map[AppendProof]bool, fact Fact) bool {
	return guards[AppendProof{Seq: fact.Seq, Hash: fact.Hash}]
}

// CompareBacklogInputs 对既有快照和当前预检做纯比较。落账标识可以识别历史同号、
// 同内容的重新保存。只有状态变化而来源相同（如草稿被提交）时，内容引用仍有效。
func CompareBacklogInputs(snapshot BacklogSnapshotPins, unit Unit, latest []BacklogInput) (freshness string, changed []string) {
	if snapshot.ProjectID != unit.Proj || snapshot.UnitID != unit.ID || len(snapshot.Pins) != 5 {
		return BacklogInputsUnknown, nil
	}
	freshness = BacklogInputsCurrent
	for _, old := range snapshot.Pins {
		i := slices.IndexFunc(latest, func(input BacklogInput) bool { return input.Kind == old.Kind })
		if i < 0 {
			freshness = BacklogInputsUnknown
			continue
		}
		row := latest[i]
		// 判「输入有没有变」看内容，不看版本号与来源事实：执行流水线在收敛时会把
		// AD/AT 重算出新版本号，正文却与锁定的一版逐字相同（见 wf 的「按上游最新版本重算」）。
		// 若按版本号/来源序号比，跑通一个工作项就让别的已确认 Backlog 判成「输入已变化」，
		// 下一个工作项再也接不上（#162 执行 × #160 锁定快照）。内容相同即视为没变。
		bothDigest := row.Digest != "" && old.Digest != ""
		if !bothDigest && (row.Status == BacklogInputUnknown || row.Status == BacklogInputParsing) {
			// 来源换号不能证明内容变化。临时读不到原件时，阻断推进并保留重新核对的机会。
			freshness = BacklogInputsUnknown
			continue
		}
		sourceMatches := row.SourceSeq > 0 && row.SourceSeq == old.SourceSeq &&
			row.SourceHash == old.SourceHash && row.Version == old.Version
		switch {
		case bothDigest:
			if row.Digest != old.Digest {
				changed = append(changed, old.Kind)
			}
		case !sourceMatches:
			changed = append(changed, old.Kind)
		}
		if row.Status != BacklogInputReady {
			freshness = BacklogInputsUnknown
		}
	}
	if len(changed) > 0 || snapshot.RegistrySeq != unit.RegistrySeq {
		return BacklogInputsChanged, changed
	}
	return freshness, changed
}
