package store

import (
	"encoding/json"
	"fmt"
)

// 通用连接器（Gitee #IL2RJ7）：登记一个外部系统，凭据只留引用，能力只声明不保证。
//
// 三条事实只追加、都可从零重建投影：
//   - connector.registered  首次登记（名称、类型、Base URL、凭据 id、掩码、能力、路径覆盖）；
//   - connector.updated     编辑（后一条覆盖前一条的登记字段，停用状态不因此复活）；
//   - connector.disabled    停用（登记本身仍可读，页面标「已停用」，不物理删除）。
//   - connector.tested      一次真实的连通性检查结果（成功/失败、原因原文）。
//
// 为什么凭据只存 id + 掩码：密文由 internal/gitcred 的 AES-GCM 写进 Dapr 状态存储，
// 账本是公开可审计的（哈希链、可导出），一旦出现明文就再也收不回来。
// 这条事实里永远没有 token 字段——BFF 的写入路径也不接受把它塞进 payload 之外的任何位置。
const (
	FactConnectorRegistered = "connector.registered"
	FactConnectorUpdated    = "connector.updated"
	FactConnectorDisabled   = "connector.disabled"
	FactConnectorTested     = "connector.tested"
)

// Connector 是一条连接器登记（可进账本，永远不含明文凭据）。
type Connector struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"` // workbuddy | http
	BaseURL string `json:"baseUrl"`
	// CredentialID 指向 internal/gitcred 加密保存的那份凭据；Mask 是它的掩码。
	CredentialID   string `json:"credentialId,omitempty"`
	CredentialMask string `json:"credentialMask,omitempty"`
	// Capabilities 是声明支持的能力（brd.read / issues.read / status.write）。
	// 声明不等于接通：每个能力的真实接入状态由页面按口径标注。
	Capabilities []string `json:"capabilities"`
	// PullPath / TestPath 覆盖默认接口路径；留空走内置默认或环境变量。
	PullPath string `json:"pullPath,omitempty"`
	TestPath string `json:"testPath,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	By       string `json:"by,omitempty"`
	At       string `json:"at,omitempty"`
}

// ConnectorHealth 是最近一次连通性检查与最近一次成功/失败时间。
//
// 分开记「最近成功」与「最近失败」：只记最后一次结果时，一次成功会把之前的
// 失败时间抹掉，事后说不清「这个连接器是不是一直不稳」。
type ConnectorHealth struct {
	LastTestAt    string `json:"lastTestAt,omitempty"`
	LastTestOK    bool   `json:"lastTestOk"`
	LastError     string `json:"lastError,omitempty"`
	LastSuccessAt string `json:"lastSuccessAt,omitempty"`
	LastFailureAt string `json:"lastFailureAt,omitempty"`
}

// ConnectorTest 是一次连通性检查的落账内容。
type ConnectorTest struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	At    string `json:"at"`
	By    string `json:"by,omitempty"`
	Error string `json:"error,omitempty"`
	// Path 是这次探测实际用的路径，回执与账本都带上，免得人猜「探的是哪儿」。
	Path string `json:"path,omitempty"`
}

// ConnectorRow 是投影里的一条连接器：登记 + 由测试事实派生的健康状态。
type ConnectorRow struct {
	Connector
	Health ConnectorHealth `json:"health"`
}

// ConnectorsView 是连接器事实的投影。
type ConnectorsView struct {
	Seq  int            `json:"seq"`
	List []ConnectorRow `json:"connectors"`
}

// ProjectConnectors 重放连接器事实。
//
// 登记顺序按首次登记固定（后到的编辑不改变次序）；已停用的仍列出——
// 「停用了」和「没登记过」是两件事，页面分别显示。
// 载荷解不开按账本损坏处理，与其它投影一致。
func ProjectConnectors(facts []Fact) (*ConnectorsView, error) {
	v := &ConnectorsView{Seq: len(facts), List: []ConnectorRow{}}
	index := map[string]int{}
	for _, f := range facts {
		switch f.Type {
		case FactConnectorRegistered, FactConnectorUpdated:
			var c Connector
			if err := json.Unmarshal(f.Payload, &c); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if c.ID == "" {
				continue
			}
			if i, ok := index[c.ID]; ok {
				disabled := v.List[i].Disabled
				health := v.List[i].Health
				v.List[i] = ConnectorRow{Connector: c, Health: health}
				// 编辑不复活一个已停用的连接器：停用是后一条事实，编辑只改登记字段。
				v.List[i].Disabled = disabled || c.Disabled
			} else {
				index[c.ID] = len(v.List)
				v.List = append(v.List, ConnectorRow{Connector: c})
			}
		case FactConnectorDisabled:
			var p struct {
				ID string `json:"id"`
				By string `json:"by"`
				At string `json:"at"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if i, ok := index[p.ID]; ok {
				v.List[i].Disabled = true
			}
		case FactConnectorTested:
			var t ConnectorTest
			if err := json.Unmarshal(f.Payload, &t); err != nil {
				return nil, fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			i, ok := index[t.ID]
			if !ok {
				continue
			}
			h := &v.List[i].Health
			h.LastTestAt, h.LastTestOK = t.At, t.OK
			if t.OK {
				h.LastSuccessAt, h.LastError = t.At, ""
			} else {
				h.LastFailureAt, h.LastError = t.At, t.Error
			}
		}
	}
	return v, nil
}

// ConnectorByID 在投影里按 id 找连接器。
func (v *ConnectorsView) ConnectorByID(id string) (ConnectorRow, bool) {
	if v == nil {
		return ConnectorRow{}, false
	}
	for _, c := range v.List {
		if c.ID == id {
			return c, true
		}
	}
	return ConnectorRow{}, false
}
