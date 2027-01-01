// Package mesh 提供业务侧 Dapr 网格资源和事件契约。
package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/dapr"
)

type CloudEventEnvelope struct {
	SpecVersion     string `json:"specversion"`
	ID              string `json:"id"`
	Source          string `json:"source"`
	Type            string `json:"type"`
	Subject         string `json:"subject,omitempty"`
	Time            string `json:"time"`
	DataContentType string `json:"datacontenttype"`
	TenantID        string `json:"ginlooptenantid,omitempty"`
	ProjectID       string `json:"ginloopprojectid,omitempty"`
	TraceID         string `json:"ginlooptraceid,omitempty"`
	AgentID         string `json:"ginloopagentid,omitempty"`
	// Dapr 写入的扩展属性用于核对死信的原始主题。
	Topic string          `json:"topic,omitempty"`
	Data  json.RawMessage `json:"data"`
}

func (e CloudEventEnvelope) Validate() error {
	_, err := time.Parse(time.RFC3339Nano, e.Time)
	if e.SpecVersion != "1.0" || strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.Source) == "" || strings.TrimSpace(e.Type) == "" || err != nil || e.DataContentType != "application/json" || !json.Valid(e.Data) {
		return errors.New("无效的 CloudEvents 1.0 JSON 信封")
	}
	return nil
}

func (e CloudEventEnvelope) MarshalJSON() ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	type event CloudEventEnvelope
	return json.Marshal(event(e))
}

func (e *CloudEventEnvelope) UnmarshalJSON(data []byte) error {
	type event CloudEventEnvelope
	var decoded event
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if err := CloudEventEnvelope(decoded).Validate(); err != nil {
		return err
	}
	*e = CloudEventEnvelope(decoded)
	return nil
}

func (CloudEventEnvelope) IsCloudEvent() {}

type IdempotentConsumerGuard struct {
	Client *dapr.Client
	Store  string
}

// HandleOnce 只保留成功消费的占位。失败清理使用独立超时，避免业务超时连带取消解锁。
func (g *IdempotentConsumerGuard) HandleOnce(ctx context.Context, consumerAppID, topic string, ev CloudEventEnvelope, fn func(context.Context, CloudEventEnvelope) error) (duplicate bool, err error) {
	if err = ev.Validate(); err != nil {
		return false, err
	}
	if g == nil || g.Client == nil || fn == nil || !appName.MatchString(consumerAppID) || !topicName.MatchString(topic) {
		return false, errors.New("无效的消费配置")
	}
	store := g.Store
	if store == "" {
		store = "statestore"
	}
	key := "ce-dedup:" + consumerAppID + ":" + topic + ":" + ev.ID
	err = g.Client.CreateState(ctx, store, key, true)
	if errors.Is(err, dapr.ErrConflict) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	ok := false
	defer func() {
		if !ok {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if release := g.Client.DeleteState(cleanup, store, key); release != nil {
				err = errors.Join(err, release)
			}
		}
	}()
	err = fn(ctx, ev)
	ok = err == nil
	return false, err
}
