package store

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProjectGitWebhooks(t *testing.T) {
	f := Fact{Type: FactWebhookConfigured, Payload: json.RawMessage(`{"id":"a","secretId":"a"}`)}
	fs := []Fact{{Type: FactWebhookReceived}, f, {Type: FactWebhookConfigured, Payload: json.RawMessage(`{"id":"a","secretId":"b"}`)}, {Type: FactWebhookRevoked, Payload: json.RawMessage(`{"id":"a"}`)}, f}
	a, err := ProjectGitWebhooks(fs)
	b, e := ProjectGitWebhooks(fs)
	if err != nil || e != nil || !reflect.DeepEqual(a, b) || len(a) != 1 || !a["a"].Revoked || a["a"].SecretID != "b" {
		t.Fatal(a, err, e)
	}
}
