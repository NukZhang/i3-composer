// 本地验收驱动只读演示专属账本和转录卷。只输出断言和计数。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func main() {
	if len(os.Args) != 3 || !regexp.MustCompile(`^[A-Z2-7]{26,64}$`).MatchString(os.Args[1]) || !artifacts.ValidDigest(os.Args[2]) {
		log.Fatal("需要浏览器读回的 Session ID 和执行器版本摘要")
	}
	id, browserDraftVersion := os.Args[1], os.Args[2]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := store.New(dapr.New("http://daprd:3500"), "statestore", "il1o7n-conversation-demo/")
	projects, err := s.Load(ctx, "projects")
	if err != nil || len(projects) != 1 || projects[0].Type != store.FactProjectCreated || projects[0].Actor != "seed" {
		log.Fatal("项目种子必须只落一次")
	}
	facts, err := s.Load(ctx, store.SessionLedger(id))
	if err != nil {
		log.Fatal(err)
	}
	view, err := store.ProjectSession(id, facts)
	binding := domain.CoordinatorSessionBinding("il1o7n-demo", id)
	if err != nil || view.Session.ID != id || view.Session.Binding == nil || *view.Session.Binding != binding ||
		view.OwnerDigest != artifacts.DigestOf([]byte("local:il1o7n-demo")) || len(view.Messages) != 1 || len(view.Turns) != 1 {
		log.Fatal("会话投影、归属、消息数或轮数不一致")
	}
	if view.Session.DraftVersion != browserDraftVersion {
		log.Fatal("账本执行器版本摘要与浏览器不一致")
	}
	want := []string{store.FactSessionCreated, store.FactSessionBound, store.FactSessionMessagePosted,
		store.FactSessionTurnStarted, store.FactSessionAppended}
	const input, reply = "请整理合成演示的验收口径。", "本机 Docker 合成模型回复"
	if len(facts) != len(want) {
		log.Fatal("私有会话事实数不一致")
	}
	for i, fact := range facts {
		if fact.Type != want[i] || bytes.Contains(fact.Payload, []byte(input)) || bytes.Contains(fact.Payload, []byte(reply)) {
			log.Fatal("私有事实顺序不一致或包含明文")
		}
	}
	for _, i := range []int{0, 1, 2} {
		if facts[i].Actor != "BA" {
			log.Fatal("发起或发送角色不一致")
		}
	}
	blobs, err := artifacts.NewPrivate("/transcripts")
	if err != nil {
		log.Fatal(err)
	}
	message, turn := view.Messages[0].Ref, view.Turns[0].Ref
	msg, err := blobs.GetSized(message.Digest, message.Bytes)
	if err != nil || string(msg) != input {
		log.Fatal("消息私有制品与引用不一致")
	}
	body, err := blobs.GetSized(turn.Digest, turn.Bytes)
	var transcript domain.SessionTranscript
	if err != nil || json.Unmarshal(body, &transcript) != nil ||
		transcript != (domain.SessionTranscript{Version: 1, Input: input, Reply: reply}) {
		log.Fatal("私有转录与引用不一致")
	}
	payload, _ := json.Marshal(map[string]any{
		"projectSeedCount": 1, "factTypes": want, "actor": "BA",
		"sessionAndOwnerVerified": true, "ledgerContainsTranscriptText": false,
		"draftVersion": view.Session.DraftVersion, "draftVersionMatchesBrowser": true,
		"privateMessageDigestVerified": true, "privateTranscriptDigestVerified": true,
	})
	fmt.Println(string(payload))
}
