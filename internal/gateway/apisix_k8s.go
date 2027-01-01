package gateway

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

func pluginList(plugins object) []object {
	var list []object
	for _, k := range slices.Sorted(maps.Keys(plugins)) {
		list = append(list, object{"name": k, "enable": true, "config": plugins[k]})
	}
	return list
}
func crds(s ReconcileSpec, auth object, units []unit) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	// 清单缩减或回滚时，只有本控制面在该项目、命名空间内管理的旧资源可以退出。
	var names []string
	for _, u := range units {
		names = append(names, u.slug, u.target.Host)
	}
	inventory := digest(strings.Join(names, "/"))[:32]
	doc := func(kind, name, unit string, spec object) error {
		labels := object{"ginloop.io/project": s.ProjectID, "ginloop.io/gateway-inventory": inventory}
		if unit != "" {
			labels["ginloop.io/unit"] = unit
		}
		return enc.Encode(object{"apiVersion": "apisix.apache.org/v2", "kind": kind, "metadata": object{"name": name, "namespace": s.Namespace, "labels": labels}, "spec": spec})
	}
	if err := doc("ApisixPluginConfig", profileID, "", object{"plugins": pluginList(auth)}); err != nil {
		return nil, err
	}
	for _, u := range units {
		// Ingress Controller 按同命名空间下的 Service 同名查找 ApisixUpstream。
		if err := doc("ApisixUpstream", u.target.Host, u.slug, object{"timeout": object{"connect": "6s", "read": "60s", "send": "60s"}, "healthCheck": object{"active": object{"type": "http", "httpPath": "/healthz"}}}); err != nil {
			return nil, err
		}
		if err := doc("ApisixRoute", "ginloop-"+u.slug, u.slug, object{"http": u.routes}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), enc.Close()
}

type K8sApplier interface {
	Apply(context.Context, string) error
	Health(context.Context) GatewayHealth
}
type Kubectl struct{ Kubeconfig string }

func (k Kubectl) Apply(ctx context.Context, data string) error {
	if k.Kubeconfig == "" {
		return errors.New("未配置 kubeconfig")
	}
	var first struct {
		Metadata struct {
			Namespace string
			Labels    map[string]string
		}
	}
	if err := yaml.NewDecoder(strings.NewReader(data)).Decode(&first); err != nil {
		return err
	}
	ns := first.Metadata.Namespace
	project := first.Metadata.Labels["ginloop.io/project"]
	inventory := first.Metadata.Labels["ginloop.io/gateway-inventory"]
	if !dns.MatchString(ns) || !ident.MatchString(project) || !ident.MatchString(inventory) {
		return errors.New("网关资源缺少归属")
	}
	cmd := exec.CommandContext(ctx, "kubectl", "--kubeconfig", k.Kubeconfig, "apply", "--server-side", "-f", "-")
	cmd.Stdin = strings.NewReader(data)
	if err := cmd.Run(); err != nil {
		return errors.New("kubectl apply 失败，请核对集群及 CRD")
	}
	// server-side apply 不会删除清单中消失的对象。存在性选择器保护第三方管理的 CRD。
	selector := "ginloop.io/project=" + project + ",ginloop.io/gateway-inventory,ginloop.io/gateway-inventory!=" + inventory
	prune := exec.CommandContext(ctx, "kubectl", "--kubeconfig", k.Kubeconfig, "delete", "apisixroutes.apisix.apache.org,apisixupstreams.apisix.apache.org", "--namespace", ns, "--selector", selector, "--ignore-not-found")
	if err := prune.Run(); err != nil {
		return errors.New("网关清单已提交，但旧资源清理失败")
	}
	return nil
}
func (k Kubectl) Health(ctx context.Context) GatewayHealth {
	if k.Kubeconfig == "" {
		return Unknown
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, "kubectl", "--kubeconfig", k.Kubeconfig, "get", "--raw=/apis/apisix.apache.org/v2").Run() != nil {
		return Unhealthy
	}
	return Healthy
}

type K8sCRDAdapter struct {
	Applier    K8sApplier
	HistoryDir string
}

func (*K8sCRDAdapter) Render(s ReconcileSpec) (RenderedBundle, error) { return render(s, Kubernetes) }
func (a *K8sCRDAdapter) Health(ctx context.Context) GatewayHealth {
	if a.Applier == nil {
		return Unknown
	}
	return a.Applier.Health(ctx)
}
func (a *K8sCRDAdapter) Apply(ctx context.Context, b RenderedBundle) (ApplyReceipt, error) {
	data := b.Files["apisix-crd.yaml"]
	if data == "" || digest(data) != b.BundleDigest {
		return ApplyReceipt{}, errors.New("配置摘要不符")
	}
	if a.Applier == nil {
		return ApplyReceipt{}, errors.New("未配置 kubeconfig")
	}
	if err := archive(a.HistoryDir, data); err != nil {
		return ApplyReceipt{}, err
	}
	if err := a.Applier.Apply(ctx, data); err != nil {
		return ApplyReceipt{}, err
	}
	return ApplyReceipt{b.BundleDigest}, nil
}
func (a *K8sCRDAdapter) Rollback(ctx context.Context, id string) (ApplyReceipt, error) {
	data, err := restore(filepath.Join(a.HistoryDir, id), id)
	if err != nil {
		return ApplyReceipt{}, err
	}
	return a.Apply(ctx, RenderedBundle{BundleDigest: id, Files: map[string]string{"apisix-crd.yaml": data}})
}
