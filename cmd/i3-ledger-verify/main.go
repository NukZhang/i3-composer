package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/store"
)

func main() {
	url := flag.String("dapr-http", "http://127.0.0.1:3500", "Dapr HTTP 地址")
	state := flag.String("state-store", "statestore", "状态组件")
	prefix := flag.String("prefix", "", "账本键前缀")
	ids := flag.String("ledgers", "units,projects,releases", "逗号分隔的账本名")
	asJSON := flag.Bool("json", true, "输出 JSON 报告")
	flag.Parse()
	s := store.New(dapr.New(*url), *state, *prefix)
	var reports []store.LedgerConsistencyReport
	ok := true
	for _, id := range strings.Split(*ids, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			ok = false
			continue
		}
		report, err := store.VerifyLedgerConsistency(context.Background(), s, id, "")
		reports = append(reports, report)
		ok = ok && err == nil && report.ByteEqual && report.IndexEqual
		if !*asJSON {
			fmt.Printf("%s seq=%d byteEqual=%t indexEqual=%t diffs=%v\n", id, report.HeadSeq, report.ByteEqual, report.IndexEqual, report.Diffs)
		}
	}
	if *asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": ok, "checked": len(reports), "reports": reports}); err != nil {
			ok = false
		}
	}
	if !ok {
		os.Exit(1)
	}
}
