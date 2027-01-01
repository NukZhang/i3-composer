package bff

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

func (s *Server) releasePreflight(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActTag); err != nil {
		return err
	}
	var in struct {
		Env   string
		Units []struct{ UnitID, Tag string }
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in) != nil || len(in.Units) == 0 {
		return fmt.Errorf("%w：请提供目标环境与候选 tag", errBadRequest)
	}
	proj := r.PathValue("id")
	targets, err := s.resolveProjectReleaseEnvs(r.Context(), proj)
	if err != nil {
		return err
	}
	cfg, ok := targets.lookup(in.Env)
	if !ok {
		return errBadRequest
	}
	r = withReleaseTarget(r, cfg)
	if cfg.Production() {
		if err := s.requireProdRelease(r.Context(), c, proj); err != nil {
			return err
		}
	}
	var units []store.ReleaseUnit
	for _, u := range in.Units {
		units = append(units, store.ReleaseUnit{ID: u.UnitID, Tag: u.Tag})
	}
	report, err := s.evaluateRelease(r, proj, in.Env, units)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, report)
	return nil
}

// Go 二进制没有文件树，优先取同一提交的代码版本。打包制品也可随包携带清单。
func releaseManifest(v *store.View, u store.ReleaseUnit, payload []byte) (*domain.CapabilityManifestSlice, string) {
	var data []byte
	for _, h := range v.Commits {
		if h.No != u.Commit || h.Digest != u.Digest || h.Tag != u.Tag {
			continue
		}
		code, _ := domain.Find(v.Versions, domain.Code, h.Tree[domain.Code])
		data = []byte(code.Files["capability-manifest.yaml"])
		break
	}
	if z, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload))); err == nil {
		for _, f := range z.File {
			switch f.Name {
			case "capability-manifest.yaml", "BOOT-INF/classes/capability-manifest.yaml", "META-INF/capability-manifest.yaml", "dist/capability-manifest.yaml":
				src, err := f.Open()
				if err != nil {
					return nil, ""
				}
				raw, err := io.ReadAll(io.LimitReader(src, 1<<20+1))
				src.Close()
				if err != nil || len(raw) > 1<<20 || len(data) > 0 && !bytes.Equal(raw, data) {
					return nil, ""
				}
				data = raw
			}
		}
	}
	if len(data) == 0 || len(data) > 1<<20 {
		return nil, ""
	}
	m, err := domain.ParseReleaseManifest(data)
	if err != nil || m.Metadata.AssetKind != "pbc" {
		return nil, ""
	}
	digest := artifacts.DigestOf(data)
	if u.ManifestDigest != "" && u.ManifestDigest != digest {
		return nil, ""
	}
	return &m, digest
}

func (s *Server) evaluateRelease(r *http.Request, proj, env string, units []store.ReleaseUnit) (domain.ReleasePreflightReport, error) {
	var empty domain.ReleasePreflightReport
	ctx := r.Context()
	views, nodes, err := s.blueprintUnits(r, proj)
	if err != nil {
		return empty, err
	}
	bp, err := s.loadBlueprint(ctx, proj)
	if err != nil {
		return empty, err
	}
	rel, err := s.loadReleases(ctx)
	if err != nil {
		return empty, err
	}
	kinds := map[string]string{}
	for _, v := range views {
		kinds[v.ID] = v.Kind
	}
	var in domain.ReleasePreflightInput
	for _, e := range bp.Edges {
		in.Edges = append(in.Edges, domain.BlueprintEdge{From: e.From, To: e.To, Via: e.Via})
	}
	active := map[string]store.ReleaseUnit{}
	for _, b := range rel.Batches {
		if b.Proj != proj || b.Env != env || b.Status != "active" {
			continue
		}
		for _, u := range b.Units {
			if _, ok := active[u.ID]; !ok && u.Status == "deployed" {
				active[u.ID] = u
			}
		}
	}
	for id, n := range nodes {
		_, n.Online = active[id]
		in.Nodes = append(in.Nodes, n)
	}
	for i := range units {
		u := &units[i]
		n, ok := nodes[u.ID]
		if !ok || n.Archived {
			return empty, fmt.Errorf("%w：候选单元不属于当前项目或已归档", errBadRequest)
		}
		delete(active, u.ID)
		facts, err := s.Log.Load(ctx, u.ID)
		if err != nil {
			return empty, err
		}
		v, err := store.Project(u.ID, facts)
		if err != nil {
			return empty, err
		}
		candidate := domain.ReleaseCandidate{ID: u.ID}
		if len(v.Commits) > 0 {
			h := v.Commits[0]
			// 辅助闸（视觉等）在原门禁契约中允许 OK 且 Unknown，不冒充必选证据。
			addGates := func(gs []domain.Gate) {
				for _, g := range gs {
					if g.Unknown && g.OK && (g.Key == "visual" || g.Key == "e2e" || g.Key == "spec" || g.Key == "structure" || g.Key == "security" || g.Key == "contract_dapr") {
						continue
					}
					candidate.Gates = append(candidate.Gates, g)
				}
			}
			addGates(s.pbcGates(ctx, v, proj))
			for _, ev := range v.GateEvals {
				if ev.Commit == h.No && ev.Tag == u.Tag {
					addGates(ev.Gates)
				}
			}
			require := func(ok bool, label string) {
				candidate.Gates = append(candidate.Gates, domain.Gate{OK: ok, Label: label})
			}
			// 新 tag 事实已记录 digest，后续同提交重构建不能替换该证据。
			tagged := false
			for _, f := range facts {
				if f.Type != store.FactTagCreated {
					continue
				}
				var tag struct{ Tag, Commit, Digest string }
				if json.Unmarshal(f.Payload, &tag) == nil && tag.Tag == u.Tag && tag.Commit == h.No {
					tagged = true
					require(tag.Digest == "" || tag.Digest == h.Digest, "tag 的制品摘要已变化")
				}
			}
			require(tagged, "缺少打 tag 事实")
			for _, check := range v.Checks {
				if v.HasRunningRepair(check.ID) {
					require(false, "验收项仍在修复 "+check.ID)
				}
			}
			require(u.Tag != "" && u.Tag == h.Tag && (u.Commit == "" || u.Commit == h.No && u.Digest == h.Digest), "候选 tag 与 HEAD 不符")
			require(kinds[u.ID] == "pbc" && v.Binaries[h.No] && !h.Isolated, "需要可执行 PBC")
			require(v.Test != nil && v.Test.Commit == h.No && v.Test.Total > 0 && v.Test.Pass == v.Test.Total, "缺少本次提交的全绿测试")
			require(domain.CheckBlock(v.Checks, h.No) == "" && v.SpecTagBlock(h.No) == "", "验收清单或规格交付未通过")
			var payload []byte
			if s.Pipe != nil && s.Pipe.Store != nil && artifacts.ValidDigest(h.Digest) {
				payload, _ = s.Pipe.Store.Get(h.Digest)
			}
			require(len(payload) > 0, "制品摘要不可读")
			u.Commit, u.Digest = h.No, h.Digest
			candidate.Manifest, u.ManifestDigest = releaseManifest(v, *u, payload)
		}
		in.Candidates = append(in.Candidates, candidate)
	}
	for id, u := range active {
		if _, ok := nodes[id]; !ok || u.Kind != "pbc" {
			continue
		}
		v, err := s.load(r, id)
		if err != nil {
			return empty, err
		}
		var payload []byte
		if s.Pipe != nil && s.Pipe.Store != nil && artifacts.ValidDigest(u.Digest) {
			payload, _ = s.Pipe.Store.Get(u.Digest)
		}
		if m, _ := releaseManifest(v, u, payload); m != nil {
			in.Active = append(in.Active, *m)
		}
	}
	return domain.EvaluateReleasePreflight(in), nil
}

func (s *Server) registryBuilder(ctx context.Context) (pipeline.OCIBuilder, error) {
	if s.ociBuilder != nil {
		return s.ociBuilder, nil
	}
	if e := releaseTarget(ctx); e.ID != "" {
		x, err := s.targetCredentials(ctx, e)
		if err != nil {
			return nil, err
		}
		repo := strings.TrimSuffix(strings.TrimPrefix(e.Registry.URL, "https://"), "/")
		if e.Registry.Namespace != "" {
			repo += "/" + e.Registry.Namespace
		}
		return pipeline.NewOCIBuilder(repo, x.RegistryAuth.Username, x.RegistryAuth.Token)
	}
	repo := os.Getenv("I3_OCI_REPOSITORY")
	id := os.Getenv("I3_OCI_CREDENTIAL_ID")
	if repo == "" || id == "" {
		return nil, fmt.Errorf("%w：未配置 OCI 仓库或凭据引用", errBadRequest)
	}
	creds, err := s.gitCredentialStore()
	if err != nil {
		return nil, err
	}
	host, _, _ := strings.Cut(repo, "/")
	connectors, err := s.loadConnectors(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(connectors.List, func(row store.ConnectorRow) bool {
		return !row.Disabled && row.CredentialID == id && strings.TrimSuffix(row.BaseURL, "/") == "https://"+host
	}) {
		return nil, fmt.Errorf("%w：未登记启用的 OCI 仓库连接器", errBadRequest)
	}
	secret, err := creds.Load(ctx, id)
	if err != nil || secret.Provider != gitcred.ProviderConnector {
		return nil, fmt.Errorf("%w：OCI 连接器凭据与仓库不匹配", errBadRequest)
	}
	return pipeline.NewOCIBuilder(repo, os.Getenv("I3_OCI_USERNAME"), secret.Token)
}

func (s *Server) lockReleaseImages(r *http.Request, proj, env string, locked []store.ReleaseUnit) error {
	report, err := s.evaluateRelease(r, proj, env, locked)
	if err != nil {
		return err
	}
	if !report.Passed || len(report.DeployOrder) != len(locked) {
		var details []string
		for _, check := range report.Checks {
			if check.Status != "pass" {
				details = append(details, check.Detail)
			}
		}
		return fmt.Errorf("%w：发布联检未通过 %s", errBadRequest, strings.Join(details, "；"))
	}
	builder, err := s.registryBuilder(r.Context())
	if err != nil {
		return err
	}
	ordered := canaryOrderLocked(locked, report.DeployOrder)
	copy(locked, ordered)
	for i := range locked {
		u := &locked[i]
		payload, err := s.Pipe.Store.Get(u.Digest)
		if err != nil {
			return err
		}
		kind := classifySSHSITArtifactKind(*u, payload)
		if z, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload))); err == nil {
			for _, f := range z.File {
				if f.Name == "index.html" || f.Name == "dist/index.html" {
					kind = "vue"
					break
				}
			}
		}
		receipt, err := builder.BuildAndPush(r.Context(), pipeline.OCIBuildRequest{Unit: u.ID, Tag: u.Tag, Commit: u.Commit, ArtifactDigest: u.Digest, ManifestDigest: u.ManifestDigest, Kind: kind, Payload: payload})
		if err != nil || !receipt.Valid() {
			return fmt.Errorf("%w：%s 构建推送失败或未回读不可变 RepoDigest", errBadRequest, u.ID)
		}
		u.DeployOrder, u.ImageRef, u.ImageDigest = i+1, receipt.ImageRef, receipt.ImageDigest
	}
	// 推送可能耗时数分钟，期间出现新草稿、拓扑变化或依赖下线时放弃本批。
	current, err := s.evaluateRelease(r, proj, env, slices.Clone(locked))
	if err != nil {
		return err
	}
	if !current.Passed || !slices.Equal(current.DeployOrder, report.DeployOrder) {
		return fmt.Errorf("%w：镜像推送期间发布证据已变化，请重新联检", errBadRequest)
	}
	return nil
}

func imageRemote(env, mode string, locked []store.ReleaseUnit) *store.RemoteRelease {
	remote := &store.RemoteRelease{EnvID: env, Provider: mode, DeployMode: mode, UnitImages: map[string]string{}, UnitDigests: map[string]string{}}
	for _, u := range locked {
		remote.UnitImages[u.ID] = u.ImageRef
		remote.UnitDigests[u.ID] = u.ImageDigest
	}
	return remote
}
