package pipeline

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

const (
	backlogTestImage          = "BACKLOG_TEST_GO_IMAGE"
	backlogTestDockerSocket   = "BACKLOG_TEST_DOCKER_SOCKET"
	deliveryNodeTestImage     = "DELIVERY_TEST_NODE_IMAGE"
	backlogTestOwnerLabel     = "io.i3-composer.backlog-test"
	backlogTestRunLabel       = "io.i3-composer.backlog-test-run"
	backlogTestSandboxTimeout = 2 * time.Minute
	// 并发 DinD 执行多个单测容器时 overlayfs 卸载与容器回收可能超过 5s，
	// 将总回收超时窗口放宽至 30s，避免已通过单测因回收 I/O 抖动被误判阻断（#IL2D9G）。
	backlogTestCleanupTimeout = 30 * time.Second
	backlogTestDeleteAttempts = 3
	backlogTestCreateLookups  = 8
	backlogTestCreatePoll     = 100 * time.Millisecond
	backlogTestSandboxFiles   = 1024
	backlogTestSandboxOutput  = 8 << 20
	backlogTestSandboxMemory  = 768 << 20
	// Go 在 TMPDIR 下运行测试二进制，显式覆盖 Docker tmpfs 默认的 noexec。
	backlogTestSandboxTmpfs = "rw,nosuid,nodev,exec,size=536870912,mode=0700,uid=65532,gid=65532"
	backlogTestSandboxSetup = `mkdir -p /work/source /work/home /work/tmp /work/cache /work/modcache &&
tar -xf - -C /work/source &&
cd /work/source || exit 125
`
	// 若镜像未声明 I3_GO_MODCACHE 但内置了默认只读驱动缓存目录，在无外网沙箱内自动切换 GOMODCACHE；
	// 镜像无该目录时保持 /work/modcache，纯标准库模块 100% 向后兼容（#IL2143）。
	backlogGoSandboxModCacheSetup = `if [ "${GOMODCACHE:-}" = "/work/modcache" ] && [ -d /app/toolchains/gomod ]; then export GOMODCACHE=/app/toolchains/gomod; fi
`
	backlogTestSandboxCommand = "exec /usr/local/go/bin/go test -json -count=1 -mod=readonly -p=2 -timeout=90s ./..."
)

// DELETE 瞬态失败后的短退避序列（最多 3 次尝试对应 2 次退避）；保留包内变量便于单测验证。
var backlogTestDeleteRetryBackoffs = []time.Duration{
	200 * time.Millisecond,
	600 * time.Millisecond,
}

// 只有受控语句可以进入业务报告。Docker 响应及传输错误仅用于分类。
type backlogSandboxFailure string

func (e backlogSandboxFailure) Error() string { return string(e) }

const (
	errBacklogSandboxCreateUnknown backlogSandboxFailure = "无法确认自动测试沙箱创建结果，请核对 Docker Engine 后重试"
	errBacklogSandboxCleanup       backlogSandboxFailure = "无法确认自动测试沙箱已回收，请联系运维核对本次测试容器"
	errBacklogSandboxOutputLimit   backlogSandboxFailure = "自动测试输出超过沙箱上限，请减少测试输出后重试"
)

func backlogSandboxReportError(err error) string {
	var failure backlogSandboxFailure
	if !errors.As(err, &failure) {
		return "无法完成自动测试，请核对沙箱配置"
	}
	if failure != errBacklogSandboxCleanup && errors.Is(err, errBacklogSandboxCleanup) {
		return failure.Error() + "。" + errBacklogSandboxCleanup.Error()
	}
	return failure.Error()
}

type backlogTestSandboxImage struct {
	ID     string
	OS     string
	Config struct {
		Env     []string
		Volumes map[string]any
	}
}

type dockerTestSandboxConfig struct {
	imageEnv  string
	socketEnv string
	setup     string
	command   string
	env       []string
	// evidenceCommand 是不含沙箱准备脚本的那段命令行，用来回传「跑了哪些命令」。
	// runDockerTestSandbox 在拼接 mkdir 等准备脚本前把它固定下来：
	// 准备脚本属于执行环境细节，写进证据只会让页面显示一串无关的 shell 片段，
	// 而真正要核对的「跑了什么」是紧随其后的那条命令。
	evidenceCommand string
}

var backlogGoSandboxEnv = []string{
	"GOCACHE=/work/cache", "GOMODCACHE=/work/modcache", "GOENV=off", "GOWORK=off",
	"GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "GOVCS=*:off", "CGO_ENABLED=0", "GOMAXPROCS=2",
}

func runBacklogTestSandbox(ctx context.Context, runID string, files map[string]string, output io.Writer) (backlogTestExecution, error) {
	if _, ok := files["go.mod"]; !ok {
		return backlogTestExecution{}, backlogSandboxFailure("Go 源码缺少 go.mod，请重新生成工作区")
	}
	config := dockerTestSandboxConfig{
		imageEnv: backlogTestImage,
		setup:    backlogGoSandboxModCacheSetup,
		command:  backlogTestSandboxCommand,
		env:      backlogGoSandboxEnv,
	}
	// stdout 与 stderr 各自按完整行缓冲后再写入共享 output，防止两流半行交错拼坏 go test -json 事件（#IL281E）。
	stdout := newLineBufferedWriter(output)
	stderr := newLineBufferedWriter(output)
	execRes, err := runDockerTestSandbox(ctx, runID, files, config, stdout, stderr)
	flushErr := flushSeparatedLineWriters(output, stdout, stderr)
	if err == nil {
		err = flushErr
	}
	return execRes, err
}

// lineBufferedWriter 将单路流按完整换行符切分后写入下游，避免并发/多路复用场景下半行交错破坏 JSONL。
type lineBufferedWriter struct {
	dst     io.Writer
	pending []byte
}

func newLineBufferedWriter(dst io.Writer) *lineBufferedWriter {
	return &lineBufferedWriter{dst: dst}
}

func (w *lineBufferedWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		nl := bytes.IndexByte(p, '\n')
		if nl < 0 {
			w.pending = append(w.pending, p...)
			// 单行异常超大时提前透传，避免超过下游单行限额前无限堆积缓冲。
			if len(w.pending) > maxBacklogTestLog {
				if _, err := w.dst.Write(w.pending); err != nil {
					return total - len(p), err
				}
				w.pending = w.pending[:0]
			}
			break
		}
		line := p[:nl+1]
		if len(w.pending) > 0 {
			w.pending = append(w.pending, line...)
			if _, err := w.dst.Write(w.pending); err != nil {
				return total - len(p), err
			}
			w.pending = w.pending[:0]
		} else {
			if _, err := w.dst.Write(line); err != nil {
				return total - len(p), err
			}
		}
		p = p[nl+1:]
	}
	return total, nil
}

func (w *lineBufferedWriter) hasPending() bool { return len(w.pending) > 0 }

func (w *lineBufferedWriter) Flush() error {
	if len(w.pending) == 0 {
		return nil
	}
	_, err := w.dst.Write(w.pending)
	w.pending = w.pending[:0]
	return err
}

func flushSeparatedLineWriters(dst io.Writer, first, second *lineBufferedWriter) error {
	bothPending := first.hasPending() && second.hasPending()
	err1 := first.Flush()
	var sepErr error
	if bothPending && err1 == nil {
		_, sepErr = dst.Write([]byte{'\n'})
	}
	err2 := second.Flush()
	return errors.Join(err1, sepErr, err2)
}

// runDeliveryNodeTestSandbox 接收平台固定命令及 ValidateNode 后选定的环境值。
// 工作目录固定为 /work/source，源码不得提供命令或环境。
func runDeliveryNodeTestSandbox(ctx context.Context, runID string, files map[string]string, command string, env []string, stdout, stderr io.Writer) (backlogTestExecution, error) {
	config := dockerTestSandboxConfig{imageEnv: deliveryNodeTestImage, command: command, env: env}
	return runDockerTestSandbox(ctx, runID, files, config, stdout, stderr)
}

func backlogTestSocketEnv() string {
	// 已接入共用引擎的实例可继续工作。显式指定测试 socket 后，错误也留在测试引擎。
	if os.Getenv(backlogTestDockerSocket) != "" {
		return backlogTestDockerSocket
	}
	return backlogDockerSocket
}

type sandboxTransfer func(context.Context, string, backlogTestAttachConn, io.Reader) error

func runDockerTestSandbox(ctx context.Context, runID string, files map[string]string, config dockerTestSandboxConfig, stdout, stderr io.Writer) (backlogTestExecution, error) {
	// 证据里只留真正的测试命令，准备脚本在拼接前记下原样。
	config.evidenceCommand = config.command
	config.command = backlogTestSandboxSetup + config.setup + config.command
	config.socketEnv = backlogTestSocketEnv()
	return runDockerSandbox(ctx, runID, config, func() (sandboxTransfer, error) {
		archive, err := backlogTestArchive(files)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, _ string, stream backlogTestAttachConn, reader io.Reader) error {
			return streamBacklogTestSandbox(ctx, stream, reader, archive, stdout, stderr)
		}, nil
	})
}

func runDockerSandbox(ctx context.Context, runID string, config dockerTestSandboxConfig, prepareTransfer func() (sandboxTransfer, error)) (_ backlogTestExecution, retErr error) {
	var result backlogTestExecution
	imageRef := strings.TrimSpace(os.Getenv(config.imageEnv))
	if imageRef == "" {
		return result, backlogSandboxFailure("未配置 " + config.imageEnv + "，请指定预装的本地测试工具链镜像")
	}
	socketEnv := config.socketEnv
	if os.Getenv(socketEnv) == "" {
		if socketEnv == backlogDockerSocket {
			return result, backlogSandboxFailure("未配置 " + backlogTestDockerSocket + " 或 " + backlogDockerSocket + "，请指定可信 Docker Engine 的 Unix socket")
		}
		return result, backlogSandboxFailure("未配置 " + socketEnv + "，请指定可信 Docker Engine 的 Unix socket")
	}
	engine, err := backlogDockerEngineForEnv(socketEnv)
	if err != nil {
		return result, backlogSandboxFailure("无法使用 " + socketEnv + "，请核对 Unix socket 配置和访问权限")
	}
	defer engine.client.CloseIdleConnections()
	transfer, err := prepareTransfer()
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, backlogTestSandboxTimeout)
	defer cancel()
	var image backlogTestSandboxImage
	if err := engine.json(ctx, http.MethodGet, "/images/"+url.PathEscape(imageRef)+"/json", nil, &image); err != nil {
		if backlogDockerStatus(err, http.StatusNotFound) {
			return result, backlogSandboxFailure("未找到 " + config.imageEnv + " 的本地镜像，请预装该镜像后重试")
		}
		return result, backlogSandboxFailure("无法核对本地测试工具链镜像，请检查 Docker Engine 与 " + config.imageEnv)
	}
	if !backlogSHA256.MatchString(image.ID) || image.OS != "linux" || len(image.Config.Volumes) != 0 ||
		(backlogSHA256.MatchString(imageRef) && image.ID != imageRef) {
		return result, backlogSandboxFailure(config.imageEnv + " 必须是可按 ID 锁定且不声明卷的本地 Linux 镜像")
	}
	attempt := strings.ToLower(rand.Text())
	name := "i3-backlog-test-" + attempt
	labels := map[string]string{
		backlogTestOwnerLabel: attempt,
		backlogTestRunLabel:   strings.TrimPrefix(artifacts.DigestOf([]byte(runID)), "sha256:"),
	}
	var created struct {
		ID       string
		Warnings []string
	}
	var cleanupID string
	unknownCreate := false
	defer func() {
		if cleanupID == "" && !unknownCreate {
			return
		}
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), backlogTestCleanupTimeout)
		defer stop()
		retErr = errors.Join(retErr, removeBacklogTestSandbox(cleanupCtx, engine, name, cleanupID, image.ID, labels))
	}()
	createPath := "/containers/create?" + url.Values{"name": {name}}.Encode()
	if err := engine.json(ctx, http.MethodPost, createPath, backlogTestContainerConfig(image, labels, config), &created); err != nil {
		if backlogSandboxCreateRejected(err) {
			return result, backlogSandboxFailure("Docker 拒绝创建自动测试沙箱，请核对镜像与资源限制配置")
		}
		unknownCreate = true
		return result, errBacklogSandboxCreateUnknown
	}
	if !backlogDockerID.MatchString(created.ID) {
		unknownCreate = true
		return result, errBacklogSandboxCreateUnknown
	}
	cleanupID = created.ID
	if len(created.Warnings) != 0 {
		return result, backlogSandboxFailure("Docker 无法保证自动测试沙箱限制，请核对资源限制支持")
	}
	container := "/containers/" + created.ID
	stream, reader, closeStream, err := attachBacklogTestSandbox(ctx, engine, container)
	if err != nil {
		return result, err
	}
	defer closeStream()
	if err := engine.json(ctx, http.MethodPost, container+"/start", nil, nil); err != nil {
		return result, backlogSandboxFailure("无法启动自动测试沙箱，请核对 Docker Engine 和工具链镜像后重试")
	}
	result.startedAt, result.sandbox = time.Now().UTC(), created.ID
	if err := transfer(ctx, created.ID, stream, reader); err != nil {
		return result, err
	}
	var waited struct {
		StatusCode *int
		Error      *struct{ Message string }
	}
	if err := engine.json(ctx, http.MethodPost, container+"/wait?condition=not-running", nil, &waited); err != nil {
		return result, backlogSandboxFailure("无法读取自动测试沙箱退出状态，请核对 Docker Engine 后重试")
	}
	if waited.StatusCode == nil || *waited.StatusCode < 0 || waited.Error != nil {
		return result, backlogSandboxFailure("Docker 未返回有效的自动测试沙箱退出状态，请核对 Docker Engine 后重试")
	}
	result.exitCode = *waited.StatusCode
	// 只有 Go 的常规退出码足以佐证执行。准备失败、无法 exec 和容器被杀不能证明 Go 已启动。
	if result.exitCode <= 2 {
		result.command = config.evidenceCommand
	}
	return result, nil
}

func backlogSandboxCreateRejected(err error) bool {
	var response *backlogDockerHTTPError
	if !errors.As(err, &response) {
		return false
	}
	switch response.status {
	case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		// 传输层的超时或代理错误没有证明 daemon 是否处理了请求。
		return false
	default:
		return true
	}
}

func backlogTestArchive(files map[string]string) ([]byte, error) {
	if len(files) > backlogTestSandboxFiles {
		return nil, backlogSandboxFailure("自动测试沙箱工作区文件过多，请缩小执行范围")
	}
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	remaining := maxBacklogWorkspace
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if len(name) > 512 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00\r\n\t") ||
			strings.Contains("/"+strings.ToLower(name)+"/", "/.git/") {
			return nil, backlogSandboxFailure("自动测试沙箱工作区包含非法路径，请重新生成工作区")
		}
		content := files[name]
		remaining -= len(content)
		if remaining < 0 {
			return nil, backlogSandboxFailure("自动测试沙箱工作区超过 4 MiB，请缩小执行范围")
		}
		header := tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(content))}
		if err := writer.WriteHeader(&header); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(writer, content); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return archive.Bytes(), nil
}

func backlogTestContainerConfig(image backlogTestSandboxImage, labels map[string]string, config dockerTestSandboxConfig) map[string]any {
	env := append(slices.Clone(config.env),
		"PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin", "HOME=/work/home", "TMPDIR=/work/tmp")
	// 仅从已核验的沙箱镜像自身环境变量读取预热 Go 模块缓存路径，绝不透传宿主路径（#IL2143）。
	if config.imageEnv == backlogTestImage {
		if modCache := sandboxImageGoModCache(image.Config.Env); modCache != "" {
			env = replaceSandboxEnvKey(env, "GOMODCACHE", modCache)
		}
	}
	// Docker 使用不含等号的环境项删除同名镜像默认值，避免把镜像配置带进测试。
	for _, entry := range image.Config.Env {
		key, _, _ := strings.Cut(entry, "=")
		if key != "" && !slices.ContainsFunc(env, func(item string) bool {
			return item == key || strings.HasPrefix(item, key+"=")
		}) {
			env = append(env, key)
		}
	}
	return map[string]any{
		"Image": image.ID, "Labels": labels, "User": backlogServiceUser, "WorkingDir": "/", "Hostname": "backlog-test",
		"Entrypoint": []string{"/bin/sh", "-euc"}, "Cmd": []string{config.command}, "Env": env,
		"OpenStdin": true, "StdinOnce": true, "AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
		"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		"HostConfig": map[string]any{
			"NetworkMode": "none", "IpcMode": "private", "ReadonlyRootfs": true,
			"CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"},
			"PidsLimit": 128, "Memory": backlogTestSandboxMemory, "MemorySwap": backlogTestSandboxMemory,
			"NanoCpus": 2_000_000_000, "ShmSize": 16 << 20,
			"Tmpfs":     map[string]string{"/work": backlogTestSandboxTmpfs},
			"LogConfig": map[string]string{"Type": "none"},
		},
	}
}

// sandboxImageGoModCache 解析沙箱镜像声明的 I3_GO_MODCACHE 绝对路径。
// 非规范路径（相对路径、含空白/控制字符或根路径）一律拒绝，回落到默认隔离目录。
func sandboxImageGoModCache(imageEnv []string) string {
	for _, entry := range imageEnv {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || key != "I3_GO_MODCACHE" {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" || val == "/" || !path.IsAbs(val) || path.Clean(val) != val || strings.ContainsAny(val, " \t\r\n\x00") {
			return ""
		}
		return val
	}
	return ""
}

func replaceSandboxEnvKey(env []string, key, value string) []string {
	prefix := key + "="
	for i, item := range env {
		if strings.HasPrefix(item, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

func streamBacklogTestSandbox(ctx context.Context, stream backlogTestAttachConn, reader io.Reader, archive []byte, stdout, stderr io.Writer) error {
	wrote := make(chan error, 1)
	go func() {
		_, err := io.Copy(stream, bytes.NewReader(archive))
		wrote <- errors.Join(err, stream.CloseWrite())
	}()
	readErr := readBacklogSandboxOutput(stdout, stderr, reader)
	// 流异常时关闭连接，确保写入方也离开阻塞，然后才能清理容器。
	if readErr != nil {
		_ = stream.Close()
	}
	if err := errors.Join(readErr, <-wrote); err != nil {
		if errors.Is(err, errBacklogSandboxOutputLimit) {
			return errBacklogSandboxOutputLimit
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return backlogSandboxFailure("自动测试沙箱执行超时，请缩小执行范围后重试")
		}
		return backlogSandboxFailure("自动测试沙箱输入或日志传输中断，请核对 Docker Engine 后重试")
	}
	return nil
}

type backlogTestAttachConn interface {
	net.Conn
	CloseWrite() error
}

func attachBacklogTestSandbox(ctx context.Context, engine backlogEngine, container string) (backlogTestAttachConn, *bufio.Reader, func(), error) {
	transport, ok := engine.client.Transport.(*http.Transport)
	if !ok || transport.DialContext == nil {
		return nil, nil, nil, backlogSandboxFailure("无法附加自动测试沙箱，请核对测试 Docker Engine 的 Unix socket")
	}
	conn, err := transport.DialContext(ctx, "tcp", "docker:80")
	if err != nil {
		return nil, nil, nil, backlogSandboxFailure("无法连接自动测试沙箱输入输出流，请核对 Docker Engine 后重试")
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeStream := func() {
		stop()
		_ = conn.Close()
	}
	stream, ok := conn.(backlogTestAttachConn)
	if !ok {
		closeStream()
		return nil, nil, nil, backlogSandboxFailure("自动测试沙箱输入流不兼容，请核对 Docker Engine 的 Unix socket")
	}
	path := backlogDockerAPI + container + "/attach?stream=1&stdin=1&stdout=1&stderr=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+path, nil)
	if err == nil {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "tcp")
		err = req.Write(stream)
	}
	reader := bufio.NewReader(stream)
	if err == nil {
		var response *http.Response
		response, err = http.ReadResponse(reader, req)
		if err == nil && response.StatusCode != http.StatusSwitchingProtocols {
			err = errors.New("Docker 未接受流握手")
		}
	}
	if err != nil {
		closeStream()
		return nil, nil, nil, backlogSandboxFailure("无法附加自动测试沙箱，请核对 Docker Engine 后重试")
	}
	return stream, reader, closeStream, nil
}

func readBacklogSandboxOutput(stdout, stderr io.Writer, reader io.Reader) error {
	// Docker 的非 TTY 流以 8 字节头标识 stdout/stderr，避免将帧头写成用户日志。
	var header [8]byte
	var remaining int64 = backlogTestSandboxOutput
	for {
		_, err := io.ReadFull(reader, header[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if (header[0] != 1 && header[0] != 2) || header[1] != 0 || header[2] != 0 || header[3] != 0 {
			return errors.New("自动测试沙箱返回非法 Docker 日志帧")
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		remaining -= int64(len(header)) + size
		if remaining < 0 {
			return errBacklogSandboxOutputLimit
		}
		output := stdout
		if header[0] == 2 {
			output = stderr
		}
		if _, err := io.CopyN(output, reader, size); err != nil {
			return err
		}
	}
}

func removeBacklogTestSandbox(ctx context.Context, engine backlogEngine, name, id, imageID string, labels map[string]string) error {
	key := name // 创建回执丢失时只查本次随机名称，仍需核对精确归属。
	if id != "" {
		if !backlogDockerID.MatchString(id) {
			return errBacklogSandboxCleanup
		}
		key = id
	}
	var inspected struct {
		ID     string
		Image  string
		Config struct{ Labels map[string]string }
	}
	for attempt := 1; ; attempt++ {
		err := engine.json(ctx, http.MethodGet, "/containers/"+key+"/json", nil, &inspected)
		if err == nil {
			break
		}
		if !backlogDockerStatus(err, http.StatusNotFound) {
			return errBacklogSandboxCleanup
		}
		if id != "" {
			return nil
		}
		// 回执不明时首个 404 只说明尚未可见。仅回收，永不启动找到的容器。
		if attempt == backlogTestCreateLookups {
			return errBacklogSandboxCleanup
		}
		select {
		case <-ctx.Done():
			return errBacklogSandboxCleanup
		case <-time.After(backlogTestCreatePoll):
		}
	}
	if !backlogDockerID.MatchString(inspected.ID) || (key == id && inspected.ID != id) || inspected.Image != imageID ||
		inspected.Config.Labels[backlogTestOwnerLabel] != labels[backlogTestOwnerLabel] ||
		inspected.Config.Labels[backlogTestRunLabel] != labels[backlogTestRunLabel] {
		return errBacklogSandboxCleanup
	}
	deletePath := "/containers/" + inspected.ID + "?force=1"
	for attempt := 1; attempt <= backlogTestDeleteAttempts; attempt++ {
		err := engine.json(ctx, http.MethodDelete, deletePath, nil, nil)
		if err == nil || backlogDockerStatus(err, http.StatusNotFound) {
			return nil
		}
		if attempt == backlogTestDeleteAttempts || !backlogSandboxDeleteRetryable(ctx, err) {
			return errBacklogSandboxCleanup
		}
		backoff := backlogSandboxDeleteBackoff(attempt)
		if backoff <= 0 {
			if ctx.Err() != nil {
				return errBacklogSandboxCleanup
			}
			continue
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errBacklogSandboxCleanup
		case <-timer.C:
		}
	}
	return errBacklogSandboxCleanup
}

// backlogSandboxDeleteRetryable 判断容器 DELETE 失败是否属于可重试的瞬态故障。
// 仅在清理上下文尚未取消且错误为 408/409（如 removal-in-progress）/5xx 或底层网络与超时瞬断时重试；
// 400/401/403 等明确拒绝直接 fail-closed，避免无效重试掩盖权限或请求错误。
func backlogSandboxDeleteRetryable(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var response *backlogDockerHTTPError
	if errors.As(err, &response) {
		switch response.status {
		case http.StatusRequestTimeout, http.StatusConflict:
			return true
		default:
			return response.status >= http.StatusInternalServerError && response.status <= 599
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return !errors.Is(err, context.Canceled)
}

func backlogSandboxDeleteBackoff(attempt int) time.Duration {
	if len(backlogTestDeleteRetryBackoffs) == 0 {
		return 0
	}
	idx := attempt - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(backlogTestDeleteRetryBackoffs) {
		idx = len(backlogTestDeleteRetryBackoffs) - 1
	}
	return backlogTestDeleteRetryBackoffs[idx]
}
