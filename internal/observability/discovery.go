package observability

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
	"go.yaml.in/yaml/v3"
)

type PrometheusFileSDGroup struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}
type DiscoveryTarget struct {
	Kind        string            `json:"kind"`
	UnitID      string            `json:"unitId,omitempty"`
	Address     string            `json:"address"`
	MetricsPath string            `json:"metricsPath,omitempty"`
	Service     string            `json:"service,omitempty"`
	Scheme      string            `json:"scheme,omitempty"`
	Module      string            `json:"module,omitempty"`
	Labels      map[string]string `json:"labels"`
}
type DiscoverySnapshot struct {
	ServiceNamespace string            `json:"serviceNamespace,omitempty"`
	Proj             string            `json:"proj"`
	Env              string            `json:"env"`
	BatchID          string            `json:"batchId,omitempty"`
	Targets          []DiscoveryTarget `json:"targets"`
}
type DiscoverySyncReceipt struct {
	Proj            string `json:"proj"`
	Env             string `json:"env"`
	BatchID         string `json:"batchId,omitempty"`
	RuntimeMode     string `json:"runtimeMode"`
	TargetCount     int    `json:"targetCount"`
	SnapshotDigest  string `json:"snapshotDigest"`
	OK              bool   `json:"ok"`
	ReloadTriggered bool   `json:"reloadTriggered,omitempty"`
	Error           string `json:"error,omitempty"`
	At              string `json:"at"`
	By              string `json:"by"`
}

func Discover(p domain.ObservabilityProfile, b store.ReleaseBatch) DiscoverySnapshot {
	s := DiscoverySnapshot{Proj: p.Proj, Env: p.Env, Targets: []DiscoveryTarget{}}
	base := map[string]string{"ginloop_project": p.Proj, "ginloop_env": p.Env}
	if b.Status == "active" && b.Env == p.Env && b.Proj == p.Proj {
		s.BatchID = b.ID
		for _, u := range b.Units {
			if !u.Binary || u.Status == "rolledback" {
				continue
			}
			raw := u.URL
			// 联合发布锁定共享网络服务名与 8080 端口，不使用宿主机随机映射。
			serviceName := ""
			if b.Remote.Joint() {
				host := u.ID
				if b.Remote.DeployMode == "helm" {
					if b.Remote.HelmRelease == "" {
						continue
					}
					serviceName = b.Remote.HelmRelease + "-" + u.ID
					namespace := b.Remote.HelmNamespace
					if namespace == "" {
						namespace = p.Namespace
					}
					if namespace == "" {
						namespace = b.Remote.HelmRelease
					}
					s.ServiceNamespace = namespace
					host = serviceName + "." + namespace + ".svc"
				}
				raw = "http://" + host + ":8080"
			}
			if b.Remote != nil {
				if v := b.Remote.UnitURLs[u.ID]; v != "" {
					raw = v
				} else if b.Remote.PublicURL != "" {
					raw = b.Remote.PublicURL
				}
			}
			a, err := url.Parse(raw)
			if err != nil || a.User != nil || a.Hostname() == "" || (a.Scheme != "http" && a.Scheme != "https") {
				continue
			}
			labels := maps.Clone(base)
			labels["ginloop_unit"], labels["ginloop_tag"], labels["ginloop_commit"], labels["ginloop_batch"] = u.ID, u.Tag, u.Commit, b.ID
			port := a.Port()
			if port == "" {
				port = "80"
				if a.Scheme == "https" {
					port = "443"
				}
			}
			service := net.JoinHostPort(a.Hostname(), port)
			path := "/metrics"
			if u.ArtifactKind == "jar" {
				path = "/actuator/prometheus"
			}
			if o := u.Metrics; o != nil {
				if o.MetricsPort > 0 {
					port = strconv.Itoa(o.MetricsPort)
				}
				if o.MetricsPath != "" {
					path = o.MetricsPath
				}
			}
			prefix := strings.TrimRight(a.EscapedPath(), "/")
			s.Targets = append(s.Targets,
				DiscoveryTarget{Kind: "app_metrics", Service: serviceName, UnitID: u.ID, Address: net.JoinHostPort(a.Hostname(), port), MetricsPath: prefix + path, Scheme: a.Scheme, Labels: labels},
				DiscoveryTarget{Kind: "blackbox_http", UnitID: u.ID, Address: a.Scheme + "://" + a.Host + prefix + "/healthz", Module: "http_healthz_2xx", Labels: labels},
				DiscoveryTarget{Kind: "blackbox_tcp", UnitID: u.ID, Address: service, Module: "tcp_connect", Labels: labels})
			if u.DaprEnabled || b.Remote.Joint() {
				l := maps.Clone(labels)
				l["ginloop_component"] = "dapr"
				s.Targets = append(s.Targets, DiscoveryTarget{Kind: "dapr_metrics", Service: serviceName, UnitID: u.ID, Address: net.JoinHostPort(a.Hostname(), "9090"), MetricsPath: "/metrics", Scheme: "http", Labels: l})
			}
		}
	}
	m := p.Middleware
	tsPort := "5432"
	if m.TSDBType == "tdengine" {
		tsPort = "6030"
	}
	for _, item := range []struct{ name, address, raw, port string }{
		{"postgres", m.PostgresAddress, m.PostgresExporterURL, "5432"},
		{"redis", m.RedisAddress, m.RedisExporterURL, "6379"},
		{"emqx", m.EMQXAddress, m.EMQXMetricsURL, "1883"},
		{"tsdb", m.TSDBAddress, m.TSDBExporterURL, tsPort},
	} {
		if item.address == "" {
			a, err := url.Parse(item.raw)
			if err != nil || a.Hostname() == "" {
				continue
			}
			item.address = net.JoinHostPort(a.Hostname(), item.port)
		}
		l := maps.Clone(base)
		l["ginloop_component"] = item.name
		s.Targets = append(s.Targets, DiscoveryTarget{Kind: "middleware", Address: item.address, Module: "tcp_connect", Labels: l})
	}
	sort.SliceStable(s.Targets, func(i, j int) bool {
		a, b := s.Targets[i], s.Targets[j]
		if a.UnitID != b.UnitID {
			return a.UnitID < b.UnitID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Address < b.Address
	})
	return s
}

func atomicWrite(dir, name string, data []byte) error {
	if !filepath.IsAbs(dir) || filepath.Base(name) != name {
		return errors.New("输出目录或文件名无效")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return errors.New("无法创建输出目录")
	}
	f, err := os.CreateTemp(dir, ".ginloop-*")
	if err != nil {
		return errors.New("无法创建临时文件")
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0644)
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Rename(f.Name(), filepath.Join(dir, name)) != nil {
		return errors.New("无法原子更新监控文件")
	}
	return nil
}

func (s DiscoverySnapshot) WriteFileSD(dir string) error {
	app, probe := []PrometheusFileSDGroup{}, []PrometheusFileSDGroup{}
	for _, t := range s.Targets {
		g := PrometheusFileSDGroup{[]string{t.Address}, maps.Clone(t.Labels)}
		if t.Module != "" {
			g.Labels["module"] = t.Module
			probe = append(probe, g)
		} else {
			g.Labels["__metrics_path__"] = t.MetricsPath
			g.Labels["__scheme__"] = t.Scheme
			app = append(app, g)
		}
	}
	for _, file := range []struct {
		name   string
		groups []PrometheusFileSDGroup
	}{{"app", app}, {"blackbox", probe}} {
		data, err := json.MarshalIndent(file.groups, "", "  ")
		if err != nil {
			return err
		}
		if err = atomicWrite(dir, "ginloop-"+file.name+"-"+s.Proj+"-"+s.Env+".json", data); err != nil {
			return err
		}
	}
	return nil
}

func (s DiscoverySnapshot) Kubernetes(p domain.ObservabilityProfile) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	prober := p.Prometheus.BlackboxProber
	if prober == "" {
		prober = "blackbox-exporter:9115"
	}
	for _, t := range s.Targets {
		kind := "Probe"
		probeLabels := maps.Clone(t.Labels)
		probeLabels["module"] = t.Module
		spec := map[string]any{
			"interval": "15s", "module": t.Module,
			"prober":  map[string]string{"url": prober},
			"targets": map[string]any{"staticConfig": map[string]any{"static": []string{t.Address}, "labels": probeLabels}},
		}
		if t.Module == "" {
			kind = "ServiceMonitor"
			_, port, err := net.SplitHostPort(t.Address)
			if err != nil {
				return nil, err
			}
			n, err := strconv.Atoi(port)
			if err != nil {
				return nil, err
			}
			selector := map[string]string{"ginloop_project": s.Proj, "ginloop_env": s.Env, "ginloop_unit": t.UnitID}
			var relabel []map[string]any
			if t.Service != "" {
				// 联合部署只公开应用端口。保留 Pod 地址，按抓取类型替换端口。
				selector = map[string]string{"app": t.Service}
				if n != 8080 {
					relabel = append(relabel, map[string]any{"sourceLabels": []string{"__address__"}, "regex": "(.+):[0-9]+", "targetLabel": "__address__", "replacement": "${1}:" + port})
					n = 8080
				}
			}
			for _, key := range []string{"ginloop_project", "ginloop_env", "ginloop_unit", "ginloop_batch", "ginloop_tag", "ginloop_commit", "ginloop_component"} {
				if v := t.Labels[key]; v != "" {
					relabel = append(relabel, map[string]any{"targetLabel": key, "replacement": strings.ReplaceAll(v, "$", "$$")})
				}
			}
			spec = map[string]any{
				"selector": map[string]any{"matchLabels": selector},
				"endpoints": []any{map[string]any{
					"targetPort": n, "path": t.MetricsPath, "scheme": t.Scheme,
					"interval": "15s", "relabelings": relabel,
				}},
			}
			if t.Service != "" && s.ServiceNamespace != "" && p.Namespace != "" && p.Namespace != s.ServiceNamespace {
				spec["namespaceSelector"] = map[string][]string{"matchNames": {s.ServiceNamespace}}
			}
		}
		id := sha256.Sum256([]byte(strings.Join([]string{s.Proj, s.Env, t.UnitID, t.Kind, t.Labels["ginloop_component"]}, "/")))
		meta := map[string]string{"name": fmt.Sprintf("ginloop-%x", id[:12])}
		if p.Namespace != "" {
			meta["namespace"] = p.Namespace
		} else if s.ServiceNamespace != "" {
			meta["namespace"] = s.ServiceNamespace
		}
		if err := enc.Encode(map[string]any{"apiVersion": "monitoring.coreos.com/v1", "kind": kind, "metadata": meta, "spec": spec}); err != nil {
			return nil, err
		}
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s DiscoverySnapshot) Sync(ctx context.Context, p domain.ObservabilityProfile, token string) (r DiscoverySyncReceipt) {
	data, _ := json.Marshal(s)
	r = DiscoverySyncReceipt{Proj: s.Proj, Env: s.Env, BatchID: s.BatchID, RuntimeMode: p.RuntimeMode, TargetCount: len(s.Targets), SnapshotDigest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
	e := p.Prometheus
	if !e.Enabled || p.Mode == domain.ObsModeDisabled || e.BaseURL == "" {
		r.Error = "Prometheus 未配置或停用"
		return
	}
	var err error
	if p.RuntimeMode == "k8s" {
		var raw []byte
		raw, err = s.Kubernetes(p)
		if err == nil && e.FileSDDir != "" {
			err = atomicWrite(e.FileSDDir, "ginloop-"+s.Proj+"-"+s.Env+".yaml", raw)
		}
	} else {
		err = s.WriteFileSD(e.FileSDDir)
		if err == nil && e.ReloadEndpoint != "" && p.Mode == domain.ObsModeManaged {
			endpoint := strings.TrimSuffix(e.ReloadEndpoint, "/-/reload")
			if token != "" && endpoint != e.BaseURL {
				r.Error = "重载地址与凭据绑定不符"
				return
			}
			e.BaseURL = endpoint
			r.ReloadTriggered = true
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			_, _, err = apiRequest(ctx, e, token, http.MethodPost, "/-/reload", nil)
		}
	}
	if err == nil && !r.ReloadTriggered && p.RuntimeMode == "compose" {
		// 文件已提交不代表采集端可达。接管模式只读检查，不触发重载。
		_, _, err = apiRequest(ctx, e, token, http.MethodGet, "/-/ready", nil)
	}
	if err != nil {
		r.Error = err.Error()
		return
	}
	r.OK = true
	return
}
