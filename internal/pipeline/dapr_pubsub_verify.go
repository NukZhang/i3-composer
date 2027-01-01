package pipeline

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/mesh"
)

func DaprRequirements(ad *domain.ADContract, files map[string]string) ([]domain.ADEvent, bool) {
	var events []domain.ADEvent
	if ad != nil && ad.Confirmed {
		for _, e := range ad.Events {
			if e.Direction == "pub" {
				events = append(events, e)
			}
		}
	}
	for _, src := range files {
		if strings.Contains(strings.ToLower(src), "pbc_outbox") {
			return events, true
		}
	}
	return events, false
}

func cloudEvent(raw []byte, e domain.ADEvent) (domain.DaprMessageEvidence, bool) {
	var m mesh.CloudEventEnvelope
	var data map[string]any
	var out domain.DaprMessageEvidence
	if json.Unmarshal(raw, &m) != nil || m.Topic != e.Topic || e.Name != "" && m.Type != e.Name || json.Unmarshal(m.Data, &data) != nil {
		return out, false
	}
	id, _ := data["eventId"].(string)
	entity := false
	for key, value := range data {
		if key == "eventId" || !(key == "id" || strings.HasSuffix(key, "Id") || strings.HasSuffix(key, "ID")) {
			continue
		}
		switch v := value.(type) {
		case string:
			entity = entity || strings.TrimSpace(v) != ""
		case float64:
			entity = true
		}
	}
	if !entity || strings.TrimSpace(id) == "" {
		return out, false
	}
	return domain.DaprMessageEvidence{Topic: m.Topic, Type: m.Type, EventID: id, SpecVersion: m.SpecVersion, Source: m.Source, CloudEventDigest: fmt.Sprintf("sha256:%x", sha256.Sum256(raw))}, true
}

type delivery struct {
	raw      []byte
	topic    string
	received time.Time
}

func probeHandler(token string, events []domain.ADEvent, ch chan<- delivery) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dapr/subscribe", func(w http.ResponseWriter, r *http.Request) {
		var subs []map[string]string
		for _, e := range events {
			subs = append(subs, map[string]string{"pubsubname": mesh.PubSub, "topic": e.Topic, "route": "/probe/events/" + e.Topic})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(subs)
	})
	mux.HandleFunc("POST /probe/events/{topic}", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		select {
		case ch <- delivery{raw, r.PathValue("topic"), time.Now()}:
			w.WriteHeader(204)
		default:
			w.WriteHeader(503)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("dapr-api-token") != token {
			w.WriteHeader(403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func dockerProbe(ctx context.Context, args ...string) (string, error) {
	data, err := exec.CommandContext(ctx, "docker", args...).Output()
	return strings.TrimSpace(string(data)), err
}

// 只有运维指定的适配器能驱动写请求和查询候选库。源码里的脚本绝不在宿主机执行。
// trigger 输出本次写入的 event_id；pending 按该 ID 查询 pbc_outbox 的实际行数。
func VerifyDapr(ctx context.Context, unit, commit string, files map[string]string, ad *domain.ADContract, ev *domain.ContractDaprEvidence) {
	events, outbox := DaprRequirements(ad, files)
	ev.HasOutbox = outbox
	ev.Status = "unknown"
	if len(events) == 0 && !outbox {
		ev.Status = "not_applicable"
		return
	}
	driver := os.Getenv("I3_DAPR_VERIFY_BIN")
	if !filepath.IsAbs(driver) {
		return
	}
	if len(events) == 0 {
		if topic := os.Getenv("I3_DAPR_OUTBOX_TOPIC"); topic != "" {
			events = []domain.ADEvent{{Topic: topic}}
		} else {
			return
		}
	}
	for _, e := range events {
		if e.Topic == "" || strings.ContainsAny(e.Topic, "/?#") {
			return
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	tree, err := verificationTree(files)
	if err != nil {
		return
	}
	defer os.RemoveAll(tree)
	dir, err := os.MkdirTemp("", "i3-components-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	name := "i3-" + strings.ToLower(rand.Text())
	// 与共享网格使用同一组件、主题校验和 Redis Streams 配置，仅隔离实例和应用名。
	var manifest domain.CapabilityManifest
	manifest.Metadata.Slug = name
	manifest.Runtime.DaprAppID = name
	for _, event := range events {
		manifest.EastWest.Pubsub.Publishes = append(manifest.EastWest.Pubsub.Publishes, domain.ManifestPublish{Topic: event.Topic, IdempotencyKey: "eventId"})
	}
	rendered, err := mesh.Render([]domain.CapabilityManifest{manifest}, mesh.MeshRenderConfig{RedisHost: name + "-redis:6379"})
	if err != nil {
		return
	}
	component := rendered.Files["pubsub.yaml"]
	if os.WriteFile(filepath.Join(dir, "pubsub.yaml"), []byte(component), 0644) != nil {
		return
	}
	listener, err := net.Listen("tcp4", ":0")
	if err != nil {
		return
	}
	token := rand.Text()
	ch := make(chan delivery, 64)
	srv := http.Server{Handler: probeHandler(token, events, ch), ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	go srv.Serve(listener)
	defer srv.Close()
	if _, err = dockerProbe(ctx, "network", "create", name); err != nil {
		return
	}
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		dockerProbe(clean, "rm", "-f", name, name+"-redis")
		dockerProbe(clean, "network", "rm", name)
	}()
	if _, err = dockerProbe(ctx, "run", "-d", "--pull=never", "--network", name, "--name", name+"-redis", "redis:7-alpine"); err != nil {
		return
	}
	if _, err = dockerProbe(ctx, "run", "-d", "--pull=never", "--network", name, "--name", name, "--add-host=host.docker.internal:host-gateway", "-p", "127.0.0.1::3500", "-e", "APP_API_TOKEN="+token, "-v", dir+":/components:ro", "daprio/daprd:1.19.0", "./daprd", "--app-id", name, "--app-channel-address", "host.docker.internal", "--app-port", strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), "--resources-path", "/components", "--dapr-listen-addresses", "0.0.0.0"); err != nil {
		return
	}
	addr, err := dockerProbe(ctx, "port", name, "3500/tcp")
	if err != nil {
		return
	}
	endpoint := "http://" + addr
	client := http.Client{Timeout: time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"/v1.0/healthz", nil)
		if err != nil {
			return
		}
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 204 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	run := func(action, value string) (string, error) {
		cmd := exec.CommandContext(ctx, driver, action, unit, commit, tree, endpoint, value)
		cmd.Env = append(os.Environ(), "I3_DAPR_PUBSUB_NAME="+mesh.PubSub)
		data, err := cmd.Output()
		return strings.TrimSpace(string(data)), err
	}
	for _, e := range events {
		start := time.Now()
		expected, err := run("trigger", e.Topic)
		if err != nil || expected == "" {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case d := <-ch:
				if d.topic != e.Topic || d.received.Before(start) {
					continue
				}
				msg, ok := cloudEvent(d.raw, e)
				if !ok {
					ev.Status = "failed"
					return
				}
				if msg.EventID != expected {
					continue
				}
				msg.LatencyMS = d.received.Sub(start).Milliseconds()
				if outbox {
					for i := 0; i < 10; i++ {
						count, err := run("pending", expected)
						if err != nil {
							return
						}
						n, err := strconv.Atoi(count)
						if err != nil || n < 0 {
							return
						}
						if n == 0 {
							msg.OutboxDrained = true
							break
						}
						time.Sleep(200 * time.Millisecond)
					}
				}
				ev.Messages = append(ev.Messages, msg)
				if outbox && !msg.OutboxDrained {
					ev.Status = "failed"
					return
				}
			}
			break
		}
	}
	ev.Status = "passed"
}
