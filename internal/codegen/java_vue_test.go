package codegen

import (
	"strings"
	"testing"
)

func TestIsJavaVueStackAndJavaVueFiles(t *testing.T) {
	if !IsJavaVueStack("前端 Vue 3 + TypeScript，后端 Java Spring Boot 3 + 达梦 DM8") {
		t.Fatalf("应识别 Java Spring Boot AD 声明")
	}
	if IsJavaVueStack("后端采用 Go 1.26 标准库") {
		t.Fatalf("纯 Go AD 不应识别为 Java 栈")
	}
	files := JavaVueFiles(Spec{
		UnitID:   "pbc-gz",
		UnitName: "智慧监管平台",
		Title:    "US-02 填报端表单",
		Accept:   []string{"当提交表单时则校验金额"},
	})
	paths := map[string]string{}
	for _, f := range files {
		paths[f.Path] = f.Content
	}
	for _, want := range []string{
		"backend/pom.xml",
		"backend/src/main/java/com/gzw/supervision/SupervisionApplication.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestController.java",
		"backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java",
		"frontend/package.json",
		"frontend/src/App.vue",
	} {
		if strings.TrimSpace(paths[want]) == "" {
			t.Fatalf("JavaVueFiles 缺少必要文件 %s", want)
		}
	}
}
