package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/testutil/ledgerperf"
)

func TestLedgerPerf100kHTTPP95(t *testing.T) {
	n := ledgerperf.Size()
	lf := newLatencyFakeDapr(0)
	ds := httptest.NewServer(lf)
	defer ds.Close()
	seed := store.New(dapr.New(ds.URL), "fake")
	seed.SetCheckpointConfig(store.CheckpointConfig{Enabled: true, Interval: 1})
	seedProject(t, seed, "heat", "供热")
	for id, count := range ledgerperf.Ledgers(n) {
		if id != "releases" {
			seedUnitIn(t, seed, id, "heat")
		}
		prev := ""
		lf.mu.Lock()
		for i := 1; i <= count; i++ {
			typ, p := ledgerperf.Event(id, i)
			raw, _ := json.Marshal(p)
			f := store.Fact{Seq: i, Type: typ, Payload: raw, At: fmt.Sprintf("%08d", i), Actor: "seed", PBC: id, Prev: prev}
			f.Hash = hashFactForTest(f)
			k := fmt.Sprintf("log:%s:%08d:%s", id, i, f.Hash[7:23])
			lf.data[k], _ = json.Marshal(f)
			lf.etags[k] = 1
			prev = f.Hash
		}
		key := "log:" + id + ":head"
		lf.data[key], _ = json.Marshal(map[string]any{"seq": count, "hash": prev})
		lf.etags[key] = 1
		lf.mu.Unlock()
		var err error
		if id == "releases" {
			_, err = seed.LoadReleasesView(t.Context())
		} else {
			_, err = seed.LoadView(t.Context(), id)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	lf.perGetDelay = time.Millisecond
	cold := store.New(dapr.New(ds.URL), "fake")
	cold.SetCheckpointConfig(store.CheckpointConfig{})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	_, err := cold.LoadUnitSummary(ctx, "pbc01")
	if err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("无索引冷读应超时: %v", err)
	}
	cancel()
	s, srv := newColdServer(t, ds.URL, "", "perf")
	rec := httptest.NewRecorder()
	s.Sess.Issue(rec, RoleBA)
	cookie := rec.Result().Cookies()[0]
	t.Logf("facts=%d RTT=1ms 无索引冷读超过 300ms", n)
	for _, path := range []string{"/api/projects/heat/overview", "/api/units", "/api/projects/heat/trace", "/api/items/US-0001?pbc=pbc01"} {
		times := make([]time.Duration, 100)
		var wg sync.WaitGroup
		var unavailable atomic.Int32
		for worker := 0; worker < 2; worker++ {
			wg.Go(func() {
				for i := worker; i < 100; i += 2 {
					start := time.Now()
					req, _ := http.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
					req.AddCookie(cookie)
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Error(err)
						return
					}
					body, err := io.ReadAll(resp.Body)
					resp.Body.Close()
					times[i] = time.Since(start)
					if resp.StatusCode == 503 {
						unavailable.Add(1)
					}
					if err != nil || resp.StatusCode != 200 || !json.Valid(body) {
						t.Errorf("%s %d %s %v", path, resp.StatusCode, body, err)
						return
					}
				}
			})
		}
		wg.Wait()
		ledgerperf.Stats(t, path, times, int(unavailable.Load()))
		if t.Failed() {
			return
		}
	}
}

func TestVerifyLedgerRole(t *testing.T) {
	h := newHarness(t)
	registerUnit(t, h.st, "fee")
	for _, role := range []Role{RoleBA, RoleSA} {
		resp, out := h.do(t, http.MethodPost, "/api/ops/ledger/verify-consistency", map[string]string{"ledger": "units"}, role)
		if role == RoleBA && resp.StatusCode != 403 || role == RoleSA && (resp.StatusCode != 200 || out["byteEqual"] != true || out["indexEqual"] != true) {
			t.Fatalf("%v %d %v", role, resp.StatusCode, out)
		}
	}
}
