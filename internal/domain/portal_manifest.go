package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type PortalEnvironment struct {
	ProjectID string `json:"projectId"`
	EnvID     string `json:"envId"`
	EnvName   string `json:"envName"`
	Tier      string `json:"tier"`
}

type PortalManifest struct {
	PortalEnvironment
	SchemaVersion         int                 `json:"schemaVersion"`
	GeneratedFromBatchIDs []string            `json:"generatedFromBatchIds"`
	ETag                  string              `json:"etag"`
	Menus                 []PortalMenu        `json:"menus"`
	MicroApps             []PortalMicroApp    `json:"microApps"`
	DegradedUnits         []PortalDegradation `json:"degradedUnits"`
	RedirectsVersion      string              `json:"redirectsVersion"`
	NonProdContextEnabled bool                `json:"nonProdContextEnabled"`
}

type PortalDegradation struct {
	UnitID         string `json:"unitId"`
	Reason         string `json:"reason"`
	ManifestStatus string `json:"manifestStatus"`
}

type PortalMicroApp struct {
	UnitID          string `json:"unitId"`
	Slug            string `json:"slug"`
	Kind            string `json:"kind"`
	Tag             string `json:"tag"`
	ImageDigest     string `json:"imageDigest"`
	ManifestDigest  string `json:"manifestDigest"`
	EntryURL        string `json:"entryUrl"`
	PublicBaseURL   string `json:"publicBaseUrl"`
	InternalBaseURL string `json:"internalBaseUrl"`
	RoutePrefix     string `json:"routePrefix"`
	APIPrefix       string `json:"apiPrefix"`
	ManifestStatus  string `json:"manifestStatus"`
	RuntimeStatus   string `json:"runtimeStatus"`
	HealthStatus    string `json:"healthStatus"`
}

type PortalMenu struct {
	ManifestMenu
	UnitID string `json:"unitId"`
}

// 批次按账本倒序输入，同一单元只取最近的有效锁。清单按批次和单元联合寻址。
type PortalBatch struct {
	ID, ProjectID, EnvID, Status string
	Units                        []PortalUnit
}
type PortalUnit struct{ ID, Kind, Tag, ImageDigest, ManifestDigest, PublicURL, InternalURL string }
type PortalLock struct{ BatchID, UnitID string }

func portalHash(v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}

func BuildPortalManifest(env PortalEnvironment, batches []PortalBatch, manifests map[PortalLock]*CapabilityManifest, rules []LegacyRedirectRule, ctx NonProdTestContext) PortalManifest {
	p := PortalManifest{
		PortalEnvironment: env, SchemaVersion: 1, GeneratedFromBatchIDs: []string{},
		Menus: []PortalMenu{}, MicroApps: []PortalMicroApp{}, DegradedUnits: []PortalDegradation{},
		RedirectsVersion: portalHash(orderedRules(rules)), NonProdContextEnabled: ctx.Enabled && !env.Production(),
	}
	seen := map[string]bool{}
	for _, b := range batches {
		if b.Status != "active" || b.ProjectID != env.ProjectID || b.EnvID != env.EnvID {
			continue
		}
		p.GeneratedFromBatchIDs = append(p.GeneratedFromBatchIDs, b.ID)
		for _, u := range b.Units {
			if seen[u.ID] {
				continue
			}
			seen[u.ID] = true
			// 批次 active 不能证明进程仍然存活，健康结论留给执行侧。
			a := PortalMicroApp{
				UnitID: u.ID, Kind: u.Kind, Tag: u.Tag, ImageDigest: u.ImageDigest,
				ManifestDigest: u.ManifestDigest, PublicBaseURL: u.PublicURL, InternalBaseURL: u.InternalURL,
				ManifestStatus: "unknown", RuntimeStatus: "unknown", HealthStatus: "unknown",
			}
			m := manifests[PortalLock{b.ID, u.ID}]
			if m == nil || m.Metadata.ID != u.ID || m.Metadata.AssetKind != u.Kind || validateManifest(*m) != nil || !validPortal(m.Portal) {
				p.DegradedUnits = append(p.DegradedUnits, PortalDegradation{u.ID, "锁定的 capability-manifest.yaml 缺失、校验失败或与批次不符", "unknown"})
			} else {
				a.ManifestStatus = "valid"
				a.Slug = m.Metadata.Slug
				a.EntryURL = m.Portal.Entry
				a.RoutePrefix = m.Portal.Entry
				a.APIPrefix = m.NorthSouth.Prefix
				for _, menu := range m.Portal.Menus {
					if menu.ID == "" {
						menu.ID = menu.Page
					}
					p.Menus = append(p.Menus, PortalMenu{menu, u.ID})
				}
			}
			p.MicroApps = append(p.MicroApps, a)
		}
	}
	slices.Sort(p.GeneratedFromBatchIDs)
	slices.SortFunc(p.Menus, func(a, b PortalMenu) int {
		return cmp.Or(cmp.Compare(a.GroupOrder, b.GroupOrder), cmp.Compare(a.MenuOrder, b.MenuOrder), cmp.Compare(a.UnitID, b.UnitID), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(p.MicroApps, func(a, b PortalMicroApp) int { return cmp.Compare(a.UnitID, b.UnitID) })
	slices.SortFunc(p.DegradedUnits, func(a, b PortalDegradation) int { return cmp.Compare(a.UnitID, b.UnitID) })
	p.ETag = portalHash(p)
	return p
}

func validPortal(p ManifestPortal) bool {
	if p.Entry != "" && !safePath(p.Entry) {
		return false
	}
	ids := map[string]bool{}
	for _, m := range p.Menus {
		id := cmp.Or(m.ID, m.Page)
		if id == "" || m.Title == "" || ids[id] || m.Path != "" && !safePath(m.Path) {
			return false
		}
		ids[id] = true
	}
	return true
}

type NonProdTestContext struct {
	Enabled        bool                   `json:"enabled"`
	ActivePresetID string                 `json:"activePresetId"`
	Presets        []NonProdContextPreset `json:"presets"`
}

type NonProdContextPreset struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	TenantID string   `json:"tenantId"`
	UserID   string   `json:"userId"`
	Roles    []string `json:"roles"`
	OrgScope string   `json:"orgScope"`
}

var productionName = regexp.MustCompile(`(?i)(^|[^a-z0-9])(prod|production)($|[^a-z0-9])`)

func (e PortalEnvironment) Production() bool {
	for _, v := range []string{e.Tier, e.EnvName, e.EnvID} {
		if productionName.MatchString(v) || strings.Contains(strings.ReplaceAll(v, "非生产", ""), "生产") {
			return true
		}
	}
	return false
}

func cleanField(v string) bool { return strings.IndexFunc(v, unicode.IsControl) < 0 }

func (c NonProdTestContext) Validate() error {
	seen := map[string]bool{}
	for _, p := range c.Presets {
		if strings.TrimSpace(p.ID) == "" || seen[p.ID] || strings.TrimSpace(p.UserID) == "" {
			return errors.New("预设 ID 重复、为空或缺少用户")
		}
		seen[p.ID] = true
		for _, v := range []string{p.ID, p.Label, p.TenantID, p.UserID, p.OrgScope} {
			if !cleanField(v) {
				return errors.New("预设含控制字符")
			}
		}
		for _, r := range p.Roles {
			if !cleanField(r) || strings.TrimSpace(r) == "" || strings.Contains(r, ",") {
				return errors.New("角色不合法")
			}
		}
	}
	if (c.Enabled || c.ActivePresetID != "") && !seen[c.ActivePresetID] {
		return errors.New("activePresetId 不存在")
	}
	return nil
}

func BuildSecurityContextHeaders(env PortalEnvironment, c NonProdTestContext, id string) (map[string]string, error) {
	if env.Production() || !cleanField(env.ProjectID) || !c.Enabled || c.Validate() != nil {
		return nil, errors.New("测试上下文未启用或不合法")
	}
	for _, p := range c.Presets {
		if p.ID == cmp.Or(id, c.ActivePresetID) {
			return map[string]string{"X-Tenant-Id": cmp.Or(p.TenantID, "default"), "X-User-Id": p.UserID, "X-User-Roles": strings.Join(p.Roles, ","), "X-Org-Scope": p.OrgScope, "X-Project-Id": env.ProjectID}, nil
		}
	}
	return nil, errors.New("预设不存在")
}
