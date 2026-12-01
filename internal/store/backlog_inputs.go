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
	guards, err := backlogAppendProofs(unit.ID, registryLog, FactBacklogInputsGuard, registryFacts)
	if err != nil {
		return nil, err
	}
	history := []BacklogSnapshot{}
	for _, fact := range slices.Backward(unitFacts) {
		if fact.Type != FactBacklogInputsLocked ||
			(registryLog != unit.ID && !guards[AppendProof{Ledger: unit.ID, Seq: fact.Seq, Hash: fact.Hash}]) {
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

func backlogAppendProofs(unit, registryLog, kind string, registryFacts []Fact) (map[AppendProof]bool, error) {
	guards := map[AppendProof]bool{}
	if registryLog != unit {
		for _, fact := range registryFacts {
			if fact.Type != kind {
				continue
			}
			var proof AppendProof
			if err := json.Unmarshal(fact.Payload, &proof); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", fact, err)
			}
			if proof.Ledger == unit {
				guards[proof] = true
			}
		}
	}
	return guards, nil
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
		if (row.SourceSeq > 0 && (row.SourceSeq != old.SourceSeq || row.SourceHash != old.SourceHash || row.Version != old.Version)) ||
			(row.Digest != "" && row.Digest != old.Digest) {
			changed = append(changed, old.Kind)
		} else if row.Status != BacklogInputReady || row.BacklogInputPin != old {
			freshness = BacklogInputsUnknown
		}
	}
	if len(changed) > 0 || snapshot.RegistrySeq != unit.RegistrySeq {
		return BacklogInputsChanged, changed
	}
	return freshness, changed
}
