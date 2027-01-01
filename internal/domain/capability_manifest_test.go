package domain

import (
	"os"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const maintenanceManifest = `apiVersion: ginloop.io/v1alpha1
kind: CapabilityManifest
metadata: {id: gs-pbc02-maint, slug: pbc02, name: 维护管理, version: 1.0.0, assetKind: pbc}
runtime: {port: 8082}
northSouth:
  prefix: /api/v1/pbc02
  rewrite: {stripPrefix: true, upstreamPrefix: /api}
  rateLimit: {count: 200, timeWindowSec: 1, burst: 400}
  routes:
    - id: metrics-by-code
      method: GET
      externalPath: /api/v1/pbc02/metrics/{code}
      internalPath: /api/metrics/{code}
      timeoutMs: 3000
    - id: workorders-crud
      method: ALL
      externalPath: /api/v1/pbc02/workorders/*
      internalPath: /api/workorders/*
eastWest:
  serviceInvocation:
    exportedMethods: [create-alarm-workorder, query-open-workorder]
    dependencies:
      - {targetAppId: pbc01, method: writeback-alarm-sla, timeoutMs: 1500, maxRetries: 3}
  pubsub:
    publishes:
      - {topic: patrol.meter.reading, idempotencyKey: eventId}
    subscribes:
      - topic: iot.alarm.raised
        route: /dapr/events/iot-alarm-raised
        consumerGroup: pbc02-alarm-consumer
        deadLetterTopic: iot.alarm.raised.dlq
        maxRetries: 3
        idempotencyRequired: true
middlewares:
  postgres: {dialect: postgresql16, extensions: [btree_gist], rlsReady: true}
  redis: {required: true}
  timeseries: timescaledb
  objectStorage: {provider: minio, buckets: [reports]}
portal:
  entry: /apps/pbc02/
  menus: [{page: orders, title: 工单}]
  legacyRedirects: [{from: /maint/orders/*, to: /apps/pbc02/workorders/$1}]
`

const reservedAgentManifest = `apiVersion: ginloop.io/v1alpha1
kind: CapabilityManifest
metadata: {id: gs-agent-wo, slug: agent-wo, name: 工单助手, version: 1.0.0-rc.1+build, assetKind: agent}
runtime: {protocol: sse}
agentSlot:
  ssePath: /api/chat
  a2aCapabilities: [chat]
  allowedPbcTools: [pbc02.query-open-workorder]
  highRiskPolicy: l2_approval
  maxStepsPerTurn: 8
  modelTierRef: reasoning-std
northSouth:
  prefix: /api/v1/agent-wo
  routes:
    - {id: chat, method: POST, externalPath: /api/v1/agent-wo/chat, internalPath: /api/chat, sse: true}
`

func mustManifest(t *testing.T, doc string) CapabilityManifest {
	t.Helper()
	m, err := ParseCapabilityManifest([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCapabilityManifest(t *testing.T) {
	m := mustManifest(t, maintenanceManifest)
	if m.Runtime.Port != 8082 || m.Runtime.Protocol != "http" || m.Runtime.DaprAppID != "pbc02" || m.Runtime.HealthPath != "/healthz" || m.NorthSouth.AuthProfile != manifestAuth || m.EastWest.Pubsub.Component != "ginloop-pubsub" || m.Portal.LegacyRedirects[0].To != "/apps/pbc02/workorders/$1" {
		t.Fatal(m)
	}
	a := mustManifest(t, reservedAgentManifest)
	if a.Runtime.Port != 8080 || a.AgentSlot.ModelTierRef != "reasoning-std" || !a.NorthSouth.Routes[0].SSE {
		t.Fatal(a)
	}
	for _, kind := range []string{"model", "llm"} {
		_, err := ParseCapabilityManifest([]byte(strings.Replace(maintenanceManifest, "assetKind: pbc", "assetKind: "+kind, 1)))
		if err == nil || !strings.Contains(err.Error(), "FORBIDDEN_MODEL_IN_BLUEPRINT") {
			t.Fatal(err)
		}
	}
	for _, tc := range [][2]string{
		{"reasoning-std", "https://example.org"}, {"reasoning-std", "sk-test"}, {"reasoning-std", "sk-proj-abcdefgh"}, {"reasoning-std", "null"}, {"l2_approval", "none"}, {"maxStepsPerTurn: 8", "maxStepsPerTurn: 0"}, {"agentSlot:", "wrong:"}, {"assetKind: agent", "assetKind: pbc"}, {"1.0.0-rc.1+build", "1.0.0-01"}, {"slug: agent-wo", "slug: Agent"}, {"protocol: sse", "port: 0"}, {"protocol: sse", "port: 65536"}, {"protocol: sse", "protocol: tcp"}, {"method: POST", "method: INVALID"}, {"agent-wo/chat", "agent-wo/../chat"}, {"agent-wo/chat", "agent-wo2/chat"}, {"northSouth:", "northSouth:\n  authProfile: ''"}, {"northSouth:", "northSouth:\n  authProfile: null"}, {"northSouth:", "northSouth:\n  apiKey: private"}, {"sse: true", "sse: yes"},
	} {
		doc := strings.Replace(reservedAgentManifest, tc[0], tc[1], 1)
		if _, err := ParseCapabilityManifest([]byte(doc)); err == nil || strings.Contains(err.Error(), "sk-proj-") {
			t.Errorf("应拒绝 %v，得到 %v", tc, err)
		}
	}
	for _, doc := range []string{maintenanceManifest + "---\n{}", strings.NewReplacer("name: 维护管理", "name: &name 维护管理", "dialect: postgresql16", "dialect: *name").Replace(maintenanceManifest), maintenanceManifest + "kind: PBC", strings.Replace(maintenanceManifest, "assetKind: pbc", "assetKind: agent", 1)} {
		if _, err := ParseCapabilityManifest([]byte(doc)); err == nil {
			t.Error("未拒绝非法清单")
		}
	}
	public := strings.NewReplacer("northSouth:", "northSouth:\n  authProfile: ''", "sse: true", "sse: true, public: true").Replace(reservedAgentManifest)
	if mustManifest(t, public).NorthSouth.AuthProfile != "" {
		t.Fatal("丢失显式公开设置")
	}
}

func TestUpgradeLegacyPBCYAML(t *testing.T) {
	raw, err := os.ReadFile("../../.agents/skills/i3-pbc/assets/pbc.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{string(raw), strings.NewReplacer("@@slug@@", "orders", "@@title@@", "工单", "@@write@@", "", "@@end@@", "").Replace(string(raw))} {
		m, err := UpgradeLegacyPBCYAML([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if m.LegacyYAML != doc || m.NorthSouth.Prefix != "/api/v1/"+m.Metadata.Slug || m.EastWest.Pubsub.Publishes[0].Topic != m.Metadata.Slug+".created" {
			t.Fatal(m)
		}
		data, err := yaml.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		mustManifest(t, string(data))
	}
}
