package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/bff"
	"github.com/zhangkun/i3-composer/internal/domain"
)

type projectSessionCLIPilotConfig struct {
	ProjectID     string `json:"projectId"`
	SyntheticData bool   `json:"syntheticData"`
	agentexec.CLIPilotConfig
}

func readProjectSessionCLIPilot(path string) (projectSessionCLIPilotConfig, error) {
	var cfg projectSessionCLIPilotConfig
	f, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	const maxConfigBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return cfg, err
	}
	if len(data) > maxConfigBytes {
		return cfg, errors.New("CLI 试点配置过大")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return cfg, errors.New("CLI 试点配置格式无效")
	}
	if !cfg.Enabled || !cfg.SyntheticData || cfg.ProjectID == "" || strings.TrimSpace(cfg.ProjectID) != cfg.ProjectID {
		return cfg, errors.New("CLI 试点需要显式启用并限定为一个项目的合成数据")
	}
	return cfg, nil
}

func configureProjectSessionCLI(srv *bff.Server, path string, sharedRoots ...string) error {
	cfg, err := readProjectSessionCLIPilot(path)
	if err != nil {
		return err
	}
	if err := isolateProjectSessionCLIRoots(cfg, sharedRoots); err != nil {
		return err
	}
	pilot, err := agentexec.NewCLIPilot(cfg.CLIPilotConfig)
	if err != nil {
		return err
	}
	return srv.ConfigureAgentSessionExecutor(cfg.ProjectID, &projectSessionCLIExecutor{pilot: pilot, unit: cfg.UnitID})
}

func isolateProjectSessionCLIRoots(cfg projectSessionCLIPilotConfig, sharedRoots []string) error {
	// 工作区只读，CLI 状态只在专用根目录写入。两者均远离公开及通用业务数据。
	for _, root := range []string{cfg.Workspace, cfg.StateRoot} {
		if !filepath.IsAbs(root) {
			return errors.New("CLI 工作区和状态根须使用独立绝对路径")
		}
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		for _, shared := range sharedRoots {
			if shared == "" {
				continue
			}
			other, err := resolveSessionCLIRoot(shared)
			if err != nil {
				return err
			}
			// 默认 macOS 文件系统不区分大小写，拒绝仅大小写不同的重叠路径。
			a, b := strings.ToLower(resolved)+string(filepath.Separator), strings.ToLower(other)+string(filepath.Separator)
			if other == string(filepath.Separator) || strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return errors.New("CLI 工作区和状态根必须与站点、通用工作区及制品和转录目录隔离")
			}
		}
	}
	return nil
}

// 通用制品根可能尚未创建。沿已有父目录处理链接，仍可发现共享路径。
func resolveSessionCLIRoot(root string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	parent, err := resolveSessionCLIRoot(filepath.Dir(root))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(root)), nil
}

var (
	_ bff.ProjectSessionExecutor = (*projectSessionCLIExecutor)(nil)
	_ bff.ProjectSessionSteerer  = (*projectSessionCLIExecutor)(nil)
)

type projectSessionCLIExecutor struct {
	pilot *agentexec.CLIPilot
	unit  string
	live  sync.Map // session id -> *projectSessionCLITurn
}

type projectSessionCLITurn struct {
	mu       sync.Mutex
	closed   bool
	ctx      context.Context
	cli      *agentexec.CLISession
	identity agentexec.CLIIdentity
	binding  domain.SessionRuntimeBinding
}

func (e *projectSessionCLIExecutor) Version() string { return "sha256:" + e.pilot.Version() }

func (e *projectSessionCLIExecutor) Run(ctx context.Context, req domain.ProjectSessionRun, bind func(domain.SessionRuntimeBinding) error) (string, error) {
	var cli *agentexec.CLISession
	var err error
	// 首轮由应用分配 Session，续轮只恢复账本已核对的同一原生线程。
	if req.ThreadID == "" {
		cli, err = e.pilot.Open(ctx, e.unit, req.SessionID)
	} else {
		cli, err = e.pilot.Resume(ctx, e.unit, agentexec.CLIIdentity{SessionID: req.SessionID, ThreadID: req.ThreadID, Version: e.pilot.Version()})
	}
	if err != nil {
		return "", err
	}
	live := &projectSessionCLITurn{ctx: ctx, cli: cli, identity: cli.Identity()}
	defer func() {
		e.live.CompareAndDelete(req.SessionID, live)
		live.mu.Lock()
		defer live.mu.Unlock()
		live.closed = true
		cli.Close()
	}()
	started, err := cli.StartTurn(ctx, "http-"+req.TurnID, req.Input)
	if err != nil {
		return "", err
	}
	live.binding = domain.SessionRuntimeBinding{ThreadID: live.identity.ThreadID, TurnID: started.TurnID, ExecutionID: req.ExecutionID}
	if _, loaded := e.live.LoadOrStore(req.SessionID, live); loaded {
		return "", agentexec.ErrCLIConflict
	}
	if err := bind(live.binding); err != nil {
		return "", err
	}
	turn, err := cli.WaitTurn(ctx, started.TurnID)
	if err != nil {
		return "", err
	}
	if turn.Status != "completed" || turn.TurnID != started.TurnID || turn.ThreadID != live.identity.ThreadID {
		return "", agentexec.ErrCLIUnknown
	}
	return turn.Reply, nil
}

func (e *projectSessionCLIExecutor) Steer(ctx context.Context, req domain.ProjectSessionSteer) (domain.ProjectSessionConsumption, error) {
	var empty domain.ProjectSessionConsumption
	stored, ok := e.live.Load(req.SessionID)
	if !ok {
		return empty, agentexec.ErrCLIUnknown
	}
	live := stored.(*projectSessionCLITurn)
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.closed || req.Runtime != live.binding || artifacts.DigestOf([]byte(req.Input)) != req.InputDigest {
		return empty, agentexec.ErrCLIConflict
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(live.ctx, cancel)
	defer stop()
	defer cancel()
	messageID := "http-" + req.MessageID
	receipt, err := live.cli.Steer(ctx, live.binding.TurnID, messageID, req.Input)
	if err != nil {
		return empty, err
	}
	if receipt.State == agentexec.CLISteerAccepted {
		receipt, err = live.cli.WaitSteer(ctx, messageID)
		if err != nil {
			return empty, err
		}
	}
	if receipt.State != agentexec.CLISteerConsumed || receipt.MessageID != messageID || receipt.ThreadID != live.binding.ThreadID ||
		receipt.TurnID != live.binding.TurnID || receipt.Generation != live.identity.Generation ||
		"sha256:"+receipt.InputSHA256 != req.InputDigest || receipt.UserItemID == "" || receipt.ModelResponseID == "" {
		return empty, agentexec.ErrCLIUnknown
	}
	// 只给 BFF 已核对消费的证据摘要，原生回执留在适配器的私有状态根。
	data, err := json.Marshal(receipt)
	if err != nil {
		return empty, err
	}
	return domain.ProjectSessionConsumption{MessageID: req.MessageID, InputDigest: req.InputDigest,
		EvidenceDigest: artifacts.DigestOf(data), Runtime: req.Runtime}, nil
}
