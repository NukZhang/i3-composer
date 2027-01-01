package deployer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"go.yaml.in/yaml/v3"
)

type HelmJointDeployer struct{ Runner CommandRunner }

func (d HelmJointDeployer) Render(s JointDeploySpec) ([]byte, error) {
	if e := s.Validate(); e != nil {
		return nil, e
	}
	return yaml.Marshal(s)
}
func (d HelmJointDeployer) upgrade(ctx context.Context, s JointDeploySpec, migration bool) (string, error) {
	data, e := d.Render(s)
	if e != nil {
		return "", e
	}
	file := "values.rendered.yaml"
	name := s.Name
	if migration {
		file = "migration.rendered.yaml"
		name += "-db"
	}
	path, e := s.save(file, data)
	if e != nil {
		return "", e
	}
	args := []string{"upgrade", "--install", name, filepath.Join(s.Root, "deploy/helm/ginloop-release"), "-n", s.Namespace, "--create-namespace", "-f", path, "--atomic", "--wait", "--timeout", "5m", "--history-max", "0", "-o", "json"}
	// 迁移专用 release 只跑有序 Hook，证据落账后业务 release 不重复执行。
	if migration {
		args = append(args, "--set", "migrationOnly=true")
	} else {
		args = append(args, "--no-hooks")
	}
	raw, e := run(ctx, d.Runner, "helm", args...)
	return raw, e
}
func (d HelmJointDeployer) ready(ctx context.Context, s JointDeploySpec) error {
	for _, u := range s.Units {
		if _, e := run(ctx, d.Runner, "kubectl", "rollout", "status", "deployment/"+u.AppID, "-n", s.Namespace, "--timeout=60s"); e != nil {
			return fmt.Errorf("%s 未就绪", u.ID)
		}
		image, e := run(ctx, d.Runner, "kubectl", "get", "deployment", u.AppID, "-n", s.Namespace, "-o", "jsonpath={.spec.template.spec.containers[0].image}")
		if e != nil || image != u.Image {
			return fmt.Errorf("%s 镜像不匹配", u.ID)
		}
	}
	return nil
}
func (d HelmJointDeployer) Deploy(ctx context.Context, s JointDeploySpec) (out JointDeployReceipt, e error) {
	data, e := d.Render(s)
	if e != nil {
		return out, e
	}
	raw, e := d.upgrade(ctx, s, false)
	if e != nil {
		return out, e
	} // upgrade 命令自身失败由 --atomic 收尾。
	var result struct {
		Name    string
		Version int
	}
	if json.Unmarshal([]byte(raw), &result) != nil || result.Version <= 0 || result.Name != s.Name {
		e = errors.New("缺少 Helm Revision")
	} else {
		e = d.ready(ctx, s)
	}
	if e != nil {
		return out, d.Compensate(ctx, s, e)
	}
	out.HelmRelease = result.Name
	out.HelmRevision = result.Version
	out.RenderedManifestDigest = manifestDigest(data)
	return out, nil
}
func (d HelmJointDeployer) Rollback(ctx context.Context, b JointRollbackSpec) (JointRollbackReceipt, error) {
	s := b.Target
	if b.Revision < 1 || s.Validate() != nil {
		return JointRollbackReceipt{}, errors.New("无效 Helm 回滚目标")
	}
	_, e := run(ctx, d.Runner, "helm", "rollback", s.Name, strconv.Itoa(b.Revision), "-n", s.Namespace, "--wait", "--no-hooks")
	if e == nil {
		e = d.ready(ctx, s)
	}
	return JointRollbackReceipt{Name: s.Name}, e
}

func (d HelmJointDeployer) Compensate(ctx context.Context, s JointDeploySpec, e error) error {
	return compensate(ctx, d, s, func(c context.Context) error {
		_, err := run(c, d.Runner, "helm", "uninstall", s.Name, "-n", s.Namespace, "--wait")
		return err
	}, e)
}
