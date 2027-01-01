package bff

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func jointSetting(env, key, fallback string) string {
	if v := os.Getenv("I3_JOINT_" + envVarSegment(env) + "_" + key); v != "" {
		return v
	}
	return fallback
}
func jointMode(env, requested string) string { return jointSetting(env, "MODE", requested) }

func (s *Server) jointTools(ctx context.Context, b store.ReleaseBatch, dir string) (deployer.JointDeployer, deployer.MigrationPreflightRunner, error) {
	runner := s.jointRunner
	if runner == nil {
		runner = deployer.CLI{}
		if cfg := releaseTarget(ctx); cfg.ID != "" {
			x, err := s.targetCredentials(ctx, cfg)
			if err != nil {
				return nil, deployer.MigrationPreflightRunner{}, err
			}
			runner, err = targetCLI(cfg, x, dir)
			if err != nil {
				return nil, deployer.MigrationPreflightRunner{}, err
			}
		}
	}
	m := deployer.MigrationPreflightRunner{Runner: runner, Volume: jointSetting(b.Env, "SNAPSHOTS", "")}
	if b.Remote.DeployMode == "helm" {
		return deployer.HelmJointDeployer{Runner: runner}, m, nil
	}
	return deployer.ComposeJointDeployer{Runner: runner}, m, nil
}

func jointSpec(cfg store.ReleaseEnvConfig, b store.ReleaseBatch, dir string) (deployer.JointDeploySpec, error) {
	get := func(k, v string) string { return jointSetting(b.Env, k, v) }
	env := strings.ToLower(envVarSegment(b.Env))
	if cfg.ID != "" {
		if cfg.DeployMode != b.Remote.DeployMode || cfg.ID != b.Remote.EnvID {
			return deployer.JointDeploySpec{}, errBadRequest
		}
		env = cfg.ID
		bindings := map[string]string{"NAMESPACE": cfg.Namespace}
		for k, key := range map[string]string{"POSTGRES_HOST": "postgresHost", "MYSQL_HOST": "mysqlHost", "REDIS_ADDR": "redisAddr", "NETWORK": "network", "PUBSUB": "daprPubSubName", "EMQX": "emqxBroker", "TIMESCALE": "timescaleHost", "MINIO": "minioEndpoint"} {
			bindings[k] = cfg.MiddlewareBindings[key]
		}
		get = func(k, v string) string {
			if x := bindings[k]; x != "" {
				return x
			}
			if k == "ROOT" || k == "COMPONENTS" {
				return jointSetting(b.Env, k, v)
			}
			return v
		}
	}
	name := "ginloop-" + b.Proj + "-" + env
	root := get("ROOT", ".")
	components, e := filepath.Abs(get("COMPONENTS", filepath.Join(root, "deploy/compose-joint/components")))
	if e != nil {
		return deployer.JointDeploySpec{}, e
	}
	mw := deployer.MiddlewareBindings{PostgresHost: get("POSTGRES_HOST", "pg16-shared"), MySQLHost: get("MYSQL_HOST", "mysql-shared"), RedisAddr: get("REDIS_ADDR", "ginloop-redis:6379"), Network: get("NETWORK", "ginloop-shared-net"), Components: components, DaprPubSubName: get("PUBSUB", "ginloop-pubsub"), EMQXBroker: get("EMQX", ""), TimescaleHost: get("TIMESCALE", ""), MinioEndpoint: get("MINIO", "")}
	spec := deployer.JointDeploySpec{Resources: map[string]map[string]string{"limits": {"cpu": get("CPU", "1"), "memory": get("MEMORY", "1Gi")}}, Batch: b.ID, Name: name, Environment: env, Namespace: get("NAMESPACE", name), Middleware: mw, Dir: dir, Root: root}
	for _, u := range b.Units {
		if u.ImageRef != b.Remote.UnitImages[u.ID] || u.ImageDigest != b.Remote.UnitDigests[u.ID] || !strings.HasSuffix(u.ImageRef, "@"+u.ImageDigest) {
			return spec, errors.New("联合发布缺少锁定镜像")
		}
		schema := strings.ReplaceAll(u.ID, "-", "_")
		jdbc := "jdbc:postgresql://" + mw.PostgresHost + ":5432/postgres?currentSchema=" + schema
		key := strings.ToUpper(schema)
		mysql := get(key+"_DB", "postgresql") == "mysql"
		if mysql {
			jdbc = "jdbc:mysql://" + mw.MySQLHost + ":3306/" + schema
		}
		vars := map[string]string{"GINLOOP_TRUST_GATEWAY_HEADERS": "true", "PBC_JDBC_URL": jdbc, "SPRING_FLYWAY_ENABLED": "false", "SERVER_ADDRESS": "0.0.0.0", "SERVER_PORT": "8080", "PORT": "8080", "DAPR_PUBSUB_NAME": mw.DaprPubSubName, "REDIS_ADDR": mw.RedisAddr, "EMQX_BROKER": mw.EMQXBroker, "TIMESCALE_HOST": mw.TimescaleHost, "MINIO_ENDPOINT": mw.MinioEndpoint}
		spec.Units = append(spec.Units, deployer.JointUnit{ID: u.ID, Commit: u.Commit, Order: u.DeployOrder, Image: u.ImageRef, Schema: schema, Port: 8080, AppID: name + "-" + u.ID, Health: get(key+"_HEALTH", "/healthz"), Env: vars, MySQL: mysql})
	}
	if spec.Batch == "" {
		spec.Batch = "pending"
	}
	return spec, spec.Validate()
}

// 目标只记摘要，环境或数据库绑定变化后禁止向另一套库恢复快照。
func jointBinding(cfg store.ReleaseEnvConfig, spec deployer.JointDeploySpec) string {
	values := []string{spec.Namespace}
	if cfg.ID != "" {
		values = append(values, cfg.ID, cfg.Endpoint)
	}
	for _, u := range spec.Units {
		values = append(values, u.ID, u.Env["PBC_JDBC_URL"])
	}
	data, _ := json.Marshal(values)
	return artifacts.DigestOf(data)
}

// 二进制以同一提交的文件树为准。压缩制品若带独立 SQL，必须和提交逐字节一致。
func jointFiles(files map[string]string, payload []byte) (map[string]string, error) {
	z, e := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if e != nil {
		return files, nil
	}
	merged := maps.Clone(files)
	if merged == nil {
		merged = map[string]string{}
	}
	remaining := int64(16 << 20)
	for _, f := range z.File {
		name := strings.TrimPrefix(f.Name, "BOOT-INF/classes/")
		if strings.HasPrefix(name, "db/migration/") {
			name = "database/migrations/" + strings.TrimPrefix(name, "db/migration/")
		}
		if name != "database/migrations.lock.json" && !(strings.HasPrefix(name, "database/migrations/") && strings.HasSuffix(name, ".sql")) {
			continue
		}
		src, e := f.Open()
		if e != nil {
			return nil, e
		}
		raw, e := io.ReadAll(io.LimitReader(src, remaining+1))
		src.Close()
		remaining -= int64(len(raw))
		if e != nil || remaining < 0 {
			return nil, errors.New("迁移制品读取失败或过大")
		}
		if prev, ok := merged[name]; ok && prev != string(raw) {
			return nil, errors.New("制品迁移与锁定提交不一致")
		}
		merged[name] = string(raw)
	}
	return merged, nil
}

func jointTarget(cfg store.ReleaseEnvConfig, view *store.ReleasesView, b store.ReleaseBatch, dir, status string) (*deployer.JointRollbackSpec, error) {
	for _, prev := range view.Batches {
		if prev.Proj != b.Proj || prev.Env != b.Env || prev.ID != b.Remote.PreviousBatch || prev.Status != status || !prev.Remote.Joint() || prev.Remote.DeployMode != b.Remote.DeployMode {
			continue
		}
		target, e := jointSpec(cfg, prev, filepath.Join(dir, "prior"))
		if e != nil {
			return nil, e
		}
		if prev.Remote.DeployMode == "helm" && (prev.Remote.HelmRelease != target.Name || prev.Remote.HelmRevision <= 0) || prev.Remote.DeployMode == "compose" && prev.Remote.ComposeProject != target.Name {
			return nil, errors.New("回滚目标身份不匹配")
		}
		if prev.Remote.MigrationReceipt == nil || prev.Remote.MigrationReceipt.BindingDigest != jointBinding(cfg, target) {
			return nil, errors.New("目标环境绑定已变化")
		}
		if prev.Remote.DeployMode == "compose" {
			data, e := (deployer.ComposeJointDeployer{}).Render(target)
			if e != nil || artifacts.DigestOf(data) != prev.Remote.RenderedManifestDigest {
				return nil, errors.New("上一批 Compose 清单已漂移")
			}
		}
		return &deployer.JointRollbackSpec{Target: target, Revision: prev.Remote.HelmRevision, ManifestDigest: prev.Remote.RenderedManifestDigest}, nil
	}
	return nil, fmt.Errorf("%w：缺少上一锁定批次", errBadRequest)
}

func (s *Server) executeJoint(w http.ResponseWriter, r *http.Request, b store.ReleaseBatch, mode string, byID map[string]store.Unit) error {
	s.jointMu.Lock()
	defer s.jointMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Minute)
	defer cancel()
	dir, e := os.MkdirTemp("", "joint-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	b.At = stampNow()
	b.Status = "pending"
	b.Remote = imageRemote(b.Env, mode, b.Units)
	cfg := releaseTarget(ctx)
	if cfg.ID != "" {
		b.Remote.EnvID = cfg.ID
	}
	manifests := map[string]domain.CapabilityManifest{}
	spec, e := jointSpec(releaseTarget(ctx), b, dir)
	if e != nil {
		return fmt.Errorf("%w：%v", errBadRequest, e)
	}
	if mode == "helm" {
		// 动态环境允许指定独立命名空间，回滚对账不能从当前配置反推旧批次。
		b.Remote.HelmNamespace = spec.Namespace
	}
	for i, u := range b.Units {
		facts, e := s.Log.Load(ctx, u.ID)
		if e != nil {
			return e
		}
		v, e := store.Project(u.ID, facts)
		if e != nil {
			return e
		}
		commit, files, ok := releaseLockedCommit(v, u)
		if !ok || commit.Digest != u.Digest {
			return fmt.Errorf("%w：无法核对锁定提交", errBadRequest)
		}
		var payload []byte
		if s.Pipe != nil && s.Pipe.Store != nil {
			payload, e = s.Pipe.Store.Get(u.Digest)
			if e != nil {
				return fmt.Errorf("%w：无法读取锁定制品", errBadRequest)
			}
			files, e = jointFiles(files, payload)
			if e != nil {
				return e
			}
		}
		if cfg.Gateway.Provider != "" {
			if m, _ := releaseManifest(v, u, payload); m != nil {
				manifests[u.ID] = *m
			} else if u.ManifestDigest != "" {
				return errBadRequest
			}
		}
		spec.Units[i].Files = files
	}
	d, m, e := s.jointTools(ctx, b, dir)
	if e != nil {
		return e
	}
	if e = s.recordReleaseBatch(ctx, &b); e != nil {
		return e
	}
	spec.Batch = b.ID
	update := store.RemoteReleaseUpdate{ID: b.ID, Proj: b.Proj}
	appendFact := func(kind string) error {
		c, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		op := fmt.Sprintf("joint/%s/%s/%s/%d", b.Proj, b.ID, kind, len(update.SnapshotRefs))
		_, err := s.sharedLog().AppendOp(c, releasesLog, op, kind, b.By, update)
		if err != nil && c.Err() == nil {
			// 网络应答丢失时按同一操作号确认，不重复写入。
			_, err = s.sharedLog().AppendOp(c, releasesLog, op, kind, b.By, update)
		}
		if err == nil {
			s.publish("releases", kind, map[string]any{"id": b.ID, "proj": b.Proj})
		}
		return err
	}
	fail := func(cause error) error {
		update.Phase = "failed"
		update.Reason = "联合部署失败"
		if len(update.SnapshotRefs) > 0 {
			update.Reason += "，需核对数据库快照，未自动回灌"
		}
		if strings.Contains(cause.Error(), "补偿失败") {
			update.Reason += "，整批补偿失败"
		}
		if err := appendFact(store.FactReleaseFailed); err != nil {
			return err
		}
		return fmt.Errorf("%w：%s（%v）", errBadRequest, update.Reason, cause)
	}
	if b.Remote.PreviousBatch != "" {
		view, e := s.loadReleases(ctx)
		if e != nil {
			return fail(e)
		}
		spec.Previous, e = jointTarget(releaseTarget(ctx), view, b, dir, "active")
		if e != nil {
			return fail(e)
		}
	}
	ev, e := m.Run(ctx, spec, mode, func(ev deployer.MigrationEvidence) error {
		update.SnapshotRefs = ev.Snapshots
		return appendFact(store.FactReleaseSnapshotCreated)
	})
	if e != nil {
		return fail(e)
	}
	update.MigrationReceipt = &store.ReleaseMigrationReceipt{BindingDigest: jointBinding(cfg, spec), Checked: ev.Checked, RequiresSnapshotRestore: len(ev.Destructive) > 0, DestructiveUnits: ev.Destructive}
	if e = appendFact(store.FactReleaseMigrationChecked); e != nil {
		return fail(e)
	}
	result, e := d.Deploy(ctx, spec)
	if e != nil {
		return fail(e)
	}
	update.Phase = "deployed"
	update.HelmRelease = result.HelmRelease
	update.HelmRevision = result.HelmRevision
	update.ComposeProject = result.ComposeProject
	update.RenderedManifestDigest = result.RenderedManifestDigest
	if e = appendFact(store.FactReleaseRemote); e != nil {
		// CAS 应答不确定时先读回，不能撤掉已经生效的批次。
		check, readErr := s.loadReleases(context.WithoutCancel(ctx))
		if readErr != nil {
			return errors.Join(e, readErr)
		}
		for _, item := range check.Batches {
			if item.Proj == b.Proj && item.ID == b.ID && item.Status == "pending" {
				return fail(d.Compensate(ctx, spec, e))
			}
		}
	}

	view, e := s.loadReleases(context.WithoutCancel(ctx))
	if e != nil {
		return e
	}
	for _, current := range view.Batches {
		if current.Proj == b.Proj && current.ID == b.ID {
			// 部署已落账，网关即使同步失败也要监控实际运行的批次。
			if current.Status == "active" {
				s.triggerObservabilitySync(r.Context(), b.Proj, b.Env, b.ID, b.By)
			}
			if cfg.Gateway.Provider != "" {
				if current.Status != "active" {
					return errGatewaySync
				}
				if e = s.syncGateway(ctx, cfg, current, manifests); e != nil {
					return e
				}
				synced, err := s.loadReleases(context.WithoutCancel(ctx))
				if err != nil {
					return err
				}
				for _, item := range synced.Batches {
					if item.Proj == b.Proj && item.ID == b.ID {
						current = item
						break
					}
				}
			}
			writeJSON(w, http.StatusCreated, s.releaseBatchView(r, current, byID))
			return nil
		}
	}
	return errors.New("联合发布缺少完成证据")
}

func (s *Server) rollbackJoint(w http.ResponseWriter, r *http.Request, actor string, b store.ReleaseBatch, restore bool, refs map[string]string, ref string) error {
	s.jointMu.Lock()
	defer s.jointMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	view, e := s.loadReleases(ctx)
	if e != nil {
		return e
	}
	for _, current := range view.Batches {
		if current.Proj == b.Proj && current.ID == b.ID {
			b = current
		}
	}
	if b.Status != "active" {
		return fmt.Errorf("%w：仅 active 联合批次可回滚", errBadRequest)
	}
	dir, e := os.MkdirTemp("", "joint-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	target, e := jointTarget(releaseTarget(ctx), view, b, dir, "superseded")
	if e != nil {
		return e
	}
	d, m, e := s.jointTools(ctx, b, dir)
	if e != nil {
		return e
	}
	receipt := b.Remote.MigrationReceipt
	if restore && receipt == nil {
		return fmt.Errorf("%w：缺少迁移证据", errBadRequest)
	}
	if receipt != nil && receipt.RequiresSnapshotRestore || restore {
		required := map[string]string{}
		for _, id := range receipt.DestructiveUnits {
			required[id] = b.Remote.SnapshotRefs[id]
		}
		if len(required) == 0 {
			required = b.Remote.SnapshotRefs
		}
		if len(required) == 1 {
			for id, v := range required {
				if ref != "" {
					refs = map[string]string{id: ref}
				}
				ref = v
			}
		}
		if !restore || len(required) == 0 || !maps.Equal(required, refs) {
			writeJSON(w, http.StatusConflict, map[string]any{"restoreRequired": true, "snapshotRefs": required, "snapshotRef": ref})
			return nil
		}
		current, e := jointSpec(releaseTarget(ctx), b, dir)
		if e != nil {
			return e
		}
		if receipt.BindingDigest != jointBinding(releaseTarget(ctx), current) {
			return errors.New("数据库绑定已变化，禁止恢复")
		}
		if e = m.Restore(ctx, current, refs); e != nil {
			return e
		}
	}
	if _, e = d.Rollback(ctx, *target); e != nil {
		return e
	}
	update := store.RemoteReleaseUpdate{ID: b.ID, Proj: b.Proj, Phase: "rolledback"}
	if _, e = s.sharedLog().AppendOp(context.WithoutCancel(ctx), releasesLog, "joint/"+b.Proj+"/"+b.ID+"/rolledback", store.FactReleaseRemote, actor, update); e != nil {
		return e
	}
	s.publish("releases", "release.batch.rolledback", map[string]any{"id": b.ID, "proj": b.Proj})
	s.triggerObservabilitySync(r.Context(), b.Proj, b.Env, b.ID, actor)
	writeJSON(w, http.StatusOK, map[string]string{"id": b.ID, "status": "rolledback", "active": target.Target.Batch})
	return nil
}
