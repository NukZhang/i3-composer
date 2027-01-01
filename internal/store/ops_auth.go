package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// 运营权限矩阵、生产发布单独授权与成员角色管理（Gitee #IL2RJ6）。
//
// 所有权限与成员变更全部以 append-only 事实落在独立的 ops 账本里，
// 投影纯函数可从零确定性重放，回答「当前谁有哪些权限」以及「谁在什么时候把哪个权限给了谁」。
const (
	OpsLog                       = "ops"
	FactOpsSecurityPolicyUpdated = "ops.security.policy.updated"

	// FactOpsRolePolicyUpdated 记录某个角色可用动作集合的完整快照与增删明细。
	FactOpsRolePolicyUpdated = "ops.role.policy.updated"
	// FactOpsProdReleaseGranted / Revoked 记录高风险「生产发布」单独授权的授予与撤销。
	// 高风险动作不进入普通角色默认矩阵，必须走这两条独立事实，确保可审计与可撤销。
	FactOpsProdReleaseGranted = "ops.prod_release.granted"
	FactOpsProdReleaseRevoked = "ops.prod_release.revoked"
	// FactOpsMemberUpdated / Removed 记录工作台成员及其角色归属的登记、调岗与移除。
	FactOpsMemberUpdated = "ops.member.updated"
	FactOpsMemberRemoved = "ops.member.removed"
)

// OpsRolePolicyFact 是角色权限矩阵变更事实载荷。
type OpsRolePolicyFact struct {
	Role    string   `json:"role"`
	Acts    []string `json:"acts"`
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	By      string   `json:"by,omitempty"`
	At      string   `json:"at,omitempty"`
}

// OpsProdReleaseAuthFact 是生产发布单独授权 / 撤销事实载荷。
type OpsProdReleaseAuthFact struct {
	TargetType string `json:"targetType"` // "role" | "member"
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName,omitempty"`
	Role       string `json:"role,omitempty"`
	Proj       string `json:"proj,omitempty"` // 空表示全工作空间生效；非空表示仅限指定项目
	Reason     string `json:"reason,omitempty"`
	By         string `json:"by,omitempty"`
	At         string `json:"at,omitempty"`
}

// OpsMemberFact 是成员登记 / 调整 / 移除事实载荷。
type OpsMemberFact struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	PrevRole string `json:"prevRole,omitempty"`
	Note     string `json:"note,omitempty"`
	By       string `json:"by,omitempty"`
	At       string `json:"at,omitempty"`
}

// OpsProdGrant 是当前仍然生效的一条生产发布单独授权。
type OpsProdGrant struct {
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName,omitempty"`
	Role       string `json:"role,omitempty"`
	Proj       string `json:"proj,omitempty"`
	Reason     string `json:"reason,omitempty"`
	GrantedBy  string `json:"grantedBy"`
	GrantedAt  string `json:"grantedAt"`
	Seq        int    `json:"seq"`
}

// OpsMember 是当前在册的一名成员及其角色。
type OpsMember struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Note      string `json:"note,omitempty"`
	UpdatedBy string `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
	Seq       int    `json:"seq"`
}

// OpsAuditEntry 是 ops 账本的一条可读审计记录（新的在前）。
type OpsAuditEntry struct {
	Seq      int            `json:"seq"`
	At       string         `json:"at"`
	Actor    string         `json:"actor"`
	Type     string         `json:"type"`
	Category string         `json:"category"` // permission | prod_release | member
	Target   string         `json:"target"`
	Summary  string         `json:"summary"`
	Reason   string         `json:"reason,omitempty"`
	Proj     string         `json:"proj,omitempty"`
	Detail   map[string]any `json:"detail,omitempty"`
}

// OpsAuthView 是 ops 账本的确定性投影。
type OpsAuthView struct {
	Seq        int                 `json:"seq"`
	RoleActs   map[string][]string `json:"roleActs"`
	RoleCustom map[string]bool     `json:"roleCustom"`
	ProdGrants []OpsProdGrant      `json:"prodGrants"`
	Members    []OpsMember         `json:"members"`
	History    []OpsAuditEntry     `json:"history"`
}

func prodGrantKey(targetType, targetID, proj string) string {
	return strings.TrimSpace(targetType) + "\x00" + strings.TrimSpace(targetID) + "\x00" + strings.TrimSpace(proj)
}

// ProjectOpsAuth 从 ops 事实列表确定性重放权限矩阵、生产发布单独授权、成员列表与变更历史。
//
// defaultRoleActs 提供未配置任何覆盖事实前的基线权限表；函数内部完整拷贝，不修改调用方切片。
func ProjectOpsAuth(facts []Fact, defaultRoleActs map[string][]string) (*OpsAuthView, error) {
	v := &OpsAuthView{
		Seq:        len(facts),
		RoleActs:   make(map[string][]string, len(defaultRoleActs)),
		RoleCustom: make(map[string]bool, len(defaultRoleActs)),
		ProdGrants: []OpsProdGrant{},
		Members:    []OpsMember{},
		History:    make([]OpsAuditEntry, 0, len(facts)),
	}
	for role, acts := range defaultRoleActs {
		v.RoleActs[role] = normalizeStringSlice(acts)
	}

	grantsByKey := map[string]OpsProdGrant{}
	membersByID := map[string]OpsMember{}

	for _, f := range facts {
		actor := f.Actor
		at := f.At
		switch f.Type {
		case FactOpsRolePolicyUpdated:
			var p OpsRolePolicyFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			role := strings.TrimSpace(p.Role)
			if role == "" {
				continue
			}
			if p.By != "" {
				actor = p.By
			}
			if p.At != "" {
				at = p.At
			}
			nextActs := normalizeStringSlice(p.Acts)
			v.RoleActs[role] = nextActs
			v.RoleCustom[role] = true

			var parts []string
			if len(p.Added) > 0 {
				parts = append(parts, "新增 "+strings.Join(p.Added, "、"))
			}
			if len(p.Removed) > 0 {
				parts = append(parts, "移除 "+strings.Join(p.Removed, "、"))
			}
			summary := fmt.Sprintf("更新角色 %s 权限矩阵（共 %d 项动作）", role, len(nextActs))
			if len(parts) > 0 {
				summary = fmt.Sprintf("更新角色 %s 权限：%s", role, strings.Join(parts, "；"))
			}
			v.History = append(v.History, OpsAuditEntry{
				Seq: f.Seq, At: at, Actor: actor, Type: f.Type, Category: "permission",
				Target:  "角色 " + role,
				Summary: summary,
				Reason:  p.Reason,
				Detail: map[string]any{
					"role":    role,
					"acts":    nextActs,
					"added":   slices.Clone(p.Added),
					"removed": slices.Clone(p.Removed),
				},
			})

		case FactOpsProdReleaseGranted:
			var p OpsProdReleaseAuthFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if strings.TrimSpace(p.TargetType) == "" || strings.TrimSpace(p.TargetID) == "" {
				continue
			}
			if p.By != "" {
				actor = p.By
			}
			if p.At != "" {
				at = p.At
			}
			g := OpsProdGrant{
				TargetType: strings.TrimSpace(p.TargetType),
				TargetID:   strings.TrimSpace(p.TargetID),
				TargetName: strings.TrimSpace(p.TargetName),
				Role:       strings.TrimSpace(p.Role),
				Proj:       strings.TrimSpace(p.Proj),
				Reason:     strings.TrimSpace(p.Reason),
				GrantedBy:  actor,
				GrantedAt:  at,
				Seq:        f.Seq,
			}
			grantsByKey[prodGrantKey(g.TargetType, g.TargetID, g.Proj)] = g
			targetLabel := opsTargetLabel(g.TargetType, g.TargetID, g.TargetName, g.Role)
			scopeText := "全工作空间"
			if g.Proj != "" {
				scopeText = "项目 " + g.Proj
			}
			v.History = append(v.History, OpsAuditEntry{
				Seq: f.Seq, At: at, Actor: actor, Type: f.Type, Category: "prod_release",
				Target:  targetLabel,
				Summary: fmt.Sprintf("授予 %s 生产发布权限（范围：%s）", targetLabel, scopeText),
				Reason:  g.Reason,
				Proj:    g.Proj,
				Detail: map[string]any{
					"targetType": g.TargetType,
					"targetId":   g.TargetID,
					"targetName": g.TargetName,
					"role":       g.Role,
					"proj":       g.Proj,
				},
			})

		case FactOpsProdReleaseRevoked:
			var p OpsProdReleaseAuthFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if strings.TrimSpace(p.TargetType) == "" || strings.TrimSpace(p.TargetID) == "" {
				continue
			}
			if p.By != "" {
				actor = p.By
			}
			if p.At != "" {
				at = p.At
			}
			key := prodGrantKey(p.TargetType, p.TargetID, p.Proj)
			prev := grantsByKey[key]
			delete(grantsByKey, key)
			targetName := strings.TrimSpace(p.TargetName)
			if targetName == "" {
				targetName = prev.TargetName
			}
			role := strings.TrimSpace(p.Role)
			if role == "" {
				role = prev.Role
			}
			proj := strings.TrimSpace(p.Proj)
			targetLabel := opsTargetLabel(strings.TrimSpace(p.TargetType), strings.TrimSpace(p.TargetID), targetName, role)
			scopeText := "全工作空间"
			if proj != "" {
				scopeText = "项目 " + proj
			}
			v.History = append(v.History, OpsAuditEntry{
				Seq: f.Seq, At: at, Actor: actor, Type: f.Type, Category: "prod_release",
				Target:  targetLabel,
				Summary: fmt.Sprintf("撤销 %s 生产发布权限（范围：%s）", targetLabel, scopeText),
				Reason:  strings.TrimSpace(p.Reason),
				Proj:    proj,
				Detail: map[string]any{
					"targetType": strings.TrimSpace(p.TargetType),
					"targetId":   strings.TrimSpace(p.TargetID),
					"targetName": targetName,
					"role":       role,
					"proj":       proj,
				},
			})

		case FactOpsMemberUpdated:
			var p OpsMemberFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			id := strings.TrimSpace(p.ID)
			if id == "" {
				continue
			}
			if p.By != "" {
				actor = p.By
			}
			if p.At != "" {
				at = p.At
			}
			prev, existed := membersByID[id]
			m := OpsMember{
				ID:        id,
				Name:      strings.TrimSpace(p.Name),
				Role:      strings.TrimSpace(p.Role),
				Note:      strings.TrimSpace(p.Note),
				UpdatedBy: actor,
				UpdatedAt: at,
				Seq:       f.Seq,
			}
			membersByID[id] = m
			targetLabel := opsTargetLabel("member", m.ID, m.Name, m.Role)
			summary := fmt.Sprintf("新增成员 %s，分配角色 %s", m.Name, m.Role)
			if existed {
				prevRole := p.PrevRole
				if prevRole == "" {
					prevRole = prev.Role
				}
				if prevRole != "" && prevRole != m.Role {
					summary = fmt.Sprintf("调整成员 %s 角色：%s → %s", m.Name, prevRole, m.Role)
				} else {
					summary = fmt.Sprintf("更新成员 %s（角色 %s）", m.Name, m.Role)
				}
			}
			v.History = append(v.History, OpsAuditEntry{
				Seq: f.Seq, At: at, Actor: actor, Type: f.Type, Category: "member",
				Target:  targetLabel,
				Summary: summary,
				Reason:  m.Note,
				Detail: map[string]any{
					"id":       m.ID,
					"name":     m.Name,
					"role":     m.Role,
					"prevRole": prev.Role,
				},
			})

		case FactOpsMemberRemoved:
			var p OpsMemberFact
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			id := strings.TrimSpace(p.ID)
			if id == "" {
				continue
			}
			if p.By != "" {
				actor = p.By
			}
			if p.At != "" {
				at = p.At
			}
			prev := membersByID[id]
			delete(membersByID, id)
			name := strings.TrimSpace(p.Name)
			if name == "" {
				name = prev.Name
			}
			role := strings.TrimSpace(p.Role)
			if role == "" {
				role = prev.Role
			}
			targetLabel := opsTargetLabel("member", id, name, role)
			v.History = append(v.History, OpsAuditEntry{
				Seq: f.Seq, At: at, Actor: actor, Type: f.Type, Category: "member",
				Target:  targetLabel,
				Summary: fmt.Sprintf("移除成员 %s（原角色 %s）", name, role),
				Reason:  strings.TrimSpace(p.Note),
				Detail: map[string]any{
					"id":   id,
					"name": name,
					"role": role,
				},
			})
		}
	}

	for _, g := range grantsByKey {
		// 成员已被移除后，挂在该成员上的授权不再视作有效授权，防止离场成员残留生产发布权限。
		if g.TargetType == "member" {
			m, ok := membersByID[g.TargetID]
			if !ok {
				continue
			}
			// 成员调岗后同步反映其当前角色。
			g.Role = m.Role
			if m.Name != "" {
				g.TargetName = m.Name
			}
		}
		v.ProdGrants = append(v.ProdGrants, g)
	}
	sort.Slice(v.ProdGrants, func(i, j int) bool {
		if v.ProdGrants[i].Seq != v.ProdGrants[j].Seq {
			return v.ProdGrants[i].Seq > v.ProdGrants[j].Seq
		}
		return prodGrantKey(v.ProdGrants[i].TargetType, v.ProdGrants[i].TargetID, v.ProdGrants[i].Proj) <
			prodGrantKey(v.ProdGrants[j].TargetType, v.ProdGrants[j].TargetID, v.ProdGrants[j].Proj)
	})

	for _, m := range membersByID {
		v.Members = append(v.Members, m)
	}
	sort.Slice(v.Members, func(i, j int) bool {
		if v.Members[i].Role != v.Members[j].Role {
			return v.Members[i].Role < v.Members[j].Role
		}
		return v.Members[i].ID < v.Members[j].ID
	})

	// 审计历史按最新在前展示。
	slices.Reverse(v.History)
	return v, nil
}

// HasProdRelease 判定指定角色在给定项目下是否拥有生效的生产发布单独授权。
//
// 匹配顺序：
//  1. 角色级授权（全局或匹配该项目）；
//  2. 在册成员级授权（成员当前仍属于该角色，且范围为全局或匹配该项目）。
//
// 无任何匹配授权时返回 false，绝不默认放行。
func (v *OpsAuthView) HasProdRelease(role, proj string) (bool, *OpsProdGrant) {
	if v == nil || strings.TrimSpace(role) == "" {
		return false, nil
	}
	role = strings.TrimSpace(role)
	proj = strings.TrimSpace(proj)
	for i := range v.ProdGrants {
		g := &v.ProdGrants[i]
		if g.Proj != "" && g.Proj != proj {
			continue
		}
		if g.TargetType == "role" && g.TargetID == role {
			cp := *g
			return true, &cp
		}
	}
	for i := range v.ProdGrants {
		g := &v.ProdGrants[i]
		if g.Proj != "" && g.Proj != proj {
			continue
		}
		if g.TargetType == "member" && g.Role == role {
			cp := *g
			return true, &cp
		}
	}
	return false, nil
}

// HasActiveGrant 检查某个精确的 (targetType, targetID, proj) 授权条目是否处于生效状态。
func (v *OpsAuthView) HasActiveGrant(targetType, targetID, proj string) (OpsProdGrant, bool) {
	if v == nil {
		return OpsProdGrant{}, false
	}
	want := prodGrantKey(targetType, targetID, proj)
	for _, g := range v.ProdGrants {
		if prodGrantKey(g.TargetType, g.TargetID, g.Proj) == want {
			return g, true
		}
	}
	return OpsProdGrant{}, false
}

// MemberByID 返回指定 ID 的在册成员。
func (v *OpsAuthView) MemberByID(id string) (OpsMember, bool) {
	if v == nil {
		return OpsMember{}, false
	}
	for _, m := range v.Members {
		if m.ID == id {
			return m, true
		}
	}
	return OpsMember{}, false
}

func opsTargetLabel(targetType, targetID, targetName, role string) string {
	if targetType == "role" {
		return "角色 " + targetID
	}
	if targetName != "" && role != "" {
		return fmt.Sprintf("成员 %s（%s · %s）", targetName, targetID, role)
	}
	if targetName != "" {
		return fmt.Sprintf("成员 %s（%s）", targetName, targetID)
	}
	return "成员 " + targetID
}

func normalizeStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
