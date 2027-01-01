package store

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/testutil/ledgerperf"
)

func perfStore(tb testing.TB, n int) *Store {
	tb.Helper()
	m := newMem()
	srv := httptest.NewServer(m)
	tb.Cleanup(srv.Close)
	s := New(dapr.New(srv.URL), "mem")
	s.SetCheckpointConfig(CheckpointConfig{Enabled: true, Interval: 1})
	for id, count := range ledgerperf.Ledgers(n) {
		var h head
		for i := 1; i <= count; i++ {
			typ, p := ledgerperf.Event(id, i)
			raw, err := json.Marshal(p)
			if err != nil {
				tb.Fatal(err)
			}
			f := Fact{Seq: i, Type: typ, Payload: raw, At: fmt.Sprintf("%08d", i), Actor: "seed", PBC: id, Prev: h.Hash}
			f.Hash = hashFact(f)
			h = head{i, f.Hash}
			m.data[s.factKey(id, i, h.Hash)], _ = json.Marshal(f)
		}
		m.data[s.headKey(id)], _ = json.Marshal(h)
		var err error
		if id == "releases" {
			_, err = s.LoadReleasesView(tb.Context())
		} else {
			_, err = s.LoadView(tb.Context(), id)
		}
		if err != nil {
			tb.Fatal(err)
		}
	}
	return New(s.c, s.state)
}

func TestPerf100kFactsConsistencyAndLatency(t *testing.T) {
	n := ledgerperf.Size()
	s := perfStore(t, n)
	for id, count := range ledgerperf.Ledgers(n) {
		r, err := VerifyLedgerConsistency(t.Context(), s, id, "")
		t.Logf("%+v", r)
		if err != nil || r.HeadSeq != count || r.CheckpointAt != count || !r.ByteEqual || !r.IndexEqual {
			t.Fatalf("%s err=%v", id, err)
		}
	}
	times := make([]time.Duration, 100)
	for i := range times {
		start := time.Now()
		if _, err := s.LoadUnitSummary(t.Context(), "pbc01"); err != nil {
			t.Fatal(err)
		}
		times[i] = time.Since(start)
	}
	ledgerperf.Stats(t, "summary", times, 0)
}

func BenchmarkLoadView100k(b *testing.B) {
	s := perfStore(b, 100000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.LoadView(b.Context(), "pbc01"); err != nil {
			b.Fatal(err)
		}
	}
}
