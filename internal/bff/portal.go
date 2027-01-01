package bff

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func configuredPortalEnvironment(project string, e store.ReleaseEnvConfig) domain.PortalEnvironment {
	return domain.PortalEnvironment{ProjectID: project, EnvID: e.ID, EnvName: e.Name, Tier: e.Tier}
}

// 仅未配置动态环境的旧项目沿用静态名称。
func portalEnvironment(project, id string) domain.PortalEnvironment {
	for _, name := range ReleaseEnvs {
		if strings.EqualFold(name, id) {
			id = name
			break
		}
	}
	e := domain.PortalEnvironment{ProjectID: project, EnvID: id, EnvName: id, Tier: strings.ToLower(id)}
	if e.Production() {
		e.Tier = "prod"
	}
	return e
}

func portalLedger(env domain.PortalEnvironment) string {
	return fmt.Sprintf("portal:%x", sha256.Sum256([]byte(env.ProjectID+"\x00"+env.EnvID)))
}

func (s *Server) portal(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	q := r.URL.Query()
	project, id := r.PathValue("id"), r.PathValue("envID")
	if project == "" {
		project, id = q.Get("project"), q.Get("env")
		if r.URL.Path == "/portal-manifest.json" && r.Header.Get("X-Portal-Project") != "" {
			project, id = r.Header.Get("X-Portal-Project"), r.Header.Get("X-Portal-Env")
		}
	}
	if strings.ContainsAny(project+id, "\x00\r\n") || strings.TrimSpace(project) == "" || strings.TrimSpace(id) == "" || strings.TrimSpace(id) != id {
		return errBadRequest
	}
	env := portalEnvironment(project, id)
	test := strings.HasSuffix(r.Pattern, "/test-context") || strings.HasSuffix(r.Pattern, "/test-context/headers")
	prodDenied := fmt.Errorf("%w：生产环境严禁启用测试角色与站点上下文切换", ErrForbidden)
	if test && env.Production() {
		return prodDenied
	}
	write := r.Method != "GET" && r.Method != "HEAD"
	if err := s.requireProjectAccess(r.Context(), project, c, write); err != nil {
		return err
	}
	if err := s.requireProject(r.Context(), project); err != nil {
		return err
	}
	targets, err := s.resolveProjectReleaseEnvs(r.Context(), project)
	if err != nil {
		return err
	}
	if len(targets.Envs) > 0 {
		// 名称与 ID 跨环境重名时拒绝歧义，任何生产匹配都优先封禁。
		var matches []store.ReleaseEnvConfig
		for _, e := range targets.Envs {
			if e.ID != id && e.Name != id {
				continue
			}
			if test && configuredPortalEnvironment(project, e).Production() {
				return prodDenied
			}
			matches = append(matches, e)
		}
		if len(matches) != 1 || matches[0].Disabled {
			return errNotFound
		}
		env = configuredPortalEnvironment(project, matches[0])
	}
	act := ActView
	if write {
		if err := c.requireSigned(); err != nil {
			return err
		}
		act = ActDeploy
	}
	if err := c.require(act); err != nil {
		return err
	}
	log := s.sharedLog()
	key := portalLedger(env)
	facts, err := log.Load(r.Context(), key)
	if err != nil {
		return err
	}
	v, err := store.ProjectPortal(facts)
	if err != nil {
		return err
	}
	// 校验与追加绑定同一游标，防止并发保存两条互相指向的规则。
	save := func(kind string, payload any) error {
		if err := log.Ensure(r.Context(), key); err != nil {
			return err
		}
		_, err := log.Append(r.Context(), key, kind, c.Role.String(), payload, store.AppendCondition{AfterSeq: len(facts)})
		if err == nil {
			writeJSON(w, 200, payload)
		}
		return err
	}
	decode := func(dst any) error {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		d.DisallowUnknownFields()
		if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
			return errBadRequest
		}
		return nil
	}
	w.Header().Set("Cache-Control", "private, no-store")
	switch {
	case strings.HasSuffix(r.Pattern, "/test-context/headers"):
		headers, err := domain.BuildSecurityContextHeaders(env, v.Context, q.Get("preset"))
		if err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
		writeJSON(w, 200, map[string]any{"headers": headers})
	case test:
		if !write {
			writeJSON(w, 200, v.Context)
			return nil
		}
		var cfg *domain.NonProdTestContext
		if decode(&cfg) != nil || cfg == nil {
			return errBadRequest
		}
		if err := cfg.Validate(); err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
		return save(store.FactNonProdContextUpdated, cfg)
	case strings.HasSuffix(r.Pattern, "/resolve-redirect"):
		return resolvePortalRedirect(w, q, v.Redirects)
	case r.Method == "DELETE":
		rid := r.PathValue("ruleID")
		if !slices.ContainsFunc(v.Redirects, func(r domain.LegacyRedirectRule) bool { return r.ID == rid }) {
			return errNotFound
		}
		return save(store.FactPortalRedirectDeleted, map[string]string{"id": rid})
	case strings.HasSuffix(r.Pattern, "/redirects"):
		if !write {
			writeJSON(w, 200, map[string]any{"redirects": v.Redirects})
			return nil
		}
		rule := domain.LegacyRedirectRule{StatusCode: 301, PreserveQuery: true}
		if err := decode(&rule); err != nil {
			return err
		}
		if rule.ID == "" {
			for _, prev := range v.Redirects {
				if prev.SourcePattern == rule.SourcePattern {
					return fmt.Errorf("%w：来源路径重复，更新时请指定规则 ID", errBadRequest)
				}
			}
			rule.ID = fmt.Sprintf("redirect-%x", sha256.Sum256([]byte(rule.SourcePattern)))
		}
		rules := slices.DeleteFunc(v.Redirects, func(prev domain.LegacyRedirectRule) bool { return prev.ID == rule.ID })
		if err := domain.ValidateRedirectRules(append(rules, rule)); err != nil {
			return fmt.Errorf("%w：%v", errBadRequest, err)
		}
		return save(store.FactPortalRedirectUpserted, rule)
	default:
		return s.portalManifest(w, r, env, v)
	}
	return nil
}

func resolvePortalRedirect(w http.ResponseWriter, q url.Values, rules []domain.LegacyRedirectRule) error {
	raw, query, _ := strings.Cut(q.Get("path"), "?")
	values, err := url.ParseQuery(query)
	if err != nil {
		return errBadRequest
	}
	for k, v := range q {
		switch k {
		case "project", "env", "path", "mode":
			continue
		}
		values[k] = append(values[k], v...)
	}
	result, err := domain.ResolveLegacyRedirect(rules, raw+"?"+values.Encode())
	if err != nil {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	if result.Matched && q.Get("mode") == "redirect" {
		w.Header().Set("Location", result.Target)
		w.WriteHeader(result.StatusCode)
		return nil
	}
	writeJSON(w, 200, result)
	return nil
}

func (s *Server) portalManifest(w http.ResponseWriter, r *http.Request, env domain.PortalEnvironment, v store.PortalView) error {
	rv, err := s.loadReleases(r.Context())
	if err != nil {
		return err
	}
	var batches []domain.PortalBatch
	manifests := map[domain.PortalLock]*domain.CapabilityManifest{}
	for _, b := range rv.Batches {
		if b.Proj != env.ProjectID || b.Status != "active" {
			continue
		}
		if b.Remote != nil && b.Remote.EnvID != "" {
			if b.Remote.EnvID != env.EnvID {
				continue
			}
		} else if b.Env != env.EnvName && !(env.EnvID == env.EnvName && portalEnvironment(b.Proj, b.Env).EnvID == env.EnvID) {
			continue
		}
		batch := domain.PortalBatch{ID: b.ID, ProjectID: b.Proj, EnvID: env.EnvID, Status: b.Status}
		for _, u := range b.Units {
			lock := domain.PortalUnit{ID: u.ID, Kind: u.Kind, Tag: u.Tag, ImageDigest: u.ImageDigest, ManifestDigest: u.ManifestDigest, PublicURL: u.BrowserURL, InternalURL: u.URL}
			if pub, internal, _ := gatewayPreview(b, u.ID); pub != "" || internal != "" {
				lock.PublicURL, lock.InternalURL = pub, internal
			}
			view, err := s.load(r, u.ID)
			if err != nil {
				return err
			}
			var payload []byte
			if s.Pipe != nil && s.Pipe.Store != nil && artifacts.ValidDigest(u.Digest) {
				payload, _ = s.Pipe.Store.Get(u.Digest)
			}
			if m, digest := releaseManifest(view, u, payload); m != nil {
				manifests[domain.PortalLock{BatchID: b.ID, UnitID: u.ID}] = m
				lock.ManifestDigest = digest
			}
			batch.Units = append(batch.Units, lock)
		}
		batches = append(batches, batch)
	}
	out := domain.BuildPortalManifest(env, batches, manifests, v.Redirects, v.Context)
	tag := `"` + out.ETag + `"`
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", tag)
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		val := strings.TrimSpace(candidate)
		if val == "*" || strings.TrimPrefix(val, "W/") == tag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	writeJSON(w, 200, out)
	return nil
}
