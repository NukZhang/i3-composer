package bff

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestEnvMiddlewares(t *testing.T) {
	h := newHarness(t)
	setSecretKey(t)
	const base = "/api/environments/SIT/middlewares"
	const password = "private-middleware-password"
	const rotated = "rotated-private-material"
	const dsn = "private-dsn-value"
	const key = "private-minio-key"
	safe := func(v any) {
		t.Helper()
		raw, _ := json.Marshal(v)
		for _, secret := range []string{password, rotated, dsn, key} {
			if strings.Contains(string(raw), secret) {
				t.Fatal("明文泄漏")
			}
		}
	}
	call := func(method, path string, body any, role Role, status int) map[string]any {
		t.Helper()
		res, out := h.do(t, method, path, body, role)
		safe(out)
		if res.StatusCode != status {
			t.Fatalf("%s %s %d %v", method, path, res.StatusCode, out)
		}
		return out
	}
	before := len(connectorFacts(t, h))
	for _, role := range []Role{"", RolePA, RoleBA, RoleDA} {
		call("PUT", base+"/redis", nil, role, 403)
		call("DELETE", base+"/redis", nil, role, 403)
	}
	call("GET", base, nil, RoleBA, 403)
	call("POST", base+"/check", nil, RolePA, 403)
	call("PUT", base+"/emqx", map[string]string{"brokerUrl": "mqtt://admin:" + password + "@broker", "username": "u", "password": password}, RoleSA, 400)
	call("PUT", base+"/redis", map[string]any{"host": "redis", "port": 6379, "credentialId": "other"}, RoleSA, 400)
	if len(connectorFacts(t, h)) != before {
		t.Fatal("越权或非法请求写入账本")
	}
	proj := createOverviewProject(t, h, "供热")
	for id, dep := range map[string]string{
		"pbc-01": "  postgres: {dialect: postgresql16}\n  timeseries: timescaledb\n  mqtt: {broker: emqx, topics: [iot/raw]}\n  objectStorage: {provider: minio, buckets: [reports]}\n  redis: {required: true}",
		"pbc-02": "  postgres: {dialect: postgresql16}",
		"pbc-03": "  timeseries: tdengine",
	} {
		createProjectUnit(t, h, proj, id, id)
		doc := strings.NewReplacer("heating", id, "pbc02", id).Replace(manifestYAML) + "middlewares:\n" + dep + "\n"
		call("PUT", "/api/units/"+id+"/manifest", map[string]string{"yaml": doc}, RolePA, 200)
	}
	check := func(id string) map[string]any {
		return call("POST", base+"/check", map[string]string{"unitId": id, "projectId": proj}, RoleSA, 200)
	}
	configs := map[string]map[string]any{
		"postgres":   {"host": "pg", "port": 5432, "username": "u", "database": "db", "password": password},
		"timeseries": {"host": "ts", "port": 5432, "username": "u", "database": "db", "dialect": "timescaledb", "password": password, "dsnPassword": dsn},
		"minio":      {"endpoint": "minio:9000", "bucket": "reports", "accessKey": "access", "secretKey": key},
		"redis":      {"host": "cache", "port": 6379, "password": password},
		"emqx":       {"brokerUrl": "mqtt://broker:1883", "username": "u", "topics": []string{"iot/raw"}, "password": password},
	}
	cs, err := h.bff.gitCredentialStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"postgres", "timeseries", "redis", "minio", "emqx"} {
		if kind == "emqx" {
			report := check("pbc-01")
			if report["ready"] != false || len(report["missing"].([]any)) != 1 || report["missing"].([]any)[0] != "emqx" {
				t.Fatal(report)
			}
		}
		body := configs[kind]
		path := base + "/" + kind
		saved := call("PUT", path, body, RoleSA, 200)
		id := saved["credentialId"].(string)
		rec, err := cs.Load(t.Context(), id)
		field := "password"
		if kind == "minio" {
			field = "secretKey"
		}
		var packed map[string]string
		if err != nil || rec.Provider != gitcred.ProviderMiddleware || json.Unmarshal([]byte(rec.Token), &packed) != nil || packed[field] != body[field] || kind == "timeseries" && packed["dsnPassword"] != dsn {
			t.Fatal("密文读回失败", kind)
		}
		body[field] = ""
		delete(body, "dsnPassword")
		if call("PUT", path, body, RoleSA, 200)["credentialId"] != id {
			t.Fatal("空密码未沿用")
		}
		body[field] = rotated
		if call("PUT", path, body, RoleSA, 200)["credentialId"] == id {
			t.Fatal("未轮换")
		}
	}
	if len(call("GET", base, nil, RolePA, 200)["middlewares"].([]any)) != 5 {
		t.Fatal("列表不完整")
	}
	result := check("pbc-01")
	if result["ready"] != true || check("pbc-02")["ready"] != true || check("pbc-03")["ready"] != false {
		t.Fatal(result)
	}
	preview := result["preview"].(map[string]any)
	for _, name := range strings.Fields("PG_HOST PG_PORT PG_DB PG_USER PG_PASSWORD SPRING_DATASOURCE_URL TSDB_DIALECT TSDB_HOST TSDB_PORT TSDB_DATABASE TSDB_USER TSDB_PASSWORD TSDB_DSN EMQX_BROKER_URL EMQX_USERNAME EMQX_PASSWORD EMQX_CLIENT_ID_PREFIX EMQX_TOPICS MINIO_ENDPOINT MINIO_ACCESS_KEY MINIO_SECRET_KEY MINIO_BUCKET MINIO_USE_SSL REDIS_HOST REDIS_PORT REDIS_PASSWORD DAPR_PUBSUB_NAME") {
		if preview[name] != "****" {
			t.Error(name)
		}
	}
	for kind := range configs {
		call("DELETE", base+"/"+kind, nil, RoleSA, 200)
	}
	facts := connectorFacts(t, h)
	safe(facts)
	if len(store.ProjectEnvMiddlewares(facts)) != 0 {
		t.Fatal("删除未生效")
	}
}
