package observability

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"text/template"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
)

//go:embed templates/*.json.tmpl
var templates embed.FS

var DashboardKeys = []string{"host-container", "pbc-services", "middleware-core", "heating-iot-tsdb"}
var dashboards = template.Must(template.New("").Funcs(template.FuncMap{"json": func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }}).ParseFS(templates, "templates/*.json.tmpl"))

func uid(key string) string { return fmt.Sprintf("gl-%x", sha256.Sum256([]byte(key)))[:35] }

func RenderDashboard(p domain.ObservabilityProfile, key string) (json.RawMessage, error) {
	if !slices.Contains(DashboardKeys, key) {
		return nil, errors.New("未知面板")
	}
	m := p.Middleware
	if m.HotTierMount == "" {
		m.HotTierMount = "/"
	}
	if m.HotTierRedlinePct == 0 {
		m.HotTierRedlinePct = 80
	}
	if m.EMQXExpectedPoints == 0 {
		m.EMQXExpectedPoints = 26200
	}
	ds := p.Grafana.DatasourceUID
	if ds == "" {
		ds = "prometheus"
	}
	// PromQL 字符串先引用，再转义到 JSON 字符串内部。
	mount, _ := json.Marshal(strconv.Quote(m.HotTierMount))
	var buf bytes.Buffer
	err := dashboards.ExecuteTemplate(&buf, key+".json.tmpl", map[string]any{"uid": uid(p.Proj + "/" + p.Env + "/" + key), "project": p.Proj, "env": p.Env, "mount": string(mount[1 : len(mount)-1]), "points": m.EMQXExpectedPoints, "red": m.HotTierRedlinePct, "ds": ds})
	var doc struct {
		Panels []struct {
			ID          int
			Type, Title string
			Targets     []any
		}
	}
	if err != nil || !json.Valid(buf.Bytes()) || json.Unmarshal(buf.Bytes(), &doc) != nil || len(doc.Panels) == 0 {
		return nil, errors.New("面板 JSON 无效")
	}
	seen := map[int]bool{}
	for _, panel := range doc.Panels {
		if panel.ID <= 0 || seen[panel.ID] || panel.Title == "" || panel.Type == "" || len(panel.Targets) == 0 {
			return nil, errors.New("面板定义无效")
		}
		seen[panel.ID] = true
	}
	return buf.Bytes(), nil
}

// 只返回状态码，远端错误正文与请求头严禁进入回执。
func apiRequest(ctx context.Context, e domain.ObsEndpoint, token, method, path string, body any) ([]byte, int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, 0, errors.New("请求编码失败")
	}
	if body == nil {
		data = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, e.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, 0, errors.New("请求地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	switch e.AuthType {
	case "basic":
		req.SetBasicAuth(e.Username, token)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client, closeClient := (Client{}).httpClient(e)
	defer closeClient()
	client.Timeout = 3 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New("监控服务连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, resp.StatusCode, errors.New("监控响应读取失败")
	}
	return raw, resp.StatusCode, nil
}

func ensureFolder(ctx context.Context, e domain.ObsEndpoint, token, id, title string) error {
	data, status, err := apiRequest(ctx, e, token, "GET", "/api/folders/"+id, nil)
	if status == 404 {
		data, _, err = apiRequest(ctx, e, token, "POST", "/api/folders", map[string]string{"uid": id, "title": title})
	}
	if err != nil {
		return err
	}
	var f struct{ UID, Title string }
	if json.Unmarshal(data, &f) != nil || f.UID != id || f.Title != title {
		return errors.New("Grafana 文件夹归属不符")
	}
	return nil
}

func pushDashboard(ctx context.Context, e domain.ObsEndpoint, token, folder, id string, doc json.RawMessage) error {
	// UID 跨文件夹全局唯一。校验现有归属并携带版本更新，拒绝并发覆盖。
	data, status, err := apiRequest(ctx, e, token, "GET", "/api/dashboards/uid/"+id, nil)
	if status != 404 {
		if err != nil {
			return err
		}
		var current struct {
			Meta      struct{ FolderUID string }
			Dashboard struct{ ID, Version int }
		}
		if json.Unmarshal(data, &current) != nil || current.Meta.FolderUID != folder || current.Dashboard.ID <= 0 {
			return errors.New("拒绝覆盖其他文件夹的面板")
		}
		var obj map[string]any
		if json.Unmarshal(doc, &obj) != nil {
			return errors.New("面板解析失败")
		}
		obj["id"], obj["version"] = current.Dashboard.ID, current.Dashboard.Version
		doc, err = json.Marshal(obj)
		if err != nil {
			return errors.New("面板编码失败")
		}
	}
	_, _, err = apiRequest(ctx, e, token, "POST", "/api/dashboards/db", map[string]any{"dashboard": doc, "folderUid": folder, "overwrite": false})
	return err
}

type DashboardResult struct {
	Key   string `json:"key"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
type DashboardReceipt struct {
	Proj    string            `json:"proj"`
	Env     string            `json:"env"`
	Folder  string            `json:"folder"`
	Synced  int               `json:"synced"`
	Results []DashboardResult `json:"results"`
	OK      bool              `json:"ok"`
	Error   string            `json:"error,omitempty"`
	At      string            `json:"at"`
	By      string            `json:"by"`
}

func SyncDashboards(ctx context.Context, p domain.ObservabilityProfile, token string, keys []string) (r DashboardReceipt) {
	e := p.Grafana
	r = DashboardReceipt{Proj: p.Proj, Env: p.Env, Folder: "GinLoop-" + p.Proj, Results: []DashboardResult{}}
	folder := uid(r.Folder)
	file := p.Mode == domain.ObsModeManaged && e.ProvisioningDir != ""
	if !e.Enabled || p.Mode == domain.ObsModeDisabled || (!file && token == "") {
		r.Error = "Grafana 未配置推送或托管目录"
		return
	}
	if !file {
		if err := ensureFolder(ctx, e, token, folder, r.Folder); err != nil {
			r.Error = err.Error()
			return
		}
	}
	if len(keys) == 0 {
		keys = DashboardKeys
	}
	for _, key := range keys {
		doc, err := RenderDashboard(p, key)
		if err == nil {
			if file {
				err = atomicWrite(e.ProvisioningDir, "ginloop-"+p.Proj+"-"+p.Env+"-"+key+".json", doc)
			} else {
				err = pushDashboard(ctx, e, token, folder, uid(p.Proj+"/"+p.Env+"/"+key), doc)
			}
		}
		result := DashboardResult{Key: key, OK: err == nil}
		if err != nil {
			result.Error = err.Error()
		} else {
			r.Synced++
		}
		r.Results = append(r.Results, result)
	}
	r.OK = r.Synced == len(keys)
	return
}
