package domain

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// 取自 GinSpace 架构包 evidence/routes.tsv，保留编号和多方法行，以免业务编号数与 HTTP 操作数混淆。
const heatingRoutes = `
pbc01	API-01-01	GET	/api/assets
pbc01	API-01-02	POST	/api/assets
pbc01	API-01-03	PUT	/api/assets/{id}
pbc01	API-01-04	POST	/api/assets/import
pbc01	API-01-05	POST	/api/assets/{id}/transfer
pbc01	API-01-06	GET	/api/orgs/tree
pbc01	API-01-07	POST	/api/orgs/sync-preview
pbc01	API-01-08	GET	/api/spaces/tree
pbc01	API-01-09	POST	/api/spaces
pbc01	API-01-10	GET	/api/classes/tree
pbc01	API-01-11	POST	/api/classes/import
pbc01	API-01-12	GET	/api/spares
pbc01	API-01-13	POST	/api/spares/{id}/io
pbc01	API-01-14	GET	/api/ops/overview
pbc01	API-01-15	GET	/api/ops/trend
pbc01	API-01-16	GET/POST	/api/ops/screens
pbc01	API-01-17	GET	/api/alarms
pbc01	API-01-18	POST	/api/alarms/{id}/dispatch
pbc01	API-01-19	GET/POST	/api/alarm-rules
pbc01	API-01-20	POST	/api/alarm-rules/{id}/publish
pbc01	IOT-01	POST	/api/iot/devices
pbc01	IOT-02	POST	/api/iot/devices/{id}/disable
pbc01	IOT-03	POST	/api/iot/devices/{id}/dispatch
pbc01	IOT-04	GET	/api/iot/devices/{id}/shadow
pbc01	IOT-05	GET	/api/iot/devices
pbc01	IOT-06	POST	/api/iot/models
pbc01	IOT-07	POST	/api/iot/models/{code}/publish
pbc01	IOT-08	POST	/api/iot/models/{code}/bindings
pbc01	IOT-09	GET	/api/iot/points/{tag}/history
pbc01	IOT-10	GET	/api/iot/channels/{id}/availability
pbc01	IOT-11	POST	/api/iot/gateways/{id}/firmware/batches
pbc01	IOT-12	GET	/api/iot/rules
pbc01	IOT-13	GET	/api/iot/audit
pbc02	API-02-01	GET	/api/wo/types
pbc02	API-02-02	POST	/api/wo/types
pbc02	API-02-03	POST	/api/wo/sla
pbc02	API-02-04	GET	/api/workorders/board
pbc02	API-02-05	POST	/api/workorders
pbc02	API-02-06	POST	/api/workorders/{id}/dispatch
pbc02	API-02-07	GET	/api/defects
pbc02	API-02-08	POST	/api/defects
pbc02	API-02-09	POST	/api/defects/{id}/verify
pbc02	API-02-10	POST	/api/defects/{id}/to-workorder
pbc02	API-02-11	GET	/api/patrol/points
pbc02	API-02-12	POST	/api/patrol/points
pbc02	API-02-13	GET	/api/teams
pbc02	API-02-14	POST	/api/teams/{id}/shifts
pbc02	API-02-15	GET/POST	/api/patrol/plans
pbc02	API-02-16	GET	/api/patrol/video-points
pbc02	API-02-17	GET	/api/metrics/{code}
pbc02	API-02-18	POST	/api/ai/tasks
pbc02	API-02-19	POST	/api/ai/tasks/{id}/review
pbc02	API-02-20	POST	/api/patrol/rechecks
pbc02	API-02-21	GET/POST	/api/risks
pbc02	API-02-22	POST	/api/risks/{id}/list
pbc02	API-02-23	POST	/api/permits
pbc02	API-02-24	POST	/api/permits/{id}/approve
pbc02	API-02-25	POST	/api/checks
pbc02	API-02-26	POST	/api/accidents
pbc02	API-02-27	GET	/api/safety/stats
pbc02	API-02-28	POST	/api/workorders/{id}/transition
pbc02	API-02-29	POST	/api/workorders/{id}/accept
pbc02	API-02-30	POST	/api/repairs
pbc02	API-02-31	GET	/api/repairs/visits
pbc02	API-02-32	POST	/api/repairs/{id}/visit
pbc02	API-02-33	POST	/api/patrol/tasks/{id}/submit
pbc02	API-02-34	GET	/api/emergency/plans
pbc02	API-02-35	POST	/api/emergency/drills
pbc02	API-02-36	GET	/api/emergency/supplies
pbc03	API-03-01	GET	/api/meters
pbc03	API-03-02	POST	/api/meters
pbc03	API-03-03	GET	/api/meters/{id}/anomalies
pbc03	API-03-04	POST	/api/meters/{id}/readings
pbc03	API-03-05	POST	/api/readings/{id}/review
pbc03	API-03-06	GET	/api/energy/report
pbc03	API-03-07	POST	/api/energy/split-rules
pbc03	API-03-08	GET/POST	/api/energy/kpi-defs
pbc03	API-03-09	POST	/api/energy/measures
pbc03	API-03-10	GET	/api/bills
pbc03	API-03-11	POST	/api/bills
pbc03	API-03-12	POST	/api/bills/{id}/audit
pbc03	API-03-13	POST	/api/bills/{id}/diff
pbc03	API-03-14	POST	/api/bills/{id}/alloc
pbc03	API-03-15	GET/POST	/api/carbon/factors
pbc03	API-03-16	POST	/api/carbon/calcs
pbc03	API-03-17	GET	/api/carbon/report
pbc03	API-03-18	GET/POST	/api/meters/assets
pbc03	API-03-19	POST	/api/periods/{period}/lock
pbc03	API-03-20	POST	/api/bills/{id}/adjust
pbc01	MQTT-01	MQTT	iot/raw/{plant}/{station}/{gwId}
pbc01	MQTT-02	MQTT	iot/norm/{tag}
pbc01	MQTT-03	MQTT	iot/event/{deviceId}
pbc01	MQTT-04	MQTT	iot/filled/{tag}
pbc01	MQTT-05	MQTT	iot/shadow/desired/{deviceId}
pbc01	MQTT-06	MQTT	iot/cmd/firmware/{gwId}
`

func TestDetectManifestConflictsHeating(t *testing.T) {
	var ms []CapabilityManifest
	var business, operations, iot, mqtt, metrics int
	for _, slug := range []string{"pbc01", "pbc02", "pbc03"} {
		m := mustManifest(t, maintenanceManifest)
		m.Metadata.ID = "gs-" + slug
		m.Metadata.Slug = slug
		m.Metadata.Name = map[string]string{"pbc01": "设备物联", "pbc02": "维护管理", "pbc03": "能碳"}[slug]
		m.Runtime.DaprAppID = slug
		m.NorthSouth.Prefix = "/api/v1/" + slug
		m.NorthSouth.Routes = nil
		if slug != "pbc02" {
			m.EastWest = ManifestEastWest{}
		}
		if slug == "pbc01" {
			m.EastWest.Pubsub.Publishes = []ManifestPublish{{Topic: "iot.alarm.raised", IdempotencyKey: "eventId"}}
			m.Middlewares.MQTT = &ManifestMQTT{Broker: "emqx"}
		}
		for _, line := range strings.Split(strings.TrimSpace(heatingRoutes), "\n") {
			f := strings.Fields(line)
			if f[0] != slug {
				continue
			}
			id, methods, p := f[1], f[2], f[3]
			if methods == "MQTT" {
				mqtt++
				m.Middlewares.MQTT.Topics = append(m.Middlewares.MQTT.Topics, p)
				continue
			}
			if strings.HasPrefix(id, "API-") {
				business++
			} else {
				iot++
			}
			for _, method := range strings.Split(methods, "/") {
				operations++
				if p == "/api/metrics/{code}" {
					metrics++
					if slug != "pbc02" || method != "GET" {
						t.Fatal(line)
					}
				}
				m.NorthSouth.Routes = append(m.NorthSouth.Routes, ManifestRoute{ID: id + "-" + method, Method: method, ExternalPath: m.NorthSouth.Prefix + strings.TrimPrefix(p, "/api"), InternalPath: p})
			}
		}
		raw, err := yaml.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		ms = append(ms, mustManifest(t, string(raw)))
	}
	if business != 76 || operations != 96 || iot != 13 || mqtt != 6 || metrics != 1 {
		t.Fatal(business, operations, iot, mqtt, metrics)
	}
	ms = append(ms, mustManifest(t, reservedAgentManifest))
	if r := DetectManifestConflicts(ms); len(r.Errors)+len(r.Warnings) != 0 {
		t.Fatal(r)
	}
}

func TestDetectManifestConflicts(t *testing.T) {
	a, b := mustManifest(t, maintenanceManifest), mustManifest(t, reservedAgentManifest)
	a.NorthSouth.Routes = a.NorthSouth.Routes[:1]
	a.NorthSouth.Routes[0].ExternalPath = "/api/sample/{code}"
	b.NorthSouth.Routes[0].ExternalPath = "/api/sample/:id"
	b.NorthSouth.Routes[0].Method = "GET"
	b.NorthSouth.Rewrite = a.NorthSouth.Rewrite
	for _, m := range []*CapabilityManifest{&a, &b} {
		m.NorthSouth.Routes[0].InternalPath = m.NorthSouth.Routes[0].ExternalPath
	}
	report := DetectManifestConflicts([]CapabilityManifest{a, b})
	if len(report.Errors) != 3 || report.Errors[0].Code != "NAKED_ROUTE_PREFIX" || !strings.Contains(report.Errors[0].Message, "proxy-rewrite") || report.Errors[1].Code != "NAKED_ROUTE_PREFIX" || report.Errors[2].Code != "ROUTE_COLLISION" {
		t.Fatal(report)
	}
	if !reflect.DeepEqual(report, DetectManifestConflicts([]CapabilityManifest{b, a})) {
		t.Fatal("报告受输入顺序影响")
	}
	for _, m := range []*CapabilityManifest{&a, &b} {
		r := &m.NorthSouth.Routes[0]
		r.ExternalPath = m.NorthSouth.Prefix + strings.TrimPrefix(r.InternalPath, "/api")
	}
	if r := DetectManifestConflicts([]CapabilityManifest{a, b}); len(r.Errors) != 0 {
		t.Fatal(r)
	}
	for _, test := range []struct {
		method, path string
		collision    bool
	}{
		{"GET", "/sample/{id}", true}, {"POST", "/sample/{id}", false}, {"ALL", "/sample/*", true}, {"GET", "/sample-other/*", false}, {"GET", "/*", true},
	} {
		a.NorthSouth.Routes = append(a.NorthSouth.Routes[:1], ManifestRoute{ID: "second", Method: test.method, ExternalPath: a.NorthSouth.Prefix + test.path})
		r := DetectManifestConflicts([]CapabilityManifest{a})
		if (len(r.Errors) > 0) != test.collision {
			t.Fatal(test, r)
		}
	}
}

func TestDetectManifestConflictsPolicies(t *testing.T) {
	a, b := mustManifest(t, maintenanceManifest), mustManifest(t, reservedAgentManifest)
	b.Metadata.AssetKind = "model"
	b.Metadata.Slug = a.Metadata.Slug
	b.Runtime.DaprAppID = a.Runtime.DaprAppID
	a.NorthSouth.AuthProfile = ""
	sub := &a.EastWest.Pubsub.Subscribes[0]
	sub.DeadLetterTopic = ""
	sub.IdempotencyRequired = false
	r := DetectManifestConflicts([]CapabilityManifest{a, b})
	for _, code := range []string{"DUPLICATE_SLUG", "DUPLICATE_DAPR_APP_ID", "MISSING_AUTH_PROFILE", "FORBIDDEN_MODEL_IN_BLUEPRINT"} {
		if !slices.ContainsFunc(r.Errors, func(p ManifestConflict) bool { return p.Code == code }) {
			t.Fatal(r)
		}
	}
	if len(r.Warnings) != 3 || r.Warnings[0].Code != "PUBSUB_MISSING_DLQ" || r.Warnings[1].Code != "PUBSUB_MISSING_IDEMPOTENCY" || r.Warnings[2].Code != "PUBSUB_ORPHAN_SUBSCRIBER" {
		t.Fatal(r)
	}
	sub.ExternalProducer = true
	if len(DetectManifestConflicts([]CapabilityManifest{a}).Warnings) != 2 {
		t.Fatal("外部生产者误判")
	}
}
