package mesh

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"go.yaml.in/yaml/v3"
)

func heatingBindings() (domain.CapabilityManifest, map[string]store.EnvMiddlewareConfig) {
	m := domain.CapabilityManifest{Metadata: domain.ManifestMetadata{Slug: "pbc-01"}, Middlewares: domain.ManifestMiddlewares{
		Postgres: &domain.ManifestPostgres{}, Timeseries: "timescaledb", MQTT: &domain.ManifestMQTT{Broker: "emqx"}, ObjectStorage: &domain.ManifestObjectStorage{Provider: "minio"}, Redis: &domain.ManifestRedis{Required: true},
	}}
	return m, map[string]store.EnvMiddlewareConfig{
		"postgres":   {Host: "pg", Port: 5432, Database: "heating", SchemaPrefix: "gs_", Username: "pguser", CredentialID: "p"},
		"timeseries": {Dialect: "timescaledb", Host: "ts", Port: 5432, Database: "events", Username: "user", CredentialID: "t"},
		"emqx":       {BrokerURL: "mqtt://broker", Topics: []string{"iot/raw", "iot/norm"}, CredentialID: "e"},
		"minio":      {Bucket: "reports", UseSSL: true, CredentialID: "m"},
		"redis":      {Host: "cache", Port: 6379, CredentialID: "r"},
	}
}

func TestCheckManifestMiddlewares(t *testing.T) {
	m, c := heatingBindings()
	if !CheckManifestMiddlewares(m, c).Ready {
		t.Fatal("齐全")
	}
	delete(c, "emqx")
	if r := CheckManifestMiddlewares(m, c); r.Ready || !slices.Equal(r.Missing, []string{"emqx"}) {
		t.Fatal(r)
	}
	m.Middlewares.Timeseries = "tdengine"
	m.Middlewares.Redis.Required = false
	delete(c, "redis")
	if r := CheckManifestMiddlewares(m, c); !slices.Equal(r.Missing, []string{"timeseries", "emqx"}) || len(RenderComposeEnv(m, c, nil)) != 0 {
		t.Fatal(r)
	}
}

func TestRenderComposeEnv(t *testing.T) {
	m, c := heatingBindings()
	secrets := map[string]MiddlewareSecret{"p": {Password: "pgpwd"}, "t": {Password: "tspwd", DSNPassword: "a@b"}, "e": {Password: "empwd"}, "m": {SecretKey: "minpwd"}, "r": {Password: "redpwd"}}
	got := RenderComposeEnv(m, c, secrets, map[string]string{"PG_HOST": "explicit", "REDIS_HOST": ""})
	for k, v := range map[string]string{"PG_HOST": "explicit", "PG_PASSWORD": "pgpwd", "SPRING_DATASOURCE_URL": "jdbc:postgresql://pg:5432/heating?currentSchema=gs_pbc_01", "TSDB_DSN": "postgresql://user:a%40b@ts:5432/events", "TSDB_PASSWORD": "tspwd", "EMQX_PASSWORD": "empwd", "EMQX_TOPICS": "iot/raw,iot/norm", "MINIO_SECRET_KEY": "minpwd", "MINIO_USE_SSL": "true", "REDIS_HOST": "", "REDIS_PASSWORD": "redpwd", "DAPR_PUBSUB_NAME": "ginloop-pubsub"} {
		if val, ok := got[k]; !ok || val != v {
			t.Errorf("变量 %s 不匹配", k)
		}
	}
	m.Middlewares = domain.ManifestMiddlewares{Timeseries: "tdengine"}
	c["timeseries"] = store.EnvMiddlewareConfig{Dialect: "tdengine", Host: "td", Port: 6030, Username: "u", Database: "db", CredentialID: "t"}
	if env := RenderComposeEnv(m, c, secrets); len(env) != 7 || env["TSDB_DSN"] != "u:a@b@tcp(td:6030)/db" {
		t.Fatal("TDengine")
	}
}

func TestRenderK8sSecret(t *testing.T) {
	m, c := heatingBindings()
	if RenderComposeEnv(m, c, nil) != nil {
		t.Fatal("缺密钥仍生成可执行配置")
	}
	env := RenderComposeEnv(m, c, map[string]MiddlewareSecret{
		"p": {Password: "sensitive: #\nvalue"}, "t": {Password: "ts"}, "m": {SecretKey: "minio"}, "e": {Password: "mqtt"}, "r": {Password: "redis"},
	})
	doc := RenderK8sSecret("sit", "pbc-01", env)
	var secret struct {
		Kind     string
		Metadata map[string]string
		Data     map[string]string `yaml:"stringData"`
	}
	if yaml.Unmarshal([]byte(doc), &secret) != nil || secret.Kind != "Secret" || secret.Metadata["namespace"] != "sit" || secret.Metadata["name"] != "pbc-01-middleware-env" || !maps.Equal(secret.Data, env) {
		t.Fatal("Secret 未正确往返")
	}
	if !strings.Contains(RenderK8sEnvFrom("pbc-01"), "name: pbc-01-middleware-env") || strings.Contains(RenderK8sSecret("sit", "pbc-01", RedactEnv(env)), "sensitive") {
		t.Fatal("引用或脱敏错误")
	}
}

func TestValidateInjectedEnvKey(t *testing.T) {
	for _, key := range []string{"EMQX_BROKER_URL", "TSDB_DSN", "MINIO_BUCKET", "PG_HOST", "REDIS_PASSWORD", "DAPR_PUBSUB_NAME", "GINLOOP_" + strings.Repeat("A", 56)} {
		if ValidateInjectedEnvKey(key) != nil {
			t.Error(key)
		}
	}
	for _, key := range []string{"PATH", "LD_PRELOAD", "JAVA_TOOL_OPTIONS", "BASH_ENV", "LD_LIBRARY_PATH", "PG_a", "PG_H\n", "EMQX_URL=X", "GINLOOP_" + strings.Repeat("A", 57)} {
		if ValidateInjectedEnvKey(key) == nil {
			t.Error(key)
		}
	}
}
