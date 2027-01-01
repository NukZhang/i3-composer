package store

import "encoding/json"

// EnvMiddlewareConfig 仅包含可公开的连接信息。敏感字段只存在于加密存储。
type EnvMiddlewareConfig struct {
	Env            string   `json:"env,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	Host           string   `json:"host,omitempty"`
	Port           int      `json:"port,omitempty"`
	Database       string   `json:"database,omitempty"`
	Username       string   `json:"username,omitempty"`
	SSLMode        string   `json:"sslMode,omitempty"`
	SchemaPrefix   string   `json:"schemaPrefix,omitempty"`
	Dialect        string   `json:"dialect,omitempty"`
	RetentionDays  int      `json:"retentionDays,omitempty"`
	BrokerURL      string   `json:"brokerUrl,omitempty"`
	HTTPAPIURL     string   `json:"httpApiUrl,omitempty"`
	ClientIDPrefix string   `json:"clientIdPrefix,omitempty"`
	Topics         []string `json:"topics,omitempty"`
	Endpoint       string   `json:"endpoint,omitempty"`
	Bucket         string   `json:"bucket,omitempty"`
	Region         string   `json:"region,omitempty"`
	UseSSL         bool     `json:"useSSL,omitempty"`
	AccessKey      string   `json:"accessKey,omitempty"`
	DB             int      `json:"db,omitempty"`
	EnableTLS      bool     `json:"enableTLS,omitempty"`
	CredentialID   string   `json:"credentialId,omitempty"`
	CredentialMask string   `json:"credentialMask,omitempty"`
	By             string   `json:"by,omitempty"`
	At             string   `json:"at,omitempty"`
}

// ProjectEnvMiddlewares 按账本顺序覆盖，删除只影响同环境的同类连接。
func ProjectEnvMiddlewares(facts []Fact) map[string]map[string]EnvMiddlewareConfig {
	out := make(map[string]map[string]EnvMiddlewareConfig)
	for _, f := range facts {
		if f.Type != FactEnvMiddlewareSaved && f.Type != FactEnvMiddlewareRemoved {
			continue
		}
		var cfg EnvMiddlewareConfig
		if json.Unmarshal(f.Payload, &cfg) != nil || cfg.Env == "" || cfg.Kind == "" {
			continue
		}
		if f.Type == FactEnvMiddlewareRemoved {
			delete(out[cfg.Env], cfg.Kind)
			if len(out[cfg.Env]) == 0 {
				delete(out, cfg.Env)
			}
			continue
		}
		if out[cfg.Env] == nil {
			out[cfg.Env] = make(map[string]EnvMiddlewareConfig)
		}
		out[cfg.Env][cfg.Kind] = cfg
	}
	return out
}
