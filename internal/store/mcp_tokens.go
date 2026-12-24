package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MCP 访问令牌（Gitee #IL367H / #IL5Q0M）。
//
// 一条令牌对应一个「MCP 连接」：WorkBuddy 在客户机上用这把令牌出站连到锦程的 /mcp。
// 默认签发平台级全项目令牌（scope="all"），同时向下兼容历史单项目令牌（scope="project"）。
// 账本只记令牌的**元数据**——id、作用域、绑定项目（单项目时）、备注、掩码、创建人、时间、吊销状态；
// 令牌与它的 SHA-256 摘要都不在这里（摘要落在状态存储里，见 bff 的 mcpTokenIndex）。
//
// 为什么摘要也不进账本：账本是可导出、可审计的全文。摘要虽然不是明文，
// 但把「用来验凭据的那份值」放进公开账本，等于给离线爆破留了一份对照物；
// 账本只回答「谁在什么时候发了一把什么范围/掩码的令牌、后来吊销了没有」。
const (
	FactMCPTokenIssued  = "mcp.token.issued"
	FactMCPTokenRevoked = "mcp.token.revoked"

	// MCPTokenScopeAll 表示平台级全项目令牌（默认签发类型）。
	MCPTokenScopeAll = "all"
	// MCPTokenScopeProject 表示单项目受限令牌（兼容存量旧令牌，也支持按需受限签发）。
	MCPTokenScopeProject = "project"
)

// MCPToken 是一把 MCP 访问令牌的登记（永远不含明文与摘要）。
type MCPToken struct {
	ID string `json:"id"`
	// Scope 定义令牌的项目权限边界："all"（平台级全项目）| "project"（单项目受限）。
	// 存量账本无此字段时，投影自动归一化：Proj != "" 视为 "project"，否则 "all"。
	Scope string `json:"scope,omitempty"`
	// Proj 仅在 Scope=="project" 时保存绑定项目 ID；Scope=="all" 时为空串。
	// 保留 json:"proj,omitempty" 兼容历史事实与 ops 审计读取。
	Proj string `json:"proj,omitempty"`
	// Label 是给人看的令牌备注/持有人标签（如「张三 · MacBook」），最多 40 字。
	Label string `json:"label,omitempty"`

	// 演进预留字段（本期不开放配置界面，空值不序列化，保证旧账本字节兼容）：
	// AllowedProjects 预留多项目白名单；OwnerID 预留企业用户身份；Capabilities 预留按模块授权（brd/prd/ad/at）。
	AllowedProjects []string `json:"allowedProjects,omitempty"`
	OwnerID         string   `json:"ownerId,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`

	// Mask 只露头尾各 4 位，页面用它辨认是哪一把，不泄露可用内容。
	Mask string `json:"mask"`
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"`

	Revoked   bool   `json:"revoked,omitempty"`
	RevokedBy string `json:"revokedBy,omitempty"`
	RevokedAt string `json:"revokedAt,omitempty"`
}

// EffectiveScope 归一化新旧令牌的作用域：显式声明优先；历史缺省时按 Proj 是否非空推导。
func (t MCPToken) EffectiveScope() string {
	switch strings.TrimSpace(t.Scope) {
	case MCPTokenScopeAll:
		return MCPTokenScopeAll
	case MCPTokenScopeProject:
		return MCPTokenScopeProject
	default:
		if strings.TrimSpace(t.Proj) != "" {
			return MCPTokenScopeProject
		}
		return MCPTokenScopeAll
	}
}

// IsAllProjects 报告该令牌是否为平台级全项目令牌。
func (t MCPToken) IsAllProjects() bool {
	return t.EffectiveScope() == MCPTokenScopeAll
}

// AllowsProject 判定该令牌自身边界是否允许访问指定项目（不含项目存在性/归档检查）。
func (t MCPToken) AllowsProject(projectID string) bool {
	projectID = strings.TrimSpace(projectID)
	if t.Revoked || projectID == "" {
		return false
	}
	if t.IsAllProjects() {
		if len(t.AllowedProjects) == 0 {
			return true
		}
		for _, allowed := range t.AllowedProjects {
			if strings.TrimSpace(allowed) == projectID {
				return true
			}
		}
		return false
	}
	return t.Proj != "" && t.Proj == projectID
}

// MCPTokensView 是令牌事实的投影。顺序按签发顺序固定，吊销不改变次序。
type MCPTokensView struct {
	Seq  int        `json:"seq"`
	List []MCPToken `json:"tokens"`
}

// ProjectMCPTokens 重放令牌事实，可按项目过滤（proj 为空表示全部项目）。
//
// 载荷解不开按账本损坏处理，与其它投影一致：宁可报错，也不把读坏的事实当成「没发过令牌」。
func ProjectMCPTokens(facts []Fact, proj string) (*MCPTokensView, error) {
	v := &MCPTokensView{Seq: len(facts), List: []MCPToken{}}
	index := map[string]int{}
	for _, f := range facts {
		switch f.Type {
		case FactMCPTokenIssued:
			var t MCPToken
			if err := json.Unmarshal(f.Payload, &t); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if t.ID == "" {
				continue
			}
			t.Proj = strings.TrimSpace(t.Proj)
			t.Label = strings.TrimSpace(t.Label)
			t.Scope = t.EffectiveScope()
			if t.Scope == MCPTokenScopeAll {
				t.Proj = ""
			}
			if t.By == "" {
				t.By = f.Actor
			}
			if t.At == "" {
				t.At = f.At
			}
			// 轮换是同一个 id 上的新签发：覆盖展示字段，不追加第二行——
			// 否则列表里同一把令牌出现两行，吊销只标中其中一行，另一行看起来仍然有效。
			if i, ok := index[t.ID]; ok {
				prev := v.List[i]
				if t.Label == "" {
					t.Label = prev.Label
				}
				if len(t.AllowedProjects) == 0 && len(prev.AllowedProjects) > 0 {
					t.AllowedProjects = prev.AllowedProjects
				}
				if t.OwnerID == "" {
					t.OwnerID = prev.OwnerID
				}
				if len(t.Capabilities) == 0 && len(prev.Capabilities) > 0 {
					t.Capabilities = prev.Capabilities
				}
				v.List[i] = t
				v.List[i].Revoked, v.List[i].RevokedBy, v.List[i].RevokedAt = prev.Revoked, prev.RevokedBy, prev.RevokedAt
				continue
			}
			index[t.ID] = len(v.List)
			v.List = append(v.List, t)
		case FactMCPTokenRevoked:
			var p struct {
				ID        string `json:"id"`
				RevokedBy string `json:"revokedBy"`
				RevokedAt string `json:"revokedAt"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			i, ok := index[p.ID]
			if !ok {
				continue
			}
			v.List[i].Revoked = true
			v.List[i].RevokedBy = p.RevokedBy
			v.List[i].RevokedAt = p.RevokedAt
			if v.List[i].RevokedBy == "" {
				v.List[i].RevokedBy = f.Actor
			}
			if v.List[i].RevokedAt == "" {
				v.List[i].RevokedAt = f.At
			}
		}
	}
	if proj != "" {
		kept := make([]MCPToken, 0, len(v.List))
		for _, t := range v.List {
			if t.Proj == proj {
				kept = append(kept, t)
			}
		}
		v.List = kept
	}
	return v, nil
}

// ActiveMCPTokens 返回未吊销的令牌（签发顺序）；proj 非空时按绑定项目过滤，为空返回全部有效令牌。
func (v *MCPTokensView) ActiveMCPTokens(proj string) []MCPToken {
	out := make([]MCPToken, 0, len(v.List))
	for _, t := range v.List {
		if t.Revoked {
			continue
		}
		if proj != "" && t.Proj != proj {
			continue
		}
		out = append(out, t)
	}
	return out
}

// MCPTokenByID 取一把令牌；不存在返回 false。
func (v *MCPTokensView) MCPTokenByID(id string) (MCPToken, bool) {
	id = strings.TrimSpace(id)
	for _, t := range v.List {
		if t.ID == id {
			return t, true
		}
	}
	return MCPToken{}, false
}