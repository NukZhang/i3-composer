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
	files := legacyJavaVueFiles(Spec{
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
		"backend/src/main/resources/application.yml",
		"backend/src/main/resources/db/migration/common/V001__init_schema.sql",
		"backend/src/main/java/com/gzw/supervision/SupervisionApplication.java",
		"backend/src/main/java/com/gzw/supervision/HealthController.java",
		"backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java",
		"backend/src/main/java/com/gzw/supervision/common/DecimalJsonConfig.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestException.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestService.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestController.java",
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateRepository.java",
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

	pom := byPath["backend/pom.xml"]
	for _, dep := range []string{
		"spring-boot-starter-web",
		"spring-boot-starter-jdbc",
		"spring-boot-starter-validation",
		"spring-boot-starter-actuator",
		"com.h2database",
		"spring-boot-starter-test",
		"mysql-connector-j",
		"org.postgresql:postgresql",
		"sqlite-jdbc",
		"spring-boot-starter-data-redis",
		"http://127.0.0.1:3500/v1.0/state/statestore",
	} {
		if !strings.Contains(pom, dep) {
			t.Fatalf("backend/pom.xml 应包含依赖或离线预热说明 %s", dep)
		}
	}

	yml := byPath["backend/src/main/resources/application.yml"]
	for _, token := range []string{
		"${DM_JDBC_URL:jdbc:h2:file:${I3_SPEC_DATA_DIR:${I3_DATA_DIR:./data}}/h2/app;MODE=Oracle;DATABASE_TO_UPPER=false;AUTO_SERVER=FALSE}",
		"${DM_DRIVER_CLASS_NAME:org.h2.Driver}",
		"${DM_USERNAME:sa}",
		"${DM_PASSWORD:}",
		"MODE=Oracle",
		"DATABASE_TO_UPPER=false",
		"DAPR_HTTP_ENDPOINT",
		"DAPR_STATE_STORE",
		"http://127.0.0.1:3500/v1.0/state/statestore",
	} {
		if !strings.Contains(yml, token) {
			t.Fatalf("application.yml 缺少数据源或 Dapr 配置要素 %s", token)
		}
	}
	for _, forbidden := range []string{"java.io.tmpdir", "h2:mem"} {
		if strings.Contains(yml, forbidden) {
			t.Fatalf("application.yml 严禁包含非持久化默认路径 %s", forbidden)
		}
	}

	// 验证 pom.xml 已以正式依赖声明离线预热的 MySQL / PostgreSQL / SQLite runtime 驱动
	for _, runtimeDep := range []string{
		"<artifactId>mysql-connector-j</artifactId>",
		"<artifactId>postgresql</artifactId>",
		"<artifactId>sqlite-jdbc</artifactId>",
	} {
		if !strings.Contains(pom, runtimeDep) {
			t.Fatalf("backend/pom.xml 应显式声明 runtime 驱动依赖 %s 以便容器注入 DM_JDBC_URL 开箱即用", runtimeDep)
		}
	}

	sql := byPath["backend/src/main/resources/db/migration/common/V001__init_schema.sql"]
	for _, table := range []string{
		"sys_schema_migration",
		"sys_enterprise",
		"sys_user",
		"sys_user_session",
		"sys_audit_log",
		"fin_submission",
		"inv_record",
		"inv_record_version",
		"sys_runtime_snapshot",
	} {
		if !strings.Contains(sql, "CREATE TABLE IF NOT EXISTS "+table) {
			t.Fatalf("V001__init_schema.sql 缺少核心表 %s", table)
		}
	}
	if !strings.Contains(sql, "checksum VARCHAR(128)") {
		t.Fatal("V001__init_schema.sql 中 sys_schema_migration 必须包含 checksum 字段")
	}

	// 验证 SchemaMigrationRunner 已升级为多版本增量扫描器（#IL29WL）
	runner := byPath["backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java"]
	for _, token := range []string{
		"PathMatchingResourcePatternResolver",
		"classpath*:db/migration/common/V*__*.sql",
		"Comparator.comparingInt(MigrationScript::versionNumber)",
		"SEED_V001",
		"checksum",
		"ALTER TABLE sys_schema_migration ADD COLUMN checksum",
		"isAlreadyExistsColumnError",
		"isAlreadyExistsObjectError",
		"isDestructiveStatement",
		"42S21",
		"42701",
		"42121",
		"1060",
		"-2123",
	} {
		if !strings.Contains(runner, token) {
			t.Fatalf("SchemaMigrationRunner.java 缺少多版本增量迁移与哨兵保护要素：%s", token)
		}
	}
	if strings.Contains(runner, `private static final String MIGRATION_PATH = "db/migration/common/V001__init_schema.sql"`) {
		t.Fatal("SchemaMigrationRunner.java 不得再硬编码单版本 V001 迁移路径")
	}
	if runner != JavaVueSchemaMigrationRunner() {
		t.Fatal("JavaVueFiles 生成的 SchemaMigrationRunner.java 应与 JavaVueSchemaMigrationRunner() 完全一致")
	}

	// 验证 RuntimeStateController.parseJson 为 Fail-Closed，严禁吞错返回空 Map 覆盖真实数据（#IL29WL）
	rtCtrl := byPath["backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java"]
	for _, token := range []string{
		"LoggerFactory.getLogger(RuntimeStateController.class)",
		"HttpStatus.INTERNAL_SERVER_ERROR",
		"ResponseStatusException",
		"log.error(",
	} {
		if !strings.Contains(rtCtrl, token) {
			t.Fatalf("RuntimeStateController.java 缺少 Fail-Closed 错误日志或 500 抛出要素：%s", token)
		}
	}
	if strings.Contains(rtCtrl, "catch (Exception ex) {\n      return new LinkedHashMap<>();") {
		t.Fatal("RuntimeStateController.parseJson 严禁静默吞掉反序列化异常并返回空 Map")
	}

	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/SupervisionApplication.java"], `System.err.println("listen="`) {
		t.Fatal("SupervisionApplication 应按 deployer 契约输出 listen= 地址")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/HealthController.java"], `SELECT 1`) {
		t.Fatal("HealthController 应包含 SELECT 1 数据库连通性探针")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/HealthController.java"], `System.getenv("COMMIT")`) {
		t.Fatal("HealthController 应透出 COMMIT 环境变量供远端 SIT 核对版本")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java"], "opt_version = opt_version + 1") {
		t.Fatal("InvestRepository 必须实现基于 opt_version 的乐观锁条件更新 SQL")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/invest/InvestService.java"], "TransactionTemplate") {
		t.Fatal("InvestService 必须使用 TransactionTemplate 管理写事务")
	}
	if !strings.Contains(byPath["backend/src/main/java/com/gzw/supervision/invest/InvestController.java"], `/invest/FG-03/records/{id}/transfer`) {
		t.Fatal("InvestController 应暴露 AD 1.0.3 标准 FG-03 转入接口")
	}

	// 严格核查已彻底移除内存集合与临时文件伪持久化
	for _, path := range []string{
		"backend/src/main/java/com/gzw/supervision/invest/InvestController.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestService.java",
		"backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java",
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java",
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateRepository.java",
	} {
		src := byPath[path]
		for _, forbidden := range []string{"CopyOnWriteArrayList", "ConcurrentHashMap", "i3-supervision-state-", "Files.writeString"} {
			if strings.Contains(src, forbidden) {
				t.Fatalf("%s 不得包含伪持久化代码 %s", path, forbidden)
			}
		}
	}

	testSrc := byPath["backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java"]
	for _, check := range []string{
		"jdbc:h2:mem:supervision_test",
		"JdbcTemplate",
		"sys_schema_migration",
		"SEED_V001",
		"isInternalServerError()",
		"Idempotency-Key",
		"isConflict()",
		"/api/v1/invest/FG-03/records/",
		"sys_runtime_snapshot",
		"/export",
	} {
		if !strings.Contains(testSrc, check) {
			t.Fatalf("SupervisionApplicationTest 缺少关键真实数据库测试覆盖：%s", check)
		}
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

	files := legacyJavaVueFiles(Spec{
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
