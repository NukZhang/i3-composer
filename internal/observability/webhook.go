package observability

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Webhook struct {
	URL    string `json:"webhookUrl"`
	Secret string `json:"secret"`
}

func (h Webhook) Valid() bool {
	u, err := url.Parse(h.URL)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http")
}

func sign(key, msg string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(msg))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// 只返回送达与否，避免 net/url、传输错误与机器人回显携带密钥。
func (h Webhook) Send(ctx context.Context, provider, title, content string) bool {
	if !h.Valid() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, _ := url.Parse(h.URL)
	now := time.Now()
	type obj = map[string]any
	var payload obj
	switch provider {
	case "feishu":
		payload = obj{"msg_type": "interactive", "card": obj{"header": obj{"title": obj{"tag": "plain_text", "content": title}}, "elements": []obj{{"tag": "markdown", "content": content}}}}
		if h.Secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			payload["timestamp"] = ts
			payload["sign"] = sign(ts+"\n"+h.Secret, "")
		}
	case "wecom":
		payload = obj{"msgtype": "markdown", "markdown": obj{"content": "**" + title + "**\n" + content}}
	case "dingtalk":
		payload = obj{"msgtype": "markdown", "markdown": obj{"title": title, "text": "### " + title + "\n" + content}}
		if h.Secret != "" {
			ts := strconv.FormatInt(now.UnixMilli(), 10)
			q := u.Query()
			q.Set("timestamp", ts)
			q.Set("sign", sign(h.Secret, ts+"\n"+h.Secret))
			u.RawQuery = q.Encode()
		}
	default:
		return false
	}
	b, _ := json.Marshal(payload)
	hc := http.Client{CheckRedirect: noRedirect}
	for i := 0; i < 2 && ctx.Err() == nil; i++ {
		req, err := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(b))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 500 && resp.StatusCode != 429 {
			return false
		}
		if err != nil || len(body) > 65536 || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			continue
		}
		var ack struct{ Code, Errcode, StatusCode *int }
		if len(body) == 0 {
			return true
		}
		if json.Unmarshal(body, &ack) != nil {
			continue
		}
		if (ack.Code != nil || ack.Errcode != nil || ack.StatusCode != nil) && (ack.Code == nil || *ack.Code == 0) && (ack.Errcode == nil || *ack.Errcode == 0) && (ack.StatusCode == nil || *ack.StatusCode == 0) {
			return true
		}
	}
	return false
}
