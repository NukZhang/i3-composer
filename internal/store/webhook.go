package store

import "encoding/json"

// GitWebhookConfig 只引用密文。轮换使用新的引用，避免未落账的密钥提前生效。
type GitWebhookConfig struct {
	AutoCreateItems bool     `json:"autoCreateItems,omitempty"`
	ID              string   `json:"id"`
	Provider        string   `json:"provider"`
	ProjectID       string   `json:"projectId,omitempty"`
	UnitID          string   `json:"unitId,omitempty"`
	Repo            string   `json:"repo,omitempty"`
	Events          []string `json:"events"`
	SecretID        string   `json:"secretId"`
	SecretMask      string   `json:"secretMask"`
	At              string   `json:"at"`
	By              string   `json:"by"`
	Revoked         bool     `json:"revoked,omitempty"`
}

// GitWebhookDelivery 只记录标量，禁止把原始请求或 Issue 正文写入审计账本。
type GitWebhookDelivery struct {
	DeliveryID   string `json:"deliveryId"`
	Kind         string `json:"kind"`
	Repo         string `json:"repo"`
	Branch       string `json:"branch,omitempty"`
	SHA          string `json:"sha,omitempty"`
	ReviewNumber string `json:"reviewNumber,omitempty"`
	IssueNumber  string `json:"issueNumber,omitempty"`
	Actor        string `json:"actor,omitempty"`
	Status       string `json:"status"`
}

func ProjectGitWebhooks(facts []Fact) (map[string]GitWebhookConfig, error) {
	out := make(map[string]GitWebhookConfig)
	for _, fact := range facts {
		if fact.Type != FactWebhookConfigured && fact.Type != FactWebhookRevoked {
			continue
		}
		var cfg GitWebhookConfig
		if err := json.Unmarshal(fact.Payload, &cfg); err != nil {
			return nil, err
		}
		old, ok := out[cfg.ID]
		if cfg.ID == "" || old.Revoked {
			continue
		}
		if fact.Type == FactWebhookRevoked {
			if !ok {
				continue
			}
			old.Revoked = true
			cfg = old
		}
		out[cfg.ID] = cfg
	}
	return out, nil
}
