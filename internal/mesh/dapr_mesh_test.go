package mesh

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"go.yaml.in/yaml/v3"
)

func TestRender(t *testing.T) {
	ms := make([]domain.CapabilityManifest, 3)
	for i, app := range []string{"pbc01", "pbc02", "pbc03"} {
		ms[i].Runtime.DaprAppID = app
		ms[i].Metadata.Slug = app
	}
	ms[0].EastWest.ServiceInvocation.Dependencies = []domain.ManifestDependency{{TargetAppID: "pbc02", TimeoutMS: 1500, MaxRetries: 2}}
	ms[0].EastWest.Pubsub.Publishes = []domain.ManifestPublish{{Topic: "iot.alarm.raised"}}
	ms[1].EastWest.Pubsub.Subscribes = []domain.ManifestSubscribe{{Topic: "iot.alarm.raised", Route: "/events/alarm"}}
	ms[2].EastWest.Pubsub.Subscribes = []domain.ManifestSubscribe{{Topic: "patrol.meter.reading", Route: "/events/meter"}, {Topic: "iot.event", Route: "/events/iot", DeadLetterTopic: "custom.dlq"}}
	for _, mode := range []string{"compose", "k8s"} {
		cfg := MeshRenderConfig{Mode: mode, Namespace: "sit", RedisSecretRef: "redis-auth"}
		out, err := Render(ms, cfg)
		if err != nil {
			t.Fatal(err)
		}
		other, err := Render([]domain.CapabilityManifest{ms[2], ms[0], ms[1]}, cfg)
		if err != nil || !reflect.DeepEqual(other, out) {
			t.Fatal("清单顺序影响渲染", err)
		}
		for path, values := range map[string][]string{
			"pubsub.yaml":              {"pubsub.redis", "ginloop-pubsub", "secretKeyRef", "redis-auth", "100000", "60s", "30s"},
			"subscriptions/pbc02.yaml": {"iot.alarm.raised.dlq", "/events/alarm"},
			"subscriptions/pbc03.yaml": {"patrol.meter.reading.dlq", "custom.dlq"},
			"resiliency.yaml":          {"rpc-pbc01-to-pbc02: 1500ms", "rpc-retry-2", "maxRetries: 3", "circuitBreaker:"},
		} {
			doc := out.Files[path]
			for _, v := range values {
				if !strings.Contains(doc, v) {
					t.Fatal(path, v, doc)
				}
			}
			if strings.Contains(doc, "namespace: sit") != (mode == "k8s") {
				t.Fatal(path, mode)
			}
		}
		var comp struct{ Scopes []string }
		if yaml.Unmarshal([]byte(out.Files["pubsub.yaml"]), &comp) != nil || !reflect.DeepEqual(comp.Scopes, []string{"pbc01", "pbc02", "pbc03"}) {
			t.Fatal(comp)
		}
	}
}
