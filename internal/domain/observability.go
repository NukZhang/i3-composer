package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	ObsModeManaged  = "managed"
	ObsModeTakeover = "takeover"
	ObsModeDisabled = "disabled"
)

type ObsEndpoint struct {
	DatasourceUID   string `json:"datasourceUid,omitempty"`
	BlackboxProber  string `json:"blackboxProber,omitempty"`
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"baseUrl"`
	AuthType        string `json:"authType,omitempty"`
	Username        string `json:"username,omitempty"`
	CredentialID    string `json:"credentialId,omitempty"`
	CredentialMask  string `json:"credentialMask,omitempty"`
	TenantHeader    string `json:"tenantHeader,omitempty"`
	TLSInsecureSkip bool   `json:"tlsInsecureSkip,omitempty"`
	FileSDDir       string `json:"fileSdDir,omitempty"`
	ReloadEndpoint  string `json:"reloadEndpoint,omitempty"`
	DashboardFolder string `json:"dashboardFolder,omitempty"`
	ProvisioningDir string `json:"provisioningDir,omitempty"`
}

type ObsMiddlewareTarget struct {
	// 独立 exporter 与被探测服务可能不在同一台主机。
	PostgresAddress string `json:"postgresAddress,omitempty"`
	RedisAddress    string `json:"redisAddress,omitempty"`
	EMQXAddress     string `json:"emqxAddress,omitempty"`
	TSDBAddress     string `json:"tsdbAddress,omitempty"`

	PostgresCredentialID   string  `json:"postgresCredentialId,omitempty"`
	PostgresCredentialMask string  `json:"postgresCredentialMask,omitempty"`
	PostgresExporterURL    string  `json:"postgresExporterUrl,omitempty"`
	RedisExporterURL       string  `json:"redisExporterUrl,omitempty"`
	EMQXMetricsURL         string  `json:"emqxMetricsUrl,omitempty"`
	EMQXExpectedPoints     int     `json:"emqxExpectedPoints,omitempty"`
	TSDBType               string  `json:"tsdbType,omitempty"`
	TSDBExporterURL        string  `json:"tsdbExporterUrl,omitempty"`
	HotTierMount           string  `json:"hotTierMount,omitempty"`
	HotTierRedlinePct      float64 `json:"hotTierRedlinePct,omitempty"`
}

type ObservabilityProfile struct {
	Proj        string              `json:"proj,omitempty"`
	Env         string              `json:"env,omitempty"`
	Mode        string              `json:"mode,omitempty"`
	RuntimeMode string              `json:"runtimeMode,omitempty"`
	Namespace   string              `json:"namespace,omitempty"`
	Prometheus  ObsEndpoint         `json:"prometheus,omitempty"`
	Grafana     ObsEndpoint         `json:"grafana,omitempty"`
	Loki        ObsEndpoint         `json:"loki,omitempty"`
	Middleware  ObsMiddlewareTarget `json:"middleware,omitempty"`
	By          string              `json:"by,omitempty"`
	At          string              `json:"at,omitempty"`
}

var obsHost = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
var obsLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9_.-]{0,61}[a-zA-Z0-9])?$`)

// 地址会进账本和运维文件，认证参数只允许经独立凭据字段提交。
func normalizeObsURL(raw *string) error {
	*raw = strings.TrimSpace(*raw)
	if *raw == "" {
		return nil
	}
	u, err := url.Parse(*raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(*raw, "?#$'\\\r\n ") {
		return errors.New("仅支持无凭据、查询参数和片段的 HTTP(S) 地址")
	}
	*raw = strings.TrimRight(u.String(), "/")
	return nil
}

func ValidObservabilityScope(proj, env string) bool {
	return obsLabel.MatchString(proj) && obsLabel.MatchString(env)
}

func (p ObservabilityProfile) Normalize() (ObservabilityProfile, error) {
	if !ValidObservabilityScope(p.Proj, p.Env) {
		return p, errors.New("项目或环境标识无效")
	}
	if p.Mode != ObsModeManaged && p.Mode != ObsModeTakeover && p.Mode != ObsModeDisabled {
		return p, errors.New("监控模式无效")
	}
	if p.RuntimeMode != "k8s" && p.RuntimeMode != "compose" {
		return p, errors.New("运行模式无效")
	}
	for _, e := range []*ObsEndpoint{&p.Prometheus, &p.Grafana, &p.Loki} {
		if err := normalizeObsURL(&e.BaseURL); err != nil {
			return p, err
		}
		if err := normalizeObsURL(&e.ReloadEndpoint); err != nil {
			return p, err
		}
		if p.Mode == ObsModeTakeover && !e.Enabled || e.Enabled && e.BaseURL == "" {
			return p, errors.New("启用的端点必须有地址，接管须启用全部三项")
		}
		if e.AuthType == "" {
			e.AuthType = "none"
		}
		invalidBasic := e.AuthType == "basic" && (strings.TrimSpace(e.Username) == "" || strings.Contains(e.Username, ":"))
		validAuth := e.AuthType == "none" || e.AuthType == "basic" || e.AuthType == "bearer"
		if !validAuth || invalidBasic || strings.ContainsAny(e.TenantHeader+e.Username, "\r\n") {
			return p, errors.New("认证参数无效")
		}
	}
	m := &p.Middleware
	for _, address := range []string{p.Prometheus.BlackboxProber, m.PostgresAddress, m.RedisAddress, m.EMQXAddress, m.TSDBAddress} {
		if address == "" {
			continue
		}
		host, port, err := net.SplitHostPort(address)
		n, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || portErr != nil || n == 0 || (!obsHost.MatchString(host) && net.ParseIP(host) == nil) {
			return p, errors.New("探测地址应为 host:port")
		}
	}
	if p.Grafana.DatasourceUID != "" && !obsLabel.MatchString(p.Grafana.DatasourceUID) {
		return p, errors.New("数据源 UID 不合法")
	}
	for _, raw := range []*string{&m.PostgresExporterURL, &m.RedisExporterURL, &m.EMQXMetricsURL, &m.TSDBExporterURL} {
		if err := normalizeObsURL(raw); err != nil {
			return p, err
		}
	}
	if m.HotTierRedlinePct == 0 {
		m.HotTierRedlinePct = 80
	}
	if m.EMQXExpectedPoints == 0 {
		m.EMQXExpectedPoints = 26200
	}
	if m.HotTierRedlinePct < 50 || m.HotTierRedlinePct > 95 || m.EMQXExpectedPoints < 0 || m.TSDBType != "" && m.TSDBType != "tdengine" && m.TSDBType != "timescaledb" {
		return p, errors.New("中间件参数无效，热层红线应在 50~95 之间")
	}
	return p, nil
}

// 仅导出部署参数，运维另行挂载 Secret。JSON 流式对象也是合法 YAML。
func (p ObservabilityProfile) Render(format string) (string, error) {
	if p.Mode == ObsModeDisabled {
		return "", errors.New("监控已停用")
	}
	m := p.Middleware
	switch format {
	case "compose":
		return fmt.Sprintf(`GINLOOP_OBS_MODE=%s
GINLOOP_PROJECT=%s
GINLOOP_ENV=%s
PROMETHEUS_URL='%s'
GRAFANA_URL='%s'
LOKI_URL='%s'
POSTGRES_EXPORTER_URL='%s'
REDIS_EXPORTER_URL='%s'
EMQX_METRICS_URL='%s'
TSDB_EXPORTER_URL='%s'
`, p.Mode, p.Proj, p.Env, p.Prometheus.BaseURL, p.Grafana.BaseURL, p.Loki.BaseURL, m.PostgresExporterURL, m.RedisExporterURL, m.EMQXMetricsURL, m.TSDBExporterURL), nil
	case "helm":
		enabled := p.Mode == ObsModeManaged
		m.PostgresCredentialID, m.PostgresCredentialMask = "", ""
		middleware, err := json.Marshal(m)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf(`mode: %s
project: %q
env: %q
prometheus:
  enabled: %t
  url: %q
  serviceMonitor:
    enabled: true
grafana:
  enabled: %t
  url: %q
  dashboardConfigMap:
    enabled: true
loki:
  enabled: %t
  url: %q
middleware: %s
`, p.Mode, p.Proj, p.Env, enabled, p.Prometheus.BaseURL, enabled, p.Grafana.BaseURL, enabled, p.Loki.BaseURL, middleware), nil
	}
	return "", errors.New("format 仅支持 compose 或 helm")
}
