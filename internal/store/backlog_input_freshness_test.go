package store

import "testing"

func TestBacklogFreshnessDoesNotInventPrototypeChangeWithoutContent(t *testing.T) {
	unit := Unit{ID: "unit", Proj: "project", RegistrySeq: 7}
	pins := BacklogSnapshotPins{ProjectID: unit.Proj, UnitID: unit.ID, RegistrySeq: unit.RegistrySeq}
	var latest []BacklogInput
	for i, kind := range BacklogInputKinds() {
		pin := BacklogInputPin{Kind: kind, Version: "1", SourceSeq: i + 1, SourceHash: "old", Digest: "known"}
		pins.Pins = append(pins.Pins, pin)
		latest = append(latest, BacklogInput{BacklogInputPin: pin, Status: BacklogInputReady})
	}
	proto := &latest[len(latest)-1]
	proto.SourceSeq, proto.Version, proto.SourceHash, proto.Digest = 99, "2", "new", ""
	proto.Status = BacklogInputUnknown
	if status, changed := CompareBacklogInputs(pins, unit, latest); status != BacklogInputsUnknown || len(changed) != 0 {
		t.Fatalf("只知道原型来源变化、内容不可读时应判不了：%s %v", status, changed)
	}
	proto.Digest, proto.Status = "known", BacklogInputReady
	if status, changed := CompareBacklogInputs(pins, unit, latest); status != BacklogInputsCurrent || len(changed) != 0 {
		t.Fatalf("相同字节恢复可读后应重新判为当前：%s %v", status, changed)
	}
}
