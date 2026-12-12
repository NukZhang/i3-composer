package bff

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// sshSITTarget 描述直连 SSH 的远端 SIT 应用服务器目标。
// 相比 GitLab SIT 链路，它直接将 i3 产物仓库中已锁定 digest 的真实构建产物（Go 二进制、Spring Boot JAR 或 TypeScript/Node 归档）
// 流式传输到远端受限 Docker 接收器完成原子切换、健康核对与原镜像回滚。
type sshSITTarget struct {
	env          string
	allUnits     bool
	units        map[string]bool
	publicURL    string
	probeURL     string
	pathRouting  bool
	TargetGoArch string
	DataStore    string
	DaprEnabled  bool
	client       deployer.SSHSITClient
}

// ConfigureSSHSIT 从环境变量初始化直连 SSH 的远端 SIT 目标。未配置 I3_SSH_SIT_HOST 时保持关闭。
func (s *Server) ConfigureSSHSIT() error {
	host := strings.TrimSpace(os.Getenv("I3_SSH_SIT_HOST"))
	if host == "" {
		return nil
	}
	publicURL, err := url.Parse(strings.TrimSpace(os.Getenv("I3_SSH_SIT_PUBLIC_URL")))
	if err != nil || !releaseOriginOK(publicURL) || publicURL.Hostname() == "" {
		return errors.New("I3_SSH_SIT_PUBLIC_URL 必须是合法的 HTTP(S) 入口地址")
	}
	pubClean := strings.TrimRight(publicURL.String(), "/")
	probeClean := pubClean
	if rawProbe := strings.TrimSpace(os.Getenv("I3_SSH_SIT_PROBE_URL")); rawProbe != "" {
		probeURL, err := url.Parse(rawProbe)
		if err != nil || !releaseOriginOK(probeURL) || probeURL.Hostname() == "" {
			return errors.New("I3_SSH_SIT_PROBE_URL 必须是合法的 HTTP(S) 探活地址")
		}
		probeClean = strings.TrimRight(probeURL.String(), "/")
	}
	routing := strings.ToLower(strings.TrimSpace(os.Getenv("I3_SSH_SIT_ROUTING")))
	if routing != "" && routing != "single" && routing != "path" {
		return errors.New("I3_SSH_SIT_ROUTING 仅支持 single 或 path")
	}
	// 远端 SIT 目标主机架构默认为 amd64；本地宿主机为 arm64 或 macOS 时据此判断是否需要按锁定源码交叉编译。
	targetGoArch := strings.ToLower(strings.TrimSpace(os.Getenv("I3_SSH_SIT_GOARCH")))
	if targetGoArch == "" {
		targetGoArch = "amd64"
	}
	if targetGoArch != "amd64" && targetGoArch != "arm64" {
		return errors.New("I3_SSH_SIT_GOARCH 仅支持 amd64 或 arm64")
	}
	// 远端 SIT 数据存储默认为 mysql，可通过环境变量切换为 postgres / redis / sqlite / none。
	dataStore := strings.ToLower(strings.TrimSpace(os.Getenv("I3_SSH_SIT_DATA_STORE")))
	if dataStore == "" {
		dataStore = "mysql"
	}
	if err := deployer.ValidateSSHDataStore(dataStore); err != nil {
		return fmt.Errorf("I3_SSH_SIT_DATA_STORE 配置无效：%w", err)
	}
	// 远端 SIT 默认启用 Dapr Sidecar；允许显式通过 I3_SSH_SIT_DAPR=false/0 关闭。
	daprEnabled := true
	if rawDapr := strings.ToLower(strings.TrimSpace(os.Getenv("I3_SSH_SIT_DAPR"))); rawDapr != "" {
		switch rawDapr {
		case "true", "1", "yes", "on":
			daprEnabled = true
		case "false", "0", "no", "off":
			daprEnabled = false
		default:
			return fmt.Errorf("I3_SSH_SIT_DAPR 仅支持 true 或 false（当前为 %q）", rawDapr)
		}
	}
	client, err := deployer.NewSSHSITClient(deployer.SSHSITConfig{
		Host:           host,
		User:           os.Getenv("I3_SSH_SIT_USER"),
		KeyFile:        os.Getenv("I3_SSH_SIT_KEY_FILE"),
		KnownHostsFile: os.Getenv("I3_SSH_SIT_KNOWN_HOSTS_FILE"),
		PublicURL:      pubClean,
		Command:        os.Getenv("I3_SSH_SIT_COMMAND"),
	})
	if err != nil {
		return err
	}
	envName := strings.TrimSpace(os.Getenv("I3_SSH_SIT_ENV"))
	if envName == "" {
		envName = "SIT"
	}
	rawUnits := strings.TrimSpace(os.Getenv("I3_SSH_SIT_UNITS"))
	t := &sshSITTarget{
		env:          envName,
		publicURL:    pubClean,
		probeURL:     probeClean,
		pathRouting:  routing == "path",
		TargetGoArch: targetGoArch,
		DataStore:    dataStore,
		DaprEnabled:  daprEnabled,
		client:       client,
		units:        map[string]bool{},
	}
	if rawUnits == "" || rawUnits == "*" {
		t.allUnits = true
	} else {
		for _, part := range strings.Split(rawUnits, ",") {
			if id := strings.TrimSpace(part); id != "" {
				t.units[id] = true
			}
		}
		if len(t.units) == 0 {
			return errors.New("I3_SSH_SIT_UNITS 未包含有效单元 ID")
		}
	}
	s.sshSIT = t
	return nil
}

func (t *sshSITTarget) targetGoArch() string {
	if t == nil {
		return "amd64"
	}
	if arch := strings.ToLower(strings.TrimSpace(t.TargetGoArch)); arch != "" {
		return arch
	}
	return "amd64"
}

func (t *sshSITTarget) dataStore() string {
	if t == nil {
		return "mysql"
	}
	if ds := strings.ToLower(strings.TrimSpace(t.DataStore)); ds != "" {
		return ds
	}
	return "mysql"
}

func sshSITSupportsUnit(u store.ReleaseUnit) bool {
	if u.Kind != "pbc" || !u.Binary {
		return false
	}
	return u.Execution == nil || u.Execution.Executor == domain.NodeLayeredV1
}

// classifySSHSITArtifactKind 根据单元执行方案与产物字节头精确区分远端 SIT 产物类型（node / jar / go）。
// TypeScript 产物（node-zip-v1）与 Spring Boot JAR 同为 ZIP 魔数 PK\x03\x04，必须优先看执行方案再核查 ZIP 目录项，
// 避免把 node-zip-v1 误判成 JAR，也避免把含静态前端 package.json 的 Fat JAR 误判成 Node。
func classifySSHSITArtifactKind(unit store.ReleaseUnit, payload []byte) string {
	if unit.Execution != nil && unit.Execution.Executor == domain.NodeLayeredV1 {
		return "node"
	}
	if len(payload) >= 4 && payload[0] == 'P' && payload[1] == 'K' && payload[2] == 0x03 && payload[3] == 0x04 {
		if zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload))); err == nil {
			hasPackageJSON := false
			for _, f := range zr.File {
				name := strings.TrimPrefix(f.Name, "./")
				if name == "META-INF/MANIFEST.MF" || strings.HasPrefix(name, "BOOT-INF/") {
					return "jar"
				}
				if name == "package.json" {
					hasPackageJSON = true
				}
			}
			if hasPackageJSON {
				return "node"
			}
		}
		return "jar"
	}
	return "go"
}

// elfGoArch 读取文件前 20 字节 ELF 头并识别目标 GOARCH（仅支持 64 位小端 ELF）。
func elfGoArch(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var hdr [20]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	return elfGoArchBytes(hdr[:n])
}

// elfGoArchBytes 解析 64 位小端 ELF 头部的 e_machine 字段（偏移 18..19），
// 映射 EM_X86_64 (0x003e) -> "amd64"、EM_AARCH64 (0x00b7) -> "arm64"。
// 非 ELF 文件（如 ZIP/JAR 或 macOS Mach-O）返回错误，调用方据此判断是否需要交叉编译。
func elfGoArchBytes(b []byte) (string, error) {
	if len(b) < 20 {
		return "", errors.New("产物字节长度不足，不是合法的 64 位小端 ELF 头")
	}
	if b[0] != 0x7f || b[1] != 'E' || b[2] != 'L' || b[3] != 'F' {
		return "", errors.New("产物不是 ELF 可执行文件")
	}
	// EI_CLASS=2 (ELFCLASS64), EI_DATA=1 (ELFDATA2LSB)
	if b[4] != 2 || b[5] != 1 {
		return "", fmt.Errorf("不支持的 ELF 类别或字节序（class=%d data=%d），仅支持 64 位小端 ELF", b[4], b[5])
	}
	switch machine := binary.LittleEndian.Uint16(b[18:20]); machine {
	case 0x003e:
		return "amd64", nil
	case 0x00b7:
		return "arm64", nil
	default:
		return "", fmt.Errorf("不支持的 ELF 架构 e_machine=0x%04x", machine)
	}
}

func (t *sshSITTarget) unitPublicURL(unitID string) string {
	if t == nil {
		return ""
	}
	if t.pathRouting {
		return t.publicURL + "/app/" + unitID + "/"
	}
	return t.publicURL
}

func (t *sshSITTarget) unitProbeURL(unitID string) string {
	if t == nil {
		return ""
	}
	base := t.probeURL
	if base == "" {
		base = t.publicURL
	}
	if t.pathRouting {
		return base + "/app/" + unitID + "/"
	}
	return base
}

func (t *sshSITTarget) probeURLForBatch(batch store.ReleaseBatch) string {
	if batch.Remote == nil {
		return ""
	}
	u := batch.Remote.PublicURL
	if t != nil && t.probeURL != "" && t.publicURL != "" && strings.HasPrefix(u, t.publicURL) {
		return t.probeURL + strings.TrimPrefix(u, t.publicURL)
	}
	return u
}

func (t *sshSITTarget) matchesUnit(unitID string) bool {
	if t == nil {
		return false
	}
	return t.allUnits || t.units[unitID]
}

func (t *sshSITTarget) includes(env string, units []store.ReleaseUnit) bool {
	if t == nil || env != t.env {
		return false
	}
	for _, u := range units {
		if sshSITSupportsUnit(u) && t.matchesUnit(u.ID) {
			return true
		}
	}
	return false
}

func (t *sshSITTarget) matches(batch store.ReleaseBatch) bool {
	if t == nil || batch.Remote == nil || batch.Remote.Provider != "ssh" || len(batch.Units) != 1 {
		return false
	}
	unitID := batch.Units[0].ID
	if !t.matchesUnit(unitID) {
		return false
	}
	got := strings.TrimRight(batch.Remote.PublicURL, "/")
	want := strings.TrimRight(t.unitPublicURL(unitID), "/")
	return got == want || got == t.publicURL
}

func (s *Server) executeSSHSITRelease(r *http.Request, c reqCtx, proj, env, mode string, locked []store.ReleaseUnit, builtBy map[string]string, byID map[string]store.Unit) (releaseBatchView, error) {
	if len(locked) != 1 || !sshSITSupportsUnit(locked[0]) {
		return releaseBatchView{}, fmt.Errorf("%w：远端 SIT 当前每批仅支持一个可执行 PBC（Go 二进制、Java JAR 或 TypeScript/Node）", errBadRequest)
	}
	unit := locked[0]
	_, finishOps, err := s.prepareWorkerRun(r.Context(), "x-ops", unit.ID, "", "SIT 发布",
		fmt.Sprintf("远端 SSH SIT 发布 %s（%s）", unit.Name, unit.Commit))
	if err != nil {
		return releaseBatchView{}, err
	}
	opsOK := false
	defer func() { finishOps(opsOK, 0) }()

	if s.Pipe == nil || s.Pipe.Store == nil {
		return releaseBatchView{}, fmt.Errorf("执行侧产物仓库未接入，无法发布到远端 SIT")
	}
	payload, err := s.Pipe.Store.Get(unit.Digest)
	if err != nil {
		where := fmt.Sprintf("仓库根 %s", s.Pipe.Root())
		if src := builtBy[unit.ID]; src != "" {
			where += " · digest 出自 " + src
		}
		return releaseBatchView{}, fmt.Errorf("%w：读取锁定构建产物失败（%v；%s）", errBadRequest, err, where)
	}
	kind := classifySSHSITArtifactKind(unit, payload)

	s.sshSITMu.Lock()
	defer s.sshSITMu.Unlock()

	ctx := r.Context()
	if err := s.Log.Ensure(ctx, unit.ID); err != nil {
		return releaseBatchView{}, err
	}
	t := s.sshSIT
	dataStore := t.dataStore()
	if err := deployer.ValidateSSHDataStore(dataStore); err != nil {
		return releaseBatchView{}, fmt.Errorf("%w：%v", errBadRequest, err)
	}

	// 默认直接传输产物仓库中锁定的原生产物；若为 Go 二进制且其 ELF 架构与远端 Linux SIT 不一致
	// （例如本地在 arm64 容器或 macOS 上构建，而远端 SIT 为 linux/amd64），则按该 tag 锁定的提交源码
	// 交叉编译一次目标架构静态二进制发往远端。账本批次仍锁定原 tag 的 unit.Digest，保留血缘不变；
	// 远端 receive-app.sh 用本次传输的 deployDigest 校验字节完整性并生成目标架构镜像（回滚直接复用镜像摘要）。
	deployPayload := payload
	deployDigest := unit.Digest
	if kind == "go" {
		targetArch := t.targetGoArch()
		localArch, archErr := elfGoArchBytes(payload)
		if archErr != nil || localArch != targetArch {
			files, err := s.lockedGoSource(ctx, unit)
			if err != nil {
				return releaseBatchView{}, fmt.Errorf("%w：跨架构发布 Go 产物（目标 linux/%s）读取锁定提交源码失败：%v", errBadRequest, targetArch, err)
			}
			crossBin, crossDigest, err := s.Pipe.BuildGoForTarget(ctx, unit.ID, unit.Commit, files, "linux", targetArch)
			if err != nil {
				return releaseBatchView{}, fmt.Errorf("%w：跨架构编译目标 linux/%s Go 二进制失败：%v", errBadRequest, targetArch, err)
			}
			gotArch, err := elfGoArchBytes(crossBin)
			if err != nil || gotArch != targetArch {
				return releaseBatchView{}, fmt.Errorf("%w：跨架构编译产物 ELF 架构校验失败（期望 %s，实际 %q：%v）", errBadRequest, targetArch, gotArch, err)
			}
			if artifacts.DigestOf(crossBin) != crossDigest {
				return releaseBatchView{}, fmt.Errorf("%w：跨架构编译产物摘要校验不一致", errBadRequest)
			}
			slog.Info("远端 SIT 触发 Go 跨架构交叉编译",
				"unit", unit.ID, "commit", unit.Commit, "localArch", localArch,
				"targetArch", targetArch, "localDigest", unit.Digest, "deployDigest", crossDigest)
			deployPayload = crossBin
			deployDigest = crossDigest
		}
	}

	// 先落 pending 批次，保证远端部署任何一步失败都有可追溯记录。
	batch := store.ReleaseBatch{
		Proj:   proj,
		Env:    env,
		Mode:   mode,
		Units:  locked,
		By:     string(c.Role),
		At:     stampNow(),
		Status: "pending",
	}
	s.releaseMu.Lock()
	rel := s.sharedLog()
	if err := rel.Ensure(ctx, releasesLog); err != nil {
		s.releaseMu.Unlock()
		return releaseBatchView{}, err
	}
	view, err := s.loadReleases(ctx)
	if err != nil {
		s.releaseMu.Unlock()
		return releaseBatchView{}, err
	}
	batch.ID = s.nextBatchID(ctx, proj)
	identity := sha256.Sum256([]byte(s.Log.Prefix() + "/ssh/" + proj + "/" + batch.ID + "/" + unit.ID))
	expectedURL := t.unitPublicURL(unit.ID)
	probeURL := t.unitProbeURL(unit.ID)
	batch.Remote = &store.RemoteRelease{
		Provider:  "ssh",
		Ref:       fmt.Sprintf("i3-ssh-%x", identity[:12]),
		PublicURL: expectedURL,
	}
	_, err = rel.Append(ctx, releasesLog, store.FactReleaseBatch, batch.By, batch, store.AppendCondition{AfterSeq: view.Seq})
	s.releaseMu.Unlock()
	if err != nil {
		if errors.Is(err, store.ErrSnapshotChanged) {
			return releaseBatchView{}, fmt.Errorf("%w：发布记录已变化，请刷新后重试", errBadRequest)
		}
		return releaseBatchView{}, err
	}

	fail := func(reason string) (releaseBatchView, error) {
		update := store.RemoteReleaseUpdate{ID: batch.ID, Proj: proj, Phase: "failed", Reason: reason}
		if _, werr := rel.AppendOp(ctx, releasesLog, "ssh/"+batch.Remote.Ref+"/failed", store.FactReleaseRemote, "i3-ssh-sit", update); werr != nil {
			slog.Warn("远端 SIT 失败事实未落账", "batch", batch.ID, "err", werr)
		}
		s.publish("releases", "release.batch.failed", map[string]any{"id": batch.ID, "proj": proj})
		return releaseBatchView{}, fmt.Errorf("%w：批次 %s 未上线：%s", errBadRequest, batch.ID, reason)
	}

	daprEnabled := t.DaprEnabled
	res, err := t.client.Deploy(ctx, deployer.SSHDeployRequest{
		Unit:      unit.ID,
		Name:      unit.Name,
		Commit:    unit.Commit,
		Digest:    deployDigest,
		Kind:      kind,
		Env:       env,
		DataStore: dataStore,
		Dapr:      &daprEnabled,
	}, deployPayload)
	if err != nil {
		return fail("部署 " + unit.Name + "（" + unit.Commit + "）到远端 SIT 失败：" + err.Error())
	}
	if !remoteImageID.MatchString(res.ImageDigest) {
		return fail(fmt.Sprintf("远端 SIT 返回的镜像摘要不合法：%q", res.ImageDigest))
	}
	if strings.TrimRight(res.URL, "/") != strings.TrimRight(expectedURL, "/") {
		return fail(fmt.Sprintf("远端 SIT 返回地址 %q 与预期 %q 不一致", res.URL, expectedURL))
	}
	if !waitSSHSITHealthy(ctx, probeURL, unit.ID, unit.Commit, 8*time.Second) {
		return fail("远端 SIT 容器已切换，但从工作台探测 " + probeURL + "healthz 未通过本批版本核对")
	}

	d := store.Deploy{
		ID: "release", Tag: unit.Tag, Commit: unit.Commit, URL: expectedURL,
		Env: env, At: stampNow(), By: string(c.Role), Status: "success", Batch: batch.ID,
	}
	if _, err := s.Log.AppendOp(ctx, unit.ID, "ssh/"+batch.Remote.Ref+"/deployed", store.FactDeploySucceeded, "i3-ssh-sit", d); err != nil {
		return fail("远端 SIT 已上线，但单元部署事实未落账：" + err.Error())
	}
	update := store.RemoteReleaseUpdate{ID: batch.ID, Proj: proj, Phase: "deployed", ImageDigest: res.ImageDigest}
	if _, err := rel.AppendOp(ctx, releasesLog, "ssh/"+batch.Remote.Ref+"/deployed", store.FactReleaseRemote, "i3-ssh-sit", update); err != nil {
		return fail("远端 SIT 已上线，但批次完成事实未落账：" + err.Error())
	}
	s.publish("releases", "release.batch.created", map[string]any{"id": batch.ID, "proj": proj})

	batch.Status = "active"
	batch.Remote.ImageDigest = res.ImageDigest
	batch.Units[0].Status = "deployed"
	batch.Units[0].URL = expectedURL
	opsOK = true
	return s.releaseBatchView(r, batch, byID), nil
}

func (s *Server) executeSSHSITRollback(r *http.Request, c reqCtx, proj string, target store.ReleaseBatch, note string, byID map[string]store.Unit) (any, error) {
	if !s.sshSIT.matches(target) || target.Status != "active" {
		return nil, fmt.Errorf("%w：此远端 SIT 批次当前无法回滚", errBadRequest)
	}
	unitID := ""
	if len(target.Units) > 0 {
		unitID = target.Units[0].ID
	}
	_, finishOps, err := s.prepareWorkerRun(r.Context(), "x-ops", unitID, "", "SIT 回滚",
		fmt.Sprintf("远端 SSH SIT 回滚批次 %s", target.ID))
	if err != nil {
		return nil, err
	}
	opsOK := false
	defer func() { finishOps(opsOK, 0) }()

	s.sshSITMu.Lock()
	defer s.sshSITMu.Unlock()

	ctx := r.Context()
	t := s.sshSIT
	rel := s.sharedLog()
	view, err := s.loadReleases(ctx)
	if err != nil {
		return nil, err
	}
	// 找到同一单元最近一个已替换且保留了镜像摘要的远端 SIT 批次。
	var previous *store.ReleaseBatch
	for i := range view.Batches {
		other := &view.Batches[i]
		if other.Proj != proj || other.Env != target.Env || other.ID == target.ID || !t.matches(*other) {
			continue
		}
		if other.Status == "superseded" && other.Remote.ImageDigest != "" && other.Units[0].ID == target.Units[0].ID {
			previous = other
			break
		}
	}

	unit := target.Units[0]
	if err := s.Log.Ensure(ctx, unit.ID); err != nil {
		return nil, err
	}

	// 情况 1：没有上一个可恢复版本（首发批次），直接停掉远端容器并撤销当前批次。
	if previous == nil {
		if err := t.client.Stop(ctx, unit.ID); err != nil {
			return nil, fmt.Errorf("%w：停止远端 SIT 容器失败：%v", errBadRequest, err)
		}
		rb := map[string]any{"url": target.Remote.PublicURL, "batch": target.ID, "reason": "远端 SIT 回滚（首发停机）：" + note, "at": stampNow()}
		if _, err := s.Log.Append(ctx, unit.ID, store.FactDeployRolledback, string(c.Role), rb); err != nil {
			return nil, err
		}
		update := store.RemoteReleaseUpdate{ID: target.ID, Proj: proj, Phase: "rolledback", Reason: note}
		if _, err := rel.AppendOp(ctx, releasesLog, "ssh/"+target.Remote.Ref+"/rolledback", store.FactReleaseRemote, "i3-ssh-sit", update); err != nil {
			return nil, err
		}
		s.publish("releases", "release.batch.rolledback", map[string]any{"id": target.ID})
		opsOK = true
		return map[string]any{"id": target.ID, "status": "rolledback"}, nil
	}

	// 情况 2：存在上一成功版本，发一条新的回滚批次把原镜像切回上线。
	prevUnit := previous.Units[0]
	prevUnit.URL, prevUnit.Status = "", ""
	rbBatch := store.ReleaseBatch{
		Proj:   proj,
		Env:    target.Env,
		Mode:   target.Mode,
		Units:  []store.ReleaseUnit{prevUnit},
		By:     string(c.Role),
		At:     stampNow(),
		Status: "pending",
	}
	s.releaseMu.Lock()
	view, err = s.loadReleases(ctx)
	if err != nil {
		s.releaseMu.Unlock()
		return nil, err
	}
	rbBatch.ID = s.nextBatchID(ctx, proj)
	identity := sha256.Sum256([]byte(s.Log.Prefix() + "/ssh-rb/" + proj + "/" + rbBatch.ID + "/" + prevUnit.ID))
	expectedURL := t.unitPublicURL(prevUnit.ID)
	probeURL := t.unitProbeURL(prevUnit.ID)
	rbBatch.Remote = &store.RemoteRelease{
		Provider:      "ssh",
		Ref:           fmt.Sprintf("i3-ssh-%x", identity[:12]),
		PublicURL:     expectedURL,
		RollbackOf:    target.ID,
		RollbackImage: previous.Remote.ImageDigest,
	}
	_, err = rel.Append(ctx, releasesLog, store.FactReleaseBatch, rbBatch.By, rbBatch, store.AppendCondition{AfterSeq: view.Seq})
	s.releaseMu.Unlock()
	if err != nil {
		return nil, err
	}

	fail := func(reason string) (any, error) {
		update := store.RemoteReleaseUpdate{ID: rbBatch.ID, Proj: proj, Phase: "failed", Reason: reason}
		_, _ = rel.AppendOp(ctx, releasesLog, "ssh/"+rbBatch.Remote.Ref+"/failed", store.FactReleaseRemote, "i3-ssh-sit", update)
		s.publish("releases", "release.batch.failed", map[string]any{"id": rbBatch.ID, "proj": proj})
		return nil, fmt.Errorf("%w：远端 SIT 回滚批次 %s 失败：%s", errBadRequest, rbBatch.ID, reason)
	}

	res, err := t.client.Rollback(ctx, deployer.SSHRollbackRequest{
		Unit:        prevUnit.ID,
		Commit:      prevUnit.Commit,
		ImageDigest: previous.Remote.ImageDigest,
		Digest:      prevUnit.Digest,
		Env:         target.Env,
	})
	if err != nil {
		return fail(err.Error())
	}
	if res.ImageDigest != previous.Remote.ImageDigest {
		return fail(fmt.Sprintf("回滚后的镜像 %q 与上一批次 %q 不一致", res.ImageDigest, previous.Remote.ImageDigest))
	}
	if !waitSSHSITHealthy(ctx, probeURL, prevUnit.ID, prevUnit.Commit, 8*time.Second) {
		return fail("远端 SIT 回滚切换完成，但公网地址健康核对未通过")
	}

	d := store.Deploy{
		ID: "release", Tag: prevUnit.Tag, Commit: prevUnit.Commit, URL: expectedURL,
		Env: target.Env, At: stampNow(), By: string(c.Role), Status: "success", Batch: rbBatch.ID,
	}
	if _, err := s.Log.AppendOp(ctx, prevUnit.ID, "ssh/"+rbBatch.Remote.Ref+"/deployed", store.FactDeploySucceeded, "i3-ssh-sit", d); err != nil {
		return fail("回滚部署事实未落账：" + err.Error())
	}
	rbFact := map[string]any{"url": target.Remote.PublicURL, "batch": target.ID, "reason": "远端 SIT 回滚：" + note, "at": stampNow()}
	if _, err := s.Log.AppendOp(ctx, unit.ID, "ssh/"+rbBatch.Remote.Ref+"/rollback", store.FactDeployRolledback, "i3-ssh-sit", rbFact); err != nil {
		return fail("原批次撤销事实未落账：" + err.Error())
	}
	update := store.RemoteReleaseUpdate{ID: rbBatch.ID, Proj: proj, Phase: "deployed", ImageDigest: res.ImageDigest}
	if _, err := rel.AppendOp(ctx, releasesLog, "ssh/"+rbBatch.Remote.Ref+"/deployed", store.FactReleaseRemote, "i3-ssh-sit", update); err != nil {
		return fail("回滚批次完成事实未落账：" + err.Error())
	}
	s.publish("releases", "release.batch.rolledback", map[string]any{"id": target.ID})

	rbBatch.Status = "active"
	rbBatch.Remote.ImageDigest = res.ImageDigest
	rbBatch.Units[0].Status = "deployed"
	rbBatch.Units[0].URL = expectedURL
	opsOK = true
	return s.releaseBatchView(r, rbBatch, byID), nil
}

func waitSSHSITHealthy(ctx context.Context, origin, unit, commit string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if sshSITHealthy(ctx, origin, unit, commit) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// sshSITHealthy 探测远端 SIT 业务入口健康状态。
// 当 /healthz 返回了 commit 字段时严格核对与批次一致；兼容历史已构建未透出 commit 的 JAR 产物。
func sshSITHealthy(ctx context.Context, origin, unit, commit string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(origin, "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var health struct {
		OK     bool   `json:"ok"`
		Unit   string `json:"unit"`
		Commit string `json:"commit"`
	}
	return resp.StatusCode == http.StatusOK &&
		json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&health) == nil &&
		health.OK && health.Unit == unit && (health.Commit == "" || health.Commit == commit)
}
