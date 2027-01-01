package bff

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/mesh"
	"github.com/zhangkun/i3-composer/internal/store"
)

var middlewareFields = map[string]string{
	"postgres":   "host port database username sslMode schemaPrefix password",
	"timeseries": "dialect host port database username retentionDays password dsnPassword",
	"emqx":       "brokerUrl httpApiUrl username clientIdPrefix topics password",
	"minio":      "endpoint bucket region useSSL accessKey secretKey",
	"redis":      "host port db enableTLS username password",
}

func (s *Server) envMiddlewares(r *http.Request) (map[string]store.EnvMiddlewareConfig, int, error) {
	env := r.PathValue("env")
	switch env {
	case "SIT", "UAT", "预发", "生产":
	default:
		return nil, 0, errBadRequest
	}
	facts, err := s.Log.Load(r.Context(), integrationsLog)
	if err != nil {
		return nil, 0, err
	}
	return store.ProjectEnvMiddlewares(facts)[env], len(facts), nil
}

func (s *Server) listEnvMiddlewares(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorReadRole(c); err != nil {
		return err
	}
	configs, _, err := s.envMiddlewares(r)
	if err != nil {
		return err
	}
	rows := make([]store.EnvMiddlewareConfig, 0, len(configs))
	for _, kind := range slices.Sorted(maps.Keys(configs)) {
		rows = append(rows, configs[kind])
	}
	writeJSON(w, http.StatusOK, map[string]any{"middlewares": rows})
	return nil
}

// 连接地址不允许夹带用户信息、查询凭据或片段。
func middlewareURL(raw string, schemes ...string) bool {
	u, err := url.Parse(raw)
	return err == nil && slices.Contains(schemes, u.Scheme) && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}

func validMiddlewareConfig(c store.EnvMiddlewareConfig) bool {
	switch c.Kind {
	case "emqx":
		return middlewareURL(c.BrokerURL, "mqtt", "mqtts") && (c.HTTPAPIURL == "" || middlewareURL(c.HTTPAPIURL, "http", "https")) && c.Username != ""
	case "minio":
		endpoint := c.Endpoint
		if !strings.Contains(endpoint, "://") {
			endpoint = "http://" + endpoint
		}
		return middlewareURL(endpoint, "http", "https") && c.Bucket != "" && c.AccessKey != ""
	}
	if c.Host == "" || strings.ContainsAny(c.Host, "/?#@= \t\r\n\x00") || (strings.Contains(c.Host, ":") && net.ParseIP(c.Host) == nil) || c.Port < 1 || c.Port > 65535 {
		return false
	}
	switch c.Kind {
	case "postgres":
		return c.Database != "" && c.Username != ""
	case "timeseries":
		return c.Database != "" && c.Username != "" && c.RetentionDays >= 0 && (c.Dialect == "timescaledb" || c.Dialect == "tdengine")
	case "redis":
		return c.DB >= 0
	}
	return false
}

func (s *Server) putEnvMiddleware(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	configs, seq, err := s.envMiddlewares(r)
	if err != nil {
		return err
	}
	kind := r.PathValue("kind")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &fields) != nil {
		return errBadRequest
	}
	allowed := strings.Fields(middlewareFields[kind])
	for k := range fields {
		if !slices.Contains(allowed, k) {
			return errBadRequest
		}
	}
	var in struct {
		store.EnvMiddlewareConfig
		mesh.MiddlewareSecret
	}
	if json.Unmarshal(raw, &in) != nil {
		return errBadRequest
	}
	cfg := in.EnvMiddlewareConfig
	cfg.Env, cfg.Kind, cfg.At, cfg.By = r.PathValue("env"), kind, nowStamp(), c.Role.String()
	if !validMiddlewareConfig(cfg) {
		return errBadRequest
	}
	password := in.Password
	if kind == "minio" {
		password = in.SecretKey
	}
	if strings.ContainsAny(password+in.DSNPassword, "\x00\r\n") {
		return errBadRequest
	}
	if password == "" {
		old := configs[kind]
		if old.CredentialID == "" || in.DSNPassword != "" {
			return errBadRequest
		}
		cfg.CredentialID, cfg.CredentialMask = old.CredentialID, old.CredentialMask
	} else {
		cs, err := s.gitCredentialStore()
		if err != nil {
			return s.connectorCredentialError(w, err)
		}
		// 独立引用使 CAS 失败或并发轮换不会改写线上凭据。
		cfg.CredentialID = "mw_" + strings.ToLower(cfg.Env) + "_" + kind + "_" + rand.Text()
		cfg.CredentialMask = gitcred.Mask(password)
		packed, _ := json.Marshal(in.MiddlewareSecret)
		if err = cs.Save(r.Context(), cfg.CredentialID, gitcred.ProviderMiddleware, "", string(packed)); err != nil {
			return s.connectorCredentialError(w, err)
		}
	}
	return s.appendMiddleware(w, r, cfg, store.FactEnvMiddlewareSaved, seq)
}

func (s *Server) appendMiddleware(w http.ResponseWriter, r *http.Request, cfg store.EnvMiddlewareConfig, typ string, seq int) error {
	if _, err := s.Log.Append(r.Context(), integrationsLog, typ, cfg.By, cfg, store.AppendCondition{AfterSeq: seq}); err != nil {
		return err
	}
	s.publish(integrationsLog, typ, map[string]any{"env": cfg.Env, "kind": cfg.Kind})
	writeJSON(w, http.StatusOK, cfg)
	return nil
}

func (s *Server) deleteEnvMiddleware(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	configs, seq, err := s.envMiddlewares(r)
	if err != nil {
		return err
	}
	kind := r.PathValue("kind")
	if _, ok := configs[kind]; !ok {
		return errNotFound
	}
	return s.appendMiddleware(w, r, store.EnvMiddlewareConfig{Env: r.PathValue("env"), Kind: kind, At: nowStamp(), By: c.Role.String()}, store.FactEnvMiddlewareRemoved, seq)
}

func (s *Server) checkEnvMiddlewares(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := connectorConfigRole(c); err != nil {
		return err
	}
	var in struct {
		ProjectID string `json:"projectId"`
		UnitID    string `json:"unitId"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.UnitID == "" {
		return errBadRequest
	}
	u, err := s.registeredUnit(r.Context(), in.UnitID)
	if err != nil {
		return err
	}
	if in.ProjectID != "" && in.ProjectID != u.Proj {
		return errNotFound
	}
	if err = s.requireProjectAccess(r.Context(), u.Proj, c, false); err != nil {
		return err
	}
	configs, _, err := s.envMiddlewares(r)
	if err != nil {
		return err
	}
	v, err := s.load(r, u.ID)
	if err != nil {
		return err
	}
	if v.CapabilityManifest == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"ready": false, "unknown": true})
		return nil
	}
	m := v.CapabilityManifest.Manifest
	report := mesh.CheckManifestMiddlewares(m, configs)
	// 预览无需解密，地址、用户名和 DSN 也统一遮蔽。
	preview := mesh.PreviewComposeEnv(m, configs)
	writeJSON(w, http.StatusOK, map[string]any{"ready": report.Ready, "missing": report.Missing, "keys": slices.Sorted(maps.Keys(preview)), "preview": preview})
	return nil
}
