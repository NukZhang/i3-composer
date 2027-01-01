package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type ComposeStandaloneAdapter struct {
	YAMLPath, AdminURL, APIKeyFile, HistoryDir string
}

func (*ComposeStandaloneAdapter) Render(s ReconcileSpec) (RenderedBundle, error) {
	return render(s, Compose)
}
func standalone(auth object, units []unit) object {
	var ups, routes []object
	for _, u := range units {
		ups = append(ups, object{"id": "up-" + u.slug, "type": "roundrobin", "nodes": object{fmt.Sprintf("%s:%d", u.target.Host, u.target.Port): 1}, "checks": object{"active": object{"type": "http", "http_path": "/healthz"}}})
		routes = append(routes, u.routes...)
	}
	return object{"plugin_configs": []object{{"id": profileID, "plugins": auth}}, "upstreams": ups, "routes": routes, "global_rules": []object{{"id": "ginloop-metrics", "plugins": object{"prometheus": object{}}}}}
}
func atomicWrite(path, data string, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(data); err == nil {
		err = f.Chmod(perm)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func archive(dir, data string) error {
	if dir == "" {
		return errors.New("未配置网关历史目录")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, digest(data)), data, 0600)
}
func restore(path, id string) (string, error) {
	if !digestPattern.MatchString(id) {
		return "", errors.New("无效摘要")
	}
	raw, err := os.ReadFile(path)
	if err != nil || digest(string(raw)) != id {
		return "", errors.New("历史配置不存在或摘要不符")
	}
	return string(raw), nil
}
func (a *ComposeStandaloneAdapter) request(ctx context.Context, method, data string) error {
	key, err := os.ReadFile(a.APIKeyFile)
	if err != nil || strings.TrimSpace(string(key)) == "" {
		return errors.New("未配置 APISIX API Key")
	}
	bundleDigest := digest(data)
	endpoint := strings.TrimRight(a.AdminURL, "/") + "/apisix/admin/configs"
	if method == http.MethodPut {
		// API 驱动模式按资源版本决定是否刷新。即使回滚到旧内容，也要提交一个新的版本。
		// 版本只影响传输，不进入内容摘要或本地文件。
		var doc object
		if err := yaml.Unmarshal([]byte(data), &doc); err != nil {
			return err
		}
		version := time.Now().UnixMicro()
		for _, key := range []string{"routes", "upstreams", "plugin_configs", "global_rules"} {
			items, ok := doc[key].([]any)
			if !ok {
				return errors.New("缺少 APISIX 资源")
			}
			doc[key+"_conf_version"] = version
			for _, item := range items {
				obj, ok := item.(object)
				if !ok {
					return errors.New("无效 APISIX 资源")
				}
				obj["modifiedIndex"] = version
			}
		}
		body, err := yaml.Marshal(doc)
		if err != nil {
			return err
		}
		data = string(body)
		endpoint += "?wait=10000"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(data))
	if err != nil {
		return errors.New("管理地址无效")
	}
	if method == http.MethodPut {
		req.Header.Set("X-Digest", bundleDigest)
	}
	req.Header.Set("X-API-KEY", strings.TrimSpace(string(key)))
	req.Header.Set("Content-Type", "application/yaml")
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("APISIX 管理请求失败")
	}
	defer resp.Body.Close()
	// 3.14 的 PUT 总是返回 202，必须读回已接收的配置摘要才能落账。
	if method == http.MethodPut && resp.StatusCode == http.StatusAccepted {
		verify, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(endpoint, "?wait=10000"), nil)
		if err != nil {
			return errors.New("管理地址无效")
		}
		verify.Header.Set("X-API-KEY", req.Header.Get("X-API-KEY"))
		current, err := client.Do(verify)
		if err != nil {
			return errors.New("无法确认 APISIX 配置")
		}
		defer current.Body.Close()
		if current.StatusCode != http.StatusOK || current.Header.Get("X-Digest") != bundleDigest {
			return errors.New("APISIX 摘要读回不符")
		}
		return nil
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("APISIX HTTP %d", resp.StatusCode)
	}
	return nil
}
func (a *ComposeStandaloneAdapter) Health(ctx context.Context) GatewayHealth {
	// 文件可读不代表数据面已加载。
	if a.AdminURL == "" || a.APIKeyFile == "" {
		return Unknown
	}
	if a.request(ctx, http.MethodGet, "") != nil {
		return Unhealthy
	}
	return Healthy
}
func (a *ComposeStandaloneAdapter) Apply(ctx context.Context, b RenderedBundle) (ApplyReceipt, error) {
	data := b.Files["apisix.yaml"]
	if data == "" || digest(data) != b.BundleDigest {
		return ApplyReceipt{}, errors.New("配置摘要不符")
	}
	return a.push(ctx, data)
}
func (a *ComposeStandaloneAdapter) push(ctx context.Context, data string) (ApplyReceipt, error) {
	if err := ctx.Err(); err != nil {
		return ApplyReceipt{}, err
	}
	var err error
	switch {
	case a.YAMLPath != "" && a.AdminURL == "":
		old, e := os.ReadFile(a.YAMLPath)
		if e == nil {
			if err = atomicWrite(a.YAMLPath+".prev."+digest(string(old)), string(old), 0600); err != nil {
				return ApplyReceipt{}, err
			}
		} else if !os.IsNotExist(e) {
			return ApplyReceipt{}, e
		}
		err = atomicWrite(a.YAMLPath, data, 0644)
	case a.AdminURL != "" && a.YAMLPath == "":
		if err = archive(a.HistoryDir, data); err == nil {
			err = a.request(ctx, http.MethodPut, data)
		}
	default:
		err = errors.New("需配置唯一 APISIX 目标")
	}
	if err != nil {
		return ApplyReceipt{}, err
	}
	return ApplyReceipt{digest(data)}, nil
}
func (a *ComposeStandaloneAdapter) Rollback(ctx context.Context, id string) (ApplyReceipt, error) {
	path := filepath.Join(a.HistoryDir, id)
	if a.YAMLPath != "" {
		if data, err := restore(a.YAMLPath, id); err == nil {
			return ApplyReceipt{digest(data)}, nil
		}
		path = a.YAMLPath + ".prev." + id
	}
	data, err := restore(path, id)
	if err != nil {
		return ApplyReceipt{}, err
	}
	return a.push(ctx, data)
}
