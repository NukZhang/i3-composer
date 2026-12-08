package domain

import "testing"

// TestArtifactReadiness 钉住五类制品的选版本与就绪规则：
// accepted 才算就绪、草稿不算、superseded 跳过、缺项按依赖序点名。
func TestArtifactReadiness(t *testing.T) {
	versions := map[Artifact][]Version{
		PRD: {{T: PRD, V: "1.0.1", St: StAccepted}},
		// AT 只有草稿：不算就绪，应报 draft。
		AT: {{T: AT, V: "0.0.3", St: StDraft}},
		// AD 有一个被取代的 accepted + 一个更新的 accepted：取后者。
		AD: {
			{T: AD, V: "1.0.1", St: StAccepted},
			{T: AD, V: "1.0.2", St: StSuperseded},
			{T: AD, V: "1.0.3", St: StAccepted},
		},
		// 原型完全没有：missing。
	}

	states := ArtifactReadiness(versions)

	// 顺序必须严格是 OverviewArtifacts（PRD → 原型 → AD → AT → Backlog）。
	want := []Artifact{PRD, Proto, AD, AT, Backlog}
	if len(states) != len(want) {
		t.Fatalf("应给出 %d 类制品，实际 %d", len(want), len(states))
	}
	for i, a := range want {
		if states[i].T != a {
			t.Fatalf("第 %d 类应为 %s，实际 %s", i, a, states[i].T)
		}
	}

	byType := map[Artifact]ArtifactState{}
	for _, s := range states {
		byType[s.T] = s
	}

	if s := byType[PRD]; !s.Ready || s.St != ArtifactReady || s.V != "1.0.1" {
		t.Errorf("PRD 应就绪 1.0.1，实际 %+v", s)
	}
	if s := byType[Proto]; s.Ready || s.St != ArtifactMissing || s.V != "" {
		t.Errorf("原型应 missing，实际 %+v", s)
	}
	if s := byType[AD]; !s.Ready || s.V != "1.0.3" {
		t.Errorf("AD 应取最近 accepted 1.0.3，实际 %+v", s)
	}
	if s := byType[AT]; s.Ready || s.St != ArtifactDraft || s.V != "0.0.3" {
		t.Errorf("AT 只有草稿，应 draft 且不就绪，实际 %+v", s)
	}
	if s := byType[Backlog]; s.Ready || s.St != ArtifactMissing {
		t.Errorf("Backlog 应 missing，实际 %+v", s)
	}

	// 缺项必须按依赖序：原型（AD 之前的 proto）在 AT、Backlog 之前。
	miss := MissingArtifacts(states)
	wantMiss := []Artifact{Proto, AT, Backlog}
	if len(miss) != len(wantMiss) {
		t.Fatalf("缺项应为 %v，实际 %v", wantMiss, miss)
	}
	for i := range wantMiss {
		if miss[i] != wantMiss[i] {
			t.Fatalf("缺项应保持依赖序 %v，实际 %v", wantMiss, miss)
		}
	}
}

// TestArtifactReadinessEmpty 确认空版本线不 panic，全部 missing。
func TestArtifactReadinessEmpty(t *testing.T) {
	states := ArtifactReadiness(nil)
	if len(states) != len(OverviewArtifacts) {
		t.Fatalf("空版本线也应有 %d 类", len(OverviewArtifacts))
	}
	for _, s := range states {
		if s.Ready || s.St != ArtifactMissing {
			t.Errorf("%s 应为 missing，实际 %+v", s.T, s)
		}
	}
}

// TestNextStep 钉住「唯一下一步」的优先级：BRD → 单元 → 补制品 → 发起 → 打 tag → 发布 → 已交付。
func TestComputeNextStep(t *testing.T) {
	readyUnit := func() UnitOverview {
		return UnitOverview{
			ID: "fee", Name: "收费", Kind: "pbc",
			Artifacts: ArtifactReadiness(map[Artifact][]Version{
				PRD:     {{T: PRD, V: "1.0.1", St: StAccepted}},
				Proto:   {{T: Proto, V: "1.0.1", St: StAccepted}},
				AD:      {{T: AD, V: "1.0.1", St: StAccepted}},
				AT:      {{T: AT, V: "1.0.1", St: StAccepted}},
				Backlog: {{T: Backlog, V: "1.0.1", St: StAccepted}},
			}),
		}
	}

	cases := []struct {
		name       string
		hasBRD     bool
		confirmed  bool
		units      []UnitOverview
		hasRelease bool
		want       string
	}{
		{"无 BRD 先建 BRD", false, false, nil, false, "create_brd"},
		{"只有草稿", true, false, nil, false, "confirm_brd"},
		{"已确认 BRD 无单元", true, true, nil, false, "create_unit"},
	}
	for _, c := range cases {
		if got := ComputeNextStep(c.hasBRD, c.confirmed, c.units, c.hasRelease); got.Action != c.want {
			t.Errorf("%s：应 %s，实际 %s", c.name, c.want, got.Action)
		}
	}

	// 缺制品：应指向唯一缺项（这里让 Backlog 缺），且点名到单元。
	missing := readyUnit()
	missing.Artifacts = ArtifactReadiness(map[Artifact][]Version{
		PRD:   {{T: PRD, V: "1.0.1", St: StAccepted}},
		Proto: {{T: Proto, V: "1.0.1", St: StAccepted}},
		AD:    {{T: AD, V: "1.0.1", St: StAccepted}},
		AT:    {{T: AT, V: "1.0.1", St: StAccepted}},
	})
	missing.Missing = MissingArtifacts(missing.Artifacts)
	if got := ComputeNextStep(true, true, []UnitOverview{missing}, false); got.Action != "fill_artifacts" || got.Unit != "fee" {
		t.Errorf("缺制品应 fill_artifacts@fee，实际 %+v", got)
	}

	// 制品齐、无 HEAD：发起交付。
	b := readyUnit()
	b.Missing = MissingArtifacts(b.Artifacts)
	if got := ComputeNextStep(true, true, []UnitOverview{b}, false); got.Action != "start_delivery" || got.Unit != "fee" {
		t.Errorf("齐备无 HEAD 应 start_delivery@fee，实际 %+v", got)
	}

	// 有 HEAD 无 tag：打 tag。
	b.Head = "C-3"
	if got := ComputeNextStep(true, true, []UnitOverview{b}, false); got.Action != "tag" || got.Unit != "fee" {
		t.Errorf("有 HEAD 无 tag 应 tag@fee，实际 %+v", got)
	}

	// 已 tag 未发布：发布编排。
	b.Tag = "v1.0.0"
	if got := ComputeNextStep(true, true, []UnitOverview{b}, false); got.Action != "release" {
		t.Errorf("已 tag 未发布应 release，实际 %+v", got)
	}

	// 已发布：done。
	if got := ComputeNextStep(true, true, []UnitOverview{b}, true); got.Action != "done" {
		t.Errorf("已发布应 done，实际 %+v", got)
	}
}
