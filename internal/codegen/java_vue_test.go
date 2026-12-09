package codegen

import (
	"strings"
	"testing"
)

func TestIsJavaVueStack(t *testing.T) {
	if !IsJavaVueStack("# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 17 + Spring Boot 3.2 + 达梦 DM8") {
		t.Fatal("应识别 Vue 3 + Java Spring Boot 架构")
	}
	if IsJavaVueStack("# 架构设计\n采用 Go 1.24 标准库实现 HTTP 服务") {
		t.Fatal("纯 Go 架构不应路由到 Java+Vue3")
	}
}

func TestJavaVueFilesContainsBackendAndFrontend(t *testing.T) {
	files := JavaVueFiles(Spec{
		UnitID:   "pbc-supervision",
		UnitName: "智慧监管平台",
		Title:    "US-02 填报端分组卡片表单",
		ADText:   "Vue 3 + Spring Boot 3",
		Accept:   []string{"FG-01 必填校验通过"},
	})
	byPath := map[string]string{}
	for _, f := range files {
		byPath[f.Path] = f.Content
	}
	for _, want := range []string{
		"backend/pom.xml",
		"backend/src/main/java/com/gzw/supervision/SupervisionApplication.java",
		"backend/src/main/java/com/gzw/supervision/HealthController.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestController.java",
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java",
		"backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java",
		"frontend/package.json",
		"frontend/vite.config.js",
		"frontend/src/App.vue",
	} {
		if strings.TrimSpace(byPath[want]) == "" {
			t.Fatalf("缺少必要文件 %s", want)
		}
	}
	if !strings.Contains(byPath["backend/pom.xml"], "spring-boot-starter-web") {
		t.Fatal("pom.xml 应包含 spring-boot-starter-web")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/SupervisionApplication.java"], `System.err.println("listen="`) {
		t.Fatal("SupervisionApplication 应按 deployer 契约输出 listen= 地址")
	}
}

func TestJavaVueFilesRestoresUploadedPrototype100Percent(t *testing.T) {
	sampleProto := `<!doctype html>
<html lang="zh-CN"><head><title>智慧国资监管平台 · 交互式原型</title><style>:root{--color-primary:#2481F2}</style></head>
<body><div id="app"></div><script>
(() => {
  'use strict';
  const ENTERPRISES = [{id:101,name:'示例企业'}];
  const USERS = [{id:1,username:'reporter-a',enabled:true}];
  const state = { user:null, nextId:5000, finSubmissions:[], investRecords:[], auditLogs:[], invSelectedCols:{} };
  function render() { document.getElementById('app').textContent = 'PROTO_OK'; }
  render();
})();
</script></body></html>`

	files := JavaVueFiles(Spec{
		UnitID:        "pbc-supervision",
		UnitName:      "智慧监管平台",
		Title:         "US-05 投资全生命周期流转",
		ADText:        "Vue 3 + Spring Boot 3",
		ProtoHTML:     sampleProto,
		ProtoFileName: "prototype.html",
	})
	byPath := map[string]string{}
	for _, f := range files {
		byPath[f.Path] = f.Content
	}
	idx := byPath["frontend/index.html"]
	if !strings.Contains(idx, "--color-primary:#2481F2") || !strings.Contains(idx, "智慧国资监管平台 · 交互式原型") {
		t.Fatal("frontend/index.html 必须 100% 保留上传原型的样式与标题")
	}
	if !strings.Contains(idx, "api/v1/runtime/state") || !strings.Contains(idx, `id="i3-vue-bridge"`) {
		t.Fatal("frontend/index.html 应注入 Spring Boot 3 状态持久化桥接与 Vue 3 挂载点")
	}
	if !strings.Contains(byPath["frontend/src/App.vue"], "i3-vue3-bridge") {
		t.Fatal("原型还原模式下 App.vue 应输出轻量化 Vue 3 联调状态组件")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/HealthController.java"], `res.put("prototypeRestored", true)`) {
		t.Fatal("HealthController 应报告 prototypeRestored=true")
	}
}
