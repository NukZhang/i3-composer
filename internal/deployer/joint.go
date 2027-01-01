package deployer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

// 命令输出可能包含连接信息。错误只保留命令名，凭据由运行环境注入。
type Command struct {
	Name  string
	Args  []string
	Stdin io.Reader
}
type CommandRunner interface {
	Run(context.Context, Command) ([]byte, error)
}
type CLI struct{}

func (CLI) Run(ctx context.Context, c Command) ([]byte, error) {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Stdin = c.Stdin
	return cmd.Output()
}
func run(ctx context.Context, r CommandRunner, name string, args ...string) (string, error) {
	b, e := r.Run(ctx, Command{Name: name, Args: args})
	if e != nil {
		return "", fmt.Errorf("%s 执行失败", name)
	}
	return strings.TrimSpace(string(b)), nil
}

type MiddlewareBindings struct {
	PostgresHost   string `yaml:"postgresHost"`
	RedisAddr      string `yaml:"redisAddr"`
	DaprPubSubName string `yaml:"daprPubSubName"`
	EMQXBroker     string `yaml:"emqxBroker"`
	TimescaleHost  string `yaml:"timescaleHost"`
	MinioEndpoint  string `yaml:"minioEndpoint"`
	Network        string `yaml:"network"`
	Components     string `yaml:"-"`
	MySQLHost      string `yaml:"mysqlHost"`
}
type JointUnit struct {
	ID            string            `yaml:"unitId"`
	Order         int               `yaml:"deployOrder"`
	Image         string            `yaml:"image"`
	Commit        string            `yaml:"commit"`
	Port          int               `yaml:"port"`
	AppID         string            `yaml:"daprAppId"`
	Schema        string            `yaml:"dbSchema"`
	Env           map[string]string `yaml:"env"`
	Health        string            `yaml:"health"`
	HasMigrations bool              `yaml:"hasMigrations"`
	SQL           map[string]string `yaml:"sql,omitempty"`
	Files         map[string]string `yaml:"-"`
	MySQL         bool              `yaml:"-"`
}
type JointDeploySpec struct {
	Batch                      string                       `yaml:"releaseBatchId"`
	Environment                string                       `yaml:"environment"`
	Resources                  map[string]map[string]string `yaml:"resources,omitempty"`
	Middleware                 MiddlewareBindings           `yaml:"sharedMiddleware"`
	Units                      []JointUnit                  `yaml:"units"`
	Name, Namespace, Dir, Root string                       `yaml:"-"`
	Previous                   *JointRollbackSpec           `yaml:"-"`
}
type JointDeployReceipt struct {
	HelmRelease, ComposeProject, RenderedManifestDigest string
	HelmRevision                                        int
}
type JointRollbackSpec struct {
	Target         JointDeploySpec
	Revision       int
	ManifestDigest string
}
type JointRollbackReceipt struct{ Name string }
type JointDeployer interface {
	Compensate(context.Context, JointDeploySpec, error) error
	Deploy(context.Context, JointDeploySpec) (JointDeployReceipt, error)
	Rollback(context.Context, JointRollbackSpec) (JointRollbackReceipt, error)
}

var schemaName = regexp.MustCompile(`^[a-z_][a-z_0-9]*$`)
var batchName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
var dnsName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
var imageName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(:[0-9]+)?(/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$`)

func (s JointDeploySpec) Validate() error {
	if !batchName.MatchString(s.Batch) || !dnsName.MatchString(s.Name) || len(s.Name) > 50 || !dnsName.MatchString(s.Namespace) || len(s.Units) == 0 {
		return errors.New("联合发布目标无效")
	}
	seen := map[string]bool{}
	order := 0
	for _, u := range s.Units {
		if !dnsName.MatchString(u.ID) || !dnsName.MatchString(u.AppID) || len(u.AppID) > 58 || seen[u.ID] || u.Order <= order || !imageName.MatchString(u.Image) || u.Commit == "" || u.Port < 1 || u.Port > 65535 || !schemaName.MatchString(u.Schema) {
			return errors.New("联合发布镜像或拓扑无效")
		}
		seen[u.ID] = true
		order = u.Order
	}
	return nil
}
func (s JointDeploySpec) save(file string, data []byte) (string, error) {
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(s.Dir, file)
	return path, os.WriteFile(path, data, 0600)
}
func compensate(ctx context.Context, d JointDeployer, s JointDeploySpec, cleanup func(context.Context) error, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
	defer cancel()
	var err error
	if s.Previous != nil {
		_, err = d.Rollback(ctx, *s.Previous)
	} else {
		err = cleanup(ctx)
	}
	if err != nil {
		return errors.Join(cause, errors.New("整批补偿失败，需运维介入"), err)
	}
	return cause
}
func manifestDigest(b []byte) string { return artifacts.DigestOf(b) }
