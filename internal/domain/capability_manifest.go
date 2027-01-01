package domain

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"reflect"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

type CapabilityManifestRecord struct {
	Manifest CapabilityManifest `json:"manifest"`
}

type ManifestObservability struct {
	MetricsPath string `json:"metricsPath,omitempty" yaml:"metricsPath,omitempty"`
	MetricsPort int    `json:"metricsPort,omitempty" yaml:"metricsPort,omitempty"`
}

type CapabilityManifest struct {
	Observability *ManifestObservability `json:"observability,omitempty" yaml:"observability,omitempty"`
	APIVersion    string                 `json:"apiVersion" yaml:"apiVersion"`
	Kind          string                 `json:"kind" yaml:"kind"`
	Metadata      ManifestMetadata       `json:"metadata" yaml:"metadata"`
	Runtime       ManifestRuntime        `json:"runtime,omitempty" yaml:"runtime,omitempty"`
	AgentSlot     *ManifestAgentSlot     `json:"agentSlot,omitempty" yaml:"agentSlot,omitempty"`
	NorthSouth    ManifestNorthSouth     `json:"northSouth" yaml:"northSouth"`
	EastWest      ManifestEastWest       `json:"eastWest,omitempty" yaml:"eastWest,omitempty"`
	Middlewares   ManifestMiddlewares    `json:"middlewares,omitempty" yaml:"middlewares,omitempty"`
	Portal        ManifestPortal         `json:"portal,omitempty" yaml:"portal,omitempty"`
	// 仅迁移工具保留旧模板的构建与集成信息，原文不随清单入账。
	LegacyYAML string `json:"-" yaml:"-"`
}

type ManifestMetadata struct {
	ID        string `json:"id" yaml:"id"`
	Slug      string `json:"slug" yaml:"slug"`
	Name      string `json:"name" yaml:"name"`
	Version   string `json:"version" yaml:"version"`
	AssetKind string `json:"assetKind" yaml:"assetKind"`
}

type ManifestRuntime struct {
	Port       int    `json:"port,omitempty" yaml:"port,omitempty"`
	HealthPath string `json:"healthPath,omitempty" yaml:"healthPath,omitempty"`
	DaprAppID  string `json:"daprAppId,omitempty" yaml:"daprAppId,omitempty"`
	Protocol   string `json:"protocol,omitempty" yaml:"protocol,omitempty"`
}

type ManifestAgentSlot struct {
	SSEPath         string   `json:"ssePath" yaml:"ssePath"`
	A2ACapabilities []string `json:"a2aCapabilities" yaml:"a2aCapabilities"`
	AllowedPbcTools []string `json:"allowedPbcTools" yaml:"allowedPbcTools"`
	HighRiskPolicy  string   `json:"highRiskPolicy" yaml:"highRiskPolicy"`
	MaxStepsPerTurn int      `json:"maxStepsPerTurn" yaml:"maxStepsPerTurn"`
	ModelTierRef    string   `json:"modelTierRef" yaml:"modelTierRef"`
}

type ManifestNorthSouth struct {
	Prefix      string             `json:"prefix" yaml:"prefix"`
	AuthProfile string             `json:"authProfile" yaml:"authProfile"`
	Rewrite     *ManifestRewrite   `json:"rewrite,omitempty" yaml:"rewrite,omitempty"`
	RateLimit   *ManifestRateLimit `json:"rateLimit,omitempty" yaml:"rateLimit,omitempty"`
	Routes      []ManifestRoute    `json:"routes" yaml:"routes"`
}

type ManifestRewrite struct {
	StripPrefix    bool   `json:"stripPrefix" yaml:"stripPrefix"`
	UpstreamPrefix string `json:"upstreamPrefix" yaml:"upstreamPrefix"`
}

type ManifestRateLimit struct {
	Count         int `json:"count" yaml:"count"`
	TimeWindowSec int `json:"timeWindowSec" yaml:"timeWindowSec"`
	Burst         int `json:"burst,omitempty" yaml:"burst,omitempty"`
}

type ManifestRoute struct {
	ID           string `json:"id" yaml:"id"`
	Method       string `json:"method" yaml:"method"`
	ExternalPath string `json:"externalPath" yaml:"externalPath"`
	InternalPath string `json:"internalPath" yaml:"internalPath"`
	SSE          bool   `json:"sse,omitempty" yaml:"sse,omitempty"`
	Public       bool   `json:"public,omitempty" yaml:"public,omitempty"`
	TimeoutMS    int    `json:"timeoutMs,omitempty" yaml:"timeoutMs,omitempty"`
}

type ManifestEastWest struct {
	ServiceInvocation ManifestInvocation `json:"serviceInvocation,omitempty" yaml:"serviceInvocation,omitempty"`
	Pubsub            ManifestPubSub     `json:"pubsub,omitempty" yaml:"pubsub,omitempty"`
}

type ManifestInvocation struct {
	ExportedMethods []string             `json:"exportedMethods,omitempty" yaml:"exportedMethods,omitempty"`
	Dependencies    []ManifestDependency `json:"dependencies,omitempty" yaml:"dependencies,omitempty"`
}

type ManifestDependency struct {
	TargetAppID string `json:"targetAppId" yaml:"targetAppId"`
	Method      string `json:"method" yaml:"method"`
	TimeoutMS   int    `json:"timeoutMs,omitempty" yaml:"timeoutMs,omitempty"`
	MaxRetries  int    `json:"maxRetries,omitempty" yaml:"maxRetries,omitempty"`
}

type ManifestPubSub struct {
	Component  string              `json:"component,omitempty" yaml:"component,omitempty"`
	Publishes  []ManifestPublish   `json:"publishes,omitempty" yaml:"publishes,omitempty"`
	Subscribes []ManifestSubscribe `json:"subscribes,omitempty" yaml:"subscribes,omitempty"`
}

type ManifestPublish struct {
	Topic          string `json:"topic" yaml:"topic"`
	IdempotencyKey string `json:"idempotencyKey" yaml:"idempotencyKey"`
	SchemaRef      string `json:"schemaRef,omitempty" yaml:"schemaRef,omitempty"`
}

type ManifestSubscribe struct {
	Topic               string `json:"topic" yaml:"topic"`
	Route               string `json:"route" yaml:"route"`
	ConsumerGroup       string `json:"consumerGroup" yaml:"consumerGroup"`
	DeadLetterTopic     string `json:"deadLetterTopic,omitempty" yaml:"deadLetterTopic,omitempty"`
	MaxRetries          int    `json:"maxRetries,omitempty" yaml:"maxRetries,omitempty"`
	IdempotencyRequired bool   `json:"idempotencyRequired,omitempty" yaml:"idempotencyRequired,omitempty"`
	ExternalProducer    bool   `json:"externalProducer,omitempty" yaml:"externalProducer,omitempty"`
}

type ManifestMiddlewares struct {
	Postgres      *ManifestPostgres      `json:"postgres,omitempty" yaml:"postgres,omitempty"`
	Timeseries    string                 `json:"timeseries,omitempty" yaml:"timeseries,omitempty"`
	MQTT          *ManifestMQTT          `json:"mqtt,omitempty" yaml:"mqtt,omitempty"`
	ObjectStorage *ManifestObjectStorage `json:"objectStorage,omitempty" yaml:"objectStorage,omitempty"`
	Redis         *ManifestRedis         `json:"redis,omitempty" yaml:"redis,omitempty"`
}

type ManifestPostgres struct {
	Dialect    string   `json:"dialect" yaml:"dialect"`
	Extensions []string `json:"extensions,omitempty" yaml:"extensions,omitempty"`
	RLSReady   bool     `json:"rlsReady,omitempty" yaml:"rlsReady,omitempty"`
}

type ManifestMQTT struct {
	Broker string   `json:"broker" yaml:"broker"`
	Topics []string `json:"topics" yaml:"topics"`
}

type ManifestObjectStorage struct {
	Provider string   `json:"provider" yaml:"provider"`
	Buckets  []string `json:"buckets" yaml:"buckets"`
}

type ManifestRedis struct {
	Required bool `json:"required" yaml:"required"`
}

type ManifestPortal struct {
	Entry           string             `json:"entry,omitempty" yaml:"entry,omitempty"`
	Menus           []ManifestMenu     `json:"menus,omitempty" yaml:"menus,omitempty"`
	LegacyRedirects []ManifestRedirect `json:"legacyRedirects,omitempty" yaml:"legacyRedirects,omitempty"`
}

type ManifestMenu struct {
	ID         string `json:"id,omitempty" yaml:"id,omitempty"`
	Group      string `json:"group,omitempty" yaml:"group,omitempty"`
	GroupOrder int    `json:"groupOrder,omitempty" yaml:"groupOrder,omitempty"`
	MenuOrder  int    `json:"menuOrder,omitempty" yaml:"menuOrder,omitempty"`
	Page       string `json:"page" yaml:"page"`
	Title      string `json:"title" yaml:"title"`
	Permission string `json:"permission,omitempty" yaml:"permission,omitempty"`
	Path       string `json:"path,omitempty" yaml:"path,omitempty"`
}

type ManifestRedirect struct {
	From string `json:"from" yaml:"from"`
	To   string `json:"to" yaml:"to"`
}

var manifestVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*))*))?(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)?$`)
var manifestSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
var manifestTier = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}(-[a-z0-9]{1,16}){0,3}$`)
var manifestMethod = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|OPTIONS|HEAD|ALL)$`)

const manifestAuth = "ginloop-auth-profile"

var manifestSecret = regexp.MustCompile(`(?i)(\b(sk-|gh[pousr]_|AKIA|AIza|xox[baprs]-|glpat-)[a-z0-9_-]{8,}|bearer\s+|://[^/\s]+@|(?:api[_-]?key|password|token|secret)\s*[:=])`)

// YAML 默认会把数字转成字符串、把 null 当成缺省值。逐字段按契约检查，
// 同时拒绝别名、合并键和未知字段，避免校验与落账时解释不一致。
func checkManifestNode(n *yaml.Node, t reflect.Type, field string) error {
	if n.Kind == yaml.AliasNode {
		return fmt.Errorf("%s 不支持 YAML 别名", field)
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		if n.Kind != yaml.MappingNode || n.ShortTag() != "!!map" {
			break
		}
		fields := map[string]reflect.Type{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			key, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if key != "-" {
				fields[key] = f.Type
			}
		}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i].Value
			ft, ok := fields[k]
			if !ok || n.Content[i].Kind != yaml.ScalarNode || n.Content[i].ShortTag() != "!!str" {
				return fmt.Errorf("%s 存在未知或重复字段", field)
			}
			if err := checkManifestNode(n.Content[i+1], ft, k); err != nil {
				return err
			}
			delete(fields, k)
		}
		for i := 0; i < t.NumField(); i++ {
			key, opts, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
			if _, missing := fields[key]; missing && opts == "" && key != "authProfile" {
				return fmt.Errorf("缺少 %s.%s", field, key)
			}
		}
		return nil
	case reflect.Slice:
		if n.Kind != yaml.SequenceNode || n.ShortTag() != "!!seq" {
			break
		}
		for _, child := range n.Content {
			if err := checkManifestNode(child, t.Elem(), field); err != nil {
				return err
			}
		}
		return nil
	case reflect.String:
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" && (field == "authProfile" || strings.TrimSpace(n.Value) != "") && !manifestSecret.MatchString(n.Value) {
			return nil
		}
	case reflect.Int:
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!int" {
			return nil
		}
	case reflect.Bool:
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!bool" {
			return nil
		}
	}
	return fmt.Errorf("%s 格式不合法", field)
}

func NormalizeCapabilityManifest(m CapabilityManifest) CapabilityManifest {
	if m.Runtime.Port == 0 {
		m.Runtime.Port = 8080
	}
	if m.Runtime.HealthPath == "" {
		m.Runtime.HealthPath = "/healthz"
	}
	if m.Runtime.DaprAppID == "" {
		m.Runtime.DaprAppID = m.Metadata.Slug
	}
	if m.Runtime.Protocol == "" {
		m.Runtime.Protocol = "http"
	}
	if m.EastWest.Pubsub.Component == "" {
		m.EastWest.Pubsub.Component = "ginloop-pubsub"
	}
	if m.NorthSouth.AuthProfile == "" && !m.NorthSouth.allPublic() {
		m.NorthSouth.AuthProfile = manifestAuth
	}
	return m
}

func ParseCapabilityManifest(data []byte) (CapabilityManifest, error) {
	m, err := parseManifest(data)
	if err != nil {
		return CapabilityManifest{}, err
	}
	if problems := DetectManifestConflicts([]CapabilityManifest{m}).Errors; len(problems) > 0 {
		return CapabilityManifest{}, fmt.Errorf("%s: %s", problems[0].Code, problems[0].Message)
	}
	return m, nil
}

// 联检保留裸路径等可比较的反例，单份保存才在第一个冲突处拒绝。
func ValidateManifestSet(documents []string) (ManifestConflictReport, error) {
	ms := make([]CapabilityManifest, 0, len(documents))
	for i, doc := range documents {
		m, err := parseManifest([]byte(doc))
		if err != nil {
			return ManifestConflictReport{}, fmt.Errorf("manifests[%d]: %w", i, err)
		}
		ms = append(ms, m)
	}
	return DetectManifestConflicts(ms), nil
}

func parseManifest(data []byte) (CapabilityManifest, error) {
	var doc yaml.Node
	d := yaml.NewDecoder(bytes.NewReader(data))
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(&yaml.Node{}) != io.EOF {
		return CapabilityManifest{}, errors.New("需要一份 YAML 清单")
	}
	// 预填缺省值后再解码，显式空认证和显式零端口不能被默认值覆盖。
	m := NormalizeCapabilityManifest(CapabilityManifest{})
	if err := checkManifestNode(doc.Content[0], reflect.TypeOf(m), "manifest"); err != nil {
		return CapabilityManifest{}, err
	}
	if doc.Decode(&m) != nil {
		return CapabilityManifest{}, errors.New("清单字段格式错误")
	}
	if m.Runtime.DaprAppID == "" {
		m.Runtime.DaprAppID = m.Metadata.Slug
	}
	if err := validateManifest(m); err != nil {
		return CapabilityManifest{}, err
	}
	return m, nil
}

func manifestPath(s string) bool {
	return s != "//" && strings.HasPrefix(s, "/") && !strings.ContainsAny(s, "?#%\\ \t\r\n") && (path.Clean(s) == s || path.Clean(s)+"/" == s)
}

func validateManifest(m CapabilityManifest) error {
	if o := m.Observability; o != nil && (o.MetricsPort < 0 || o.MetricsPort > 65535 || o.MetricsPath != "" && !manifestPath(o.MetricsPath)) {
		return errors.New("observability 指标地址不合法")
	}
	meta, r, n := m.Metadata, m.Runtime, m.NorthSouth
	if meta.AssetKind == "model" || meta.AssetKind == "llm" {
		// 由联检统一输出 FORBIDDEN_MODEL_IN_BLUEPRINT，单份保存也走同一门禁。
		return nil
	}
	if m.APIVersion != "ginloop.io/v1alpha1" || m.Kind != "CapabilityManifest" || !manifestSlug.MatchString(meta.Slug) || !manifestVersion.MatchString(meta.Version) || (meta.AssetKind != "agent" && meta.AssetKind != "pbc") {
		return errors.New("apiVersion、kind 或 metadata 不合法")
	}
	if (meta.AssetKind == "agent") != (m.AgentSlot != nil) {
		return errors.New("仅 agent 必须声明 agentSlot")
	}
	if a := m.AgentSlot; a != nil {
		if !manifestPath(a.SSEPath) || a.MaxStepsPerTurn < 1 || (a.HighRiskPolicy != "allowlist" && a.HighRiskPolicy != "l2_approval") || !manifestTier.MatchString(a.ModelTierRef) || strings.HasPrefix(a.ModelTierRef, "sk-") {
			return errors.New("agentSlot 仅允许逻辑模型档位、有效 SSE 路径、步数和风险策略")
		}
	}
	if r.Port < 1 || r.Port > 65535 || !manifestPath(r.HealthPath) || (r.Protocol != "http" && r.Protocol != "sse") {
		return errors.New("runtime 不合法")
	}
	if rw := n.Rewrite; rw != nil && (!rw.StripPrefix || !manifestPath(rw.UpstreamPrefix)) {
		return errors.New("rewrite 不合法")
	}
	if l := n.RateLimit; l != nil && (l.Count <= 0 || l.TimeWindowSec <= 0 || l.Burst < 0) {
		return errors.New("rateLimit 不合法")
	}
	ids := map[string]bool{}
	for _, route := range n.Routes {
		if ids[route.ID] || !manifestMethod.MatchString(route.Method) || !manifestPath(route.ExternalPath) || !manifestPath(route.InternalPath) || route.TimeoutMS < 0 {
			return errors.New("路由 ID 重复或 method、路径、超时不合法")
		}
		ids[route.ID] = true
	}
	for _, d := range m.EastWest.ServiceInvocation.Dependencies {
		if d.MaxRetries < 0 || d.TimeoutMS < 0 {
			return errors.New("服务调用重试或超时不合法")
		}
	}
	for _, s := range m.EastWest.Pubsub.Subscribes {
		if !manifestPath(s.Route) || s.MaxRetries < 0 {
			return errors.New("订阅路径或重试不合法")
		}
	}
	mw := m.Middlewares
	if (mw.Timeseries != "" && mw.Timeseries != "timescaledb" && mw.Timeseries != "tdengine") || (mw.MQTT != nil && mw.MQTT.Broker != "emqx") || (mw.ObjectStorage != nil && mw.ObjectStorage.Provider != "minio") {
		return errors.New("中间件类型不合法")
	}
	return nil
}

// 旧模板没有具体路由表，不猜测 OpenAPI 内容。未渲染的模板保留写能力分支，
// 以合法示例 slug 替换占位符，调用方可用 LegacyYAML 无损取回原文。
func UpgradeLegacyPBCYAML(data []byte) (CapabilityManifest, error) {
	var legacy struct {
		APIVersion   string `yaml:"apiVersion"`
		Kind         string
		Metadata     struct{ ID, Name, Version string }
		Capabilities struct{ Messaging struct{ Topic string } }
	}
	text := strings.NewReplacer("@@write@@", "", "@@end@@", "", "@@slug@@", "pbc-example", "@@title@@", "PBC", "@@persistenceProvider@@", "mysql8").Replace(string(data))
	d := yaml.NewDecoder(strings.NewReader(text))
	if d.Decode(&legacy) != nil || d.Decode(&yaml.Node{}) != io.EOF || legacy.APIVersion != "i3/v1" || legacy.Kind != "PBC" {
		return CapabilityManifest{}, errors.New("旧 PBC 清单格式错误")
	}
	id := legacy.Metadata.ID
	m := NormalizeCapabilityManifest(CapabilityManifest{
		APIVersion: "ginloop.io/v1alpha1", Kind: "CapabilityManifest", LegacyYAML: string(data),
		Metadata:   ManifestMetadata{ID: id, Slug: id, Name: legacy.Metadata.Name, Version: legacy.Metadata.Version, AssetKind: "pbc"},
		NorthSouth: ManifestNorthSouth{Prefix: "/api/v1/" + id, Routes: []ManifestRoute{}, Rewrite: &ManifestRewrite{StripPrefix: true, UpstreamPrefix: "/api"}},
	})
	if topic := legacy.Capabilities.Messaging.Topic; topic != "" {
		m.EastWest.Pubsub.Publishes = []ManifestPublish{{Topic: topic, IdempotencyKey: "eventId"}}
	}
	raw, err := yaml.Marshal(m)
	if err != nil {
		return CapabilityManifest{}, err
	}
	if _, err = ParseCapabilityManifest(raw); err != nil {
		return CapabilityManifest{}, err
	}
	return m, nil
}
