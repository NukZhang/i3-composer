package events

import "testing"

// 事件总线要真的能发布与订阅：骨架不能只是几个常量。
func TestBusDeliversToSubscribers(t *testing.T) {
	bus := NewBus()
	topic := "fee.bill.created"
	got := 0
	if err := bus.Subscribe(topic, func(any) error {
		got++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(topic, map[string]any{"id": "1"}); err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("订阅者应收到一条事件，实际 %d", got)
	}
}

// 契约里的每个主题都要落成常量。
func TestContractTopicsAreDeclared(t *testing.T) {
	cases := []struct{ got, want string }{
		{TopicFeeBillCreated, "fee.bill.created"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Fatalf("事件主题不符：%q != %q", c.got, c.want)
		}
	}
}
