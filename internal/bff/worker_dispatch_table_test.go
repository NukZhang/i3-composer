package bff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 派单口径只有一份（IL48ZS）：
//
// BFF 的 AI 生成入口与 Workflow 的交付活动都必须调用 domain.WorkerForArtifact，
// 两个包内都不许再有自己的 workerFor switch。合并前这两份 switch 内容相同，
// 所以漂移不会立刻出错；一旦有一边改了派单，账本 By 与运行历史就会各说各话，
// 而且单看某一条路径根本发现不了。这里按源码扫描把它钉死。
func TestWorkerDispatchHasSingleSourceOfTruth(t *testing.T) {
	for _, dir := range []string{".", "../wf"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", dir, err)
		}
		usesShared := false
		for _, e := range entries {
			name := e.Name()
			// 只扫生产代码：用例里的字符串常量不是派单实现。
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("读取 %s 失败：%v", filepath.Join(dir, name), err)
			}
			src := string(raw)
			if strings.Contains(src, "func workerFor(") {
				t.Fatalf("%s 仍保留自己的 workerFor；派单必须走 domain.WorkerForArtifact", filepath.Join(dir, name))
			}
			if strings.Contains(src, "domain.WorkerForArtifact(") {
				usesShared = true
			}
		}
		if !usesShared {
			t.Fatalf("%s 没有任何调用点使用 domain.WorkerForArtifact", dir)
		}
	}
}
