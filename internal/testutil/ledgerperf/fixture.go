// Package ledgerperf 只供两个压测包共用。固定事实分布让两条读路径可以复测。
package ledgerperf

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func Size() int {
	if os.Getenv("I3_PERF_100K") == "1" || strings.Contains(flag.Lookup("test.run").Value.String(), "Perf100k") {
		return 100000
	}
	return 5000
}

func Ledgers(n int) map[string]int {
	batches := n / 100
	each := (n - batches) / 3
	return map[string]int{"pbc01": each, "pbc02": each, "pbc03": n - batches - 2*each, "releases": batches}
}

func Event(id string, seq int) (string, any) {
	if id == "releases" {
		return "release.batch.created", map[string]any{"id": fmt.Sprintf("b%d", seq), "proj": "heat", "units": []map[string]string{{"id": "pbc01", "tag": fmt.Sprintf("v%d", seq)}}}
	}
	cycle := (seq-1)/40 + 1
	item := fmt.Sprintf("US-%04d", cycle)
	no := fmt.Sprintf("1.0.%d", cycle)
	p := map[string]any{"id": item}
	switch (seq - 1) % 40 {
	case 0:
		p["pbc"] = id
		p["kind"] = "Story"
		p["title"] = "热量读取"
		return "item.created", p
	case 1:
		return "artifact.drafted", map[string]any{"t": "code", "v": no, "st": "draft", "files": map[string]string{"main.go": "package main"}}
	case 2:
		p["no"] = no
		p["tree"] = map[string]string{"code": no}
		return "commit.created", p
	case 3:
		p["commit"] = no
		p["digest"] = "fixture-" + no
		p["binary"] = true
		return "build.succeeded", p
	case 4:
		p["text"] = "检查温度"
		return "item.note", p
	case 38:
		p["tag"] = fmt.Sprintf("v%d", cycle)
		p["commit"] = no
		return "tag.created", p
	case 39:
		p["status"] = "success"
		p["commit"] = no
		return "deploy.succeeded", p
	default:
		if seq%4 == 0 {
			p["step"] = seq % 7
			return "item.step.done", p
		}
		p["pass"] = 2
		p["total"] = 2
		p["commit"] = no
		p["scope"] = "unit"
		return "test.run", p
	}
}

func Stats(t *testing.T, path string, times []time.Duration, unavailable int) {
	slices.Sort(times)
	p95 := times[94]
	t.Logf("%s n=%d P50=%v P95=%v P99=%v 503=%d", path, len(times), times[49], p95, times[98], unavailable)
	if p95 > 300*time.Millisecond || unavailable != 0 {
		t.Errorf("%s 超过延迟或错误预算", path)
	}
}
