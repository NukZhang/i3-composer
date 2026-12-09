// 此程序仅运行在新建本机 Compose，给浏览器和 SDK 合成测试准备独立项目与事实断言。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func main() {
	if os.Getenv("PILOT_SMOKE") != "1" {
		os.Exit(2)
	}
	ctx := context.Background()
	log := store.New(dapr.New("http://daprd:3500"), "statestore", "il1byt-managed-pilot/")
	if len(os.Args) == 1 {
		_, err := log.AppendOp(ctx, "projects", "fixture/create", store.FactProjectCreated, "PA",
			map[string]string{"id": "fixture-project", "name": "飞书 Docker 合成验收"})
		if err != nil {
			panic("烟测项目登记失败")
		}
		return
	}
	id, err := os.ReadFile("/evidence/session-id")
	if err != nil {
		panic("会话证据缺失")
	}
	facts, err := log.Load(ctx, store.SessionLedger(strings.TrimSpace(string(id))))
	if err != nil {
		panic("读取烟测事实链失败")
	}
	count := map[string]int{}
	for _, fact := range facts {
		count[fact.Type]++
		if fact.Type == store.FactDecisionResolved && fact.Actor != "PA" {
			panic("烟测结论的落账角色不符合预期")
		}
	}
	if count[store.FactDecisionResolved] != 2 || count[store.FactDecisionRequested] != 2 ||
		count[store.FactSessionMessagePosted] != 1 || count[store.FactSessionCreated] != 1 {
		panic("烟测事实数或角色不符合预期")
	}
	view, err := store.ProjectSession(strings.TrimSpace(string(id)), facts)
	if err != nil {
		panic("烟测事实无法重放")
	}
	outcomes := map[string]string{}
	for _, decision := range view.Decisions {
		outcomes[decision.ID] = decision.Resolution
	}
	if outcomes["il1byt-pilot-review"] != "approved" || outcomes["il1byt-pilot-reject"] != "rejected" {
		panic("重放后的拍板结论不符合预期")
	}
	data, _ := json.Marshal(map[string]any{"factTypes": count, "decisionActor": "PA", "resolutions": outcomes})
	fmt.Println(string(data))
}
