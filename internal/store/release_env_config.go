package store

import (
	"encoding/json"
	"sort"
)

type EnvRegistryConfig struct {
	URL       string `json:"url,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}
type EnvGatewayConfig struct {
	Provider   string `json:"provider,omitempty"`
	AdminURL   string `json:"adminUrl,omitempty"`
	PortalHost string `json:"portalHost,omitempty"`
}
type ReleaseEnvConfig struct {
	ID                 string            `json:"id"`
	ProjectID          string            `json:"projectId"`
	Name               string            `json:"name"`
	Tier               string            `json:"tier"`
	Order              int               `json:"order"`
	DeployMode         string            `json:"deployMode"`
	Endpoint           string            `json:"endpoint,omitempty"`
	Namespace          string            `json:"namespace,omitempty"`
	CredentialID       string            `json:"credentialId,omitempty"`
	CredentialMask     string            `json:"credentialMask,omitempty"`
	Registry           EnvRegistryConfig `json:"registry,omitempty"`
	Gateway            EnvGatewayConfig  `json:"gateway,omitempty"`
	MiddlewareBindings map[string]string `json:"middlewareBindings,omitempty"`
	PublicDomain       string            `json:"publicDomain,omitempty"`
	InternalBaseURL    string            `json:"internalBaseUrl,omitempty"`
	Disabled           bool              `json:"disabled,omitempty"`
}

func (e ReleaseEnvConfig) Production() bool { return e.Tier == "prod" || e.Name == "生产" }

type ReleaseEnvConfigsView struct {
	Seq  int                `json:"seq"`
	Envs []ReleaseEnvConfig `json:"envs"`
}

// 禁用行也保留。全禁用项目不能因有效列表为空而恢复旧环境。
func ProjectReleaseEnvConfigs(facts []Fact, project string) (*ReleaseEnvConfigsView, error) {
	v := &ReleaseEnvConfigsView{Seq: len(facts), Envs: []ReleaseEnvConfig{}}
	index := map[string]int{}
	for _, f := range facts {
		if f.Type == FactProjectDeleted {
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, err
			}
			if p.ID == project {
				v.Envs = []ReleaseEnvConfig{}
				index = map[string]int{}
			}
			continue
		}
		if f.Type != FactReleaseEnvSaved && f.Type != FactReleaseEnvDisabled {
			continue
		}
		var e ReleaseEnvConfig
		if err := json.Unmarshal(f.Payload, &e); err != nil {
			return nil, err
		}
		if e.ProjectID != project || e.ID == "" {
			continue
		}
		i, ok := index[e.ID]
		if f.Type == FactReleaseEnvDisabled {
			if ok {
				v.Envs[i].Disabled = true
			}
			continue
		}
		if ok {
			v.Envs[i] = e
		} else {
			index[e.ID] = len(v.Envs)
			v.Envs = append(v.Envs, e)
		}
	}
	sort.Slice(v.Envs, func(i, j int) bool {
		a, b := v.Envs[i], v.Envs[j]
		if a.Order == b.Order {
			return a.ID < b.ID
		}
		return a.Order < b.Order
	})
	return v, nil
}

type GatewaySyncReceipt struct {
	PublicPreviewURL   string            `json:"publicPreviewUrl,omitempty"`
	InternalPreviewURL string            `json:"internalPreviewUrl,omitempty"`
	UnitPublicURLs     map[string]string `json:"unitPublicUrls,omitempty"`
	UnitInternalURLs   map[string]string `json:"unitInternalUrls,omitempty"`
	RouteIDs           []string          `json:"routeIds"`
}
type ReleaseGatewaySynced struct {
	ID   string `json:"id"`
	Proj string `json:"proj"`
	GatewaySyncReceipt
}
