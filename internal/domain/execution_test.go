package domain

import (
	"strings"
	"testing"
)

func TestTypeScriptExecutionPlanIsExplicitAndImmutable(t *testing.T) {
	plan := NodeExecutionPlan()
	if err := plan.ValidateNode(); err != nil || plan.Runtime != "v24.22.3" ||
		plan.Compiler != "5.9.3" || !strings.HasPrefix(plan.Build, "tsc -p tsconfig.json") {
		t.Fatalf("TypeScript 方案未声明完整工具链：%+v %v", plan, err)
	}
	plan.Build = "echo 不执行编译"
	if plan.ValidateNode() == nil {
		t.Fatal("执行器只接受其已注册的命令方案")
	}
}
