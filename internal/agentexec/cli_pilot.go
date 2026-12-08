package agentexec

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	CodexPilotVersion = "0.173.0"
	codexPilotSHA256  = "c1b28ffe0db1902e6b4e0c8c7df8c028cd0f4509e248ed13e0008bd3923df6f2"
	cliProtocol       = "codex-app-server/v2/iss04-v1"
	cliInstruction    = "You are the i3 Composer SuperAgent in a synthetic local pilot. Follow the conversation and respond with text. Do not use external services or execute commands."
	cliTextLimit      = 16 << 10
	cliLineLimit      = 4 << 20
	cliRPCTimeout     = 15 * time.Second
)

var (
	ErrCLINotEligible = errors.New("CLI 试点未授权此单元")
	ErrCLIUnknown     = errors.New("CLI 投递或轮次状态未知")
	ErrCLIConflict    = errors.New("CLI 标识或轮次冲突")
	ErrCLIUnavailable = errors.New("CLI 试点执行环境不可用")
)

var cliID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var cliModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// CLIPilotConfig 只接受受信装配配置。调用方在进入适配器前须校验项目权限和合成数据范围。
type CLIPilotConfig struct {
	Enabled       bool
	UnitID        string
	BinaryPath    string
	Workspace     string
	StateRoot     string
	ResponsesURL  string
	Model         string
	ModelRevision string
}

type CLIPilot struct {
	cfg      CLIPilotConfig
	version  string
	endpoint *url.URL
}

type CLIIdentity struct {
	SessionID  string
	ThreadID   string
	Version    string
	Generation string
}

type CLIStart struct {
	TurnID string
}

type CLITurn struct {
	ThreadID string
	TurnID   string
	Status   string
	Reply    string
}

type CLISteerState string

const (
	CLISteerUnknown  CLISteerState = "unknown"
	CLISteerAccepted CLISteerState = "accepted"
	CLISteerConsumed CLISteerState = "consumed"
)

type CLISteerReceipt struct {
	MessageID       string        `json:"messageId"`
	ThreadID        string        `json:"threadId"`
	TurnID          string        `json:"turnId"`
	Generation      string        `json:"generation"`
	InputSHA256     string        `json:"inputSha256"`
	State           CLISteerState `json:"state"`
	UserItemID      string        `json:"userItemId,omitempty"`
	ModelResponseID string        `json:"modelResponseId,omitempty"`
}

type cliBinding struct {
	UnitID    string
	SessionID string
	ThreadID  string
	Version   string
}

type cliDelivery struct {
	CLISteerReceipt
	ProofToken string `json:"proofToken"`
}

type cliTurnState struct {
	result         CLITurn
	proof          *cliDelivery
	requestStarted bool
}

type CLISession struct {
	pilot       *CLIPilot
	identity    CLIIdentity
	dir         string
	lock        *os.File
	proc        *cliProcess
	relay       *http.Server
	relayClient *http.Client
	relayToken  string

	mu         sync.Mutex
	changed    chan struct{}
	active     *cliTurnState
	turns      map[string]CLITurn
	deliveries map[string]cliDelivery
	closed     bool
	lost       bool
	closeOnce  sync.Once
}

func NewCLIPilot(cfg CLIPilotConfig) (*CLIPilot, error) {
	if !cfg.Enabled {
		return &CLIPilot{}, nil
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || os.Geteuid() <= 0 {
		return nil, ErrCLIUnavailable
	}
	if !cliID.MatchString(cfg.UnitID) || !cliModelID.MatchString(cfg.Model) || !cliModelID.MatchString(cfg.ModelRevision) {
		return nil, errors.New("CLI 试点需要固定的单元、模型和模型修订")
	}
	endpoint, err := url.Parse(cfg.ResponsesURL)
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" ||
		endpoint.User != nil || endpoint.Path != "/v1/responses" || endpoint.RawPath != "" ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.Opaque != "" {
		return nil, errors.New("CLI 试点需要固定的 IPv4 回环 Responses 地址")
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("CLI 试点需要显式指定本机推理端口")
	}
	cfg.ResponsesURL = endpoint.String()
	if cfg.BinaryPath, err = cliCanonicalPath(cfg.BinaryPath); err != nil {
		return nil, fmt.Errorf("CLI 二进制路径: %w", err)
	}
	if cfg.Workspace, err = cliCanonicalPath(cfg.Workspace); err != nil {
		return nil, fmt.Errorf("CLI 项目目录: %w", err)
	}
	if cfg.StateRoot, err = cliCanonicalPath(cfg.StateRoot); err != nil {
		return nil, fmt.Errorf("CLI 私有状态根目录: %w", err)
	}
	project, err := os.Stat(cfg.Workspace)
	if err != nil || !project.IsDir() || cfg.Workspace == "/" {
		return nil, errors.New("CLI 项目目录不可用")
	}
	if err := cliPrivateDir(cfg.StateRoot); err != nil {
		return nil, err
	}
	if cliPathWithin(cfg.StateRoot, cfg.Workspace) || cliPathWithin(cfg.Workspace, cfg.StateRoot) ||
		cliPathWithin(cfg.BinaryPath, cfg.Workspace) || cliPathWithin(cfg.BinaryPath, cfg.StateRoot) {
		return nil, errors.New("CLI 项目、状态与运行二进制必须隔离")
	}
	if err := cliCheckBinary(cfg.BinaryPath); err != nil {
		return nil, err
	}
	revision, _ := json.Marshal([]string{
		cliProtocol, CodexPilotVersion, codexPilotSHA256, cliInstruction, cfg.UnitID,
		cfg.BinaryPath, cfg.Workspace, cfg.ResponsesURL, cfg.Model, cfg.ModelRevision,
	})
	return &CLIPilot{cfg: cfg, version: cliHash(revision), endpoint: endpoint}, nil
}

func (p *CLIPilot) Eligible(unitID string) bool {
	return p != nil && p.cfg.Enabled && p.cfg.UnitID == unitID
}

func (p *CLIPilot) Version() string { return p.version }

func (p *CLIPilot) Open(ctx context.Context, unitID, sessionID string) (*CLISession, error) {
	return p.open(ctx, unitID, sessionID, "")
}

// Resume 使用调用方已持久保存的上代绑定。进程代次在每次成功打开后重新分配。
func (p *CLIPilot) Resume(ctx context.Context, unitID string, previous CLIIdentity) (*CLISession, error) {
	if !p.Eligible(unitID) {
		return nil, ErrCLINotEligible
	}
	if !cliID.MatchString(previous.ThreadID) || previous.Version != p.version {
		return nil, ErrCLIConflict
	}
	return p.open(ctx, unitID, previous.SessionID, previous.ThreadID)
}

func (p *CLIPilot) open(ctx context.Context, unitID, sessionID, expectedThread string) (*CLISession, error) {
	if !p.Eligible(unitID) {
		return nil, ErrCLINotEligible
	}
	if !cliID.MatchString(sessionID) {
		return nil, ErrCLIConflict
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cliPrivateDir(p.cfg.StateRoot); err != nil {
		return nil, err
	}
	dir := filepath.Join(p.cfg.StateRoot, sessionID)
	if expectedThread == "" {
		if err := os.Mkdir(dir, 0700); err != nil {
			return nil, fmt.Errorf("CLI 会话目录需为新建目录: %w", err)
		}
	}
	if err := cliPrivateDir(dir); err != nil {
		return nil, err
	}
	lock, err := cliLock(dir)
	if err != nil {
		return nil, err
	}
	s := &CLISession{
		pilot: p, dir: dir, lock: lock, changed: make(chan struct{}),
		turns: make(map[string]CLITurn), deliveries: make(map[string]cliDelivery),
		identity: CLIIdentity{SessionID: sessionID, ThreadID: expectedThread, Version: p.version, Generation: rand.Text()},
	}
	success := false
	defer func() {
		if !success {
			s.Close()
		}
	}()
	binding := cliBinding{UnitID: unitID, SessionID: sessionID, ThreadID: expectedThread, Version: p.version}
	bindingPath := filepath.Join(dir, "binding.json")
	if expectedThread != "" {
		var saved cliBinding
		if err := cliReadJSON(bindingPath, &saved); err != nil || saved != binding {
			return nil, ErrCLIConflict
		}
	} else {
		for _, name := range []string{"runtime", "deliveries", "starts"} {
			if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
				return nil, err
			}
		}
	}
	if err := cliPrivateDir(filepath.Join(dir, "starts")); err != nil {
		return nil, err
	}
	if err := s.loadDeliveries(); err != nil {
		return nil, err
	}
	if err := cliCheckBinary(p.cfg.BinaryPath); err != nil {
		return nil, err
	}
	addr, err := s.startRelay()
	if err != nil {
		return nil, err
	}
	if err := s.startProcess(ctx, addr); err != nil {
		return nil, err
	}
	binding.ThreadID = s.identity.ThreadID
	if expectedThread == "" {
		if err := cliWriteJSON(bindingPath, binding); err != nil {
			return nil, fmt.Errorf("CLI 线程绑定写入失败: %w", err)
		}
	}
	success = true
	return s, nil
}

func (s *CLISession) Identity() CLIIdentity { return s.identity }

// Close 先回收子进程和回环入口，再解开独占锁。私有目录保留供同一会话恢复。
func (s *CLISession) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.signalChange()
		s.mu.Unlock()
		if s.proc != nil {
			s.proc.close()
		}
		if s.relay != nil {
			_ = s.relay.Close()
			s.relayClient.CloseIdleConnections()
		}
		_ = s.lock.Close()
	})
}

func (s *CLISession) signalChange() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func cliCanonicalPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("需要绝对路径")
	}
	return filepath.EvalSymlinks(path)
}

func cliPathWithin(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+string(os.PathSeparator))
}

func cliCheckBinary(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("固定 Codex 二进制不可读: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || info.Mode()&0022 != 0 {
		return errors.New("固定 Codex 二进制需要可执行的受保护普通文件")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil || hex.EncodeToString(hash.Sum(nil)) != codexPilotSHA256 {
		return errors.New("Codex 二进制与已批准版本的摘要不符")
	}
	return nil
}

func cliHash(b []byte) string {
	hash := sha256.Sum256(b)
	return hex.EncodeToString(hash[:])
}

func cliTextOK(id, text string) bool {
	return cliID.MatchString(id) && len(text) <= cliTextLimit && strings.TrimSpace(text) != ""
}

func cliWriteJSON(path string, value any) error {
	return cliWriteFile(path, func(f *os.File) error {
		return json.NewEncoder(f).Encode(value)
	})
}

func cliWriteFile(path string, write func(*os.File) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".cli-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func cliReadJSON(path string, value any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > cliTextLimit {
		return errors.New("CLI 私有状态文件不可核验")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (s *CLISession) startRelay() (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	s.relayToken = rand.Text()
	s.relayClient = &http.Client{
		Transport:     &http.Transport{DisableCompression: true, ResponseHeaderTimeout: 45 * time.Second},
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	s.relay = &http.Server{Handler: http.HandlerFunc(s.relayResponses), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	go s.relay.Serve(listener)
	return listener.Addr().String(), nil
}
