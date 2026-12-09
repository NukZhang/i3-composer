package pipeline

import (
	"os"
	"path/filepath"
	"testing"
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
