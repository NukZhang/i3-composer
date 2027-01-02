package pipeline

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/wf"
)

func TestParseSurefireReportsAndJavaVueDetection(t *testing.T) {
	if !IsJavaVueFiles(map[string]string{"backend/pom.xml": "<project/>"}) {
		t.Fatalf("应识别 backend/pom.xml 为 Java+Vue3 代码树")
	}
	if !IsJavaVueFiles(map[string]string{"pom.xml": "<project/>"}) {
		t.Fatalf("应兼容识别根目录 pom.xml 为 Java 代码树")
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

// TestJavaVueToolchainMissingRejectsAbsentOrNonExecutableJava 验证 #IL5HV7：
// 即使离线 Maven 仓库、Vue 工具链和 mvn 均就绪，只要 PATH 中缺失 java 或 java 不可执行，
// JavaVueToolchainMissing 仍必须报告 "JDK 21 (java)" 并阻止静默降级为 Go 脚手架。
func TestJavaVueToolchainMissingRejectsAbsentOrNonExecutableJava(t *testing.T) {
	m2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(m2, "org", "springframework", "boot"), 0o755); err != nil {
		t.Fatal(err)
	}
	vue := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vue, "node_modules", "vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vue, "node_modules", "vite", "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mvn"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I3_JAVA_M2", m2)
	t.Setenv("I3_VUE_TOOLCHAIN", vue)
	t.Setenv("PATH", bin)

	// 1) PATH 中完全没有 java：必须报告缺失 JDK 21 (java)，并拦截生成。
	if missing := JavaVueToolchainMissing(); !slices.Equal(missing, []string{"JDK 21 (java)"}) {
		t.Fatalf("缺失 java 时应精确报告 [JDK 21 (java)]，实际：%v", missing)
	}
	if JavaVueToolchainReady() {
		t.Fatal("缺失 java 时 JavaVueToolchainReady 必须返回 false")
	}
	p := &Pipeline{}
	files, err := p.Code(context.Background(), wf.GenerationInput{
		Unit:   wf.UnitInfo{ID: "pbc-gz", Name: "智慧监管平台", Kind: "pbc"},
		Title:  "智慧监管平台",
		ADText: "# 架构设计\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3",
	})
	if err == nil || !strings.Contains(err.Error(), "JDK 21 (java)") || !strings.Contains(err.Error(), "拒绝静默降级为 Go 脚手架") {
		t.Fatalf("缺失 java 时必须报错并拒绝降级，实际 files=%v err=%v", files, err)
	}

	// 2) PATH 中有同名但无执行权限的 java 文件：仍必须报告缺失 JDK 21 (java)。
	javaPath := filepath.Join(bin, "java")
	if err := os.WriteFile(javaPath, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if missing := JavaVueToolchainMissing(); !slices.Equal(missing, []string{"JDK 21 (java)"}) {
		t.Fatalf("不可执行的 java 仍应报告 [JDK 21 (java)]，实际：%v", missing)
	}

	// 3) 赋予可执行权限后，模拟 JDK 21 探针通过。
	if err := os.Chmod(javaPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if missing := JavaVueToolchainMissing(); len(missing) != 0 || !JavaVueToolchainReady() {
		t.Fatalf("可执行模拟 java 就绪后应识别通过，实际 missing=%v", missing)
	}
}

// TestBuildJavaJarCommandInjectsPersistentDataDirAndJDBC 验证 #IL29WL：
// 启动 Java Spring Boot JAR 时，复用 specDataDir(pbc, env) 创建 <dir>/h2 与 <dir>/tmp，
// 注入持久化环境变量、-Djava.io.tmpdir 与按 (pbc, env) 隔离的 H2 文件库 JDBC URL，并尊重外部数据源覆盖。
func TestBuildJavaJarCommandInjectsPersistentDataDirAndJDBC(t *testing.T) {
	storeRoot := t.TempDir()
	p := &Pipeline{Store: artifacts.New(storeRoot)}

	cmdVerify, err := p.buildJavaJarCommand("/usr/bin/java", "/tmp/demo.jar", "pbc-gz", "verify", []string{"PATH=/usr/bin", "DM_JDBC_URL="})
	if err != nil {
		t.Fatalf("buildJavaJarCommand(verify) 失败：%v", err)
	}

	wantDir, err := p.specDataDir("pbc-gz", "verify")
	if err != nil {
		t.Fatalf("specDataDir 失败：%v", err)
	}
	wantH2Dir := filepath.Join(wantDir, "h2")
	wantTmpDir := filepath.Join(wantDir, "tmp")

	for _, dir := range []string{wantH2Dir, wantTmpDir} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("期望已创建持久化目录 %s，实际 err=%v", dir, err)
		}
	}

	wantTmpArg := "-Djava.io.tmpdir=" + wantTmpDir
	if !slices.Contains(cmdVerify.Args, wantTmpArg) {
		t.Fatalf("JVM 启动参数缺少 %s，实际 args=%v", wantTmpArg, cmdVerify.Args)
	}

	wantURL := "jdbc:h2:file:" + filepath.ToSlash(filepath.Join(wantH2Dir, "app")) + ";MODE=PostgreSQL;DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE"
	if got := envValue(cmdVerify.Env, "I3_SPEC_DATA_DIR"); got != wantDir {
		t.Fatalf("I3_SPEC_DATA_DIR=%q, want %q", got, wantDir)
	}
	if got := envValue(cmdVerify.Env, "I3_DATA_DIR"); got != wantDir {
		t.Fatalf("I3_DATA_DIR=%q, want %q", got, wantDir)
	}
	if got := envValue(cmdVerify.Env, "I3_UNIT_ID"); got != "pbc-gz" {
		t.Fatalf("I3_UNIT_ID=%q, want pbc-gz", got)
	}
	if got := envValue(cmdVerify.Env, "PBC_JDBC_URL"); got != wantURL {
		t.Fatalf("PBC_JDBC_URL=%q, want %q", got, wantURL)
	}
	if got := envValue(cmdVerify.Env, "DM_JDBC_URL"); got != wantURL {
		t.Fatalf("DM_JDBC_URL=%q, want %q", got, wantURL)
	}
	if got := envValue(cmdVerify.Env, "SPRING_DATASOURCE_URL"); got != wantURL {
		t.Fatalf("SPRING_DATASOURCE_URL=%q, want %q", got, wantURL)
	}
	if !strings.Contains(wantURL, "/spec-data/") || strings.Contains(wantURL, "i3-supervision-db-") || strings.Contains(wantURL, "h2:mem") || strings.Contains(wantURL, "MODE=Oracle") || strings.Contains(wantURL, "java.io.tmpdir") {
		t.Fatalf("持久化 JDBC URL 必须落在 spec-data 持久化目录且不得为内存库、MODE=Oracle 或旧 /tmp 路径：%q", wantURL)
	}

	// 验证显式 MySQL 8 JAR 切换到 MODE=MySQL 文件型 H2（仍落盘至 spec-data/<hash>/h2/app）。
	mysqlDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mysqlDir, "pbc.yaml"), []byte("architecture:\n  persistence: {provider: mysql8, access: mybatis-plus, migration: flyway}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdMySQLH2, err := p.buildJavaJarCommand("/usr/bin/java", filepath.Join(mysqlDir, "app.jar"), "pbc-mysql", "verify", []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatalf("buildJavaJarCommand(mysql jar) 失败：%v", err)
	}
	if got := envValue(cmdMySQLH2.Env, "SPRING_DATASOURCE_URL"); !strings.Contains(got, "jdbc:h2:file:") || !strings.Contains(got, ";MODE=MySQL;DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE") {
		t.Fatalf("MySQL 工程应注入 MODE=MySQL 文件型 H2，实际：%q", got)
	}

	// 验证不同环境 (pbc, env) 完全隔离，消除 H2 文件锁冲突。
	cmdSIT, err := p.buildJavaJarCommand("/usr/bin/java", "/tmp/demo.jar", "pbc-gz", "sit", []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatalf("buildJavaJarCommand(sit) 失败：%v", err)
	}
	if envValue(cmdSIT.Env, "I3_SPEC_DATA_DIR") == envValue(cmdVerify.Env, "I3_SPEC_DATA_DIR") {
		t.Fatalf("不同环境不应共享同一 I3_SPEC_DATA_DIR：%q", envValue(cmdSIT.Env, "I3_SPEC_DATA_DIR"))
	}
	if envValue(cmdSIT.Env, "DM_JDBC_URL") == envValue(cmdVerify.Env, "DM_JDBC_URL") {
		t.Fatalf("不同环境不应共享同一 H2 JDBC URL：%q", envValue(cmdSIT.Env, "DM_JDBC_URL"))
	}

	// 验证外部显式指定 DM_JDBC_URL 时不被 H2 覆盖。
	extMySQL := "jdbc:mysql://mysql.internal:3306/supervision?useSSL=false"
	cmdMySQL, err := p.buildJavaJarCommand("/usr/bin/java", "/tmp/demo.jar", "pbc-gz", "sit", []string{"PATH=/usr/bin", "DM_JDBC_URL=" + extMySQL})
	if err != nil {
		t.Fatalf("buildJavaJarCommand(external DM_JDBC_URL) 失败：%v", err)
	}
	if got := envValue(cmdMySQL.Env, "DM_JDBC_URL"); got != extMySQL {
		t.Fatalf("外部 DM_JDBC_URL 被意外改写：%q", got)
	}
	if got := envValue(cmdMySQL.Env, "SPRING_DATASOURCE_URL"); got != "" {
		t.Fatalf("外部指定 DM_JDBC_URL 时不应再注入 H2 SPRING_DATASOURCE_URL，实际：%q", got)
	}

	// 验证外部显式指定 SPRING_DATASOURCE_URL 时不被 H2 覆盖。
	extPG := "jdbc:postgresql://pg.internal:5432/supervision"
	cmdPG, err := p.buildJavaJarCommand("/usr/bin/java", "/tmp/demo.jar", "pbc-gz", "sit", []string{"PATH=/usr/bin", "SPRING_DATASOURCE_URL=" + extPG})
	if err != nil {
		t.Fatalf("buildJavaJarCommand(external SPRING_DATASOURCE_URL) 失败：%v", err)
	}
	if got := envValue(cmdPG.Env, "SPRING_DATASOURCE_URL"); got != extPG {
		t.Fatalf("外部 SPRING_DATASOURCE_URL 被意外改写：%q", got)
	}
	if got := envValue(cmdPG.Env, "DM_JDBC_URL"); got != "" {
		t.Fatalf("外部指定 SPRING_DATASOURCE_URL 时不应再注入 H2 DM_JDBC_URL，实际：%q", got)
	}
}

// TestJavaV5OfflineEndToEnd 在离线 JDK 21 + Maven + Vue 3 容器中（设置 I3_TEST_V5_OFFLINE=1）
// 实弹验证 AD 未指定语言与数据库时，默认生成企业标准 Java V5（PostgreSQL 16+）与显式 MySQL 8 的完整闭环：
// Code → Test（含 Vite、MyBatis-Plus、Flyway、ArchUnit、SecurityContext、DddContractTest）→ Build（含 JAR 迁移检查）→ Deploy（文件型 H2 落盘 + /healthz & / 返回 200）。
func TestJavaV5OfflineEndToEnd(t *testing.T) {
	if os.Getenv("I3_TEST_V5_OFFLINE") != "1" {
		t.Skip("在具备 JDK 21 / Maven / Vue 3 离线工具链的容器内设置 I3_TEST_V5_OFFLINE=1 运行")
	}
	if missing := JavaVueToolchainMissing(); len(missing) > 0 {
		t.Fatalf("离线 Java/Vue 工具链缺失：%v", missing)
	}

	for _, tc := range []struct {
		name        string
		unitID      string
		adText      string
		withContract bool
		wantDialect string
		wantScope   string
	}{
		{
			name:        "default_pg16_plain",
			unitID:      "pbc-v5-pg-plain",
			adText:      "# 架构设计\n常规台账管理，未指定开发语言与数据库。",
			wantDialect: domain.DBDialectPostgreSQL,
			wantScope:   domain.TestScopeScaffold,
		},
		{
			name:         "default_pg16_with_contract",
			unitID:       "pbc-v5-pg-ddd",
			adText:       "",
			withContract: true,
			wantDialect:  domain.DBDialectPostgreSQL,
			wantScope:    "",
		},
		{
			name:        "explicit_mysql8",
			unitID:      "pbc-v5-mysql",
			adText:      "# 架构设计\n数据库采用 MySQL 8.0 持久化。",
			wantDialect: domain.DBDialectMySQL,
			wantScope:   domain.TestScopeScaffold,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestPipeline(t)
			in := wf.GenerationInput{
				Unit:   wf.UnitInfo{ID: tc.unitID, Name: tc.name, Kind: "pbc"},
				Title:  tc.name,
				ADText: tc.adText,
			}
			if tc.withContract {
				in.ADContract = dddContract()
			}
			files, err := p.Code(t.Context(), in)
			if err != nil {
				t.Fatalf("Code 失败：%v", err)
			}
			testOut, err := p.Test(t.Context(), tc.unitID, "1.0.1", domain.KindPBC, files)
			if err != nil {
				t.Fatalf("离线 Test 失败：%v\n%s", err, testOut.Output)
			}
			if testOut.Pass < 4 || testOut.Pass != testOut.Total {
				t.Fatalf("测试数异常：pass=%d total=%d passed=%v", testOut.Pass, testOut.Total, testOut.Passed)
			}
			if testOut.Scope != tc.wantScope {
				t.Fatalf("TestScope=%q，期望 %q（passed=%v）", testOut.Scope, tc.wantScope, testOut.Passed)
			}
			built, err := p.Build(t.Context(), tc.unitID, "1.0.1", domain.KindPBC, files)
			if err != nil {
				t.Fatalf("离线 Build 失败：%v", err)
			}
			if !built.Binary || !strings.HasPrefix(built.Digest, "sha256:") {
				t.Fatalf("构建产物异常：%+v", built)
			}
			dep, err := p.Deploy(t.Context(), tc.unitID, "test", "1.0.1", built.Digest, true)
			if err != nil {
				t.Fatalf("Deploy 启动 Java JAR 失败：%v", err)
			}
			defer p.Stop(tc.unitID, "test")

			for _, ep := range []string{"/healthz", "/api/v1/meta", "/"} {
				resp, err := http.Get(dep.URL + ep)
				if err != nil {
					t.Fatalf("访问 %s 失败：%v", ep, err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("%s 应返回 200，实际 %d", ep, resp.StatusCode)
				}
			}

			dataDir, err := p.specDataDir(tc.unitID, "test")
			if err != nil {
				t.Fatal(err)
			}
			matches, _ := filepath.Glob(filepath.Join(dataDir, "h2", "app*.db"))
			if len(matches) == 0 {
				t.Fatalf("文件型 H2 未落盘到 %s/h2/app*.db", dataDir)
			}
			t.Logf("%s 离线实弹通过：测试 %d/%d（scope=%q）· digest=%s · URL=%s · H2=%v",
				tc.name, testOut.Pass, testOut.Total, testOut.Scope, built.Digest[:19], dep.URL, matches)
		})
	}
}
