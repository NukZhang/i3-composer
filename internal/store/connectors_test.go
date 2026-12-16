package store

import (
	"encoding/json"
	"testing"
)

// 连接器投影（Gitee #IL2RJ7）：同一批事实重放两次结果相同，编辑不复活已停用的登记，
// 健康状态分别保留最近成功与最近失败。
func TestProjectConnectorsRebuildIsDeterministic(t *testing.T) {
	payload := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	facts := []Fact{
		{Seq: 1, Type: FactConnectorRegistered, Payload: payload(Connector{
			ID: "cx1", Name: "WorkBuddy", Type: "workbuddy", BaseURL: "http://127.0.0.1:50030",
			CredentialID: "cn1", CredentialMask: "wb_s****3a1c", Capabilities: []string{"brd.read"},
		})},
		{Seq: 2, Type: FactConnectorRegistered, Payload: payload(Connector{
			ID: "cx2", Name: "通用", Type: "http", BaseURL: "http://example.test",
			Capabilities: []string{"brd.read", "issues.read"},
		})},
		{Seq: 3, Type: FactConnectorTested, Payload: payload(ConnectorTest{ID: "cx1", OK: true, At: "12-16 10:00"})},
		{Seq: 4, Type: FactConnectorTested, Payload: payload(ConnectorTest{ID: "cx1", OK: false, At: "12-16 11:00", Error: "HTTP 401"})},
		{Seq: 5, Type: FactConnectorUpdated, Payload: payload(Connector{
			ID: "cx1", Name: "WorkBuddy（改）", Type: "workbuddy", BaseURL: "http://127.0.0.1:50030",
			CredentialID: "cn1", CredentialMask: "wb_s****3a1c", Capabilities: []string{"brd.read"},
		})},
		{Seq: 6, Type: FactConnectorDisabled, Payload: payload(map[string]string{"id": "cx1", "by": "SA", "at": "12-16 12:00"})},
		// 停用之后又到了一条编辑（例如迟到的写入）：不得复活。
		{Seq: 7, Type: FactConnectorUpdated, Payload: payload(Connector{
			ID: "cx1", Name: "WorkBuddy（改 2）", Type: "workbuddy", BaseURL: "http://127.0.0.1:50030",
			Capabilities: []string{"brd.read"},
		})},
	}
	for round := 0; round < 2; round++ {
		v, err := ProjectConnectors(facts)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.List) != 2 || v.List[0].ID != "cx1" || v.List[1].ID != "cx2" {
			t.Fatalf("登记顺序 = %+v", v.List)
		}
		first := v.List[0]
		if !first.Disabled {
			t.Fatalf("停用后不得被迟到编辑复活：%+v", first)
		}
		if first.Name != "WorkBuddy（改 2）" {
			t.Fatalf("编辑应覆盖登记字段：%+v", first)
		}
		if first.Health.LastSuccessAt != "12-16 10:00" || first.Health.LastFailureAt != "12-16 11:00" ||
			first.Health.LastTestOK || first.Health.LastError != "HTTP 401" {
			t.Fatalf("健康状态 = %+v", first.Health)
		}
		if got, _ := json.Marshal(v.List); len(got) == 0 {
			t.Fatal("投影应可序列化")
		}
	}
}

func TestProjectConnectorsIgnoresUnknownAndBroken(t *testing.T) {
	// 测试事实指向未登记的 id：跳过，不影响其它行。
	v, err := ProjectConnectors([]Fact{
		{Seq: 1, Type: FactConnectorTested, Payload: json.RawMessage(`{"id":"nope","ok":true}`)},
	})
	if err != nil || len(v.List) != 0 {
		t.Fatalf("v=%+v err=%v", v, err)
	}
	// 其它类型的事实不参与连接器投影。
	v, err = ProjectConnectors([]Fact{{Seq: 1, Type: FactBRDSaved, Payload: json.RawMessage(`{}`)}})
	if err != nil || len(v.List) != 0 {
		t.Fatalf("跨类型事实不应进入连接器投影：%v %v", v, err)
	}
}