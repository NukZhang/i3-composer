package domain

import "fmt"

const (
	SpecTypeScriptExecutor = "typescript"
	NodeLayeredV1          = "node24-typescript-v1"
)

// ExecutionPlan 在审批时锁定可执行的技术方案。命令用于核对，执行器按注册表传递参数。
type ExecutionPlan struct {
	Executor string `json:"executor"`
	Runtime  string `json:"runtime"`
	Compiler string `json:"compiler"`
	Types    string `json:"types"`
	LockSHA  string `json:"lockSha"`
	Build    string `json:"build"`
	Test     string `json:"test"`
	Start    string `json:"start"`
	Format   string `json:"format"`
}

func NodeExecutionPlan() ExecutionPlan {
	return ExecutionPlan{
		Executor: NodeLayeredV1, Runtime: "v24.22.3", Compiler: "5.9.3", Types: "24.10.1",
		LockSHA: "sha256:9b4289c1db93b518f9d7f3ef8874a9bd1457ba6dc937e5158f3465c2b0d44cb3",
		Build:   "tsc -p tsconfig.json --typeRoots <工具链>/node_modules/@types --noEmitOnError --rootDir . --outDir <编译目录>/dist",
		Test:    "node --test --test-reporter <平台报告器> dist/test/*.test.js",
		Start:   "node src/main.js", Format: "node-zip-v1",
	}
}

func (p ExecutionPlan) ValidateNode() error {
	if p != NodeExecutionPlan() {
		return fmt.Errorf("不支持的 Node 执行方案或版本 %q", p.Executor)
	}
	return nil
}
