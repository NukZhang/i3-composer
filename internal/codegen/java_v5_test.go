package codegen

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestJavaV5FilesDefaultPostgreSQLAndOfflineDependencies(t *testing.T) {
	files, err := JavaV5Files(Spec{
		UnitID:   "pbc-ledger",
		UnitName: "台账管理服务",
		Title:    "台账初始化",
		ADText:   "# 架构设计\n普通业务台账管理，未指定开发语言与数据库。",
	})
	if err != nil {
		t.Fatalf("JavaV5Files 失败：%v", err)
	}
	root, err := JavaRootPackage("pbc-ledger", "")
	if err != nil {
		t.Fatal(err)
	}
	rootPath := strings.ReplaceAll(root, ".", "/")

	// 1. 核对核心 V5 文件全部存在
	for _, want := range []string{
		"pbc.yaml",
		"backend/pom.xml",
		"backend/src/main/resources/application.yml",
		"database/migrations/common/V001__init.sql",
		"database/migrations.lock.json",
		"backend/src/main/java/" + rootPath + "/Application.java",
		"backend/src/main/java/" + rootPath + "/common/config/MybatisPlusConfig.java",
		"backend/src/main/java/" + rootPath + "/common/security/SecurityContextHolder.java",
		"backend/src/main/java/" + rootPath + "/interfaces/HealthController.java",
		"backend/src/main/java/" + rootPath + "/interfaces/SessionController.java",
		"backend/src/main/java/" + rootPath + "/modules/core/domain/PbcRecord.java",
		"backend/src/main/java/" + rootPath + "/modules/core/repository/mybatis/PbcRecordMapper.java",
		"backend/src/main/resources/mapper/core/PbcRecordMapper.xml",
		"backend/src/test/java/" + rootPath + "/ScaffoldHealthTest.java",
		"backend/src/test/java/" + rootPath + "/ModuleBoundaryTest.java",
		"backend/src/test/java/" + rootPath + "/SecurityContextTest.java",
		"frontend/package.json",
		"frontend/vite.config.js",
		"frontend/index.html",
		"frontend/src/main.ts",
		"frontend/src/App.vue",
	} {
		if strings.TrimSpace(files[want]) == "" {
			t.Fatalf("企业标准 V5 骨架缺少文件 %s", want)
		}
	}
	if _, hasGoMod := files["go.mod"]; hasGoMod {
		t.Fatal("默认 V5 Java 工程不得包含 go.mod")
	}

	// 2. 核对默认 PostgreSQL 16+ 与 V5 关键配置
	if !strings.Contains(files["pbc.yaml"], "provider: postgresql16") ||
		!strings.Contains(files["pbc.yaml"], "access: mybatis-plus") ||
		!strings.Contains(files["pbc.yaml"], "migration: flyway") {
		t.Fatalf("pbc.yaml 应默认 PostgreSQL 16+ / MyBatis-Plus / Flyway：\n%s", files["pbc.yaml"])
	}

	pom := files["backend/pom.xml"]
	for _, want := range []string{
		"<version>3.3.5</version>",
		"<java.version>21</java.version>",
		"<artifactId>mybatis-plus-spring-boot3-starter</artifactId>",
		"<version>3.5.7</version>",
		"<artifactId>flyway-core</artifactId>",
		"<artifactId>flyway-database-postgresql</artifactId>",
		"<artifactId>postgresql</artifactId>",
		"<artifactId>archunit</artifactId>",
		"<version>1.3.0</version>",
		"<artifactId>h2</artifactId>",
	} {
		if !strings.Contains(pom, want) {
			t.Fatalf("backend/pom.xml 缺少 V5 必要元素 %s", want)
		}
	}
	for _, forbidden := range []string{"lombok", "springdoc", "dapr-sdk", "io.dapr"} {
		if strings.Contains(strings.ToLower(pom), forbidden) {
			t.Fatalf("backend/pom.xml 严禁引入未预装离线依赖 %s", forbidden)
		}
	}

	yml := files["backend/src/main/resources/application.yml"]
	for _, want := range []string{
		"shutdown: graceful",
		"MODE=PostgreSQL;DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE",
		"PBC_JDBC_URL",
		"classpath*:/mapper/**/*.xml",
		"map-underscore-to-camel-case: true",
	} {
		if !strings.Contains(yml, want) {
			t.Fatalf("application.yml 缺少 %s：\n%s", want, yml)
		}
	}
	for _, forbidden := range []string{"h2:mem", "MODE=Oracle", "java.io.tmpdir"} {
		if strings.Contains(yml, forbidden) {
			t.Fatalf("application.yml 严禁包含 %s", forbidden)
		}
	}

	// 3. 校验 migrations.lock.json 摘要与 V001__init.sql 完全一致
	var lock map[string]string
	if err := json.Unmarshal([]byte(files["database/migrations.lock.json"]), &lock); err != nil {
		t.Fatalf("migrations.lock.json JSON 无效：%v", err)
	}
	wantSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(files["database/migrations/common/V001__init.sql"])))
	if lock["V001__init.sql"] != wantSHA {
		t.Fatalf("migrations.lock.json 摘要不匹配：got %q want %q", lock["V001__init.sql"], wantSHA)
	}
	if !strings.Contains(files["database/migrations/common/V001__init.sql"], "tenant_id VARCHAR(64) NOT NULL DEFAULT 'default'") {
		t.Fatal("V001__init.sql 业务表首列必须为 tenant_id")
	}

	// 4. 校验前端 inline favicon 零 404
	if !strings.Contains(files["frontend/index.html"], `rel="icon" href="data:,"`) {
		t.Fatal("frontend/index.html 必须包含 inline favicon 避免 404")
	}
}

func TestJavaV5FilesExplicitMySQLAndADContract(t *testing.T) {
	contract := &domain.ADContract{
		Confirmed: true,
		Datastores: []domain.ADDatastore{
			{Name: "orders_db", Kind: "MySQL 8"},
		},
		Tables: []domain.ADTable{
			{ID: "T-01", Name: "biz_order"},
		},
		APIs: []domain.ADAPI{
			{Method: "GET", Path: "/api/orders", Response: "items"},
		},
		Events: []domain.ADEvent{
			{Topic: "order.created", Direction: "pub", Payload: "id"},
		},
		Entities: []domain.ADEntity{
			{Name: "订单", Fields: []domain.ADField{{Name: "id", Type: "string", Required: true}}},
		},
	}
	spec := Spec{
		UnitID:     "pbc-order",
		UnitName:   "订单中心",
		ADText:     "# AD\n订单核心服务。",
		ADContract: contract,
	}
	files, err := JavaV5Files(spec)
	if err != nil {
		t.Fatalf("JavaV5Files(MySQL) 失败：%v", err)
	}
	for _, f := range DDDJavaVueFiles(spec) {
		files[f.Path] = f.Content
	}
	if !strings.Contains(files["pbc.yaml"], "provider: mysql8") {
		t.Fatalf("显式 MySQL 8 时 pbc.yaml 应为 mysql8：\n%s", files["pbc.yaml"])
	}
	if !strings.Contains(files["backend/pom.xml"], "<artifactId>flyway-mysql</artifactId>") ||
		!strings.Contains(files["backend/pom.xml"], "<artifactId>mysql-connector-j</artifactId>") {
		t.Fatalf("显式 MySQL 8 时 pom.xml 应切换 MySQL 依赖：\n%s", files["backend/pom.xml"])
	}
	if !strings.Contains(files["backend/src/main/resources/application.yml"], "MODE=MySQL;DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE") {
		t.Fatalf("显式 MySQL 8 时 application.yml 应使用 MODE=MySQL")
	}
	if !strings.Contains(files["database/migrations/common/V001__init.sql"], "CREATE TABLE biz_order") {
		t.Fatalf("有 ADContract 表时 V001__init.sql 应包含建表语句：\n%s", files["database/migrations/common/V001__init.sql"])
	}
	if rep := CheckContractCoverage(contract, files); !rep.OK() {
		t.Fatalf("V5 + DDDJavaVueFiles 应 100%% 通过契约一致性检查：%+v", rep)
	}
}
