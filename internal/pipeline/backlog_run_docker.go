package pipeline

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/wf"
)

// BacklogImageRun 只在 Docker 身份与 HTTP 探测均通过后返回。
type BacklogImageRun struct {
	// ImageDigest 是 Docker Engine 的内容寻址镜像 ID，可在本 daemon 上按 ID 启动。
	ImageDigest string
	ContainerID string
	PreviewURL  string
}

const (
	backlogDockerSocket   = "BACKLOG_RUN_DOCKER_SOCKET"
	backlogDockerNetwork  = "BACKLOG_RUN_DOCKER_NETWORK"
	backlogDockerAPI      = "/v1.44"
	backlogServicePort    = "8080"
	backlogExposedPort    = backlogServicePort + "/tcp"
	backlogServiceUser    = "65532:65532"
	backlogDataDir        = "/data"
	backlogStopTimeoutSec = 15
	backlogOwnerLabel     = "io.i3-composer.backlog-run"
	backlogEnvLabel       = "io.i3-composer.backlog-env"
	backlogBinaryLabel    = "io.i3-composer.backlog-binary"
	backlogBuildLabel     = "io.i3-composer.backlog-build"
	backlogManagedLabel   = "i3.managed"
	backlogUnitLabel      = "i3.unit"
	backlogUnitEnvLabel   = "i3.env"
	backlogLedgerLabel    = "i3.ledger"
	backlogVolumePrefix   = "i3-preview-data-"
	backlogEngineLimit    = 4 << 20
)

var (
	backlogRunKeyPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
	backlogNetworkPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	backlogDockerID       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	backlogSHA256         = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// StartBacklogImage 使用预先交付给工作台的可信 Linux Docker Engine Unix socket。
// Socket 权限等同 Docker 管理权限，只供工作台进程使用。Linux Engine 需支持
// API v1.44 和经典 Dockerfile 构建器，产物需按 daemon 的原生 amd64/arm64 架构
// 使用 GOOS=linux、CGO_ENABLED=0 构建。若工作台与 daemon 都能访问同一个主机
// 回环端口，可省略 BACKLOG_RUN_DOCKER_NETWORK。此模式需要 Engine 28+ 的回环
// 端口隔离或等效主机防火墙，并信任默认 bridge 上的其他工作负载及其出站配置。
// 工作台在容器中时，配置同一 daemon 上专供 demoview 的 internal IPv4 bridge，
// 将工作台接入该网络并设置 BACKLOG_RUN_DOCKER_NETWORK 为其精确名称；此模式不
// 发布主机端口。PreviewURL 只在对应的受信任范围内可达，由工作台提供浏览器入口。
func (p *Pipeline) StartBacklogImage(ctx context.Context, runKey, env, binaryDigest string) (BacklogImageRun, error) {
	if err := validateBacklogDockerScope(runKey, env); err != nil {
		return BacklogImageRun{}, err
	}
	binary, arch, err := p.readBacklogBinary(binaryDigest)
	if err != nil {
		return BacklogImageRun{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	run, err := p.backlogDockerRunFor(ctx, runKey, env, binaryDigest)
	if err != nil {
		return BacklogImageRun{}, err
	}
	defer run.engine.client.CloseIdleConnections()
	run.arch = arch
	return run.start(ctx, binary)
}

// ResumeBacklogImage 恢复终态落账前已创建的原容器。只有按运行名称查询返回 404 才允许重新编译。
func (p *Pipeline) ResumeBacklogImage(ctx context.Context, runKey, env string) (string, BacklogImageRun, error) {
	if err := validateBacklogDockerScope(runKey, env); err != nil {
		return "", BacklogImageRun{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	run, err := p.backlogDockerRunFor(ctx, runKey, env, "")
	if err != nil {
		return "", BacklogImageRun{}, err
	}
	defer run.engine.client.CloseIdleConnections()
	current, err := run.inspectContainer(ctx, run.name)
	if backlogDockerStatus(err, http.StatusNotFound) {
		return "", BacklogImageRun{}, nil
	}
	if err != nil {
		return "", BacklogImageRun{}, err
	}
	digest := current.Config.Labels[backlogBinaryLabel]
	binary, arch, err := p.readBacklogBinary(digest)
	if err != nil {
		return "", BacklogImageRun{}, err
	}
	run.labels[backlogBinaryLabel], run.arch = digest, arch
	if err := run.checkContainerImage(ctx, current); err != nil {
		return "", BacklogImageRun{}, err
	}
	if err := run.checkContainerBinary(ctx, current.ID, digest, int64(len(binary))); err != nil {
		return "", BacklogImageRun{}, err
	}
	image, err := run.startAndProbe(ctx, current.ID, current.Image)
	if err != nil {
		return "", BacklogImageRun{}, err
	}
	return digest, image, nil
}

func validateBacklogDockerScope(runKey, env string) error {
	if env != "dev" && env != "test" {
		return fmt.Errorf("Backlog Docker 环境仅支持 dev/test")
	}
	if !backlogRunKeyPattern.MatchString(runKey) {
		return fmt.Errorf("Backlog Docker runKey 格式非法")
	}
	return nil
}

func (p *Pipeline) readBacklogBinary(digest string) ([]byte, string, error) {
	if !backlogSHA256.MatchString(digest) {
		return nil, "", fmt.Errorf("Backlog Docker binary digest 格式非法")
	}
	if p.Store == nil {
		return nil, "", fmt.Errorf("Backlog Docker 缺少二进制产物仓库")
	}
	binary, err := p.Store.Get(digest)
	if err != nil {
		return nil, "", fmt.Errorf("读取 Backlog Docker 二进制：%w", err)
	}
	arch, err := backlogBinaryArch(binary)
	return binary, arch, err
}

// backlogPreviewVolumeName 按 (ledgerPrefix, unitID, env) 计算稳定的持久化 Docker Named Volume 名称。
// 卷名与 runKey、commit、镜像 tag 完全解耦，确保同单元同环境换版本时始终复用同一数据卷，
// 且严格满足 Docker 卷名规范 [a-z0-9_-]。
func backlogPreviewVolumeName(ledgerPrefix, unitID, env string) string {
	sum := sha256.Sum256([]byte(ledgerPrefix + "\x00" + unitID + "\x00" + env))
	return fmt.Sprintf("%s%x", backlogVolumePrefix, sum[:8])
}

func (p *Pipeline) backlogDockerRunFor(ctx context.Context, runKey, env, binaryDigest string) (backlogDockerRun, error) {
	if _, ok := wf.BacklogDockerScopeFromContext(ctx); !ok && p != nil && p.Log != nil {
		ctx = wf.WithBacklogDockerScope(ctx, p.Log.Prefix(), "")
	}
	return backlogDockerRunFor(ctx, runKey, env, binaryDigest)
}

func backlogDockerRunFor(ctx context.Context, runKey, env, binaryDigest string) (backlogDockerRun, error) {
	var ledgerPrefix, unitID string
	if scope, ok := wf.BacklogDockerScopeFromContext(ctx); ok {
		ledgerPrefix, unitID = scope.LedgerPrefix, scope.UnitID
	} else {
		ledgerPrefix = os.Getenv("LEDGER_PREFIX")
	}
	if strings.ContainsAny(unitID, "\x00\r\n") {
		return backlogDockerRun{}, fmt.Errorf("Backlog Docker unitID 格式非法")
	}
	engine, err := backlogDockerEngineFor()
	if err != nil {
		return backlogDockerRun{}, err
	}
	network, err := engine.previewNetwork(ctx, os.Getenv(backlogDockerNetwork))
	if err != nil {
		engine.client.CloseIdleConnections()
		return backlogDockerRun{}, err
	}
	owner := strings.TrimPrefix(artifacts.DigestOf([]byte(env+"\x00"+runKey)), "sha256:")
	name := "i3-backlog-" + env + "-" + owner
	labels := map[string]string{backlogOwnerLabel: owner, backlogEnvLabel: env}
	if binaryDigest != "" {
		labels[backlogBinaryLabel] = binaryDigest
	}
	effectiveUnit := cmp.Or(unitID, runKey)
	volumeName := backlogPreviewVolumeName(ledgerPrefix, effectiveUnit, env)
	return backlogDockerRun{
		engine:       engine,
		name:         name,
		runKey:       runKey,
		env:          env,
		ledgerPrefix: ledgerPrefix,
		unitID:       unitID,
		volumeName:   volumeName,
		labels:       labels,
		network:      network,
	}, nil
}

func backlogDockerEngineFor() (backlogEngine, error) {
	return backlogDockerEngineForEnv(backlogDockerSocket)
}

func backlogDockerEngineForEnv(socketEnv string) (backlogEngine, error) {
	socket := os.Getenv(socketEnv)
	if !filepath.IsAbs(socket) {
		return backlogEngine{}, fmt.Errorf("Backlog Docker 需要将 %s 配置为可信 Engine 的 Unix socket 绝对路径", socketEnv)
	}
	info, err := os.Stat(socket)
	if err != nil {
		return backlogEngine{}, fmt.Errorf("访问 %s：%w", socketEnv, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return backlogEngine{}, fmt.Errorf("%s 指定的路径不是 Unix socket", socketEnv)
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	return backlogEngine{client: &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		}},
		CheckRedirect: backlogNoRedirect,
	}}, nil
}

func backlogBinaryArch(binary []byte) (string, error) {
	reader := bytes.NewReader(binary)
	file, err := elf.NewFile(reader)
	if err != nil || file.Entry == 0 || (file.Type != elf.ET_EXEC && file.Type != elf.ET_DYN) {
		return "", fmt.Errorf("Backlog Docker 需要已编译的 Linux ELF 可执行文件")
	}
	defer file.Close()
	for _, prog := range file.Progs {
		if prog.Type == elf.PT_INTERP {
			return "", fmt.Errorf("Backlog Docker scratch 镜像需要静态链接的 Go 二进制")
		}
	}
	if libraries, err := file.ImportedLibraries(); err != nil || len(libraries) != 0 {
		return "", fmt.Errorf("Backlog Docker scratch 镜像需要静态链接的 Go 二进制")
	}
	var arch string
	switch file.Machine {
	case elf.EM_X86_64:
		arch = "amd64"
	case elf.EM_AARCH64:
		arch = "arm64"
	default:
		return "", fmt.Errorf("Backlog Docker 不支持二进制架构 %s", file.Machine)
	}
	info, err := buildinfo.Read(reader)
	if err == nil {
		settings := make(map[string]string, len(info.Settings))
		for _, setting := range info.Settings {
			settings[setting.Key] = setting.Value
		}
		if settings["GOOS"] == "linux" && settings["GOARCH"] == arch {
			return arch, nil
		}
	}
	return "", fmt.Errorf("Backlog Docker Go 构建信息须匹配 linux/%s", arch)
}

type backlogEngine struct {
	client *http.Client
}

type backlogDockerHTTPError struct {
	status  int
	message string
}

func (e *backlogDockerHTTPError) Error() string {
	return fmt.Sprintf("Docker Engine HTTP %d %s", e.status, e.message)
}

func backlogDockerStatus(err error, status int) bool {
	var response *backlogDockerHTTPError
	return errors.As(err, &response) && response.status == status
}

func backlogNoRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

func (d backlogEngine) request(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+backlogDockerAPI+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		var detail struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&detail)
		return nil, &backlogDockerHTTPError{status: res.StatusCode, message: detail.Message}
	}
	return res, nil
}

func (d backlogEngine) json(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	var contentType string
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	res, err := d.request(ctx, method, path, contentType, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if output == nil {
		_, err := io.Copy(io.Discard, io.LimitReader(res.Body, backlogEngineLimit))
		return err
	}
	return json.NewDecoder(io.LimitReader(res.Body, backlogEngineLimit)).Decode(output)
}

type backlogPreviewNetwork struct {
	Name     string
	ID       string
	Driver   string
	Scope    string
	Internal bool
}

func (d backlogEngine) previewNetwork(ctx context.Context, name string) (backlogPreviewNetwork, error) {
	if name == "" {
		return backlogPreviewNetwork{Name: "bridge"}, nil
	}
	if !backlogNetworkPattern.MatchString(name) {
		return backlogPreviewNetwork{}, fmt.Errorf("%s 网络名格式非法", backlogDockerNetwork)
	}
	var network backlogPreviewNetwork
	if err := d.json(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil, &network); err != nil {
		return backlogPreviewNetwork{}, fmt.Errorf("检查预览网络 %q：%w", name, err)
	}
	if network.Name != name || network.Driver != "bridge" || network.Scope != "local" ||
		!network.Internal || !backlogDockerID.MatchString(network.ID) {
		return backlogPreviewNetwork{}, fmt.Errorf("预览网络 %q 必须是精确匹配的本地 internal bridge", name)
	}
	return network, nil
}

type backlogDockerRun struct {
	engine       backlogEngine
	name         string
	runKey       string
	env          string
	ledgerPrefix string
	unitID       string
	volumeName   string
	labels       map[string]string
	arch         string
	network      backlogPreviewNetwork
}

// effectiveUnitID 返回容器环境与数据卷归属使用的单元标识；
// 旧调用方未注入 unitID 时回退到 runKey，避免不同旧运行互相复用数据卷。
func (r backlogDockerRun) effectiveUnitID() string {
	return cmp.Or(r.unitID, r.runKey)
}

func (r backlogDockerRun) managedLabels() map[string]string {
	return map[string]string{
		backlogManagedLabel: "true",
		backlogUnitLabel:    r.effectiveUnitID(),
		backlogUnitEnvLabel: r.env,
		backlogLedgerLabel:  r.ledgerPrefix,
	}
}

type backlogContainer struct {
	ID              string
	Name            string
	Image           string
	Config          struct{ Labels map[string]string }
	State           struct{ Running, Paused, Restarting bool }
	HostConfig      struct{ NetworkMode string }
	NetworkSettings struct {
		Ports    map[string][]backlogPortBinding
		Networks map[string]struct {
			NetworkID string
			IPAddress string
		}
	}
}

type backlogPortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string
}

func (r backlogDockerRun) start(ctx context.Context, binary []byte) (out BacklogImageRun, err error) {
	current, err := r.inspectContainer(ctx, r.name)
	switch {
	case err == nil:
		return r.reconcile(ctx, current)
	case !backlogDockerStatus(err, http.StatusNotFound):
		return BacklogImageRun{}, err
	}

	// 每个构建有独有标签和标记，避免重试或并发的失败回收误删先前镜像。
	attempt := strings.ToLower(rand.Text())
	tag := r.name + ":" + attempt
	var createdID string
	var createSubmitted bool
	keep := false
	defer func() {
		// 创建请求被取消时，daemon 可能已经接收。保留镜像及可能已创建的容器，
		// 让活动重试按名称核对；此时无法确认启动或探测失败。
		if keep || (createSubmitted && ctx.Err() != nil) {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		defer cancel()
		if createdID != "" {
			if cleanupErr := r.gracefulRemoveContainer(cleanupCtx, createdID); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("回收本次创建的 Backlog 容器：%w", cleanupErr))
			}
		}
		if cleanupErr := r.removeImage(cleanupCtx, tag, attempt); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		if err != nil {
			out = BacklogImageRun{}
		}
	}()

	imageID, err := r.build(ctx, binary, tag, attempt)
	if err != nil {
		return BacklogImageRun{}, err
	}
	image, err := r.inspectImage(ctx, tag)
	if err != nil {
		return BacklogImageRun{}, err
	}
	if image.ID != imageID || image.Config.Labels[backlogBuildLabel] != attempt || !r.matchesImage(image) {
		return BacklogImageRun{}, fmt.Errorf("Backlog Docker 构建镜像与锁定产物不符")
	}

	if err := r.ensureVolume(ctx); err != nil {
		return BacklogImageRun{}, err
	}
	if err := r.stopAndRemoveOldContainers(ctx, ""); err != nil {
		return BacklogImageRun{}, err
	}

	createSubmitted = true
	id, err := r.createContainer(ctx, imageID)
	if backlogDockerStatus(err, http.StatusConflict) {
		// Docker 名称冲突是原子判定。核对赢家的身份和内容，再决定能否复用。
		createSubmitted = false
		current, err := r.inspectContainer(ctx, r.name)
		if err != nil {
			return BacklogImageRun{}, err
		}
		return r.reconcile(ctx, current)
	}
	if err != nil {
		return BacklogImageRun{}, err
	}
	createdID = id
	out, err = r.startAndProbe(ctx, createdID, imageID)
	keep = err == nil
	return out, err
}

func (r backlogDockerRun) build(ctx context.Context, binary []byte, tag, attempt string) (string, error) {
	return r.buildScratch(ctx, binary, tag, attempt, nil)
}

// When provided, output receives the decoded daemon messages in stream order.
func (r backlogDockerRun) buildScratch(ctx context.Context, binary []byte, tag, attempt string, output *strings.Builder) (string, error) {
	// 不接受调用方的 Dockerfile、目录或参数。构建器只收到锁定二进制和固定指令。
	// 预先创建由非 root 用户 65532:65532 拥有的 /data 目录（不写 VOLUME 指令以保持 Config.Volumes 为空），
	// 使 Docker 首次挂载空持久化 Named Volume 到 /data 时自动复制 65532:65532 目录属主，避免只读根文件系统下写入 EACCES。
	dockerfile := fmt.Sprintf(
		"FROM scratch\nCOPY service /service\nCOPY --chown=%s data %s\nUSER %s\nEXPOSE %s\nENTRYPOINT [\"/service\"]\n",
		backlogServiceUser, backlogDataDir, backlogServiceUser, backlogExposedPort,
	)
	for _, key := range slices.Sorted(maps.Keys(r.labels)) {
		dockerfile += fmt.Sprintf("LABEL %s=%q\n", key, r.labels[key])
	}
	dockerfile += fmt.Sprintf("LABEL %s=%q\n", backlogBuildLabel, attempt)
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	for _, part := range []struct {
		name string
		mode int64
		body []byte
	}{{"Dockerfile", 0o644, []byte(dockerfile)}, {"service", 0o755, binary}} {
		if err := tw.WriteHeader(&tar.Header{Name: part.name, Mode: part.mode, Size: int64(len(part.body)), Typeflag: tar.TypeReg}); err != nil {
			return "", err
		}
		if _, err := tw.Write(part.body); err != nil {
			return "", err
		}
	}
	if err := tw.WriteHeader(&tar.Header{Name: "data/", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	query := url.Values{
		"t": {tag}, "version": {"1"}, "platform": {"linux/" + r.arch},
		"networkmode": {"none"}, "nocache": {"1"}, "forcerm": {"1"},
	}
	res, err := r.engine.request(ctx, http.MethodPost, "/build?"+query.Encode(), "application/x-tar", &archive)
	if err != nil {
		return "", fmt.Errorf("构建 Backlog Docker scratch 镜像：%w", err)
	}
	defer res.Body.Close()
	limited := &io.LimitedReader{R: res.Body, N: backlogEngineLimit}
	decoder := json.NewDecoder(limited)
	var imageID string
	for {
		var event struct {
			Aux         struct{ ID string }
			Stream      string
			Error       string
			ErrorDetail struct{ Message string }
		}
		err := decoder.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("读取 Backlog Docker 构建输出：%w", err)
		}
		if message := cmp.Or(event.ErrorDetail.Message, event.Error); message != "" {
			return "", fmt.Errorf("构建 Backlog Docker scratch 镜像：%s", message)
		}
		if output != nil {
			output.WriteString(event.Stream)
		}
		if event.Aux.ID != "" {
			imageID = event.Aux.ID
		}
	}
	if limited.N == 0 || !backlogSHA256.MatchString(imageID) {
		return "", fmt.Errorf("Backlog Docker 构建没有返回可核对的完整镜像 ID")
	}
	if output != nil {
		if output.Len() != 0 && output.String()[output.Len()-1] != '\n' {
			output.WriteByte('\n')
		}
		output.WriteString(imageID)
		output.WriteByte('\n')
	}
	return imageID, nil
}

type backlogImageInspect struct {
	ID           string
	OS           string
	Architecture string
	Config       struct {
		Labels     map[string]string
		Entrypoint []string
		User       string
		Volumes    map[string]any
	}
	RootFS struct {
		Type   string
		Layers []string
	}
}

func (r backlogDockerRun) inspectImage(ctx context.Context, ref string) (backlogImageInspect, error) {
	var image backlogImageInspect
	err := r.engine.json(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, &image)
	if err != nil {
		return image, fmt.Errorf("检查 Backlog Docker 镜像：%w", err)
	}
	return image, nil
}

func (r backlogDockerRun) matchesImage(image backlogImageInspect) bool {
	// 新版 scratch 镜像含 /service 与 --chown=65532:65532 /data 两层，同时兼容历史单层镜像的恢复核验；
	// 仍要求 image.Config.Volumes 为空，避免与运行时显式挂载的 Named Volume 产生匿名卷冲突。
	if !backlogSHA256.MatchString(image.ID) || image.OS != "linux" || image.Architecture != r.arch ||
		image.RootFS.Type != "layers" || len(image.RootFS.Layers) < 1 || len(image.RootFS.Layers) > 2 ||
		image.Config.User != backlogServiceUser || !slices.Equal(image.Config.Entrypoint, []string{"/service"}) ||
		len(image.Config.Volumes) != 0 || !r.matchesLabels(image.Config.Labels) {
		return false
	}
	for _, layer := range image.RootFS.Layers {
		if !backlogSHA256.MatchString(layer) {
			return false
		}
	}
	return true
}

func (r backlogDockerRun) removeImage(ctx context.Context, tag, attempt string) error {
	image, err := r.inspectImage(ctx, tag)
	if backlogDockerStatus(err, http.StatusNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if image.Config.Labels[backlogBuildLabel] != attempt || !r.matchesLabels(image.Config.Labels) {
		return fmt.Errorf("Backlog Docker 镜像回收前的归属检查失败")
	}
	// 只删除这次构建专用的 tag，保留其他引用和共享父层。
	err = r.engine.json(ctx, http.MethodDelete, "/images/"+url.PathEscape(tag)+"?noprune=1", nil, nil)
	if err != nil && !backlogDockerStatus(err, http.StatusNotFound) {
		return fmt.Errorf("回收本次创建的 Backlog 镜像：%w", err)
	}
	return nil
}

func (r backlogDockerRun) matchesLabels(labels map[string]string) bool {
	for key, want := range r.labels {
		if labels[key] != want {
			return false
		}
	}
	return true
}

// ensureVolume 确保按 (ledgerPrefix, unitID, env) 确定的持久化 Named Volume 存在。
// Docker Engine POST /volumes/create 对同名卷幂等，已有卷直接复用且不会清空既有数据。
func (r backlogDockerRun) ensureVolume(ctx context.Context) error {
	req := map[string]any{
		"Name":   r.volumeName,
		"Labels": r.managedLabels(),
	}
	var resp struct {
		Name string
	}
	if err := r.engine.json(ctx, http.MethodPost, "/volumes/create", req, &resp); err != nil {
		return fmt.Errorf("创建或确认 Backlog 持久化数据卷 %q：%w", r.volumeName, err)
	}
	if resp.Name != "" && resp.Name != r.volumeName {
		return fmt.Errorf("Docker Engine 返回的数据卷名 %q 与预期 %q 不符", resp.Name, r.volumeName)
	}
	return nil
}

type backlogContainerSummary struct {
	ID     string
	Names  []string
	Labels map[string]string
}

// stopAndRemoveOldContainers 查找同 (ledgerPrefix, unitID, env) 的旧版本预览容器，
// 先优雅停机（?t=15）再删除容器，防止多版本并发写同一数据卷，且绝不删除持久化数据卷。
func (r backlogDockerRun) stopAndRemoveOldContainers(ctx context.Context, excludeID string) error {
	if r.unitID == "" {
		return nil
	}
	filtersJSON, err := json.Marshal(map[string][]string{
		"label": {
			backlogManagedLabel + "=true",
			backlogUnitLabel + "=" + r.unitID,
			backlogUnitEnvLabel + "=" + r.env,
		},
	})
	if err != nil {
		return err
	}
	query := url.Values{
		"all":     {"1"},
		"filters": {string(filtersJSON)},
	}
	var containers []backlogContainerSummary
	if err := r.engine.json(ctx, http.MethodGet, "/containers/json?"+query.Encode(), nil, &containers); err != nil {
		return fmt.Errorf("查找同单元旧 Backlog 预览容器：%w", err)
	}
	for _, c := range containers {
		if !backlogDockerID.MatchString(c.ID) {
			continue
		}
		if (excludeID != "" && c.ID == excludeID) || slices.Contains(c.Names, "/"+r.name) {
			continue
		}
		// 客户端二次校验所有归属标签（含账本前缀），隔离不同 LEDGER_PREFIX 实例，防止误停他账本容器。
		if c.Labels[backlogManagedLabel] != "true" ||
			c.Labels[backlogUnitLabel] != r.unitID ||
			c.Labels[backlogUnitEnvLabel] != r.env ||
			c.Labels[backlogLedgerLabel] != r.ledgerPrefix {
			continue
		}
		if err := r.gracefulRemoveContainer(ctx, c.ID); err != nil {
			return fmt.Errorf("优雅替换旧 Backlog 预览容器 %s：%w", c.ID[:12], err)
		}
	}
	return nil
}

// gracefulRemoveContainer 先调用 POST /containers/{id}/stop?t=15 优雅停机再删除容器，
// 仅在普通删除失败时才以 ?force=1 兜底，且绝不传 v=1 也不删除关联的持久化数据卷。
func (r backlogDockerRun) gracefulRemoveContainer(ctx context.Context, id string) error {
	escaped := url.PathEscape(id)
	stopPath := fmt.Sprintf("/containers/%s/stop?t=%d", escaped, backlogStopTimeoutSec)
	stopErr := r.engine.json(ctx, http.MethodPost, stopPath, nil, nil)
	if backlogDockerStatus(stopErr, http.StatusNotFound) {
		return nil
	}
	if stopErr != nil && !backlogDockerStatus(stopErr, http.StatusNotModified) {
		// 优雅停机失败时以 force=1 兜底移除容器（仍不删除卷），避免孤儿容器持续锁住数据卷。
		if forceErr := r.engine.json(ctx, http.MethodDelete, "/containers/"+escaped+"?force=1", nil, nil); forceErr != nil && !backlogDockerStatus(forceErr, http.StatusNotFound) {
			return errors.Join(stopErr, forceErr)
		}
		return nil
	}
	delErr := r.engine.json(ctx, http.MethodDelete, "/containers/"+escaped, nil, nil)
	if delErr == nil || backlogDockerStatus(delErr, http.StatusNotFound) {
		return nil
	}
	if forceErr := r.engine.json(ctx, http.MethodDelete, "/containers/"+escaped+"?force=1", nil, nil); forceErr != nil && !backlogDockerStatus(forceErr, http.StatusNotFound) {
		return errors.Join(delErr, forceErr)
	}
	return nil
}

// DockerUnitContainer 描述属于某个交付单元的受管预览容器摘要（供 delete-plan 展示）。
type DockerUnitContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Env     string `json:"env,omitempty"`
	ImageID string `json:"imageId,omitempty"`
	State   string `json:"state,omitempty"`
}

// DockerPurgeResult 记录单个交付单元 Docker 容器、关联镜像与持久化数据卷的物理清理回执。
type DockerPurgeResult struct {
	Configured        bool     `json:"configured"`
	RemovedContainers []string `json:"removedContainers,omitempty"`
	RemovedImages     []string `json:"removedImages,omitempty"`
	RemovedVolumes    []string `json:"removedVolumes,omitempty"`
}

type dockerContainerDetailSummary struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	State   string            `json:"State"`
	Labels  map[string]string `json:"Labels"`
}

func (p *Pipeline) dockerLedgerPrefix() string {
	if p != nil && p.Log != nil {
		return p.Log.Prefix()
	}
	return os.Getenv("LEDGER_PREFIX")
}

// ListUnitDockerContainers 只读列举属于当前账本前缀与指定 unitID 的受管预览容器。
// 未配置 BACKLOG_RUN_DOCKER_SOCKET 时返回 (nil, nil)。
func (p *Pipeline) ListUnitDockerContainers(ctx context.Context, unitID string) ([]DockerUnitContainer, error) {
	unitID = strings.TrimSpace(unitID)
	if unitID == "" || strings.TrimSpace(os.Getenv(backlogDockerSocket)) == "" {
		return nil, nil
	}
	engine, err := backlogDockerEngineFor()
	if err != nil {
		return nil, err
	}
	defer engine.client.CloseIdleConnections()
	return listUnitDockerContainersWithEngine(ctx, engine, p.dockerLedgerPrefix(), unitID)
}

func listUnitDockerContainersWithEngine(ctx context.Context, engine backlogEngine, ledgerPrefix, unitID string) ([]DockerUnitContainer, error) {
	filtersJSON, err := json.Marshal(map[string][]string{
		"label": {
			backlogManagedLabel + "=true",
			backlogUnitLabel + "=" + unitID,
		},
	})
	if err != nil {
		return nil, err
	}
	query := url.Values{"all": {"1"}, "filters": {string(filtersJSON)}}
	var raw []dockerContainerDetailSummary
	if err := engine.json(ctx, http.MethodGet, "/containers/json?"+query.Encode(), nil, &raw); err != nil {
		return nil, err
	}
	out := make([]DockerUnitContainer, 0, len(raw))
	for _, c := range raw {
		if !backlogDockerID.MatchString(c.ID) {
			continue
		}
		if c.Labels[backlogManagedLabel] != "true" ||
			c.Labels[backlogUnitLabel] != unitID ||
			c.Labels[backlogLedgerLabel] != ledgerPrefix {
			continue
		}
		name := c.ID[:12]
		if len(c.Names) > 0 && c.Names[0] != "" {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, DockerUnitContainer{
			ID:      c.ID,
			Name:    name,
			Env:     c.Labels[backlogUnitEnvLabel],
			ImageID: c.ImageID,
			State:   c.State,
		})
	}
	return out, nil
}

// PurgeUnitDockerResources 彻底停删指定交付单元在当前账本前缀下的全部受管预览容器、
// 单元专属 scratch 镜像，以及全部持久化 Named Volume（i3-preview-data-<hash>）（#IL7NK9）。
func (p *Pipeline) PurgeUnitDockerResources(ctx context.Context, unitID string, extraEnvs []string) (DockerPurgeResult, error) {
	unitID = strings.TrimSpace(unitID)
	var res DockerPurgeResult
	if unitID == "" || strings.TrimSpace(os.Getenv(backlogDockerSocket)) == "" {
		return res, nil
	}
	res.Configured = true
	engine, err := backlogDockerEngineFor()
	if err != nil {
		return res, err
	}
	defer engine.client.CloseIdleConnections()
	return purgeUnitDockerResourcesWithEngine(ctx, engine, p.dockerLedgerPrefix(), unitID, extraEnvs)
}

func purgeUnitDockerResourcesWithEngine(ctx context.Context, engine backlogEngine, ledgerPrefix, unitID string, extraEnvs []string) (DockerPurgeResult, error) {
	res := DockerPurgeResult{Configured: true}
	containers, err := listUnitDockerContainersWithEngine(ctx, engine, ledgerPrefix, unitID)
	if err != nil {
		return res, fmt.Errorf("查询单元 %s 受管 Docker 容器失败：%w", unitID, err)
	}
	helper := backlogDockerRun{engine: engine}
	candidateImages := map[string]bool{}
	envSet := map[string]bool{"dev": true, "test": true, "SIT": true, "UAT": true, "预发": true, "生产": true}
	for _, e := range extraEnvs {
		if e = strings.TrimSpace(e); e != "" {
			envSet[e] = true
		}
	}
	for _, c := range containers {
		if c.Env != "" {
			envSet[c.Env] = true
		}
		if err := helper.gracefulRemoveContainer(ctx, c.ID); err != nil {
			return res, fmt.Errorf("停删单元 %s 预览容器 %s 失败：%w", unitID, c.Name, err)
		}
		res.RemovedContainers = append(res.RemovedContainers, c.Name)
		if c.ImageID != "" {
			candidateImages[c.ImageID] = true
		}
	}

	// 仅清理属于该单元的受管镜像（二次校验镜像标签），绝不删除通用基础镜像。
	for imgID := range candidateImages {
		var meta struct {
			Config struct {
				Labels map[string]string `json:"Labels"`
			} `json:"Config"`
		}
		if err := engine.json(ctx, http.MethodGet, "/images/"+url.PathEscape(imgID)+"/json", nil, &meta); err != nil {
			continue
		}
		labels := meta.Config.Labels
		if labels[backlogManagedLabel] != "true" || labels[backlogUnitLabel] != unitID || labels[backlogLedgerLabel] != ledgerPrefix {
			continue
		}
		if err := engine.json(ctx, http.MethodDelete, "/images/"+url.PathEscape(imgID)+"?noprune=1", nil, nil); err == nil {
			res.RemovedImages = append(res.RemovedImages, imgID)
		}
	}

	// 汇总待删持久化 Named Volume：既按标签检索也按确定性公式补全全环境候选，确保无遗漏。
	volNames := map[string]bool{}
	for env := range envSet {
		volNames[backlogPreviewVolumeName(ledgerPrefix, unitID, env)] = true
	}
	volFilter, _ := json.Marshal(map[string][]string{
		"label": {
			backlogManagedLabel + "=true",
			backlogUnitLabel + "=" + unitID,
		},
	})
	var volList struct {
		Volumes []struct {
			Name   string            `json:"Name"`
			Labels map[string]string `json:"Labels"`
		} `json:"Volumes"`
	}
	if err := engine.json(ctx, http.MethodGet, "/volumes?"+url.Values{"filters": {string(volFilter)}}.Encode(), nil, &volList); err == nil {
		for _, v := range volList.Volumes {
			if v.Name != "" && v.Labels[backlogManagedLabel] == "true" && v.Labels[backlogUnitLabel] == unitID && v.Labels[backlogLedgerLabel] == ledgerPrefix {
				volNames[v.Name] = true
			}
		}
	}
	for vname := range volNames {
		if err := engine.json(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(vname)+"?force=1", nil, nil); err != nil {
			if backlogDockerStatus(err, http.StatusNotFound) {
				continue
			}
			return res, fmt.Errorf("删除单元 %s 持久化数据卷 %s 失败：%w", unitID, vname, err)
		}
		res.RemovedVolumes = append(res.RemovedVolumes, vname)
	}
	slices.Sort(res.RemovedContainers)
	slices.Sort(res.RemovedImages)
	slices.Sort(res.RemovedVolumes)
	return res, nil
}

func (r backlogDockerRun) createContainer(ctx context.Context, imageID string) (string, error) {
	host := map[string]any{
		"NetworkMode":    r.network.Name,
		"IpcMode":        "private",
		"ReadonlyRootfs": true,
		"CapDrop":        []string{"ALL"},
		"SecurityOpt":    []string{"no-new-privileges"},
		"PidsLimit":      128,
		// 仅通过 Type=volume 挂载按 (ledgerPrefix, unitID, env) 固定的持久化数据卷到 /data，
		// 不暴露任意宿主路径，同时维持只读根文件系统与全部内核隔离策略。
		"Mounts": []map[string]any{{
			"Type":     "volume",
			"Source":   r.volumeName,
			"Target":   backlogDataDir,
			"ReadOnly": false,
		}},
	}
	if r.network.ID == "" {
		host["PortBindings"] = map[string][]backlogPortBinding{backlogExposedPort: {{HostIP: "127.0.0.1"}}}
	}
	containerLabels := maps.Clone(r.labels)
	if containerLabels == nil {
		containerLabels = make(map[string]string)
	}
	maps.Copy(containerLabels, r.managedLabels())
	request := map[string]any{
		"Image":        imageID,
		"Labels":       containerLabels,
		"HostConfig":   host,
		"ExposedPorts": map[string]any{backlogExposedPort: struct{}{}},
		// 当前生成器读 ADDR；同时兼容读 PORT 的服务。数据持久化写入 /data 命名卷，
		// 统一注入 I3_SPEC_DATA_DIR / I3_DATA_DIR / I3_UNIT_ID，换版本重启后数据完整保留。
		"Env": []string{
			"PORT=" + backlogServicePort,
			"ADDR=0.0.0.0:" + backlogServicePort,
			"I3_SPEC_DATA_DIR=" + backlogDataDir,
			"I3_DATA_DIR=" + backlogDataDir,
			"I3_UNIT_ID=" + r.effectiveUnitID(),
		},
	}
	if r.network.ID != "" {
		// 用已检查的网络 ID 锁住接入点，避免同名网络在检查后被替换。
		request["NetworkingConfig"] = map[string]any{
			"EndpointsConfig": map[string]map[string]string{r.network.Name: {"NetworkID": r.network.ID}},
		}
	}
	var result struct{ ID string }
	query := url.Values{"name": {r.name}, "platform": {"linux/" + r.arch}}
	if err := r.engine.json(ctx, http.MethodPost, "/containers/create?"+query.Encode(), request, &result); err != nil {
		return "", fmt.Errorf("创建 Backlog Docker 容器：%w", err)
	}
	if !backlogDockerID.MatchString(result.ID) {
		return "", fmt.Errorf("Docker Engine 未返回完整 Backlog 容器 ID")
	}
	return result.ID, nil
}

func (r backlogDockerRun) inspectContainer(ctx context.Context, ref string) (backlogContainer, error) {
	var container backlogContainer
	err := r.engine.json(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/json", nil, &container)
	if err != nil {
		return container, fmt.Errorf("检查 Backlog Docker 容器：%w", err)
	}
	if !backlogDockerID.MatchString(container.ID) || container.Name != "/"+r.name ||
		!backlogSHA256.MatchString(container.Image) || !r.matchesLabels(container.Config.Labels) {
		return container, fmt.Errorf("Backlog Docker 容器名称冲突，运行归属或锁定内容不符")
	}
	return container, nil
}

func (r backlogDockerRun) reconcile(ctx context.Context, current backlogContainer) (BacklogImageRun, error) {
	if err := r.checkContainerImage(ctx, current); err != nil {
		return BacklogImageRun{}, err
	}
	if !current.State.Running {
		if err := r.stopAndRemoveOldContainers(ctx, current.ID); err != nil {
			return BacklogImageRun{}, err
		}
	}
	return r.startAndProbe(ctx, current.ID, current.Image)
}

func (r backlogDockerRun) checkContainerImage(ctx context.Context, current backlogContainer) error {
	image, err := r.inspectImage(ctx, current.Image)
	if err != nil {
		return err
	}
	if image.ID != current.Image || !r.matchesImage(image) || image.Config.Labels[backlogBuildLabel] == "" {
		return fmt.Errorf("现有 Backlog Docker 容器的镜像与锁定内容不符")
	}
	return nil
}

// 旧活动的摘要来自容器证据。按完整 ID 只读固定的 /service，验证实际字节与内容制品一致。
func (r backlogDockerRun) checkContainerBinary(ctx context.Context, id, digest string, size int64) error {
	res, err := r.engine.request(ctx, http.MethodGet, "/containers/"+id+"/archive?path=%2Fservice", "", nil)
	if err != nil {
		return fmt.Errorf("读取原 Backlog 容器二进制：%w", err)
	}
	defer res.Body.Close()
	archive := tar.NewReader(io.LimitReader(res.Body, size+backlogEngineLimit))
	entry, err := archive.Next()
	if err != nil || strings.TrimPrefix(entry.Name, "./") != "service" || entry.Typeflag != tar.TypeReg ||
		entry.Mode&0o111 == 0 || entry.Size != size {
		return fmt.Errorf("原 Backlog 容器缺少完整的服务二进制")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, archive); err != nil {
		return fmt.Errorf("校验原 Backlog 容器二进制：%w", err)
	}
	if _, err := archive.Next(); err != io.EOF || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != digest {
		return fmt.Errorf("原 Backlog 容器二进制与锁定摘要不符")
	}
	return nil
}

func (r backlogDockerRun) startAndProbe(ctx context.Context, containerID, imageID string) (BacklogImageRun, error) {
	inspect := func() (backlogContainer, error) {
		container, err := r.inspectContainer(ctx, containerID)
		if err == nil && (container.ID != containerID || container.Image != imageID || container.HostConfig.NetworkMode != r.network.Name) {
			err = fmt.Errorf("Backlog Docker 容器 ID、镜像 ID 或配置的预览网络不符")
		}
		return container, err
	}
	container, err := inspect()
	if err != nil {
		return BacklogImageRun{}, err
	}
	if !container.State.Running {
		err = r.engine.json(ctx, http.MethodPost, "/containers/"+containerID+"/start", nil, nil)
		if err != nil && !backlogDockerStatus(err, http.StatusNotModified) {
			return BacklogImageRun{}, fmt.Errorf("启动 Backlog Docker 容器：%w", err)
		}
		container, err = inspect()
		if err != nil {
			return BacklogImageRun{}, err
		}
	}
	base, err := r.previewBase(container)
	if err != nil {
		return BacklogImageRun{}, err
	}
	if _, err := probeBacklogPreview(ctx, base); err != nil {
		return BacklogImageRun{}, err
	}
	container, err = inspect()
	if err != nil {
		return BacklogImageRun{}, err
	}
	after, err := r.previewBase(container)
	if err != nil {
		return BacklogImageRun{}, err
	}
	if after != base {
		return BacklogImageRun{}, fmt.Errorf("Backlog Docker 预览地址在探测期间变更")
	}
	return BacklogImageRun{ImageDigest: imageID, ContainerID: containerID, PreviewURL: base}, nil
}

func (r backlogDockerRun) previewBase(container backlogContainer) (string, error) {
	if !container.State.Running || container.State.Paused || container.State.Restarting {
		return "", fmt.Errorf("Backlog Docker 容器没有稳定运行")
	}
	settings := container.NetworkSettings
	endpoint, ok := settings.Networks[r.network.Name]
	if !ok || len(settings.Networks) != 1 {
		return "", fmt.Errorf("Backlog Docker 容器缺少独占的预览网络 %q", r.network.Name)
	}
	if r.network.ID != "" {
		for _, bindings := range settings.Ports {
			if len(bindings) != 0 {
				return "", fmt.Errorf("Backlog Docker 内部预览网络出现了主机端口绑定")
			}
		}
		ip, err := netip.ParseAddr(endpoint.IPAddress)
		if endpoint.NetworkID != r.network.ID || err != nil || !ip.Is4() || !ip.IsPrivate() {
			return "", fmt.Errorf("Backlog Docker 预览网络 %q 的网络 ID 或私有 IPv4 不符", r.network.Name)
		}
		return "http://" + net.JoinHostPort(ip.String(), backlogServicePort), nil
	}
	bindings := settings.Ports[backlogExposedPort]
	if len(settings.Ports) != 1 || len(bindings) != 1 || bindings[0].HostIP != "127.0.0.1" {
		return "", fmt.Errorf("Backlog Docker 预览端口须只绑定到 127.0.0.1")
	}
	port, err := strconv.ParseUint(bindings[0].HostPort, 10, 16)
	if err != nil || port == 0 {
		return "", fmt.Errorf("Backlog Docker 缺少实际分配的回环端口")
	}
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.FormatUint(port, 10)), nil
}

func probeBacklogPreview(ctx context.Context, base string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext},
		Timeout:   2 * time.Second, CheckRedirect: backlogNoRedirect,
	}
	defer client.CloseIdleConnections()
	get := func(path string, readBody bool) (int, string, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return 0, "", nil, err
		}
		res, err := client.Do(req)
		if err != nil {
			return 0, "", nil, err
		}
		defer res.Body.Close()
		if !readBody {
			return res.StatusCode, "", nil, nil
		}
		const limit = 64 << 10
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if len(raw) > limit {
			return res.StatusCode, "", nil, fmt.Errorf("Backlog Docker 预览响应超过 %d 字节", limit)
		}
		mediaType, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
		return res.StatusCode, strings.TrimSpace(mediaType), raw, err
	}
	health := func(path string) error {
		status, _, raw, err := get(path, true)
		if err != nil {
			return err
		}
		var payload struct{ OK bool }
		if status != http.StatusOK || json.Unmarshal(raw, &payload) != nil || !payload.OK {
			return fmt.Errorf("%s 未返回 HTTP 200 和 ok=true（HTTP %d）", path, status)
		}
		return nil
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := health("/healthz")
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("Backlog Docker 健康检查：%w", errors.Join(ctx.Err(), err))
		case <-ticker.C:
		}
	}
	status, _, _, err := get("/", false)
	if err != nil {
		return "", fmt.Errorf("Backlog Docker 根页面预览：%w", err)
	}
	switch status {
	case http.StatusOK:
		return base + "/", nil
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		// Go 生成服务仅提供 POST /records 和 GET /records/{id}。
		// 查询合法格式的样例编号可认出业务 API，且不会写入演示数据。
	default:
		return "", fmt.Errorf("Backlog Docker 根页面预览返回 HTTP %d", status)
	}
	const sampleID = "00000000000000000000000000000000"
	status, mediaType, raw, err := get("/records/"+sampleID, true)
	if err != nil {
		return "", fmt.Errorf("Backlog Docker 记录 API 预览：%w", err)
	}
	switch status {
	case http.StatusOK:
		var record struct{ ID string }
		if json.Unmarshal(raw, &record) != nil || record.ID != sampleID {
			return "", fmt.Errorf("Backlog Docker 记录 API 未返回可核对的记录编号")
		}
	case http.StatusNotFound:
		if mediaType == "application/json" {
			var result struct{ Error string }
			if json.Unmarshal(raw, &result) != nil || result.Error == "" {
				return "", fmt.Errorf("Backlog Docker 记录 API 未返回可核对的 404")
			}
		}
	case http.StatusMethodNotAllowed:
		// 某些模板未注册查询路由，回退到浏览器可打开的健康 JSON。
	default:
		return "", fmt.Errorf("Backlog Docker 记录 API 预览返回 HTTP %d", status)
	}
	const fallback = "/healthz?preview"
	if err := health(fallback); err != nil {
		return "", fmt.Errorf("Backlog Docker 备用预览：%w", err)
	}
	return base + fallback, nil
}
