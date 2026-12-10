package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestParseSurefireReportsAndJavaVueDetection(t *testing.T) {
	if !IsJavaVueFiles(map[string]string{"backend/pom.xml": "<project/>"}) {
		t.Fatalf("应识别 backend/pom.xml 为 Java+Vue3 代码树")
	}
	if IsJavaVueFiles(map[string]string{"go.mod": "module demo"}) {
		t.Fatalf("Go 代码树不应被识别为 Java+Vue3")
	}
	if !isZipMagic([]byte{'P', 'K', 0x03, 0x04, 0x00}) {
		t.Fatalf("应识别 JAR/ZIP 魔数")
	}

	dir := t.TempDir()
	xmlBody := `<?xml version="1.0" encoding="UTF-8"?>
<testsuite name="com.gzw.supervision.SupervisionApplicationTest" tests="3" failures="1" errors="0" skipped="0">
  <testcase classname="com.gzw.supervision.SupervisionApplicationTest" name="healthzReturnsOk()" time="0.1"/>
  <testcase classname="com.gzw.supervision.SupervisionApplicationTest" name="metaReturnsJavaVueStack()" time="0.05"/>
  <testcase classname="com.gzw.supervision.SupervisionApplicationTest" name="investFormRejectsNegativeAmount()" time="0.05">
    <failure message="expected 400">assertion failed</failure>
  </testcase>
</testsuite>`
	if err := os.WriteFile(filepath.Join(dir, "TEST-com.gzw.supervision.SupervisionApplicationTest.xml"), []byte(xmlBody), 0o644); err != nil {
		t.Fatalf("写测试报告失败：%v", err)
	}
	passed, failures, err := parseSurefireReports(dir)
	if err != nil {
		t.Fatalf("解析 Surefire 报告失败：%v", err)
	}
	if len(passed) != 2 || len(failures) != 1 || failures[0] != "investFormRejectsNegativeAmount" {
		t.Fatalf("Surefire 解析结果异常：passed=%v failures=%v", passed, failures)
	}
}

// TestCodeRejectsSilentFallbackToGoWhenJavaToolchainMissing 验证：
// 当单元 AD 明确声明 Java Spring Boot / Vue 3，但当前运行环境缺少离线工具链时，
// Pipeline.Code 必须显式报错拦截，绝不能静默降级为 Go 脚手架（go.mod / main.go）覆盖已有源码。
func TestCodeRejectsSilentFallbackToGoWhenJavaToolchainMissing(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("I3_JAVA_M2", filepath.Join(emptyDir, "missing-m2"))
	t.Setenv("I3_VUE_TOOLCHAIN", filepath.Join(emptyDir, "missing-vue3"))

	missing := JavaVueToolchainMissing()
	if len(missing) < 2 {
		t.Fatalf("缺少离线仓库与 Vue 工具链时应报告至少 2 项缺失，实际：%v", missing)
	}
	if JavaVueToolchainReady() {
		t.Fatalf("缺失工具链时 JavaVueToolchainReady 必须返回 false")
	}

	p := &Pipeline{}
	files, err := p.Code(context.Background(), wf.GenerationInput{
		Unit:   wf.UnitInfo{ID: "pbc-gz", Name: "智慧监管平台", Kind: "pbc"},
		Title:  "智慧监管平台",
		ADText: "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3 + 达梦 DM8",
	})
	if err == nil {
		t.Fatalf("AD 声明 Java+Vue 但工具链缺失时应返回错误拦截，却静默产出了 %d 个文件：%v", len(files), files)
	}
	if !strings.Contains(err.Error(), "拒绝静默降级为 Go 脚手架") {
		t.Fatalf("错误信息应明确说明拒绝静默降级并指引完整镜像构建，实际：%v", err)
	}
	if files != nil {
		t.Fatalf("拦截时不应返回任何文件映射，实际：%v", files)
	}
}
