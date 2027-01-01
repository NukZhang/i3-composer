package mesh

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"go.yaml.in/yaml/v3"
)

const PubSub = "ginloop-pubsub"

var appName = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
var topicName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]*$")

type MeshRenderConfig struct {
	Env            string `json:"env,omitempty"`
	Mode           string `json:"mode"`
	Namespace      string `json:"namespace,omitempty"`
	RedisHost      string `json:"redisHost"`
	RedisSecretRef string `json:"redisSecretRef,omitempty"`
	EnableTLS      bool   `json:"enableTLS"`
	PlacementAddr  string `json:"placementAddr,omitempty"`
	SchedulerAddr  string `json:"schedulerAddr,omitempty"`
}

type RPC struct {
	From string `json:"from"`
	domain.ManifestDependency
}
type Binding struct {
	Consumer        string `json:"consumer"`
	DeadLetterTopic string `json:"deadLetterTopic"`
}
type Topic struct {
	Producers []string  `json:"producers"`
	Consumers []Binding `json:"consumers"`
}
type Topology struct {
	Apps   []string          `json:"apps"`
	RPC    []RPC             `json:"rpc"`
	Topics map[string]*Topic `json:"topics"`
}
type RenderResult struct {
	Files    map[string]string `json:"files"`
	Config   MeshRenderConfig  `json:"config"`
	Topology Topology          `json:"topology"`
}

type object = map[string]any

func (c MeshRenderConfig) resource(kind, name string, spec object, scopes []string) (string, error) {
	meta := object{"name": name}
	if c.Mode == "k8s" {
		meta["namespace"] = c.Namespace
	}
	version := "dapr.io/v1alpha1"
	if kind == "Subscription" {
		version = "dapr.io/v2alpha1"
	}
	b, err := yaml.Marshal(object{"apiVersion": version, "kind": kind, "metadata": meta, "spec": spec, "scopes": scopes})
	return string(b), err
}

func (c MeshRenderConfig) component(apps []string) (string, error) {
	md := []object{
		{"name": "redisHost", "value": c.RedisHost},
		{"name": "enableTLS", "value": fmt.Sprint(c.EnableTLS)},
		{"name": "maxLenApprox", "value": "100000"},
		{"name": "redeliverInterval", "value": "30s"},
		{"name": "processingTimeout", "value": "60s"},
		{"name": "enableDeadLetter", "value": "true"},
	}
	if c.RedisSecretRef != "" {
		md = append(md, object{"name": "redisPassword", "secretKeyRef": object{"name": c.RedisSecretRef, "key": "redisPassword"}})
	}
	return c.resource("Component", PubSub, object{"type": "pubsub.redis", "version": "v1", "metadata": md}, apps)
}

// Dapr 按目标应用而非方法匹配策略，按调用方分文档以免覆盖其他调用方的超时。
func (c MeshRenderConfig) resiliency(t Topology) (string, error) {
	var docs []string
	for _, app := range t.Apps {
		timeouts, retries, breakers, targets := object{}, object{}, object{}, object{}
		retries["pubsub-dlq-retry"] = object{"policy": "exponential", "maxInterval": "5s", "maxRetries": 3}
		for _, dep := range t.RPC {
			if dep.From != app {
				continue
			}
			name := "rpc-" + app + "-to-" + dep.TargetAppID
			retry := fmt.Sprintf("rpc-retry-%d", dep.MaxRetries)
			duration := fmt.Sprintf("%dms", dep.TimeoutMS)
			if old := targets[dep.TargetAppID]; old != nil && (timeouts[name] != duration || old.(object)["retry"] != retry) {
				return "", errors.New("同一调用方对同一目标的策略冲突")
			}
			timeouts[name] = duration
			retries[retry] = object{"policy": "constant", "duration": "200ms", "maxRetries": dep.MaxRetries}
			breakers[name] = object{"maxRequests": 1, "timeout": "30s", "trip": "consecutiveFailures > 5"}
			targets[dep.TargetAppID] = object{"timeout": name, "retry": retry, "circuitBreaker": name}
		}
		spec := object{
			"policies": object{"timeouts": timeouts, "retries": retries, "circuitBreakers": breakers},
			"targets": object{
				"apps":       targets,
				"components": object{PubSub: object{"inbound": object{"retry": "pubsub-dlq-retry"}}},
			},
		}
		doc, err := c.resource("Resiliency", "ginloop-mesh-resiliency-"+app, spec, []string{app})
		if err != nil {
			return "", err
		}
		docs = append(docs, doc)
	}
	return strings.Join(docs, "---\n"), nil
}

func validAddress(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (!topicName.MatchString(host) && net.ParseIP(host) == nil) {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

func Render(manifests []domain.CapabilityManifest, c MeshRenderConfig) (RenderResult, error) {
	var out RenderResult
	if c.Mode == "" {
		c.Mode = "compose"
	}
	if c.RedisHost == "" {
		c.RedisHost = "ginloop-redis:6379"
	}
	if c.Mode == "compose" {
		if c.PlacementAddr == "" {
			c.PlacementAddr = "dapr-placement:50005"
		}
		if c.SchedulerAddr == "" {
			c.SchedulerAddr = "dapr-scheduler:50006"
		}
	} else if c.Mode != "k8s" || !appName.MatchString(c.Namespace) {
		return out, errors.New("无效的网格模式或命名空间")
	}
	if !validAddress(c.RedisHost) || (c.PlacementAddr != "" && !validAddress(c.PlacementAddr)) || (c.SchedulerAddr != "" && !validAddress(c.SchedulerAddr)) {
		return out, errors.New("网格地址须为主机和端口，凭据只允许使用密钥引用")
	}
	if len(manifests) == 0 || (c.RedisSecretRef != "" && !appName.MatchString(c.RedisSecretRef)) {
		return out, errors.New("缺少应用或密钥引用无效")
	}
	ms := append([]domain.CapabilityManifest(nil), manifests...)
	sort.Slice(ms, func(i, j int) bool { return ms[i].Runtime.DaprAppID < ms[j].Runtime.DaprAppID })
	t := Topology{Topics: map[string]*Topic{}, RPC: []RPC{}}
	topic := func(name string) *Topic {
		if t.Topics[name] == nil {
			t.Topics[name] = &Topic{Producers: []string{}, Consumers: []Binding{}}
		}
		return t.Topics[name]
	}
	files := map[string]string{}
	for _, m := range ms {
		app, slug := m.Runtime.DaprAppID, m.Metadata.Slug
		if !appName.MatchString(app) || !appName.MatchString(slug) || (len(t.Apps) > 0 && t.Apps[len(t.Apps)-1] == app) {
			return out, errors.New("应用标识重复或无效")
		}
		t.Apps = append(t.Apps, app)
		for _, d := range m.EastWest.ServiceInvocation.Dependencies {
			if !appName.MatchString(d.TargetAppID) || d.TimeoutMS < 0 || d.MaxRetries < 0 {
				return out, errors.New("调用依赖无效")
			}
			if d.TimeoutMS == 0 {
				d.TimeoutMS = 1500
			}
			t.RPC = append(t.RPC, RPC{app, d})
		}
		p := m.EastWest.Pubsub
		if p.Component != "" && p.Component != PubSub {
			return out, errors.New("不支持的 PubSub 组件")
		}
		for _, pub := range p.Publishes {
			if !topicName.MatchString(pub.Topic) {
				return out, errors.New("发布主题无效")
			}
			v := topic(pub.Topic)
			v.Producers = append(v.Producers, app)
		}
		var docs []string
		seen := map[string]bool{}
		for _, sub := range p.Subscribes {
			dlq := sub.DeadLetterTopic
			if dlq == "" {
				dlq = sub.Topic + ".dlq"
			}
			name := "sub-" + slug + "-" + strings.ToLower(strings.NewReplacer(".", "-", "_", "-").Replace(sub.Topic))
			if !topicName.MatchString(sub.Topic) || !topicName.MatchString(dlq) || dlq == sub.Topic || seen[name] || !strings.HasPrefix(sub.Route, "/") {
				return out, errors.New("订阅重复或无效")
			}
			seen[name] = true
			v := topic(sub.Topic)
			v.Consumers = append(v.Consumers, Binding{app, dlq})
			spec := object{"pubsubname": PubSub, "topic": sub.Topic, "routes": object{"default": sub.Route}, "deadLetterTopic": dlq, "metadata": object{"rawPayload": "false"}}
			doc, err := c.resource("Subscription", name, spec, []string{app})
			if err != nil {
				return out, err
			}
			docs = append(docs, doc)
		}
		if len(docs) > 0 {
			path := "subscriptions/" + slug + ".yaml"
			if files[path] != "" {
				return out, errors.New("重复订阅文件")
			}
			files[path] = strings.Join(docs, "---\n")
		}
	}
	var err error
	files["pubsub.yaml"], err = c.component(t.Apps)
	if err != nil {
		return out, err
	}
	files["resiliency.yaml"], err = c.resiliency(t)
	if err != nil {
		return out, err
	}
	return RenderResult{files, c, t}, nil
}
