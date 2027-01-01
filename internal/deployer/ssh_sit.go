package deployer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/mesh"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// SSHSITConfig 描述一台远端 SIT 应用服务器的受限 SSH 接收端配置。
// 控制端只通过专用密钥和 known_hosts 校验连接受限账号，不持有 root 密码。
type SSHSITConfig struct {
	Host           string
	User           string
	KeyFile        string
	KnownHostsFile string
	PublicURL      string
	Command        string
	Timeout        time.Duration
}

// SSHDeployRequest 是发往远端 SIT 接收器的部署请求头（与产物字节分离，不经 shell 拼接）。
type SSHDeployRequest struct {
	MeshMode            string `json:"meshMode,omitempty"`
	DaprAppID           string `json:"daprAppId,omitempty"`
	DaprPlacementHost   string `json:"daprPlacementHost,omitempty"`
	DaprPubsubRedisHost string `json:"daprPubsubRedisHost,omitempty"`
	MeshNetwork         string `json:"meshNetwork,omitempty"`

	Action    string `json:"action"` // deploy
	Unit      string `json:"unit"`
	Name      string `json:"name,omitempty"`
	Commit    string `json:"commit"`
	Digest    string `json:"digest"`              // sha256:<hex>
	Kind      string `json:"kind"`                // go | jar | node
	Env       string `json:"env"`
	DataStore string `json:"dataStore,omitempty"` // mysql | postgres | redis | sqlite | none
	Dapr      *bool  `json:"dapr,omitempty"`

	ExtraEnv map[string]string `json:"extraEnv,omitempty"`
}

// ValidateSSHDeployKind 校验远端 SIT 部署请求的产物类型。
func ValidateSSHDeployKind(kind string) error {
	switch kind {
	case "go", "jar", "node":
		return nil
	default:
		return fmt.Errorf("不支持的远端 SIT 产物类型 %q（仅支持 go / jar / node）", kind)
	}
}

// ValidateSSHDataStore 校验远端 SIT 数据存储类型。
func ValidateSSHDataStore(dataStore string) error {
	switch dataStore {
	case "mysql", "postgres", "redis", "sqlite", "none":
		return nil
	default:
		return fmt.Errorf("不支持的远端 SIT 数据存储类型 %q（仅支持 mysql / postgres / redis / sqlite / none）", dataStore)
	}
}

// Validate 校验部署请求的产物类型与可选数据存储配置，避免非法参数进入远端受限接收器。
func (r SSHDeployRequest) Validate() error {
	for key, value := range r.ExtraEnv {
		if err := mesh.ValidateInjectedEnvKey(key); err != nil {
			return err
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("extraEnv 必须为单行值")
		}
	}
	if err := ValidateSSHDeployKind(r.Kind); err != nil {
		return err
	}
	if r.DataStore != "" {
		if err := ValidateSSHDataStore(r.DataStore); err != nil {
			return err
		}
	}
	return nil
}

// SSHRollbackRequest 是发往远端 SIT 接收器的原镜像回滚请求头。
type SSHRollbackRequest struct {
	Action      string `json:"action"` // rollback
	Unit        string `json:"unit"`
	Commit      string `json:"commit"`
	ImageDigest string `json:"imageDigest"`
	Digest      string `json:"digest,omitempty"`
	Env         string `json:"env"`
}

// SSHStopRequest 在首发批次无上一镜像可回滚时停止远端容器。
type SSHStopRequest struct {
	Action string `json:"action"` // stop
	Unit   string `json:"unit"`
}

// SSHDeployResult 是远端 SIT 接收器在 stdout 最后一行返回的结构化回执。
type SSHDeployResult struct {
	OK          bool   `json:"ok"`
	ImageDigest string `json:"imageDigest,omitempty"`
	URL         string `json:"url,omitempty"`
	Container   string `json:"container,omitempty"`
	Error       string `json:"error,omitempty"`
}

// SSHSITClient 抽象远端 SIT 接收器调用，便于单测注入替身。
type SSHSITClient interface {
	Deploy(ctx context.Context, req SSHDeployRequest, payload []byte) (SSHDeployResult, error)
	Rollback(ctx context.Context, req SSHRollbackRequest) (SSHDeployResult, error)
	Stop(ctx context.Context, unit string) error
}

// RealSSHSITClient 使用 Go 原生 SSH 客户端将锁定产物以二进制流发送到远端受限接收器。
type RealSSHSITClient struct {
	addr       string
	user       string
	command    string
	timeout    time.Duration
	signer     ssh.Signer
	hostKeyCB  ssh.HostKeyCallback
}

// NewSSHSITClient 校验配置并加载私钥与 known_hosts。
func NewSSHSITClient(cfg SSHSITConfig) (*RealSSHSITClient, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("缺少 SIT SSH 主机地址")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "22")
	}
	user := strings.TrimSpace(cfg.User)
	if user == "" {
		user = "i3-sit-app"
	}
	keyBytes, err := os.ReadFile(strings.TrimSpace(cfg.KeyFile))
	if err != nil {
		return nil, fmt.Errorf("读取 SIT SSH 私钥失败：%w", err)
	}
	signer, err := ssh.ParsePrivateKey(keyBytes)
	if err != nil {
		return nil, fmt.Errorf("解析 SIT SSH 私钥失败：%w", err)
	}
	khFile := strings.TrimSpace(cfg.KnownHostsFile)
	if khFile == "" {
		return nil, errors.New("缺少 SIT SSH known_hosts 文件配置（I3_SSH_SIT_KNOWN_HOSTS_FILE）")
	}
	hostKeyCB, err := knownhosts.New(khFile)
	if err != nil {
		return nil, fmt.Errorf("加载 SIT SSH known_hosts 失败：%w", err)
	}
	to := cfg.Timeout
	if to <= 0 {
		to = 150 * time.Second
	}
	cmd := strings.TrimSpace(cfg.Command)
	if cmd == "" {
		cmd = "i3-sit-receive"
	}
	return &RealSSHSITClient{
		addr:      host,
		user:      user,
		command:   cmd,
		timeout:   to,
		signer:    signer,
		hostKeyCB: hostKeyCB,
	}, nil
}

func (c *RealSSHSITClient) Deploy(ctx context.Context, req SSHDeployRequest, payload []byte) (SSHDeployResult, error) {
	req.Action = "deploy"
	if err := req.Validate(); err != nil {
		return SSHDeployResult{}, err
	}
	return c.invoke(ctx, req, payload)
}

func (c *RealSSHSITClient) Rollback(ctx context.Context, req SSHRollbackRequest) (SSHDeployResult, error) {
	req.Action = "rollback"
	return c.invoke(ctx, req, nil)
}

func (c *RealSSHSITClient) Stop(ctx context.Context, unit string) error {
	_, err := c.invoke(ctx, SSHStopRequest{Action: "stop", Unit: unit}, nil)
	return err
}

func (c *RealSSHSITClient) invoke(ctx context.Context, header any, payload []byte) (SSHDeployResult, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	headerLine, err := json.Marshal(header)
	if err != nil {
		return SSHDeployResult{}, fmt.Errorf("编码远端部署请求失败：%w", err)
	}
	headerLine = append(headerLine, '\n')

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	rawConn, err := dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return SSHDeployResult{}, fmt.Errorf("连接 SIT 服务器 %s 失败：%w", c.addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = rawConn.SetDeadline(deadline)
	}
	sshCfg := &ssh.ClientConfig{
		User:              c.user,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(c.signer)},
		HostKeyCallback:   c.hostKeyCB,
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512},
		Timeout:           15 * time.Second,
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(rawConn, c.addr, sshCfg)
	if err != nil {
		_ = rawConn.Close()
		return SSHDeployResult{}, fmt.Errorf("SIT SSH 握手认证失败：%w", err)
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	defer client.Close()

	// 上下文取消时及时关闭连接，避免远端阻塞把请求挂死。
	doneWatch := make(chan struct{})
	defer close(doneWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = client.Close()
		case <-doneWatch:
		}
	}()

	sess, err := client.NewSession()
	if err != nil {
		return SSHDeployResult{}, fmt.Errorf("创建 SIT SSH 会话失败：%w", err)
	}
	defer sess.Close()

	var stdout, stderr cappedBuffer
	stdout.limit = 64 << 10
	stderr.limit = 64 << 10
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	stdin, err := sess.StdinPipe()
	if err != nil {
		return SSHDeployResult{}, fmt.Errorf("打开 SIT SSH 输入流失败：%w", err)
	}
	if err := sess.Start(c.command); err != nil {
		return SSHDeployResult{}, fmt.Errorf("触发 SIT 接收器失败：%w", err)
	}

	writeErrCh := make(chan error, 1)
	go func() {
		_, werr := stdin.Write(headerLine)
		if werr == nil && len(payload) > 0 {
			_, werr = io.Copy(stdin, bytes.NewReader(payload))
		}
		if cerr := stdin.Close(); werr == nil {
			werr = cerr
		}
		writeErrCh <- werr
	}()

	waitErr := sess.Wait()
	writeErr := <-writeErrCh
	if ctx.Err() != nil {
		return SSHDeployResult{}, fmt.Errorf("SIT 远端部署超时或已取消：%w", ctx.Err())
	}

	res, parseErr := parseSSHDeployResult(stdout.String())
	if waitErr != nil {
		detail := strings.TrimSpace(stderr.String())
		if res.Error != "" {
			detail = res.Error
		}
		if detail == "" && writeErr != nil {
			detail = writeErr.Error()
		}
		if detail == "" {
			detail = waitErr.Error()
		}
		return res, fmt.Errorf("SIT 远端接收器执行失败：%s", trimErrDetail(detail, 600))
	}
	if writeErr != nil {
		return res, fmt.Errorf("传输构建产物到 SIT 失败：%w", writeErr)
	}
	if parseErr != nil {
		return SSHDeployResult{}, fmt.Errorf("解析 SIT 接收器回执失败：%w（stderr: %s）", parseErr, trimErrDetail(stderr.String(), 300))
	}
	if !res.OK {
		msg := res.Error
		if msg == "" {
			msg = trimErrDetail(stderr.String(), 400)
		}
		if msg == "" {
			msg = "远端返回 ok=false"
		}
		return res, fmt.Errorf("SIT 部署被接收器拒绝：%s", msg)
	}
	return res, nil
}

func parseSSHDeployResult(out string) (SSHDeployResult, error) {
	var lastLine string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" {
			lastLine = line
		}
	}
	if lastLine == "" {
		return SSHDeployResult{}, errors.New("接收器未返回 JSON 回执")
	}
	var res SSHDeployResult
	if err := json.Unmarshal([]byte(lastLine), &res); err != nil {
		return SSHDeployResult{}, fmt.Errorf("回执不是合法 JSON（%q）：%w", trimErrDetail(lastLine, 120), err)
	}
	return res, nil
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.limit > 0 && b.buf.Len() < b.limit {
		rem := b.limit - b.buf.Len()
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string { return b.buf.String() }

func trimErrDetail(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return "…" + strings.ToValidUTF8(s[len(s)-max:], "…")
}
