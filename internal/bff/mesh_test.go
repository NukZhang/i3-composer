package bff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/mesh"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestMesh(t *testing.T) {
	h := newHarness(t)
	proj := createOverviewProject(t, h, "供热")
	base := "/api/projects/" + proj + "/mesh/"
	check := func(method, url string, body any, role Role, status int) map[string]any {
		t.Helper()
		res, out := h.do(t, method, url, body, role)
		if res.StatusCode != status {
			t.Fatalf("%s: %d %v", url, res.StatusCode, out)
		}
		return out
	}
	for app, ew := range map[string]string{
		"pbc01": `  serviceInvocation:
    dependencies: [{targetAppId: pbc02, method: alarm, timeoutMs: 1500, maxRetries: 2}]
  pubsub:
    publishes: [{topic: iot.alarm.raised, idempotencyKey: eventId}]`,
		"pbc02": `  pubsub:
    publishes: [{topic: patrol.meter.reading, idempotencyKey: eventId}]
    subscribes: [{topic: iot.alarm.raised, route: /alarm, consumerGroup: alarm}]`,
		"pbc03": `  pubsub:
    subscribes: [{topic: patrol.meter.reading, route: /meter, consumerGroup: carbon}]`,
	} {
		createProjectUnit(t, h, proj, app, app)
		doc := strings.NewReplacer("heating", app, "pbc02", app).Replace(manifestYAML) + "eastWest:\n" + ew + "\n"
		check("PUT", "/api/units/"+app+"/manifest", map[string]string{"yaml": doc}, RolePA, 200)
	}
	facts := func() []store.Fact {
		fs, err := h.st.Load(t.Context(), projectsLog)
		if err != nil {
			t.Fatal(err)
		}
		return fs
	}
	before := len(facts())
	out := check("POST", base+"render", nil, RolePA, 200)
	files, _ := json.Marshal(out["files"])
	for _, token := range []string{"ginloop-pubsub", "iot.alarm.raised.dlq", "patrol.meter.reading.dlq", "rpc-pbc01-to-pbc02: 1500ms", "maxRetries: 2"} {
		if !strings.Contains(string(files), token) {
			t.Fatal(token, string(files))
		}
	}
	var published atomic.Int32
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev mesh.CloudEventEnvelope
		if r.URL.Path != "/v1.0/publish/ginloop-pubsub/iot.alarm.raised" || r.Header.Get("Content-Type") != "application/cloudevents+json" || json.NewDecoder(r.Body).Decode(&ev) != nil || ev.ID != "evt-42" || ev.ProjectID != proj {
			t.Error(r.URL, ev)
		}
		published.Add(1)
		w.WriteHeader(204)
	}))
	defer sidecar.Close()
	h.bff.Dapr = dapr.New(sidecar.URL)
	event := map[string]any{"specversion": "1.0", "id": "evt-42", "time": "2026-01-02T03:04:05Z", "source": "pbc01", "type": "alarm", "datacontenttype": "application/json", "data": "private-body", "ginloopprojectid": proj}
	in := map[string]any{"topic": "iot.alarm.raised", "event": event}
	url := base + "dlq/replay"
	check("POST", url, in, "", 403)
	in["deadLetterTopic"] = "foreign.dlq"
	check("POST", url, in, RolePA, 400)
	delete(in, "deadLetterTopic")
	event["topic"] = "patrol.meter.reading"
	check("POST", url, in, RolePA, 400)
	event["topic"] = "iot.alarm.raised"
	if len(facts()) != before || published.Load() != 0 {
		t.Fatal("预览或拒绝请求产生副作用")
	}
	check("POST", url, in, RolePA, 200)
	fs := facts()
	last := fs[len(fs)-1]
	if published.Load() != 1 || last.Type != store.FactMeshDLQReplayed || last.Actor != RolePA.String() || strings.Contains(string(last.Payload), "private-body") {
		t.Fatal(last)
	}
	top := check("GET", base+"topology", nil, RolePA, 200)
	if top["topics"] == nil || len(top["audit"].(map[string]any)["replays"].([]any)) != 1 {
		t.Fatal(top)
	}
}
