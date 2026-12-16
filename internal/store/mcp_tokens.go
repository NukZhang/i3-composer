package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MCP 访问令牌（Gitee #IL367H）。
//
// 一条令牌对应一个「MCP 连接」：WorkBuddy 在客户机上用这把令牌出站连到锦程的 /mcp。
// 账本只记令牌的**元数据**——id、绑定项目、掩码、创建人、时间、吊销状态；
// 令牌与它的 SHA-256 摘要都不在这里（摘要落在状态存储里，见 bff 的 mcpTokenIndex）。
//
// 为什么摘要也不进账本：账本是可导出、可审计的全文。摘要虽然不是明文，
// 但把「用来验凭据的那份值」放进公开账本，等于给离线爆破留了一份对照物；
// 账本只回答「谁在什么时候给哪个项目发了一把什么掩码的令牌、后来吊销了没有」。
const (
	FactMCPTokenIssued  = "mcp.token.issued"
	FactMCPTokenRevoked = "mcp.token.revoked"
)

// MCPToken 是一把 MCP 访问令牌的登记（永远不含明文与摘要）。
type MCPToken struct {
	ID   string `json:"id"`
	Proj string `json:"proj"`
	// Mask 只露头尾各 4 位，页面用它辨认是哪一把，不泄露可用内容。
	Mask string `json:"mask"`
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"`

	Revoked   bool   `json:"revoked,omitempty"`
	RevokedBy string `json:"revokedBy,omitempty"`
	RevokedAt string `json:"revokedAt,omitempty"`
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
			if t.By == "" {
				t.By = f.Actor
			}
			if t.At == "" {
				t.At = f.At
			}
			// 轮换是同一个 id 上的新签发：覆盖展示字段，不追加第二行——
			// 否则列表里同一把令牌出现两行，吊销只标中其中一行，另一行看起来仍然有效。
			if i, ok := index[t.ID]; ok {
				revoked, revokedBy, revokedAt := v.List[i].Revoked, v.List[i].RevokedBy, v.List[i].RevokedAt
				v.List[i] = t
				v.List[i].Revoked, v.List[i].RevokedBy, v.List[i].RevokedAt = revoked, revokedBy, revokedAt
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

// ActiveMCPTokens 返回某个项目下未吊销的令牌（签发顺序）。
func (v *MCPTokensView) ActiveMCPTokens(proj string) []MCPToken {
	out := make([]MCPToken, 0, len(v.List))
	for _, t := range v.List {
		if t.Proj == proj && !t.Revoked {
			out = append(out, t)
		}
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