// Package events 是事件接口层：主题与载荷结构体由契约逐条生成。
//
// 只做发布/订阅两种方向；不做 Event Sourcing（事件不是唯一真相来源）。
package events

import "sync"

const (
	// TopicFeeBillCreated 是契约里的事件主题（方向：发布）。
	TopicFeeBillCreated = "fee.bill.created"
)

// FeeBillCreatedPayload 是「fee.bill.created」的载荷骨架（AD 载荷摘要：id、amount）。
type FeeBillCreatedPayload struct {
	Fields []string `json:"fields,omitempty"`
}

// Publisher 是发布方依赖的接口。
type Publisher interface {
	Publish(topic string, payload any) error
}

// Subscriber 是订阅方依赖的接口。
type Subscriber interface {
	Subscribe(topic string, handler func(payload any) error) error
}

// Bus 是进程内事件总线：单测能真跑一遍发布与订阅，不依赖外部中间件。
type Bus struct {
	mu       sync.Mutex
	handlers map[string][]func(any) error
}

// NewBus 造一个空总线。
func NewBus() *Bus { return &Bus{handlers: map[string][]func(any) error{}} }

var (
	_ Publisher  = (*Bus)(nil)
	_ Subscriber = (*Bus)(nil)
)

// Publish 把载荷交给该主题的全部订阅者。
func (b *Bus) Publish(topic string, payload any) error {
	b.mu.Lock()
	handlers := append([]func(any) error(nil), b.handlers[topic]...)
	b.mu.Unlock()
	for _, h := range handlers {
		if err := h(payload); err != nil {
			return err
		}
	}
	return nil
}

// Subscribe 登记一个订阅者。
func (b *Bus) Subscribe(topic string, handler func(payload any) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[topic] = append(b.handlers[topic], handler)
	return nil
}
