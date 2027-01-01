package store

import "encoding/json"

type GatewayRecord struct {
	ProjectID    string   `json:"projectId"`
	Env          string   `json:"env"`
	Mode         string   `json:"mode"`
	Namespace    string   `json:"namespace,omitempty"`
	BundleDigest string   `json:"bundleDigest"`
	RouteCount   int      `json:"routeCount"`
	AuthMode     string   `json:"authMode"`
	Slugs        []string `json:"slugs"`
	By           string   `json:"by"`
	At           string   `json:"at"`
}

type GatewayState struct {
	Latest  *GatewayRecord  `json:"latest"`
	History []GatewayRecord `json:"history"`
}

// 以追加顺序为准，回滚也是一次生效，不根据客户端时间重新排序。
func ProjectGatewayState(facts []Fact, project, env, mode string) (GatewayState, error) {
	var state GatewayState
	for _, f := range facts {
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return GatewayState{}, err
			}
			if p.ID == project {
				state = GatewayState{}
			}
			continue
		}
		if f.Type != FactGatewayReconciled && f.Type != FactGatewayRolledBack {
			continue
		}
		var v GatewayRecord
		if err := json.Unmarshal(f.Payload, &v); err != nil {
			return GatewayState{}, err
		}
		if v.ProjectID != project || env != "" && v.Env != env || mode != "" && v.Mode != mode {
			continue
		}
		state.History = append(state.History, v)
		state.Latest = &v
	}
	return state, nil
}
