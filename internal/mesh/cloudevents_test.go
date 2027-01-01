package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

func sampleEvent() CloudEventEnvelope {
	return CloudEventEnvelope{SpecVersion: "1.0", ID: "evt-1", Source: "pbc01", Type: "com.ginspace.iot.alarm.raised", Time: "2026-09-01T11:22:33Z", DataContentType: "application/json", Data: json.RawMessage(`{"alarm":1}`), TenantID: "t", ProjectID: "p", TraceID: "trace", AgentID: "agent"}
}

func TestCloudEventEnvelope(t *testing.T) {
	e := sampleEvent()
	b, err := json.Marshal(e)
	var got CloudEventEnvelope
	if err != nil || json.Unmarshal(b, &got) != nil || !reflect.DeepEqual(e, got) {
		t.Fatal(string(b), err)
	}
	for _, field := range []string{"id", "specversion", "time", "source", "type", "datacontenttype"} {
		var m map[string]any
		json.Unmarshal(b, &m)
		m[field] = " "
		bad, _ := json.Marshal(m)
		if json.Unmarshal(bad, &got) == nil {
			t.Fatal(field)
		}
	}
}

func TestHandleOnce(t *testing.T) {
	var locked atomic.Bool
	const key = "ce-dedup:pbc02:iot.alarm.raised:evt-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "POST":
			var batch []struct{ Key, ETag string }
			if json.NewDecoder(r.Body).Decode(&batch) != nil || len(batch) != 1 || batch[0].Key != key || batch[0].ETag != "0" {
				t.Error("缺少原子首写条件")
			}
			if locked.Swap(true) {
				w.WriteHeader(409)
				return
			}
		case "DELETE":
			if r.URL.Path != "/v1.0/state/statestore/"+key {
				t.Error(r.URL.Path)
			}
			locked.Store(false)
		default:
			t.Error(r.Method)
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	guard := IdempotentConsumerGuard{Client: dapr.New(srv.URL)}
	var calls atomic.Int32
	failure := errors.New("retry")
	handle := func() (bool, error) {
		return guard.HandleOnce(t.Context(), "pbc02", "iot.alarm.raised", sampleEvent(), func(context.Context, CloudEventEnvelope) error {
			if calls.Add(1) == 1 {
				return failure
			}
			return nil
		})
	}
	if dup, err := handle(); dup || err != failure || locked.Load() {
		t.Fatal(dup, err)
	}
	if dup, err := handle(); dup || err != nil {
		t.Fatal(dup, err)
	}
	if dup, err := handle(); !dup || err != nil || calls.Load() != 2 {
		t.Fatal(dup, err)
	}
	locked.Store(false)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := handle(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
