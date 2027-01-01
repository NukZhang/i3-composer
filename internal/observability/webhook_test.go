package observability

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWebhook(t *testing.T) {
	const secret = "private-secret"
	verify := func(key, data, sig string) {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(data))
		if base64.StdEncoding.EncodeToString(mac.Sum(nil)) != sig {
			t.Error("签名错误")
		}
	}
	var failures atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("请求格式错误")
			return
		}
		switch r.URL.Path {
		case "/feishu":
			ts, _ := body["timestamp"].(string)
			sig, _ := body["sign"].(string)
			if body["msg_type"] != "interactive" || body["card"] == nil || ts == "" {
				t.Error("飞书格式")
			}
			verify(ts+"\n"+secret, "", sig)
		case "/wecom", "/dingtalk":
			if body["msgtype"] != "markdown" || body["markdown"] == nil {
				t.Error("Markdown 格式")
			}
			if r.URL.Path == "/dingtalk" {
				q := r.URL.Query()
				verify(secret, q.Get("timestamp")+"\n"+secret, q.Get("sign"))
			}
		case "/fail":
			failures.Add(1)
			http.Error(w, secret, 500)
			return
		case "/redirect":
			http.Redirect(w, r, "/leak", 307)
			return
		default:
			t.Error("跟随重定向")
		}
		fmt.Fprint(w, `{"errcode":0}`)
	}))
	defer mock.Close()
	for _, p := range []string{"feishu", "wecom", "dingtalk", "fail", "redirect"} {
		hook := Webhook{mock.URL + "/" + p + "?token=sensitive", secret}
		provider := p
		ok := p != "fail" && p != "redirect"
		if !ok {
			provider = "feishu"
		}
		if hook.Send(t.Context(), provider, "标题", "正文") != ok {
			t.Fatal(p)
		}
	}
	if failures.Load() != 2 {
		t.Fatal(failures.Load())
	}
}
