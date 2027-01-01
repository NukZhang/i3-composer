package deployer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"text/template"
)

type ComposeJointDeployer struct{ Runner CommandRunner }

func (d ComposeJointDeployer) Render(s JointDeploySpec) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	t, e := template.New("compose.joint.tmpl.yaml").Funcs(template.FuncMap{"quote": strconv.Quote}).ParseFiles(filepath.Join(s.Root, "deploy/compose-joint/compose.joint.tmpl.yaml"))
	if e != nil {
		return nil, e
	}
	var buf bytes.Buffer
	e = t.Execute(&buf, s)
	return buf.Bytes(), e
}
func (d ComposeJointDeployer) compose(ctx context.Context, s JointDeploySpec, args ...string) (string, error) {
	return run(ctx, d.Runner, "docker", append([]string{"compose", "-p", s.Name, "-f", filepath.Join(s.Dir, "compose.joint.yaml")}, args...)...)
}
func (d ComposeJointDeployer) ready(ctx context.Context, s JointDeploySpec) error {
	for _, u := range s.Units {
		addr, e := d.compose(ctx, s, "port", u.ID, strconv.Itoa(u.Port))
		host, _, parseErr := net.SplitHostPort(addr)
		if e != nil || parseErr != nil || host != "127.0.0.1" {
			return fmt.Errorf("%s 端口未就绪", u.ID)
		}
		if _, e = run(ctx, d.Runner, "curl", "-fsS", "--retry", "20", "--retry-all-errors", "--retry-delay", "1", "--max-time", "3", "http://"+addr+u.Health); e != nil {
			return fmt.Errorf("%s 健康检查失败", u.ID)
		}
		id, e := d.compose(ctx, s, "ps", "-q", u.ID)
		if e != nil || id == "" {
			return errors.New("缺少容器证据")
		}
		raw, e := run(ctx, d.Runner, "docker", "inspect", "--format", `{"Image":{{json .Config.Image}},"Labels":{{json .Config.Labels}}}`, id)
		var cfg struct {
			Image  string
			Labels map[string]string
		}
		if e != nil || json.Unmarshal([]byte(raw), &cfg) != nil || cfg.Image != u.Image || cfg.Labels["org.ginloop.commit"] != u.Commit {
			return fmt.Errorf("%s 镜像或提交不匹配", u.ID)
		}
	}
	return nil
}
func (d ComposeJointDeployer) Deploy(ctx context.Context, s JointDeploySpec) (out JointDeployReceipt, e error) {
	data, e := d.Render(s)
	if e != nil {
		return out, e
	}
	if _, e = s.save("compose.joint.yaml", data); e != nil {
		return out, e
	}
	if _, e = d.compose(ctx, s, "up", "-d", "--remove-orphans"); e == nil {
		e = d.ready(ctx, s)
	}
	if e != nil {
		return out, d.Compensate(ctx, s, e)
	}
	out.ComposeProject = s.Name
	out.RenderedManifestDigest = manifestDigest(data)
	return out, nil
}
func (d ComposeJointDeployer) Rollback(ctx context.Context, b JointRollbackSpec) (JointRollbackReceipt, error) {
	s := b.Target
	data, e := d.Render(s)
	if e != nil || manifestDigest(data) != b.ManifestDigest {
		return JointRollbackReceipt{}, errors.New("Compose 锁定清单不匹配")
	}
	if _, e = s.save("compose.joint.yaml", data); e == nil {
		_, e = d.compose(ctx, s, "up", "-d", "--force-recreate", "--remove-orphans")
	}
	if e == nil {
		e = d.ready(ctx, s)
	}
	return JointRollbackReceipt{Name: s.Name}, e
}

func (d ComposeJointDeployer) Compensate(ctx context.Context, s JointDeploySpec, e error) error {
	return compensate(ctx, d, s, func(c context.Context) error { _, err := d.compose(c, s, "down", "--remove-orphans"); return err }, e)
}
