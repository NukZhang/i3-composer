package mesh

import (
	"errors"
	"maps"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"go.yaml.in/yaml/v3"
)

var allowedInjectedEnvPrefixes = []string{"EMQX_", "TSDB_", "MINIO_", "PG_", "REDIS_", "DAPR_", "GINLOOP_"}
var injectedKey = regexp.MustCompile("^[A-Z][A-Z0-9_]{1,63}$")

func ValidateInjectedEnvKey(key string) error {
	if injectedKey.MatchString(key) {
		for _, prefix := range allowedInjectedEnvPrefixes {
			if strings.HasPrefix(key, prefix) {
				return nil
			}
		}
	}
	return errors.New("extraEnv 变量名不在白名单内")
}

type MiddlewareReadinessReport struct {
	Ready   bool     `json:"ready"`
	Missing []string `json:"missing"`
}

func dependencies(m domain.ManifestMiddlewares) []string {
	var kinds []string
	if m.Postgres != nil {
		kinds = append(kinds, "postgres")
	}
	if m.Timeseries != "" {
		kinds = append(kinds, "timeseries")
	}
	if m.MQTT != nil {
		kinds = append(kinds, "emqx")
	}
	if m.ObjectStorage != nil {
		kinds = append(kinds, "minio")
	}
	if m.Redis != nil && m.Redis.Required {
		kinds = append(kinds, "redis")
	}
	return kinds
}

// 只判断登记和方言匹配，不把登记当作网络探活。
func CheckManifestMiddlewares(m domain.CapabilityManifest, configs map[string]store.EnvMiddlewareConfig) MiddlewareReadinessReport {
	missing := []string{}
	for _, kind := range dependencies(m.Middlewares) {
		c, ok := configs[kind]
		if !ok || (kind == "timeseries" && c.Dialect != m.Middlewares.Timeseries) {
			missing = append(missing, kind)
		}
	}
	return MiddlewareReadinessReport{Ready: len(missing) == 0, Missing: missing}
}

type MiddlewareSecret struct {
	Password    string `json:"password,omitempty"`
	SecretKey   string `json:"secretKey,omitempty"`
	DSNPassword string `json:"dsnPassword,omitempty"`
}

// RenderComposeEnv 按凭据引用取解密结果。缺依赖时不输出部分配置。
func RenderComposeEnv(m domain.CapabilityManifest, configs map[string]store.EnvMiddlewareConfig, secrets map[string]MiddlewareSecret, explicit ...map[string]string) map[string]string {
	env := map[string]string{}
	if !CheckManifestMiddlewares(m, configs).Ready {
		return env
	}
	m = domain.NormalizeCapabilityManifest(m)
	for _, kind := range dependencies(m.Middlewares) {
		c := configs[kind]
		s := secrets[c.CredentialID]
		if (kind == "minio" && s.SecretKey == "") || (kind != "minio" && s.Password == "") {
			return nil
		}
		port := strconv.Itoa(c.Port)
		addr := net.JoinHostPort(c.Host, port)
		switch kind {
		case "postgres":
			env["PG_HOST"] = c.Host
			env["PG_PORT"] = port
			env["PG_DB"] = c.Database
			env["PG_USER"] = c.Username
			env["PG_PASSWORD"] = s.Password
			q := url.Values{"currentSchema": {c.SchemaPrefix + strings.ReplaceAll(m.Metadata.Slug, "-", "_")}}
			if c.SSLMode != "" {
				q.Set("sslmode", c.SSLMode)
			}
			env["SPRING_DATASOURCE_URL"] = "jdbc:postgresql://" + addr + "/" + url.PathEscape(c.Database) + "?" + q.Encode()
		case "timeseries":
			env["TSDB_DIALECT"] = c.Dialect
			env["TSDB_HOST"] = c.Host
			env["TSDB_PORT"] = port
			env["TSDB_DATABASE"] = c.Database
			env["TSDB_USER"] = c.Username
			env["TSDB_PASSWORD"] = s.Password
			pass := s.DSNPassword
			if pass == "" {
				pass = s.Password
			}
			if c.Dialect == "tdengine" {
				env["TSDB_DSN"] = c.Username + ":" + pass + "@tcp(" + addr + ")/" + c.Database
			} else {
				dsn := url.URL{Scheme: "postgresql", Host: addr, User: url.UserPassword(c.Username, pass), Path: "/" + c.Database}
				env["TSDB_DSN"] = dsn.String()
			}
		case "emqx":
			env["EMQX_BROKER_URL"] = c.BrokerURL
			env["EMQX_USERNAME"] = c.Username
			env["EMQX_PASSWORD"] = s.Password
			env["EMQX_CLIENT_ID_PREFIX"] = c.ClientIDPrefix
			env["EMQX_TOPICS"] = strings.Join(c.Topics, ",")
		case "minio":
			env["MINIO_ENDPOINT"] = c.Endpoint
			env["MINIO_ACCESS_KEY"] = c.AccessKey
			env["MINIO_SECRET_KEY"] = s.SecretKey
			env["MINIO_BUCKET"] = c.Bucket
			env["MINIO_USE_SSL"] = strconv.FormatBool(c.UseSSL)
		case "redis":
			env["REDIS_HOST"] = c.Host
			env["REDIS_PORT"] = port
			env["REDIS_PASSWORD"] = s.Password
			env["DAPR_PUBSUB_NAME"] = m.EastWest.Pubsub.Component
			env["REDIS_USERNAME"] = c.Username
			env["REDIS_DB"] = strconv.Itoa(c.DB)
			env["REDIS_ENABLE_TLS"] = strconv.FormatBool(c.EnableTLS)
		}
	}
	for _, values := range explicit {
		maps.Copy(env, values)
	}
	return env
}

// PreviewComposeEnv 用占位值走同一套渲染逻辑，预览不需要读取任何真实凭据。
func PreviewComposeEnv(m domain.CapabilityManifest, configs map[string]store.EnvMiddlewareConfig) map[string]string {
	placeholders := map[string]MiddlewareSecret{}
	for _, c := range configs {
		placeholders[c.CredentialID] = MiddlewareSecret{Password: "****", SecretKey: "****"}
	}
	return RedactEnv(RenderComposeEnv(m, configs, placeholders))
}

func RedactEnv(env map[string]string) map[string]string {
	out := make(map[string]string, len(env))
	for k := range env {
		out[k] = "****"
	}
	return out
}

// Secret 可单独提交给集群，envFrom 片段嵌入对应容器。
func RenderK8sSecret(namespace, unitSlug string, envMap map[string]string) string {
	data, _ := yaml.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata":   map[string]string{"namespace": namespace, "name": unitSlug + "-middleware-env"},
		"stringData": envMap,
	})
	return string(data)
}

func RenderK8sEnvFrom(unitSlug string) string {
	data, _ := yaml.Marshal(map[string]any{"envFrom": []any{map[string]any{"secretRef": map[string]string{"name": unitSlug + "-middleware-env"}}}})
	return string(data)
}
