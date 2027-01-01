package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestReadIndexTailAndFallback(t *testing.T) {
	s, m, gets := checkpointStore(t)
	ctx := t.Context()
	fs := mixedFacts(t)
	for i, f := range fs {
		if _, err := s.Append(ctx, "fee", f.Type, "seed", f.Payload); err != nil {
			t.Fatal(err)
		}
		if i == 3 {
			if _, err := s.LoadView(ctx, "fee"); err != nil {
				t.Fatal(err)
			}
		}
	}
	all, err := s.Load(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Project("fee", all)
	if err != nil {
		t.Fatal(err)
	}
	h := head{len(all), all[len(all)-1].Hash}
	check := func() {
		t.Helper()
		summary, err := s.LoadUnitSummary(ctx, "fee")
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, summarize(v, h), summary)
		history, err := s.LoadBuildHistory(ctx, "fee")
		if err != nil {
			t.Fatal(err)
		}
		var want BuildHistoryIndex
		if err = want.advance(all); err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, &want, history)
		if len(history.Page(0, 2)) != 1 || history.ByTag["v1"].TagSeq != 10 {
			t.Fatal(history.Rows)
		}
		tagged, rows, err := s.LoadTaggedView(ctx, "fee", history.ByTag["v1"], history)
		if err != nil || len(rows) != 10 {
			t.Fatal(err)
		}
		at, err := ProjectAsOf("fee", all, 10)
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, at, tagged)
		items, err := s.LoadItemFactSummaries(ctx, "fee", "i")
		if err != nil {
			t.Fatal(err)
		}
		assertCheckpointEqual(t, itemTail(all)[bucket("i")]["i"], items)
		for _, limit := range []int{3, 501} {
			win, err := s.LoadTraceWindow(ctx, "fee", limit, 1)
			if err != nil {
				t.Fatal(err)
			}
			got, err := MergeTraceWindows(nil, []*TraceWindowIndex{win}, limit)
			if err != nil {
				t.Fatal(err)
			}
			trace, err := MergeTrace(nil, []TraceLedger{{"fee", all}}, limit, 1)
			if err != nil {
				t.Fatal(err)
			}
			assertCheckpointEqual(t, trace, got)
		}
	}
	check()
	for _, seq := range []int{4, len(all)} {
		if seq == len(all) {
			if _, err = s.LoadView(ctx, "fee"); err != nil {
				t.Fatal(err)
			}
		}
		report, err := VerifyLedgerConsistency(ctx, s, "fee", "view")
		if err != nil || !report.ByteEqual || !report.IndexEqual || report.CheckpointAt != seq {
			t.Fatalf("%+v %v", report, err)
		}
	}
	gets.Store(0)
	check()
	if gets.Load() > 23 {
		t.Fatalf("命中索引读取过多 %d", gets.Load())
	}
	for _, k := range indexKinds("view") {
		key := s.indexKey(k, "fee")
		saved := m.data[key]
		m.data[key] = []byte("{}")
		report, err := VerifyLedgerConsistency(ctx, s, "fee", "view")
		if err != nil || report.IndexEqual || !report.ByteEqual || string(m.data[key]) != "{}" {
			t.Fatalf("%s %+v %v", k, report, err)
		}
		m.data[key] = saved
	}
	key := s.checkpointKey("view", "fee")
	saved := m.data[key]
	m.data[key] = []byte("{}")
	report, err := VerifyLedgerConsistency(ctx, s, "fee", "view")
	if err != nil || report.ByteEqual {
		t.Fatalf("%+v %v", report, err)
	}
	m.data[key] = saved
	for _, k := range indexKinds("view") {
		delete(m.data, s.indexKey(k, "fee"))
	}
	check()
}

func TestIndexPayloadsExcludeBodies(t *testing.T) {
	s, m, _ := checkpointStore(t)
	ctx := t.Context()
	body := strings.Repeat("secret-body", 4096)
	for _, p := range []map[string]any{{"t": domain.Code, "files": map[string]string{"main.go": body}}, {"t": domain.PRD, "md": body}} {
		p["id"] = "i"
		p["token"] = "secret-body"
		if _, err := s.Append(ctx, "fee", FactArtifactDrafted, "seed", p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.LoadView(ctx, "fee"); err != nil {
		t.Fatal(err)
	}
	h, err := s.readHead(ctx, "fee")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range indexKinds("view") {
		x := emptyIndex(kind)
		if _, _, ok, err := s.indexTail(ctx, kind, "fee", h, x, nil); err != nil || !ok {
			t.Fatalf("%s %v", kind, err)
		}
		raw, _ := json.Marshal(x)
		if strings.Contains(string(raw), "secret-body") {
			t.Fatal(kind)
		}
	}
	for key, raw := range m.data {
		if strings.HasPrefix(key, s.prefix+"idx:") && strings.Contains(string(raw), "secret-body") {
			t.Fatal(key)
		}
	}
}

func TestTraceWindowOutOfOrder(t *testing.T) {
	var fs []Fact
	for i := 1; i <= 1200; i++ {
		fs = append(fs, Fact{Seq: i, At: string(rune(2000 - i)), Type: FactItemNote, Payload: json.RawMessage(`{"id":"a"}`)})
	}
	var x TraceWindowIndex
	for _, chunk := range [][]Fact{fs[:1100], fs[1100:]} {
		if err := x.advance("a", head{Seq: chunk[len(chunk)-1].Seq}, chunk); err != nil {
			t.Fatal(err)
		}
	}
	if x.DroppedThrough != 1200 || len(x.Stations) != 1000 {
		t.Fatal(x.DroppedThrough)
	}
	got, _ := MergeTraceWindows(nil, []*TraceWindowIndex{&x}, 500)
	want, _ := MergeTrace(nil, []TraceLedger{{"a", fs}}, 500, 0)
	assertCheckpointEqual(t, want, got)
}

func TestItemIndexNestedReferenceAndUnknownLedger(t *testing.T) {
	fs := []Fact{{Seq: 1, Payload: json.RawMessage(`{"spec":{"itemId":"a"},"rows":[{"id":"a"}],"files":{"id":"b"},"text":"body"}`)}}
	parts := itemTail(fs)
	if len(parts[bucket("a")]["a"]) != 1 || len(parts[bucket("b")]["b"]) != 0 {
		t.Fatal(parts)
	}
	s, _, _ := checkpointStore(t)
	if report, err := VerifyLedgerConsistency(t.Context(), s, "absent", ""); err == nil || report.ByteEqual {
		t.Fatal("缺账不能报告一致")
	}
}
