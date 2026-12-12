package codegen

import (
	"fmt"
	"strings"
)

// IsJavaVueStack 判断单元 AD 架构文档是否明确声明了 Java / Spring Boot（配合 Vue 3）。
// 只要 AD 正文同时或显式要求 Spring Boot / Java 后端，且未声明以 Go 为实现语言，即路由到 Java+Vue3 流水线。
func IsJavaVueStack(adText string) bool {
	low := strings.ToLower(adText)
	if low == "" {
		return false
	}
	return strings.Contains(low, "spring boot") ||
		strings.Contains(low, "springboot") ||
		strings.Contains(low, "java 17") ||
		strings.Contains(low, "java 21") ||
		strings.Contains(low, "jdk 17") ||
		strings.Contains(low, "jdk 21")
}

// JavaVueFiles 生成严格对齐 AD 1.0.3 的 Vue 3 (Vite + TypeScript) + Java Spring Boot 3 (Maven + JDBC + SQL 迁移) 全栈工程。
// 后端采用 Controller → Service → Repository 三层架构，默认持久化至文件型 H2（Oracle 兼容模式），
// 离线 Maven 仓库 /app/toolchains/m2 已预热 mysql-connector-j、postgresql、sqlite-jdbc 与 spring-boot-starter-data-redis，
// 支持通过环境变量无缝切换 JDBC 数据源（MySQL / PostgreSQL / SQLite / 达梦 DM8），并推荐将跨存储业务状态经由
// Dapr State Store HTTP API（${DAPR_HTTP_ENDPOINT:-http://127.0.0.1:3500}/v1.0/state/${DAPR_STATE_STORE:-statestore}）访问以实现零代码切换；
// 若单元已上传 HTML 交互原型（s.ProtoHTML），则 100% 原样保留原型视觉与交互，并通过 Spring Boot 3 数据库持久化接口接通所有 User Story 功能。
func JavaVueFiles(s Spec) []File {
	unitID := s.UnitID
	if unitID == "" {
		unitID = "supervision"
	}
	unitName := s.UnitName
	if unitName == "" {
		unitName = unitID
	}
	title := strings.TrimSpace(s.Title)
	if title == "" {
		title = unitName
	}
	hasProto := strings.TrimSpace(s.ProtoHTML) != ""
	protoFile := strings.TrimSpace(s.ProtoFileName)
	if protoFile == "" && hasProto {
		protoFile = "prototype.html"
	}

	pomXML := `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"
         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 https://maven.apache.org/xsd/maven-4.0.0.xsd">
  <modelVersion>4.0.0</modelVersion>
  <parent>
    <groupId>org.springframework.boot</groupId>
    <artifactId>spring-boot-starter-parent</artifactId>
    <version>3.3.5</version>
    <relativePath/>
  </parent>
  <groupId>com.gzw</groupId>
  <artifactId>supervision-service</artifactId>
  <version>0.1.0</version>
  <properties>
    <java.version>21</java.version>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-web</artifactId>
    </dependency>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-jdbc</artifactId>
    </dependency>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-validation</artifactId>
    </dependency>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-actuator</artifactId>
    </dependency>
    <dependency>
      <groupId>com.h2database</groupId>
      <artifactId>h2</artifactId>
      <scope>runtime</scope>
    </dependency>
    <dependency>
      <groupId>com.mysql</groupId>
      <artifactId>mysql-connector-j</artifactId>
      <scope>runtime</scope>
    </dependency>
    <dependency>
      <groupId>org.postgresql</groupId>
      <artifactId>postgresql</artifactId>
      <scope>runtime</scope>
    </dependency>
    <dependency>
      <groupId>org.xerial</groupId>
      <artifactId>sqlite-jdbc</artifactId>
      <version>3.47.1.0</version>
      <scope>runtime</scope>
    </dependency>
    <!-- 离线工具链 /app/toolchains/m2 已预热 com.mysql:mysql-connector-j、org.postgresql:postgresql、
         org.xerial:sqlite-jdbc（上述已默认声明为 runtime 驱动，注入 DM_JDBC_URL=jdbc:mysql://... 等即可开箱即用）
         以及 org.springframework.boot:spring-boot-starter-data-redis（按需启用）。
         若需在 MySQL / PostgreSQL / Redis / SQLite 之间零代码切换，推荐直接使用 Java 21 HttpClient
         或 Spring RestClient 调用 Dapr State Store HTTP API（http://127.0.0.1:3500/v1.0/state/statestore）。 -->
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-test</artifactId>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <build>
    <plugins>
      <plugin>
        <groupId>org.springframework.boot</groupId>
        <artifactId>spring-boot-maven-plugin</artifactId>
      </plugin>
    </plugins>
  </build>
</project>
`

	appYML := `server:
  address: 127.0.0.1

spring:
  application:
    name: supervision-service
  datasource:
    # 默认持久化至 I3_SPEC_DATA_DIR / I3_DATA_DIR 下的文件型 H2（Oracle 兼容模式），彻底脱离 /tmp；
    # 离线工具链 /app/toolchains/m2 已内置 mysql-connector-j、postgresql、sqlite-jdbc 驱动，
    # 生产/SIT 可通过 DM_JDBC_URL 与 DM_DRIVER_CLASS_NAME 无缝切换达梦 DM8 / MySQL / PostgreSQL / SQLite
    url: ${DM_JDBC_URL:jdbc:h2:file:${I3_SPEC_DATA_DIR:${I3_DATA_DIR:./data}}/h2/app;MODE=Oracle;DATABASE_TO_UPPER=false;AUTO_SERVER=FALSE}
    driver-class-name: ${DM_DRIVER_CLASS_NAME:org.h2.Driver}
    username: ${DM_USERNAME:sa}
    password: ${DM_PASSWORD:}
    hikari:
      pool-name: supervision-hikari
      maximum-pool-size: 10
      connection-timeout: 10000

# 推荐业务状态优先经由 Dapr State Store HTTP API（http://127.0.0.1:3500/v1.0/state/statestore）访问，
# 以便在 MySQL / PostgreSQL / Redis / SQLite 存储组件之间零代码切换；本地单测无 Sidecar 时自动回退 H2。
dapr:
  http-endpoint: ${DAPR_HTTP_ENDPOINT:http://127.0.0.1:${DAPR_HTTP_PORT:3500}}
  state-store: ${DAPR_STATE_STORE:statestore}

management:
  endpoints:
    web:
      exposure:
        include: health,info
`

	v001SQL := `-- AD 1.0.3 初始化核心表结构（ANSI SQL / H2 Oracle Mode / 达梦 DM8 兼容）
CREATE TABLE IF NOT EXISTS sys_schema_migration (
  version VARCHAR(64) PRIMARY KEY,
  checksum VARCHAR(128),
  description VARCHAR(255) NOT NULL,
  applied_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS sys_enterprise (
  id VARCHAR(64) PRIMARY KEY,
  code VARCHAR(64) NOT NULL,
  name VARCHAR(255) NOT NULL,
  status VARCHAR(32) NOT NULL,
  created_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS sys_user (
  id VARCHAR(64) PRIMARY KEY,
  enterprise_id VARCHAR(64) NOT NULL,
  username VARCHAR(64) NOT NULL,
  display_name VARCHAR(128) NOT NULL,
  role_code VARCHAR(32) NOT NULL,
  status VARCHAR(32) NOT NULL,
  created_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS sys_user_session (
  id VARCHAR(64) PRIMARY KEY,
  user_id VARCHAR(64) NOT NULL,
  token_version BIGINT NOT NULL DEFAULT 1,
  expires_at VARCHAR(64) NOT NULL,
  revoked INTEGER NOT NULL DEFAULT 0,
  created_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS sys_audit_log (
  id VARCHAR(64) PRIMARY KEY,
  module VARCHAR(64) NOT NULL,
  action VARCHAR(64) NOT NULL,
  actor VARCHAR(64) NOT NULL,
  target_id VARCHAR(128) NOT NULL,
  detail_json CLOB,
  created_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS fin_submission (
  id VARCHAR(64) PRIMARY KEY,
  enterprise_id VARCHAR(64) NOT NULL,
  period VARCHAR(32) NOT NULL,
  status VARCHAR(32) NOT NULL,
  opt_version BIGINT NOT NULL DEFAULT 1,
  payload_json CLOB,
  created_at VARCHAR(64) NOT NULL,
  updated_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS inv_record (
  id VARCHAR(64) PRIMARY KEY,
  form_code VARCHAR(32) NOT NULL,
  enterprise_id VARCHAR(64) NOT NULL,
  report_period VARCHAR(32) NOT NULL,
  project_name VARCHAR(255) NOT NULL,
  amount DECIMAL(20, 2) NOT NULL,
  status VARCHAR(32) NOT NULL,
  opt_version BIGINT NOT NULL DEFAULT 1,
  transferred_to_id VARCHAR(64),
  idempotency_key VARCHAR(128),
  payload_json CLOB,
  created_by VARCHAR(64) NOT NULL,
  created_at VARCHAR(64) NOT NULL,
  updated_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS inv_record_version (
  id VARCHAR(64) PRIMARY KEY,
  form_code VARCHAR(32) NOT NULL,
  record_id VARCHAR(64) NOT NULL,
  version_no INTEGER NOT NULL,
  action VARCHAR(32) NOT NULL,
  comment_text VARCHAR(512),
  snapshot_json CLOB,
  actor VARCHAR(64) NOT NULL,
  created_at VARCHAR(64) NOT NULL
);

CREATE TABLE IF NOT EXISTS sys_runtime_snapshot (
  unit_id VARCHAR(64) PRIMARY KEY,
  revision BIGINT NOT NULL DEFAULT 0,
  payload_json CLOB,
  updated_at VARCHAR(64) NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sys_user_username ON sys_user (username);
CREATE INDEX IF NOT EXISTS idx_sys_audit_log_created ON sys_audit_log (created_at);
CREATE INDEX IF NOT EXISTS idx_fin_submission_ent_period ON fin_submission (enterprise_id, period);
CREATE INDEX IF NOT EXISTS idx_inv_record_form_status ON inv_record (form_code, status);
CREATE INDEX IF NOT EXISTS idx_inv_record_idem ON inv_record (idempotency_key);
CREATE INDEX IF NOT EXISTS idx_inv_record_version_rec ON inv_record_version (record_id, version_no);
`

	appJava := `package com.gzw.supervision;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.web.context.WebServerInitializedEvent;
import org.springframework.context.ApplicationListener;

@SpringBootApplication
public class SupervisionApplication {
  public static void main(String[] args) {
    SpringApplication app = new SpringApplication(SupervisionApplication.class);
    String addr = System.getenv("ADDR");
    String host = "127.0.0.1";
    int port = 8080;
    if (addr != null && !addr.isBlank()) {
      int idx = addr.lastIndexOf(':');
      if (idx > 0) {
        host = addr.substring(0, idx);
        port = Integer.parseInt(addr.substring(idx + 1));
      } else {
        port = Integer.parseInt(addr.trim());
      }
    }
    // System properties 优先级高于 application.yml，确保部署器通过 ADDR 分配的随机端口始终生效。
    System.setProperty("server.address", host);
    System.setProperty("server.port", String.valueOf(port));

    final String listenHost = host;
    app.addListeners((ApplicationListener<WebServerInitializedEvent>) event -> {
      System.err.println("listen=" + listenHost + ":" + event.getWebServer().getPort());
      System.err.flush();
    });
    app.run(args);
  }
}
`

	schemaMigrationJava := JavaVueSchemaMigrationRunner()

	decimalConfigJava := `package com.gzw.supervision.common;

import com.fasterxml.jackson.core.JsonGenerator;
import com.fasterxml.jackson.databind.JsonSerializer;
import com.fasterxml.jackson.databind.SerializerProvider;
import com.fasterxml.jackson.databind.module.SimpleModule;
import java.io.IOException;
import java.math.BigDecimal;
import org.springframework.boot.autoconfigure.jackson.Jackson2ObjectMapperBuilderCustomizer;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

/**
 * 按 AD 1.0.3 ADR-01 将 BigDecimal 统一序列化为十进制明文字符串，避免前端 IEEE-754 浮点精度丢失。
 */
@Configuration
public class DecimalJsonConfig {
  @Bean
  public Jackson2ObjectMapperBuilderCustomizer bigDecimalPlainStringCustomizer() {
    return builder -> {
      SimpleModule module = new SimpleModule("Adr01BigDecimalModule");
      module.addSerializer(BigDecimal.class, new JsonSerializer<>() {
        @Override
        public void serialize(BigDecimal value, JsonGenerator gen, SerializerProvider serializers) throws IOException {
          if (value == null) {
            gen.writeNull();
          } else {
            gen.writeString(value.toPlainString());
          }
        }
      });
      builder.modulesToInstall(module);
    };
  }
}
`

	healthJava := fmt.Sprintf(`package com.gzw.supervision;

import java.util.LinkedHashMap;
import java.util.Map;
import org.springframework.context.annotation.DependsOn;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@DependsOn("schemaMigrationRunner")
public class HealthController {
  private final JdbcTemplate jdbcTemplate;

  public HealthController(JdbcTemplate jdbcTemplate) {
    this.jdbcTemplate = jdbcTemplate;
  }

  @GetMapping("/healthz")
  public ResponseEntity<Map<String, Object>> healthz() {
    Map<String, Object> res = new LinkedHashMap<>();
    boolean dbOk = false;
    String dbError = null;
    try {
      Integer ping = jdbcTemplate.queryForObject("SELECT 1", Integer.class);
      dbOk = ping != null && ping == 1;
    } catch (Exception ex) {
      dbError = ex.getMessage();
    }
    res.put("ok", dbOk);
    res.put("db", dbOk ? "ok" : "error");
    if (dbError != null) {
      res.put("dbError", dbError);
    }
    res.put("unit", %s);
    String commit = System.getenv("COMMIT");
    if (commit != null && !commit.isBlank()) {
      res.put("commit", commit.trim());
    }
    String env = System.getenv("ENV");
    if (env != null && !env.isBlank()) {
      res.put("env", env.trim());
    }
    res.put("stack", "Vue 3 + Java Spring Boot 3");
    res.put("prototypeRestored", %t);
    return dbOk
        ? ResponseEntity.ok(res)
        : ResponseEntity.status(HttpStatus.SERVICE_UNAVAILABLE).body(res);
  }

  @GetMapping("/api/v1/meta")
  public Map<String, Object> meta() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("unit", %s);
    res.put("unitName", %s);
    res.put("title", %s);
    res.put("stack", "Vue 3 + Java Spring Boot 3");
    res.put("db", "JDBC (H2 Oracle Mode / DM8 Compatible)");
    res.put("acceptCount", %d);
    res.put("prototypeRestored", %t);
    res.put("prototypeFile", %s);
    return res;
  }

  @GetMapping("/favicon.ico")
  public ResponseEntity<Void> favicon() {
    return ResponseEntity.noContent().build();
  }
}
`, javaStringLiteral(unitID), hasProto, javaStringLiteral(unitID), javaStringLiteral(unitName), javaStringLiteral(title), len(s.Accept), hasProto, javaStringLiteral(protoFile))

	investExceptionJava := `package com.gzw.supervision.invest;

import org.springframework.http.HttpStatus;

public class InvestException extends RuntimeException {
  private final HttpStatus status;

  public InvestException(HttpStatus status, String message) {
    super(message);
    this.status = status;
  }

  public HttpStatus getStatus() {
    return status;
  }

  public static InvestException badRequest(String message) {
    return new InvestException(HttpStatus.BAD_REQUEST, message);
  }

  public static InvestException notFound(String message) {
    return new InvestException(HttpStatus.NOT_FOUND, message);
  }

  public static InvestException conflict(String message) {
    return new InvestException(HttpStatus.CONFLICT, message);
  }
}
`

	investRepoJava := `package com.gzw.supervision.invest;

import java.math.BigDecimal;
import java.math.RoundingMode;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Optional;
import org.springframework.context.annotation.DependsOn;
import org.springframework.jdbc.core.RowMapper;
import org.springframework.jdbc.core.namedparam.MapSqlParameterSource;
import org.springframework.jdbc.core.namedparam.NamedParameterJdbcTemplate;
import org.springframework.stereotype.Repository;

/**
 * 投资六表（FG-01 ~ FG-07）与版本快照、审计日志的真实 JDBC 数据访问层。
 * 全部写操作直接落入 inv_record / inv_record_version / sys_audit_log，严禁使用内存集合替代持久化。
 */
@Repository
@DependsOn("schemaMigrationRunner")
public class InvestRepository {
  public record InvestRow(
      String id,
      String formCode,
      String enterpriseId,
      String reportPeriod,
      String projectName,
      BigDecimal amount,
      String status,
      long optVersion,
      String transferredToId,
      String idempotencyKey,
      String payloadJson,
      String createdBy,
      String createdAt,
      String updatedAt) {}

  public record VersionRow(
      String id,
      String formCode,
      String recordId,
      int versionNo,
      String action,
      String commentText,
      String snapshotJson,
      String actor,
      String createdAt) {}

  public record AuditRow(
      String id,
      String module,
      String action,
      String actor,
      String targetId,
      String detailJson,
      String createdAt) {}

  private static final RowMapper<InvestRow> INVEST_ROW_MAPPER = InvestRepository::mapInvestRow;
  private static final RowMapper<VersionRow> VERSION_ROW_MAPPER = InvestRepository::mapVersionRow;
  private static final RowMapper<AuditRow> AUDIT_ROW_MAPPER = InvestRepository::mapAuditRow;

  private final NamedParameterJdbcTemplate jdbc;

  public InvestRepository(NamedParameterJdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  public void insertRecord(InvestRow row) {
    String sql =
        "INSERT INTO inv_record ("
            + "id, form_code, enterprise_id, report_period, project_name, amount, status, "
            + "opt_version, transferred_to_id, idempotency_key, payload_json, created_by, created_at, updated_at"
            + ") VALUES ("
            + ":id, :formCode, :enterpriseId, :reportPeriod, :projectName, :amount, :status, "
            + ":optVersion, :transferredToId, :idempotencyKey, :payloadJson, :createdBy, :createdAt, :updatedAt"
            + ")";
    jdbc.update(sql, investParams(row));
  }

  public Optional<InvestRow> findById(String id) {
    List<InvestRow> rows = jdbc.query(
        "SELECT id, form_code, enterprise_id, report_period, project_name, amount, status, "
            + "opt_version, transferred_to_id, idempotency_key, payload_json, created_by, created_at, updated_at "
            + "FROM inv_record WHERE id = :id",
        new MapSqlParameterSource("id", id),
        INVEST_ROW_MAPPER);
    return rows.isEmpty() ? Optional.empty() : Optional.of(rows.get(0));
  }

  public Optional<InvestRow> findByFormAndId(String formCode, String id) {
    if (formCode == null || formCode.isBlank()) {
      return findById(id);
    }
    List<InvestRow> rows = jdbc.query(
        "SELECT id, form_code, enterprise_id, report_period, project_name, amount, status, "
            + "opt_version, transferred_to_id, idempotency_key, payload_json, created_by, created_at, updated_at "
            + "FROM inv_record WHERE id = :id AND UPPER(form_code) = UPPER(:formCode)",
        new MapSqlParameterSource()
            .addValue("id", id)
            .addValue("formCode", formCode.trim()),
        INVEST_ROW_MAPPER);
    return rows.isEmpty() ? Optional.empty() : Optional.of(rows.get(0));
  }

  public Optional<InvestRow> findByIdempotencyKey(String idempotencyKey) {
    if (idempotencyKey == null || idempotencyKey.isBlank()) {
      return Optional.empty();
    }
    List<InvestRow> rows = jdbc.query(
        "SELECT id, form_code, enterprise_id, report_period, project_name, amount, status, "
            + "opt_version, transferred_to_id, idempotency_key, payload_json, created_by, created_at, updated_at "
            + "FROM inv_record WHERE idempotency_key = :idemKey",
        new MapSqlParameterSource("idemKey", idempotencyKey.trim()),
        INVEST_ROW_MAPPER);
    return rows.isEmpty() ? Optional.empty() : Optional.of(rows.get(0));
  }

  public List<InvestRow> findRecords(String formCode, String status, String keyword) {
    StringBuilder sql = new StringBuilder(
        "SELECT id, form_code, enterprise_id, report_period, project_name, amount, status, "
            + "opt_version, transferred_to_id, idempotency_key, payload_json, created_by, created_at, updated_at "
            + "FROM inv_record WHERE 1=1");
    MapSqlParameterSource params = new MapSqlParameterSource();
    if (formCode != null && !formCode.isBlank()) {
      sql.append(" AND UPPER(form_code) = UPPER(:formCode)");
      params.addValue("formCode", formCode.trim());
    }
    if (status != null && !status.isBlank()) {
      sql.append(" AND UPPER(status) = UPPER(:status)");
      params.addValue("status", status.trim());
    }
    if (keyword != null && !keyword.isBlank()) {
      sql.append(" AND (LOWER(id) LIKE :kw OR LOWER(project_name) LIKE :kw "
          + "OR LOWER(enterprise_id) LIKE :kw OR LOWER(form_code) LIKE :kw OR LOWER(payload_json) LIKE :kw)");
      params.addValue("kw", "%" + keyword.trim().toLowerCase() + "%");
    }
    sql.append(" ORDER BY created_at ASC, id ASC");
    return jdbc.query(sql.toString(), params, INVEST_ROW_MAPPER);
  }

  /**
   * 乐观锁条件更新：仅当 opt_version 与 expectedVersion 一致时更新并自增 opt_version，返回受影响行数。
   */
  public int updateWithOptimisticLock(InvestRow row, long expectedVersion) {
    String sql =
        "UPDATE inv_record "
            + "SET form_code = :formCode, "
            + "    enterprise_id = :enterpriseId, "
            + "    report_period = :reportPeriod, "
            + "    project_name = :projectName, "
            + "    amount = :amount, "
            + "    status = :status, "
            + "    transferred_to_id = :transferredToId, "
            + "    payload_json = :payloadJson, "
            + "    updated_at = :updatedAt, "
            + "    opt_version = opt_version + 1 "
            + "WHERE id = :id AND opt_version = :expectedVersion";
    MapSqlParameterSource params = investParams(row).addValue("expectedVersion", expectedVersion);
    return jdbc.update(sql, params);
  }

  public void upsertSyncedRecord(InvestRow row) {
    Optional<InvestRow> existing = findById(row.id());
    if (existing.isEmpty()) {
      insertRecord(row);
      return;
    }
    String sql =
        "UPDATE inv_record "
            + "SET form_code = :formCode, "
            + "    enterprise_id = :enterpriseId, "
            + "    report_period = :reportPeriod, "
            + "    project_name = :projectName, "
            + "    amount = :amount, "
            + "    status = :status, "
            + "    transferred_to_id = :transferredToId, "
            + "    payload_json = :payloadJson, "
            + "    updated_at = :updatedAt, "
            + "    opt_version = opt_version + 1 "
            + "WHERE id = :id";
    jdbc.update(sql, investParams(row));
  }

  public int nextVersionNo(String recordId) {
    Integer next = jdbc.queryForObject(
        "SELECT COALESCE(MAX(version_no), 0) + 1 FROM inv_record_version WHERE record_id = :recordId",
        new MapSqlParameterSource("recordId", recordId),
        Integer.class);
    return next == null ? 1 : next;
  }

  public void insertVersion(VersionRow version) {
    String sql =
        "INSERT INTO inv_record_version ("
            + "id, form_code, record_id, version_no, action, comment_text, snapshot_json, actor, created_at"
            + ") VALUES ("
            + ":id, :formCode, :recordId, :versionNo, :action, :commentText, :snapshotJson, :actor, :createdAt"
            + ")";
    MapSqlParameterSource params = new MapSqlParameterSource()
        .addValue("id", version.id())
        .addValue("formCode", version.formCode())
        .addValue("recordId", version.recordId())
        .addValue("versionNo", version.versionNo())
        .addValue("action", version.action())
        .addValue("commentText", version.commentText())
        .addValue("snapshotJson", version.snapshotJson())
        .addValue("actor", version.actor())
        .addValue("createdAt", version.createdAt());
    jdbc.update(sql, params);
  }

  public List<VersionRow> findVersionsByRecordId(String recordId) {
    return jdbc.query(
        "SELECT id, form_code, record_id, version_no, action, comment_text, snapshot_json, actor, created_at "
            + "FROM inv_record_version WHERE record_id = :recordId ORDER BY version_no ASC",
        new MapSqlParameterSource("recordId", recordId),
        VERSION_ROW_MAPPER);
  }

  public void insertAuditLog(AuditRow audit) {
    String sql =
        "INSERT INTO sys_audit_log (id, module, action, actor, target_id, detail_json, created_at) "
            + "VALUES (:id, :module, :action, :actor, :targetId, :detailJson, :createdAt)";
    MapSqlParameterSource params = new MapSqlParameterSource()
        .addValue("id", audit.id())
        .addValue("module", audit.module())
        .addValue("action", audit.action())
        .addValue("actor", audit.actor())
        .addValue("targetId", audit.targetId())
        .addValue("detailJson", audit.detailJson())
        .addValue("createdAt", audit.createdAt());
    jdbc.update(sql, params);
  }

  public boolean existsAuditLog(String id) {
    Integer count = jdbc.queryForObject(
        "SELECT COUNT(*) FROM sys_audit_log WHERE id = :id",
        new MapSqlParameterSource("id", id),
        Integer.class);
    return count != null && count > 0;
  }

  public List<AuditRow> findAuditLogs(int limit) {
    List<AuditRow> rows = jdbc.query(
        "SELECT id, module, action, actor, target_id, detail_json, created_at "
            + "FROM sys_audit_log ORDER BY created_at DESC, id DESC",
        new MapSqlParameterSource(),
        AUDIT_ROW_MAPPER);
    if (limit > 0 && rows.size() > limit) {
      return rows.subList(0, limit);
    }
    return rows;
  }

  private static MapSqlParameterSource investParams(InvestRow row) {
    return new MapSqlParameterSource()
        .addValue("id", row.id())
        .addValue("formCode", row.formCode())
        .addValue("enterpriseId", row.enterpriseId())
        .addValue("reportPeriod", row.reportPeriod())
        .addValue("projectName", row.projectName())
        .addValue("amount", row.amount())
        .addValue("status", row.status())
        .addValue("optVersion", row.optVersion())
        .addValue("transferredToId", row.transferredToId())
        .addValue("idempotencyKey", row.idempotencyKey())
        .addValue("payloadJson", row.payloadJson())
        .addValue("createdBy", row.createdBy())
        .addValue("createdAt", row.createdAt())
        .addValue("updatedAt", row.updatedAt());
  }

  private static InvestRow mapInvestRow(ResultSet rs, int rowNum) throws SQLException {
    BigDecimal amt = rs.getBigDecimal("amount");
    if (amt != null) {
      amt = amt.setScale(2, RoundingMode.HALF_UP);
    } else {
      amt = BigDecimal.ZERO.setScale(2, RoundingMode.HALF_UP);
    }
    return new InvestRow(
        rs.getString("id"),
        rs.getString("form_code"),
        rs.getString("enterprise_id"),
        rs.getString("report_period"),
        rs.getString("project_name"),
        amt,
        rs.getString("status"),
        rs.getLong("opt_version"),
        rs.getString("transferred_to_id"),
        rs.getString("idempotency_key"),
        rs.getString("payload_json"),
        rs.getString("created_by"),
        rs.getString("created_at"),
        rs.getString("updated_at"));
  }

  private static VersionRow mapVersionRow(ResultSet rs, int rowNum) throws SQLException {
    return new VersionRow(
        rs.getString("id"),
        rs.getString("form_code"),
        rs.getString("record_id"),
        rs.getInt("version_no"),
        rs.getString("action"),
        rs.getString("comment_text"),
        rs.getString("snapshot_json"),
        rs.getString("actor"),
        rs.getString("created_at"));
  }

  private static AuditRow mapAuditRow(ResultSet rs, int rowNum) throws SQLException {
    return new AuditRow(
        rs.getString("id"),
        rs.getString("module"),
        rs.getString("action"),
        rs.getString("actor"),
        rs.getString("target_id"),
        rs.getString("detail_json"),
        rs.getString("created_at"));
  }
}
`

	investServiceJava := `package com.gzw.supervision.invest;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.gzw.supervision.invest.InvestRepository.AuditRow;
import com.gzw.supervision.invest.InvestRepository.InvestRow;
import com.gzw.supervision.invest.InvestRepository.VersionRow;
import java.math.BigDecimal;
import java.math.RoundingMode;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.UUID;
import org.springframework.stereotype.Service;
import org.springframework.transaction.support.TransactionTemplate;

/**
 * 投资六表业务编排与事务服务层：统一使用 TransactionTemplate 保障写操作、版本快照、审计日志及 FG-03→FG-02 转入的原子性。
 */
@Service
public class InvestService {
  public record CreateResult(Map<String, Object> record, boolean created) {}

  private final InvestRepository repository;
  private final TransactionTemplate transactionTemplate;
  private final ObjectMapper objectMapper;

  public InvestService(
      InvestRepository repository,
      TransactionTemplate transactionTemplate,
      ObjectMapper objectMapper) {
    this.repository = repository;
    this.transactionTemplate = transactionTemplate;
    this.objectMapper = objectMapper;
  }

  public Map<String, Object> listRecords(String formCode, String status, String keyword) {
    List<InvestRow> rows = repository.findRecords(formCode, status, keyword);
    List<Map<String, Object>> items = new ArrayList<>(rows.size());
    for (InvestRow row : rows) {
      items.add(toDto(row, repository.findVersionsByRecordId(row.id())));
    }
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("items", items);
    res.put("total", items.size());
    return res;
  }

  public Map<String, Object> getRecord(String formCode, String id) {
    InvestRow row = repository.findByFormAndId(formCode, id)
        .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));
    return toDto(row, repository.findVersionsByRecordId(row.id()));
  }

  public CreateResult createRecord(String pathFormCode, String headerIdemKey, Map<String, Object> payload) {
    Map<String, Object> safePayload = payload == null ? Collections.emptyMap() : payload;
    String idemKey = firstNonBlank(headerIdemKey, stringVal(safePayload.get("idempotencyKey")));

    return transactionTemplate.execute(status -> {
      if (!idemKey.isEmpty()) {
        Optional<InvestRow> existing = repository.findByIdempotencyKey(idemKey);
        if (existing.isPresent()) {
          InvestRow row = existing.get();
          return new CreateResult(toDto(row, repository.findVersionsByRecordId(row.id())), false);
        }
      }

      String formCode = firstNonBlank(
          pathFormCode,
          stringVal(safePayload.get("formCode")),
          stringVal(safePayload.get("formType")),
          stringVal(safePayload.get("form")),
          "FG-01");
      Map<String, Object> dataMap = asMap(safePayload.get("data"));
      String projectName = firstNonBlank(
          stringVal(safePayload.get("projectName")),
          stringVal(safePayload.get("fundCode")),
          stringVal(safePayload.get("fundName")),
          stringVal(dataMap.get("projectName")),
          stringVal(dataMap.get("fundName")));
      if (projectName.isEmpty()) {
        throw InvestException.badRequest("projectName/fundCode 不能为空");
      }

      BigDecimal amount = parseNonNegativeAmount(
          firstNonBlank(stringVal(safePayload.get("amount")), stringVal(dataMap.get("amount")), "0.00"));
      validatePartners(safePayload.get("partners"));

      String enterpriseId = firstNonBlank(
          stringVal(safePayload.get("enterpriseId")),
          stringVal(safePayload.get("enterprise")),
          "ENT-DEMO-01");
      String reportPeriod = firstNonBlank(
          stringVal(safePayload.get("reportPeriod")),
          stringVal(safePayload.get("period")),
          "2026-12");
      String recordStatus = firstNonBlank(stringVal(safePayload.get("status")), "DRAFT");
      String actor = firstNonBlank(stringVal(safePayload.get("actor")), "reporter-a");
      String now = Instant.now().toString();
      String id = "INV-" + shortUuid();

      Map<String, Object> storedPayload = buildStoredPayload(safePayload, projectName, null);
      InvestRow row = new InvestRow(
          id,
          formCode,
          enterpriseId,
          reportPeriod,
          projectName,
          amount,
          recordStatus,
          1L,
          null,
          idemKey.isEmpty() ? null : idemKey,
          toJson(storedPayload),
          actor,
          now,
          now);

      repository.insertRecord(row);
      VersionRow v1 = new VersionRow(
          "VER-" + shortUuid(),
          formCode,
          id,
          1,
          "CREATE",
          "在线创建投资台账",
          toJson(toSnapshotMap(row)),
          actor,
          now);
      repository.insertVersion(v1);
      insertAudit("INVEST", "CREATE", actor, formCode + "#" + id, "创建投资记录 " + projectName, now);

      return new CreateResult(toDto(row, List.of(v1)), true);
    });
  }

  public Map<String, Object> updateRecord(String pathFormCode, String id, Map<String, Object> payload) {
    Map<String, Object> safePayload = payload == null ? Collections.emptyMap() : payload;
    return transactionTemplate.execute(tx -> {
      InvestRow existing = repository.findByFormAndId(pathFormCode, id)
          .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));

      long expectedVersion = resolveExpectedVersion(safePayload, existing.optVersion());

      BigDecimal nextAmount = existing.amount();
      if (safePayload.containsKey("amount")) {
        nextAmount = parseNonNegativeAmount(stringVal(safePayload.get("amount")));
      }
      if (safePayload.containsKey("partners")) {
        validatePartners(safePayload.get("partners"));
      }

      String nextProjectName = firstNonBlank(
          stringVal(safePayload.get("projectName")),
          stringVal(safePayload.get("fundCode")),
          stringVal(safePayload.get("fundName")),
          existing.projectName());
      String nextEnterprise = firstNonBlank(
          stringVal(safePayload.get("enterpriseId")),
          stringVal(safePayload.get("enterprise")),
          existing.enterpriseId());
      String nextPeriod = firstNonBlank(
          stringVal(safePayload.get("reportPeriod")),
          stringVal(safePayload.get("period")),
          existing.reportPeriod());

      String prevStatus = existing.status();
      boolean revisingApproved = "APPROVED".equalsIgnoreCase(prevStatus);
      String nextStatus = revisingApproved ? "DRAFT" : prevStatus;
      String action = revisingApproved ? "REVISE" : "UPDATE";
      String actor = firstNonBlank(stringVal(safePayload.get("actor")), "reporter-a");
      String comment = firstNonBlank(
          stringVal(safePayload.get("comment")),
          revisingApproved ? "已通过记录发起修订，进入草稿态" : "更新草稿");
      String now = Instant.now().toString();

      Map<String, Object> mergedPayload = fromJsonMap(existing.payloadJson());
      mergedPayload.put("fundCode", firstNonBlank(stringVal(safePayload.get("fundCode")), stringVal(mergedPayload.get("fundCode")), nextProjectName));
      if (safePayload.containsKey("partners")) {
        mergedPayload.put("partners", safePayload.get("partners"));
      }
      if (safePayload.get("data") instanceof Map<?, ?>) {
        mergedPayload.put("data", safePayload.get("data"));
      }

      InvestRow candidate = new InvestRow(
          existing.id(),
          existing.formCode(),
          nextEnterprise,
          nextPeriod,
          nextProjectName,
          nextAmount,
          nextStatus,
          existing.optVersion() + 1,
          existing.transferredToId(),
          existing.idempotencyKey(),
          toJson(mergedPayload),
          existing.createdBy(),
          existing.createdAt(),
          now);

      int updated = repository.updateWithOptimisticLock(candidate, expectedVersion);
      if (updated == 0) {
        throw InvestException.conflict("记录已被其他操作修改，请刷新最新 optVersion 后重试");
      }

      InvestRow persisted = repository.findById(existing.id()).orElse(candidate);
      int nextVerNo = repository.nextVersionNo(persisted.id());
      repository.insertVersion(new VersionRow(
          "VER-" + shortUuid(),
          persisted.formCode(),
          persisted.id(),
          nextVerNo,
          action,
          comment,
          toJson(toSnapshotMap(persisted)),
          actor,
          now));
      insertAudit("INVEST", action, actor, persisted.id(), comment, now);

      return toDto(persisted, repository.findVersionsByRecordId(persisted.id()));
    });
  }

  public Map<String, Object> submitRecord(String pathFormCode, String id, Map<String, Object> body) {
    Map<String, Object> safeBody = body == null ? Collections.emptyMap() : body;
    return transactionTemplate.execute(tx -> {
      InvestRow existing = repository.findByFormAndId(pathFormCode, id)
          .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));
      if ("PENDING_APPROVAL".equalsIgnoreCase(existing.status()) || "APPROVED".equalsIgnoreCase(existing.status())) {
        throw InvestException.badRequest("当前状态不允许提交审批：" + existing.status());
      }
      long expectedVersion = resolveExpectedVersion(safeBody, existing.optVersion());
      String actor = firstNonBlank(stringVal(safeBody.get("actor")), "reporter-a");
      String comment = firstNonBlank(stringVal(safeBody.get("comment")), "提交监管审批");
      String now = Instant.now().toString();

      InvestRow candidate = new InvestRow(
          existing.id(),
          existing.formCode(),
          existing.enterpriseId(),
          existing.reportPeriod(),
          existing.projectName(),
          existing.amount(),
          "PENDING_APPROVAL",
          existing.optVersion() + 1,
          existing.transferredToId(),
          existing.idempotencyKey(),
          existing.payloadJson(),
          existing.createdBy(),
          existing.createdAt(),
          now);

      if (repository.updateWithOptimisticLock(candidate, expectedVersion) == 0) {
        throw InvestException.conflict("记录版本已变化，提交失败，请刷新后重试");
      }

      InvestRow persisted = repository.findById(existing.id()).orElse(candidate);
      repository.insertVersion(new VersionRow(
          "VER-" + shortUuid(),
          persisted.formCode(),
          persisted.id(),
          repository.nextVersionNo(persisted.id()),
          "SUBMIT",
          comment,
          toJson(toSnapshotMap(persisted)),
          actor,
          now));
      insertAudit("INVEST", "SUBMIT", actor, persisted.id(), comment, now);

      return toDto(persisted, repository.findVersionsByRecordId(persisted.id()));
    });
  }

  public Map<String, Object> approveRecord(String pathFormCode, String id, Map<String, Object> body) {
    Map<String, Object> safeBody = body == null ? Collections.emptyMap() : body;
    return transactionTemplate.execute(tx -> {
      InvestRow existing = repository.findByFormAndId(pathFormCode, id)
          .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));
      if (!"PENDING_APPROVAL".equalsIgnoreCase(existing.status())) {
        throw InvestException.badRequest("仅待审批状态可执行审批流转");
      }
      long expectedVersion = resolveExpectedVersion(safeBody, existing.optVersion());
      boolean reject = isRejectDecision(safeBody);
      String nextStatus = reject ? "REJECTED" : "APPROVED";
      String action = reject ? "REJECT" : "APPROVE";
      String actor = firstNonBlank(stringVal(safeBody.get("actor")), "approver-a");
      String comment = stringVal(safeBody.get("comment"));
      if (reject && comment.isEmpty()) {
        throw InvestException.badRequest("退回意见不能为空");
      }
      if (comment.isEmpty()) {
        comment = "审批通过并固化版本快照";
      }
      String now = Instant.now().toString();

      InvestRow candidate = new InvestRow(
          existing.id(),
          existing.formCode(),
          existing.enterpriseId(),
          existing.reportPeriod(),
          existing.projectName(),
          existing.amount(),
          nextStatus,
          existing.optVersion() + 1,
          existing.transferredToId(),
          existing.idempotencyKey(),
          existing.payloadJson(),
          existing.createdBy(),
          existing.createdAt(),
          now);

      if (repository.updateWithOptimisticLock(candidate, expectedVersion) == 0) {
        throw InvestException.conflict("记录版本已变化，审批失败，请刷新后重试");
      }

      InvestRow persisted = repository.findById(existing.id()).orElse(candidate);
      repository.insertVersion(new VersionRow(
          "VER-" + shortUuid(),
          persisted.formCode(),
          persisted.id(),
          repository.nextVersionNo(persisted.id()),
          action,
          comment,
          toJson(toSnapshotMap(persisted)),
          actor,
          now));
      insertAudit("INVEST", action, actor, persisted.id(), comment, now);

      return toDto(persisted, repository.findVersionsByRecordId(persisted.id()));
    });
  }

  public Map<String, Object> rejectRecord(String pathFormCode, String id, Map<String, Object> body) {
    Map<String, Object> safeBody = body == null ? Collections.emptyMap() : body;
    return transactionTemplate.execute(tx -> {
      InvestRow existing = repository.findByFormAndId(pathFormCode, id)
          .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));
      String comment = stringVal(safeBody.get("comment"));
      if (comment.isEmpty()) {
        throw InvestException.badRequest("退回意见不能为空");
      }
      long expectedVersion = resolveExpectedVersion(safeBody, existing.optVersion());
      String actor = firstNonBlank(stringVal(safeBody.get("actor")), "approver-a");
      String now = Instant.now().toString();

      InvestRow candidate = new InvestRow(
          existing.id(),
          existing.formCode(),
          existing.enterpriseId(),
          existing.reportPeriod(),
          existing.projectName(),
          existing.amount(),
          "REJECTED",
          existing.optVersion() + 1,
          existing.transferredToId(),
          existing.idempotencyKey(),
          existing.payloadJson(),
          existing.createdBy(),
          existing.createdAt(),
          now);

      if (repository.updateWithOptimisticLock(candidate, expectedVersion) == 0) {
        throw InvestException.conflict("记录版本已变化，退回失败，请刷新后重试");
      }

      InvestRow persisted = repository.findById(existing.id()).orElse(candidate);
      repository.insertVersion(new VersionRow(
          "VER-" + shortUuid(),
          persisted.formCode(),
          persisted.id(),
          repository.nextVersionNo(persisted.id()),
          "REJECT",
          comment,
          toJson(toSnapshotMap(persisted)),
          actor,
          now));
      insertAudit("INVEST", "REJECT", actor, persisted.id(), comment, now);

      return toDto(persisted, repository.findVersionsByRecordId(persisted.id()));
    });
  }

  public Map<String, Object> listVersions(String pathFormCode, String id) {
    InvestRow row = repository.findByFormAndId(pathFormCode, id)
        .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));
    List<VersionRow> versions = repository.findVersionsByRecordId(row.id());
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("id", row.id());
    res.put("formCode", row.formCode());
    res.put("status", row.status());
    res.put("optVersion", row.optVersion());
    res.put("versions", toVersionDtos(versions));
    return res;
  }

  /**
   * AD 1.0.3 ADR-06：FG-03 已决策待投资项目同事务原子转入 FG-02 草稿，并同时写入两侧版本快照与审计日志。
   */
  public Map<String, Object> transferFg03ToFg02(String id, Map<String, Object> body) {
    Map<String, Object> safeBody = body == null ? Collections.emptyMap() : body;
    return transactionTemplate.execute(tx -> {
      InvestRow src = repository.findById(id)
          .orElseThrow(() -> InvestException.notFound("记录不存在：" + id));
      if (!"FG-03".equalsIgnoreCase(src.formCode())) {
        throw InvestException.badRequest("仅 FG-03 已决策待投资项目支持一键转入 FG-02");
      }
      if (src.transferredToId() != null && !src.transferredToId().isBlank()) {
        throw InvestException.badRequest("该 FG-03 记录已转入 " + src.transferredToId() + "，请勿重复转入");
      }

      long expectedVersion = resolveExpectedVersion(safeBody, src.optVersion());
      String actor = firstNonBlank(stringVal(safeBody.get("actor")), "reporter-a");
      String now = Instant.now().toString();
      String dstId = "INV-" + shortUuid();

      Map<String, Object> dstPayload = fromJsonMap(src.payloadJson());
      dstPayload.put("transferredFromId", src.id());
      dstPayload.put("promotedFrom", src.id());

      InvestRow updatedSrc = new InvestRow(
          src.id(),
          src.formCode(),
          src.enterpriseId(),
          src.reportPeriod(),
          src.projectName(),
          src.amount(),
          src.status(),
          src.optVersion() + 1,
          dstId,
          src.idempotencyKey(),
          src.payloadJson(),
          src.createdBy(),
          src.createdAt(),
          now);

      if (repository.updateWithOptimisticLock(updatedSrc, expectedVersion) == 0) {
        throw InvestException.conflict("源 FG-03 记录版本已变化，原子转入失败，请刷新后重试");
      }

      InvestRow dst = new InvestRow(
          dstId,
          "FG-02",
          src.enterpriseId(),
          src.reportPeriod(),
          src.projectName(),
          src.amount(),
          "DRAFT",
          1L,
          null,
          null,
          toJson(dstPayload),
          actor,
          now,
          now);
      repository.insertRecord(dst);

      InvestRow persistedSrc = repository.findById(src.id()).orElse(updatedSrc);
      repository.insertVersion(new VersionRow(
          "VER-" + shortUuid(),
          persistedSrc.formCode(),
          persistedSrc.id(),
          repository.nextVersionNo(persistedSrc.id()),
          "TRANSFER_OUT",
          "原子转入 FG-02 #" + dstId,
          toJson(toSnapshotMap(persistedSrc)),
          actor,
          now));

      VersionRow dstV1 = new VersionRow(
          "VER-" + shortUuid(),
          "FG-02",
          dstId,
          1,
          "TRANSFER_IN",
          "由 FG-03 #" + src.id() + " 原子转入",
          toJson(toSnapshotMap(dst)),
          actor,
          now);
      repository.insertVersion(dstV1);

      insertAudit("INVEST", "TRANSFER", actor, src.id() + "->" + dstId, "FG-03 原子转入 FG-02", now);

      Map<String, Object> res = new LinkedHashMap<>();
      res.put("source", toDto(persistedSrc, repository.findVersionsByRecordId(persistedSrc.id())));
      res.put("target", toDto(dst, List.of(dstV1)));
      return res;
    });
  }

  public byte[] exportCsv(String formCode, String cols) {
    String safeForm = sanitizeFormCode(formCode);
    List<String> colList = (cols == null || cols.isBlank())
        ? Arrays.asList("id", "formCode", "reportPeriod", "status", "projectName", "amount", "enterpriseId")
        : Arrays.stream(cols.split(",")).map(String::trim).filter(s -> !s.isEmpty()).toList();

    List<InvestRow> rows = repository.findRecords(safeForm, null, null);
    StringBuilder sb = new StringBuilder("\uFEFF");
    sb.append(String.join(",", colList)).append('\n');
    for (InvestRow row : rows) {
      Map<String, Object> dto = toDto(row, Collections.emptyList());
      Map<String, Object> data = asMap(dto.get("data"));
      List<String> cells = new ArrayList<>(colList.size());
      for (String col : colList) {
        Object val = data.containsKey(col) ? data.get(col) : dto.get(col);
        String text = val == null ? "" : (val instanceof BigDecimal bd ? bd.toPlainString() : String.valueOf(val));
        cells.add("\"" + text.replace("\"", "\"\"") + "\"");
      }
      sb.append(String.join(",", cells)).append('\n');
    }
    return sb.toString().getBytes(StandardCharsets.UTF_8);
  }

  public byte[] templateCsv(String formCode) {
    String safeForm = sanitizeFormCode(formCode);
    String csv = "\uFEFFformCode,enterpriseId,reportPeriod,fundName,projectName,amount,status\n"
        + safeForm + ",ENT-DEMO-01,2026-12,示例产业基金,示例投资项目,10000.00,DRAFT\n";
    return csv.getBytes(StandardCharsets.UTF_8);
  }

  public Map<String, Object> listAuditLogs() {
    List<AuditRow> rows = repository.findAuditLogs(500);
    List<Map<String, Object>> items = new ArrayList<>(rows.size());
    for (AuditRow row : rows) {
      Map<String, Object> entry = new LinkedHashMap<>();
      entry.put("id", row.id());
      entry.put("at", row.createdAt());
      entry.put("createdAt", row.createdAt());
      entry.put("module", row.module());
      entry.put("action", row.action());
      entry.put("actor", row.actor());
      entry.put("target", row.targetId());
      entry.put("targetId", row.targetId());
      Map<String, Object> detailObj = fromJsonMap(row.detailJson());
      entry.put("detail", detailObj.getOrDefault("detail", row.detailJson() == null ? "" : row.detailJson()));
      entry.put("detailJson", detailObj);
      items.add(entry);
    }
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("items", items);
    res.put("total", items.size());
    return res;
  }

  /**
   * 将交互原型同步上来的投资记录与审计日志真实落库到 inv_record 与 sys_audit_log 表。
   */
  public void syncFromRuntimeState(List<Map<String, Object>> syncedRecords, List<Map<String, Object>> syncedAudits) {
    transactionTemplate.executeWithoutResult(tx -> {
      String now = Instant.now().toString();
      if (syncedRecords != null) {
        for (Map<String, Object> rec : syncedRecords) {
          if (rec == null) continue;
          String id = firstNonBlank(stringVal(rec.get("id")), "INV-" + shortUuid());
          String formCode = firstNonBlank(stringVal(rec.get("formCode")), stringVal(rec.get("form")), stringVal(rec.get("formType")), "FG-01");
          Map<String, Object> dataMap = asMap(rec.get("data"));
          String enterpriseId = firstNonBlank(stringVal(rec.get("enterpriseId")), stringVal(rec.get("entId")), stringVal(rec.get("enterprise")), "ENT-DEMO-01");
          String period = firstNonBlank(stringVal(rec.get("reportPeriod")), stringVal(rec.get("period")), "2026-12");
          String projectName = firstNonBlank(
              stringVal(rec.get("projectName")),
              stringVal(dataMap.get("projectName")),
              stringVal(dataMap.get("fundName")),
              stringVal(rec.get("fundCode")),
              formCode + "-" + id);
          BigDecimal amount = parseAmountOrZero(firstNonBlank(
              stringVal(rec.get("amount")),
              stringVal(dataMap.get("investAmount")),
              stringVal(dataMap.get("subscribedTotal")),
              stringVal(dataMap.get("fundInvestAmount")),
              "0.00"));
          String status = firstNonBlank(stringVal(rec.get("status")), "DRAFT");
          String actor = firstNonBlank(stringVal(rec.get("actor")), "prototype-sync");
          String transferredTo = firstNonBlank(stringVal(rec.get("transferredToId")), stringVal(rec.get("promotedTo")));
          Map<String, Object> payload = buildStoredPayload(rec, projectName, null);

          repository.upsertSyncedRecord(new InvestRow(
              id,
              formCode,
              enterpriseId,
              period,
              projectName,
              amount,
              status,
              1L,
              transferredTo.isEmpty() ? null : transferredTo,
              null,
              toJson(payload),
              actor,
              firstNonBlank(stringVal(rec.get("createdAt")), now),
              now));
        }
      }
      if (syncedAudits != null) {
        int idx = 0;
        for (Map<String, Object> a : syncedAudits) {
          idx++;
          if (a == null) continue;
          String module = firstNonBlank(stringVal(a.get("module")), "INVEST");
          String action = firstNonBlank(stringVal(a.get("action")), "SYNC");
          String actor = firstNonBlank(stringVal(a.get("actor")), "prototype-sync");
          String target = firstNonBlank(stringVal(a.get("targetId")), stringVal(a.get("target")), "runtime");
          String detail = firstNonBlank(stringVal(a.get("detail")), action);
          String createdAt = firstNonBlank(stringVal(a.get("at")), stringVal(a.get("createdAt")), now);
          String auditId = firstNonBlank(
              stringVal(a.get("id")),
              "SYNC-" + Integer.toHexString((module + "|" + action + "|" + target + "|" + detail + "|" + idx).hashCode()));
          if (!repository.existsAuditLog(auditId)) {
            repository.insertAuditLog(new AuditRow(
                auditId,
                module,
                action,
                actor,
                target,
                toJson(Map.of("detail", detail)),
                createdAt));
          }
        }
      }
    });
  }

  public static String sanitizeFormCode(String formCode) {
    if (formCode == null) return "FG-01";
    String safe = formCode.replaceAll("[^A-Za-z0-9_-]", "");
    return safe.isEmpty() ? "FG-01" : safe;
  }

  private void insertAudit(String module, String action, String actor, String targetId, String detail, String now) {
    repository.insertAuditLog(new AuditRow(
        "AUD-" + shortUuid(),
        module,
        action,
        actor,
        targetId,
        toJson(Map.of("detail", detail)),
        now));
  }

  private Map<String, Object> toDto(InvestRow row, List<VersionRow> versions) {
    Map<String, Object> extra = fromJsonMap(row.payloadJson());
    Map<String, Object> dto = new LinkedHashMap<>();
    dto.put("id", row.id());
    dto.put("formCode", row.formCode());
    dto.put("formType", row.formCode());
    dto.put("form", row.formCode());
    dto.put("enterpriseId", row.enterpriseId());
    dto.put("enterprise", row.enterpriseId());
    dto.put("reportPeriod", row.reportPeriod());
    dto.put("period", row.reportPeriod());
    dto.put("projectName", row.projectName());
    dto.put("fundCode", firstNonBlank(stringVal(extra.get("fundCode")), row.projectName()));
    dto.put("amount", row.amount());
    dto.put("status", row.status());
    dto.put("optVersion", row.optVersion());
    dto.put("transferredToId", row.transferredToId());
    dto.put("promotedTo", row.transferredToId());
    if (extra.containsKey("transferredFromId")) {
      dto.put("transferredFromId", extra.get("transferredFromId"));
      dto.put("promotedFrom", extra.get("transferredFromId"));
    }
    dto.put("idempotencyKey", row.idempotencyKey());
    dto.put("partners", extra.getOrDefault("partners", Collections.emptyList()));
    if (extra.get("data") instanceof Map<?, ?>) {
      dto.put("data", extra.get("data"));
    }
    dto.put("versions", toVersionDtos(versions));
    dto.put("createdBy", row.createdBy());
    dto.put("createdAt", row.createdAt());
    dto.put("updatedAt", row.updatedAt());
    return dto;
  }

  private List<Map<String, Object>> toVersionDtos(List<VersionRow> versions) {
    List<Map<String, Object>> list = new ArrayList<>(versions.size());
    for (VersionRow v : versions) {
      Map<String, Object> m = new LinkedHashMap<>();
      m.put("id", v.id());
      m.put("no", v.versionNo());
      m.put("versionNo", v.versionNo());
      m.put("formCode", v.formCode());
      m.put("action", v.action());
      m.put("comment", v.commentText());
      m.put("actor", v.actor());
      m.put("at", v.createdAt());
      m.put("createdAt", v.createdAt());
      list.add(m);
    }
    return list;
  }

  private Map<String, Object> toSnapshotMap(InvestRow row) {
    Map<String, Object> snap = new LinkedHashMap<>();
    snap.put("id", row.id());
    snap.put("formCode", row.formCode());
    snap.put("enterpriseId", row.enterpriseId());
    snap.put("reportPeriod", row.reportPeriod());
    snap.put("projectName", row.projectName());
    snap.put("amount", row.amount().toPlainString());
    snap.put("status", row.status());
    snap.put("optVersion", row.optVersion());
    snap.put("transferredToId", row.transferredToId());
    return snap;
  }

  private Map<String, Object> buildStoredPayload(Map<String, Object> raw, String projectName, String transferredFrom) {
    Map<String, Object> stored = new LinkedHashMap<>();
    stored.put("fundCode", firstNonBlank(stringVal(raw.get("fundCode")), stringVal(raw.get("fundName")), projectName));
    stored.put("partners", raw.getOrDefault("partners", Collections.emptyList()));
    if (raw.get("data") instanceof Map<?, ?>) {
      stored.put("data", raw.get("data"));
    }
    if (transferredFrom != null && !transferredFrom.isBlank()) {
      stored.put("transferredFromId", transferredFrom);
      stored.put("promotedFrom", transferredFrom);
    }
    return stored;
  }

  private static long resolveExpectedVersion(Map<String, Object> body, long currentVersion) {
    Object raw = body.containsKey("optVersion") ? body.get("optVersion") : body.get("opt_version");
    if (raw == null || String.valueOf(raw).isBlank()) {
      return currentVersion;
    }
    if (raw instanceof Number num) {
      return num.longValue();
    }
    try {
      return Long.parseLong(String.valueOf(raw).trim());
    } catch (NumberFormatException ex) {
      throw InvestException.badRequest("optVersion 必须为有效整数");
    }
  }

  private static boolean isRejectDecision(Map<String, Object> body) {
    Object approved = body.get("approved");
    if (approved instanceof Boolean b && !b) {
      return true;
    }
    if ("false".equalsIgnoreCase(stringVal(approved))) {
      return true;
    }
    String decision = firstNonBlank(
        stringVal(body.get("decision")),
        stringVal(body.get("action")),
        stringVal(body.get("status")));
    return "REJECT".equalsIgnoreCase(decision) || "REJECTED".equalsIgnoreCase(decision);
  }

  private static BigDecimal parseNonNegativeAmount(String raw) {
    BigDecimal amount;
    try {
      amount = new BigDecimal(raw).setScale(2, RoundingMode.HALF_UP);
    } catch (NumberFormatException ex) {
      throw InvestException.badRequest("amount 必须为有效十进制金额");
    }
    if (amount.compareTo(BigDecimal.ZERO) < 0) {
      throw InvestException.badRequest("amount 不能为负数");
    }
    return amount;
  }

  private static BigDecimal parseAmountOrZero(String raw) {
    try {
      BigDecimal bd = new BigDecimal(raw).setScale(2, RoundingMode.HALF_UP);
      return bd.compareTo(BigDecimal.ZERO) < 0 ? BigDecimal.ZERO.setScale(2, RoundingMode.HALF_UP) : bd;
    } catch (Exception ex) {
      return BigDecimal.ZERO.setScale(2, RoundingMode.HALF_UP);
    }
  }

  private static void validatePartners(Object partnersObj) {
    if (!(partnersObj instanceof List<?> list)) return;
    BigDecimal sum = BigDecimal.ZERO;
    for (Object item : list) {
      if (!(item instanceof Map<?, ?> m)) continue;
      String amtRaw = stringVal(m.get("amount"));
      if (!amtRaw.isEmpty()) {
        try {
          if (new BigDecimal(amtRaw).compareTo(BigDecimal.ZERO) < 0) {
            throw InvestException.badRequest("合伙人认缴金额不能为负数");
          }
        } catch (NumberFormatException ex) {
          throw InvestException.badRequest("合伙人认缴金额格式非法");
        }
      }
      String ratioRaw = stringVal(m.get("ratio"));
      if (!ratioRaw.isEmpty()) {
        try {
          BigDecimal rv = new BigDecimal(ratioRaw);
          if (rv.compareTo(BigDecimal.ZERO) < 0 || rv.compareTo(new BigDecimal("100")) > 0) {
            throw InvestException.badRequest("合伙人出资比例必须在 0~100% 之间");
          }
          sum = sum.add(rv);
        } catch (NumberFormatException ex) {
          throw InvestException.badRequest("合伙人出资比例格式非法");
        }
      }
    }
    if (sum.compareTo(new BigDecimal("100.000001")) > 0) {
      throw InvestException.badRequest("合伙人出资比例合计不能超过 100%");
    }
  }

  private String toJson(Object value) {
    try {
      return objectMapper.writeValueAsString(value);
    } catch (Exception ex) {
      throw new IllegalStateException("JSON 序列化失败", ex);
    }
  }

  private Map<String, Object> fromJsonMap(String json) {
    if (json == null || json.isBlank()) {
      return new LinkedHashMap<>();
    }
    try {
      return objectMapper.readValue(json, new TypeReference<>() {});
    } catch (Exception ex) {
      return new LinkedHashMap<>();
    }
  }

  @SuppressWarnings("unchecked")
  private static Map<String, Object> asMap(Object obj) {
    return obj instanceof Map<?, ?> m ? (Map<String, Object>) m : Collections.emptyMap();
  }

  private static String shortUuid() {
    return UUID.randomUUID().toString().replace("-", "").substring(0, 12).toUpperCase();
  }

  private static String stringVal(Object v) {
    return v == null ? "" : String.valueOf(v).trim();
  }

  private static String firstNonBlank(String... values) {
    for (String v : values) {
      if (v != null && !v.isBlank()) {
        return v.trim();
      }
    }
    return "";
  }
}
`

	investControllerJava := `package com.gzw.supervision.invest;

import com.gzw.supervision.invest.InvestService.CreateResult;
import java.util.Map;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestHeader;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

/**
 * 投资六表薄控制器层：仅负责参数接收、状态码转换与委派 InvestService。
 * 同时提供 AD 1.0.3 规范路径（/api/v1/invest/{formCode}/records...）及既有前端兼容路径（/api/v1/invest/forms...）。
 */
@RestController
@RequestMapping("/api/v1")
public class InvestController {
  private final InvestService investService;

  public InvestController(InvestService investService) {
    this.investService = investService;
  }

  @ExceptionHandler(InvestException.class)
  public ResponseEntity<Map<String, Object>> handleInvestException(InvestException ex) {
    return ResponseEntity.status(ex.getStatus()).body(Map.of("error", ex.getMessage()));
  }

  /* ==================== AD 1.0.3 标准 REST 接口 ==================== */

  @GetMapping("/invest/{formCode}/records")
  public Map<String, Object> listRecordsByForm(
      @PathVariable String formCode,
      @RequestParam(required = false) String status,
      @RequestParam(required = false) String keyword) {
    return investService.listRecords(formCode, status, keyword);
  }

  @PostMapping("/invest/{formCode}/records")
  public ResponseEntity<Map<String, Object>> createRecordByForm(
      @PathVariable String formCode,
      @RequestHeader(value = "Idempotency-Key", required = false) String idempotencyKey,
      @RequestBody Map<String, Object> payload) {
    CreateResult result = investService.createRecord(formCode, idempotencyKey, payload);
    return ResponseEntity.status(result.created() ? HttpStatus.CREATED : HttpStatus.OK).body(result.record());
  }

  @GetMapping("/invest/{formCode}/records/{id}")
  public ResponseEntity<Map<String, Object>> getRecordByForm(
      @PathVariable String formCode,
      @PathVariable String id) {
    return ResponseEntity.ok(investService.getRecord(formCode, id));
  }

  @PutMapping("/invest/{formCode}/records/{id}")
  public ResponseEntity<Map<String, Object>> updateRecordByForm(
      @PathVariable String formCode,
      @PathVariable String id,
      @RequestBody Map<String, Object> payload) {
    return ResponseEntity.ok(investService.updateRecord(formCode, id, payload));
  }

  @PostMapping("/invest/{formCode}/records/{id}/submit")
  public ResponseEntity<Map<String, Object>> submitRecordByForm(
      @PathVariable String formCode,
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.ok(investService.submitRecord(formCode, id, body));
  }

  @PostMapping("/invest/{formCode}/records/{id}/approve")
  public ResponseEntity<Map<String, Object>> approveRecordByForm(
      @PathVariable String formCode,
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.ok(investService.approveRecord(formCode, id, body));
  }

  @GetMapping("/invest/{formCode}/records/{id}/versions")
  public ResponseEntity<Map<String, Object>> listVersionsByForm(
      @PathVariable String formCode,
      @PathVariable String id) {
    return ResponseEntity.ok(investService.listVersions(formCode, id));
  }

  @PostMapping("/invest/FG-03/records/{id}/transfer")
  public ResponseEntity<Map<String, Object>> transferFg03ToFg02(
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.status(HttpStatus.CREATED).body(investService.transferFg03ToFg02(id, body));
  }

  @GetMapping("/invest/{formCode}/export")
  public ResponseEntity<byte[]> exportRecordsByForm(
      @PathVariable String formCode,
      @RequestParam(required = false) String cols) {
    String safeForm = InvestService.sanitizeFormCode(formCode);
    return ResponseEntity.ok()
        .header(HttpHeaders.CONTENT_DISPOSITION, "attachment; filename=\"" + safeForm + "_export.csv\"")
        .contentType(MediaType.parseMediaType("text/csv; charset=UTF-8"))
        .body(investService.exportCsv(safeForm, cols));
  }

  @GetMapping("/audit/logs")
  public Map<String, Object> listAudits() {
    return investService.listAuditLogs();
  }

  /* ==================== 原型与既有前端兼容接口 ==================== */

  @GetMapping("/invest/forms")
  public Map<String, Object> listForms(
      @RequestParam(required = false) String formType,
      @RequestParam(required = false) String status,
      @RequestParam(required = false) String keyword) {
    return investService.listRecords(formType, status, keyword);
  }

  @PostMapping("/invest/forms")
  public ResponseEntity<Map<String, Object>> createForm(
      @RequestHeader(value = "Idempotency-Key", required = false) String idempotencyKey,
      @RequestBody Map<String, Object> payload) {
    CreateResult result = investService.createRecord(null, idempotencyKey, payload);
    return ResponseEntity.status(result.created() ? HttpStatus.CREATED : HttpStatus.OK).body(result.record());
  }

  @GetMapping("/invest/forms/{id}")
  public ResponseEntity<Map<String, Object>> getForm(@PathVariable String id) {
    return ResponseEntity.ok(investService.getRecord(null, id));
  }

  @PutMapping("/invest/forms/{id}")
  public ResponseEntity<Map<String, Object>> updateForm(
      @PathVariable String id,
      @RequestBody Map<String, Object> payload) {
    return ResponseEntity.ok(investService.updateRecord(null, id, payload));
  }

  @PostMapping("/invest/forms/{id}/submit")
  public ResponseEntity<Map<String, Object>> submitForm(
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.ok(investService.submitRecord(null, id, body));
  }

  @PostMapping("/invest/forms/{id}/approve")
  public ResponseEntity<Map<String, Object>> approveForm(
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.ok(investService.approveRecord(null, id, body));
  }

  @PostMapping("/invest/forms/{id}/reject")
  public ResponseEntity<Map<String, Object>> rejectForm(
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.ok(investService.rejectRecord(null, id, body));
  }

  @PostMapping("/invest/forms/{id}/promote")
  public ResponseEntity<Map<String, Object>> promoteFg03ToFg02(
      @PathVariable String id,
      @RequestBody(required = false) Map<String, Object> body) {
    return ResponseEntity.status(HttpStatus.CREATED).body(investService.transferFg03ToFg02(id, body));
  }

  @GetMapping("/invest/forms/{id}/versions")
  public ResponseEntity<Map<String, Object>> listFormVersions(@PathVariable String id) {
    return ResponseEntity.ok(investService.listVersions(null, id));
  }

  @GetMapping("/invest/template")
  public ResponseEntity<byte[]> downloadTemplate(@RequestParam(defaultValue = "FG-01") String form) {
    String safeForm = InvestService.sanitizeFormCode(form);
    return ResponseEntity.ok()
        .header(HttpHeaders.CONTENT_DISPOSITION, "attachment; filename=\"" + safeForm + "_template.csv\"")
        .contentType(MediaType.parseMediaType("text/csv; charset=UTF-8"))
        .body(investService.templateCsv(safeForm));
  }

  @GetMapping("/invest/export")
  public ResponseEntity<byte[]> exportForms(
      @RequestParam(defaultValue = "FG-01") String form,
      @RequestParam(required = false) String cols) {
    String safeForm = InvestService.sanitizeFormCode(form);
    return ResponseEntity.ok()
        .header(HttpHeaders.CONTENT_DISPOSITION, "attachment; filename=\"" + safeForm + "_export.csv\"")
        .contentType(MediaType.parseMediaType("text/csv; charset=UTF-8"))
        .body(investService.exportCsv(safeForm, cols));
  }
}
`

	runtimeRepoJava := `package com.gzw.supervision.runtime;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.List;
import java.util.Optional;
import org.springframework.context.annotation.DependsOn;
import org.springframework.jdbc.core.RowMapper;
import org.springframework.jdbc.core.namedparam.MapSqlParameterSource;
import org.springframework.jdbc.core.namedparam.NamedParameterJdbcTemplate;
import org.springframework.stereotype.Repository;

/**
 * 原型运行态快照的真实 JDBC 仓储，全部落入 sys_runtime_snapshot 数据库表，彻底消除 /tmp/*.json 临时文件。
 */
@Repository
@DependsOn("schemaMigrationRunner")
public class RuntimeStateRepository {
  public record SnapshotRow(String unitId, long revision, String payloadJson, String updatedAt) {}

  private static final RowMapper<SnapshotRow> MAPPER = RuntimeStateRepository::mapRow;

  private final NamedParameterJdbcTemplate jdbc;

  public RuntimeStateRepository(NamedParameterJdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  public Optional<SnapshotRow> findByUnitId(String unitId) {
    List<SnapshotRow> rows = jdbc.query(
        "SELECT unit_id, revision, payload_json, updated_at FROM sys_runtime_snapshot WHERE unit_id = :unitId",
        new MapSqlParameterSource("unitId", unitId),
        MAPPER);
    return rows.isEmpty() ? Optional.empty() : Optional.of(rows.get(0));
  }

  public SnapshotRow saveSnapshot(String unitId, String payloadJson, String updatedAt) {
    Optional<SnapshotRow> existing = findByUnitId(unitId);
    if (existing.isEmpty()) {
      jdbc.update(
          "INSERT INTO sys_runtime_snapshot (unit_id, revision, payload_json, updated_at) "
              + "VALUES (:unitId, 1, :payloadJson, :updatedAt)",
          new MapSqlParameterSource()
              .addValue("unitId", unitId)
              .addValue("payloadJson", payloadJson)
              .addValue("updatedAt", updatedAt));
      return new SnapshotRow(unitId, 1L, payloadJson, updatedAt);
    }
    long nextRevision = existing.get().revision() + 1;
    jdbc.update(
        "UPDATE sys_runtime_snapshot "
            + "SET revision = :revision, payload_json = :payloadJson, updated_at = :updatedAt "
            + "WHERE unit_id = :unitId",
        new MapSqlParameterSource()
            .addValue("unitId", unitId)
            .addValue("revision", nextRevision)
            .addValue("payloadJson", payloadJson)
            .addValue("updatedAt", updatedAt));
    return new SnapshotRow(unitId, nextRevision, payloadJson, updatedAt);
  }

  public void deleteByUnitId(String unitId) {
    jdbc.update(
        "DELETE FROM sys_runtime_snapshot WHERE unit_id = :unitId",
        new MapSqlParameterSource("unitId", unitId));
  }

  private static SnapshotRow mapRow(ResultSet rs, int rowNum) throws SQLException {
    return new SnapshotRow(
        rs.getString("unit_id"),
        rs.getLong("revision"),
        rs.getString("payload_json"),
        rs.getString("updated_at"));
  }
}
`

	runtimeStateControllerJava := fmt.Sprintf(`package com.gzw.supervision.runtime;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.gzw.supervision.invest.InvestService;
import com.gzw.supervision.runtime.RuntimeStateRepository.SnapshotRow;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.http.HttpStatus;
import org.springframework.transaction.support.TransactionTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.PutMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.web.server.ResponseStatusException;

/**
 * 原型运行态快照控制器：直接通过 RuntimeStateRepository 读写 sys_runtime_snapshot，
 * 并通过 InvestService 将原型中的投资记录与审计日志真实落库。
 */
@RestController
@RequestMapping("/api/v1/runtime/state")
public class RuntimeStateController {
  private static final Logger log = LoggerFactory.getLogger(RuntimeStateController.class);

  private final String unitId;
  private final ObjectMapper mapper;
  private final RuntimeStateRepository runtimeStateRepository;
  private final InvestService investService;
  private final TransactionTemplate transactionTemplate;

  public RuntimeStateController(
      ObjectMapper mapper,
      RuntimeStateRepository runtimeStateRepository,
      InvestService investService,
      TransactionTemplate transactionTemplate) {
    this.unitId = %s;
    this.mapper = mapper;
    this.runtimeStateRepository = runtimeStateRepository;
    this.investService = investService;
    this.transactionTemplate = transactionTemplate;
  }

  @GetMapping
  public Map<String, Object> getState() {
    Optional<SnapshotRow> found = runtimeStateRepository.findByUnitId(unitId);
    Map<String, Object> res = new LinkedHashMap<>();
    if (found.isEmpty()) {
      res.put("initialized", false);
      res.put("revision", 0L);
      res.put("updatedAt", "");
      return res;
    }
    SnapshotRow row = found.get();
    res.put("initialized", true);
    res.put("revision", row.revision());
    res.put("updatedAt", row.updatedAt());
    res.put("state", parseJson(row.payloadJson()));
    return res;
  }

  @PutMapping
  @SuppressWarnings("unchecked")
  public Map<String, Object> putState(@RequestBody Map<String, Object> payload) {
    String now = Instant.now().toString();
    String serialized = writeJson(payload);
    SnapshotRow saved = transactionTemplate.execute(tx -> {
      SnapshotRow row = runtimeStateRepository.saveSnapshot(unitId, serialized, now);
      List<Map<String, Object>> inv = payload.get("investRecords") instanceof List
          ? (List<Map<String, Object>>) payload.get("investRecords")
          : null;
      List<Map<String, Object>> aud = payload.get("auditLogs") instanceof List
          ? (List<Map<String, Object>>) payload.get("auditLogs")
          : null;
      investService.syncFromRuntimeState(inv, aud);
      return row;
    });
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("ok", true);
    res.put("revision", saved == null ? 1L : saved.revision());
    res.put("updatedAt", saved == null ? now : saved.updatedAt());
    return res;
  }

  @PostMapping("/reset")
  public Map<String, Object> resetState() {
    transactionTemplate.executeWithoutResult(tx -> runtimeStateRepository.deleteByUnitId(unitId));
    return Map.of("ok", true, "initialized", false);
  }

  private String writeJson(Object value) {
    try {
      return mapper.writeValueAsString(value);
    } catch (Exception ex) {
      throw new IllegalStateException("快照 JSON 序列化失败", ex);
    }
  }

  private Map<String, Object> parseJson(String raw) {
    if (raw == null || raw.isBlank()) {
      log.error("运行时快照 payload_json 为空（unitId={}），拒绝返回空态以防止前端覆盖持久化数据", unitId);
      throw new ResponseStatusException(
          HttpStatus.INTERNAL_SERVER_ERROR,
          "运行时快照数据为空，已拒绝降级为空态以保留数据库原始记录");
    }
    try {
      Map<String, Object> parsed = mapper.readValue(raw, new TypeReference<>() {});
      if (parsed == null) {
        log.error("运行时快照 payload_json 反序列化结果为 null（unitId={}），拒绝返回空态", unitId);
        throw new ResponseStatusException(
            HttpStatus.INTERNAL_SERVER_ERROR,
            "运行时快照数据格式异常，已保留数据库原始记录");
      }
      return parsed;
    } catch (ResponseStatusException ex) {
      throw ex;
    } catch (Exception ex) {
      log.error("运行时快照 payload_json 反序列化失败（unitId={}），保留数据库原始 payload_json 并返回 500", unitId, ex);
      throw new ResponseStatusException(
          HttpStatus.INTERNAL_SERVER_ERROR,
          "运行时快照 JSON 反序列化失败，已保留数据库原始记录",
          ex);
    }
  }
}
`, javaStringLiteral(unitID))

	testJava := fmt.Sprintf(`package com.gzw.supervision;

import static org.hamcrest.Matchers.containsString;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.put;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.gzw.supervision.common.SchemaMigrationRunner;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.MediaType;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.test.context.TestPropertySource;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.MvcResult;

@SpringBootTest
@AutoConfigureMockMvc
@TestPropertySource(properties = {
    "spring.datasource.url=jdbc:h2:mem:supervision_test;MODE=Oracle;DATABASE_TO_UPPER=false;DB_CLOSE_DELAY=-1",
    "spring.datasource.driver-class-name=org.h2.Driver",
    "spring.datasource.username=sa",
    "spring.datasource.password="
})
class SupervisionApplicationTest {
  @Autowired
  private MockMvc mockMvc;

  @Autowired
  private ObjectMapper objectMapper;

  @Autowired
  private JdbcTemplate jdbcTemplate;

  @Autowired
  private SchemaMigrationRunner schemaMigrationRunner;

  @Test
  void healthzChecksDatabaseConnectivity() throws Exception {
    mockMvc.perform(get("/healthz"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.ok").value(true))
        .andExpect(jsonPath("$.db").value("ok"))
        .andExpect(jsonPath("$.stack").value("Vue 3 + Java Spring Boot 3"))
        .andExpect(jsonPath("$.prototypeRestored").value(%t));

    mockMvc.perform(get("/api/v1/meta"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.stack").value("Vue 3 + Java Spring Boot 3"))
        .andExpect(jsonPath("$.prototypeRestored").value(%t));
  }

  @Test
  void schemaMigrationInitializedCoreTablesAndSeedData() {
    Integer migrationCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM sys_schema_migration WHERE version = 'V001'", Integer.class);
    assertEquals(1, migrationCount);

    String v001Checksum = jdbcTemplate.queryForObject(
        "SELECT checksum FROM sys_schema_migration WHERE version = 'V001'", String.class);
    assertNotNull(v001Checksum);
    assertFalse(v001Checksum.isBlank());

    Integer seedSentinelCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM sys_schema_migration WHERE version = 'SEED_V001'", Integer.class);
    assertEquals(1, seedSentinelCount);

    Integer entCount = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_enterprise", Integer.class);
    Integer userCount = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_user", Integer.class);
    assertNotNull(entCount);
    assertNotNull(userCount);
    assertTrue(entCount >= 1);
    assertTrue(userCount >= 1);

    // 重复触发迁移应保持幂等，不重复写入种子或破坏既有数据
    schemaMigrationRunner.migrate();
    assertEquals(entCount, jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_enterprise", Integer.class));
    assertEquals(userCount, jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_user", Integer.class));

    // 验证其余核心业务表均可正常查询
    assertNotNull(jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_user_session", Integer.class));
    assertNotNull(jdbcTemplate.queryForObject("SELECT COUNT(*) FROM fin_submission", Integer.class));
    assertNotNull(jdbcTemplate.queryForObject("SELECT COUNT(*) FROM inv_record", Integer.class));
    assertNotNull(jdbcTemplate.queryForObject("SELECT COUNT(*) FROM inv_record_version", Integer.class));
    assertNotNull(jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_audit_log", Integer.class));
    assertNotNull(jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_runtime_snapshot", Integer.class));
  }

  @Test
  void investCrudPersistsToDatabaseAndValidatesInput() throws Exception {
    String payload = "{\"projectName\":\"中海科创一期基金\",\"fundCode\":\"FUND-2026-01\",\"reportPeriod\":\"2026-12\",\"amount\":\"12345.67\"}";
    MvcResult created = mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isCreated())
        .andExpect(jsonPath("$.formCode").value("FG-01"))
        .andExpect(jsonPath("$.projectName").value("中海科创一期基金"))
        .andExpect(jsonPath("$.amount").value("12345.67"))
        .andExpect(jsonPath("$.optVersion").value(1))
        .andReturn();

    String id = objectMapper.readTree(created.getResponse().getContentAsString()).get("id").asText();

    // 直接查库核实 inv_record 与 inv_record_version 真实落库
    Integer recordRows = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM inv_record WHERE id = ? AND form_code = 'FG-01'", Integer.class, id);
    Integer versionRows = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM inv_record_version WHERE record_id = ?", Integer.class, id);
    assertEquals(1, recordRows);
    assertEquals(1, versionRows);

    mockMvc.perform(get("/api/v1/invest/FG-01/records/" + id))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.id").value(id))
        .andExpect(jsonPath("$.amount").value("12345.67"));

    // 负金额与超 100%% 合伙人比例拦截
    mockMvc.perform(post("/api/v1/invest/FG-02/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"projectName\":\"BAD\",\"amount\":\"-10.00\"}"))
        .andExpect(status().isBadRequest())
        .andExpect(jsonPath("$.error").exists());

    mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"projectName\":\"RATIO-BAD\",\"amount\":\"1000.00\",\"partners\":[{\"name\":\"A\",\"ratio\":\"60\"},{\"name\":\"B\",\"ratio\":\"50\"}]}"))
        .andExpect(status().isBadRequest())
        .andExpect(jsonPath("$.error").exists());
  }

  @Test
  void idempotencyKeyPreventsDuplicateDatabaseRows() throws Exception {
    String idemKey = "idem-fg01-unique-001";
    String payload = "{\"projectName\":\"幂等基金\",\"amount\":\"8888.88\"}";

    MvcResult first = mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .header("Idempotency-Key", idemKey)
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isCreated())
        .andReturn();
    String firstId = objectMapper.readTree(first.getResponse().getContentAsString()).get("id").asText();

    MvcResult second = mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .header("Idempotency-Key", idemKey)
            .contentType(MediaType.APPLICATION_JSON)
            .content(payload))
        .andExpect(status().isOk())
        .andReturn();
    String secondId = objectMapper.readTree(second.getResponse().getContentAsString()).get("id").asText();

    assertEquals(firstId, secondId);
    Integer dbCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM inv_record WHERE idempotency_key = ?", Integer.class, idemKey);
    assertEquals(1, dbCount);
  }

  @Test
  void optimisticLockConflictReturns409() throws Exception {
    MvcResult created = mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"projectName\":\"并发锁测试基金\",\"amount\":\"3000.00\"}"))
        .andExpect(status().isCreated())
        .andExpect(jsonPath("$.optVersion").value(1))
        .andReturn();
    String id = objectMapper.readTree(created.getResponse().getContentAsString()).get("id").asText();

    // 第一次更新携带 optVersion=1 成功，数据库版本自增为 2
    mockMvc.perform(put("/api/v1/invest/FG-01/records/" + id)
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"amount\":\"3500.00\",\"optVersion\":1,\"comment\":\"首次调整金额\"}"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.optVersion").value(2))
        .andExpect(jsonPath("$.amount").value("3500.00"));

    // 使用过期 optVersion=1 再次更新必须返回 409 Conflict
    mockMvc.perform(put("/api/v1/invest/FG-01/records/" + id)
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"amount\":\"9999.00\",\"optVersion\":1,\"comment\":\"陈旧版本覆盖\"}"))
        .andExpect(status().isConflict())
        .andExpect(jsonPath("$.error").exists());

    // 确认数据库中金额未被脏覆盖
    String persistedAmount = jdbcTemplate.queryForObject(
        "SELECT CAST(amount AS VARCHAR(32)) FROM inv_record WHERE id = ?", String.class, id);
    assertTrue(persistedAmount != null && persistedAmount.startsWith("3500"));
  }

  @Test
  void submitApproveLifecyclePersistsVersionsAndAuditLogs() throws Exception {
    MvcResult created = mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"projectName\":\"生命周期测试基金\",\"amount\":\"5000.00\"}"))
        .andExpect(status().isCreated())
        .andReturn();
    String id = objectMapper.readTree(created.getResponse().getContentAsString()).get("id").asText();

    mockMvc.perform(post("/api/v1/invest/FG-01/records/" + id + "/submit"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.status").value("PENDING_APPROVAL"))
        .andExpect(jsonPath("$.optVersion").value(2));

    mockMvc.perform(post("/api/v1/invest/FG-01/records/" + id + "/approve")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"decision\":\"APPROVED\",\"comment\":\"复核通过\"}"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.status").value("APPROVED"))
        .andExpect(jsonPath("$.optVersion").value(3));

    mockMvc.perform(put("/api/v1/invest/FG-01/records/" + id)
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"amount\":\"6800.00\",\"optVersion\":3,\"comment\":\"已通过记录发起修订\"}"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.status").value("DRAFT"))
        .andExpect(jsonPath("$.amount").value("6800.00"));

    mockMvc.perform(get("/api/v1/invest/FG-01/records/" + id + "/versions"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.versions.length()").value(4));

    Integer versionCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM inv_record_version WHERE record_id = ?", Integer.class, id);
    Integer auditCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM sys_audit_log WHERE target_id LIKE ?", Integer.class, "%%" + id + "%%");
    assertEquals(4, versionCount);
    assertNotNull(auditCount);
    assertTrue(auditCount >= 4);

    mockMvc.perform(get("/api/v1/audit/logs"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.total").isNumber());
  }

  @Test
  void transferFg03ToFg02IsAtomicInDatabase() throws Exception {
    MvcResult created = mockMvc.perform(post("/api/v1/invest/FG-03/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"projectName\":\"待投资产业项目A\",\"amount\":\"2500.00\"}"))
        .andExpect(status().isCreated())
        .andReturn();
    String srcId = objectMapper.readTree(created.getResponse().getContentAsString()).get("id").asText();

    MvcResult transferred = mockMvc.perform(post("/api/v1/invest/FG-03/records/" + srcId + "/transfer"))
        .andExpect(status().isCreated())
        .andExpect(jsonPath("$.target.formCode").value("FG-02"))
        .andExpect(jsonPath("$.target.status").value("DRAFT"))
        .andExpect(jsonPath("$.source.transferredToId").isNotEmpty())
        .andReturn();

    JsonNode body = objectMapper.readTree(transferred.getResponse().getContentAsString());
    String dstId = body.get("target").get("id").asText();
    assertTrue(!dstId.isEmpty());

    // 查库确认 FG-03 已写入 transferred_to_id 且 FG-02 草稿与双侧版本快照均已入库
    String dbTransferredTo = jdbcTemplate.queryForObject(
        "SELECT transferred_to_id FROM inv_record WHERE id = ?", String.class, srcId);
    assertEquals(dstId, dbTransferredTo);
    Integer dstCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM inv_record WHERE id = ? AND form_code = 'FG-02'", Integer.class, dstId);
    assertEquals(1, dstCount);
    Integer dstVersions = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM inv_record_version WHERE record_id = ?", Integer.class, dstId);
    assertEquals(1, dstVersions);

    // 重复转入必须被拦截
    mockMvc.perform(post("/api/v1/invest/FG-03/records/" + srcId + "/transfer"))
        .andExpect(status().isBadRequest());
  }

  @Test
  void runtimeStatePersistsToDatabaseTableAndSyncsInvestRecords() throws Exception {
    String stateJson = "{\"nextId\":5008,\"investRecords\":[{\"id\":\"5001\",\"form\":\"FG-01\",\"status\":\"APPROVED\",\"period\":\"2026-12\",\"data\":{\"fundName\":\"持久化验证基金\",\"investAmount\":\"1200.50\"}}],\"finSubmissions\":[],\"auditLogs\":[{\"module\":\"INVEST\",\"action\":\"SYNC\",\"target\":\"FG-01#5001\",\"detail\":\"ok\"}]}";
    mockMvc.perform(put("/api/v1/runtime/state")
            .contentType(MediaType.APPLICATION_JSON)
            .content(stateJson))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.ok").value(true))
        .andExpect(jsonPath("$.revision").value(1));

    // 查库确认已落入 sys_runtime_snapshot、inv_record 与 sys_audit_log
    Integer snapCount = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_runtime_snapshot", Integer.class);
    Integer syncedInv = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM inv_record WHERE id = '5001'", Integer.class);
    assertEquals(1, snapCount);
    assertEquals(1, syncedInv);

    mockMvc.perform(get("/api/v1/runtime/state"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.initialized").value(true))
        .andExpect(jsonPath("$.state.nextId").value(5008));

    mockMvc.perform(post("/api/v1/runtime/state/reset"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.initialized").value(false));

    Integer afterReset = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_runtime_snapshot", Integer.class);
    assertEquals(0, afterReset);
  }

  @Test
  void runtimeStateFailsClosedOnCorruptedJsonAndPreservesRawPayload() throws Exception {
    String broken = "{broken-json";
    jdbcTemplate.update("DELETE FROM sys_runtime_snapshot WHERE unit_id = ?", %s);
    jdbcTemplate.update(
        "INSERT INTO sys_runtime_snapshot (unit_id, revision, payload_json, updated_at) VALUES (?, 9, ?, '2026-12-12T00:00:00Z')",
        %s,
        broken);
    try {
      mockMvc.perform(get("/api/v1/runtime/state"))
          .andExpect(status().isInternalServerError());

      String rawAfter = jdbcTemplate.queryForObject(
          "SELECT payload_json FROM sys_runtime_snapshot WHERE unit_id = ?",
          String.class,
          %s);
      assertEquals(broken, rawAfter);
    } finally {
      jdbcTemplate.update("DELETE FROM sys_runtime_snapshot WHERE unit_id = ?", %s);
    }
  }

  @Test
  void exportCsvReturnsUtf8Csv() throws Exception {
    mockMvc.perform(post("/api/v1/invest/FG-01/records")
            .contentType(MediaType.APPLICATION_JSON)
            .content("{\"projectName\":\"导出验证基金\",\"amount\":\"4567.89\"}"))
        .andExpect(status().isCreated());

    mockMvc.perform(get("/api/v1/invest/FG-01/export"))
        .andExpect(status().isOk())
        .andExpect(content().contentTypeCompatibleWith("text/csv"))
        .andExpect(content().string(containsString("导出验证基金")));

    mockMvc.perform(get("/api/v1/invest/export").param("form", "FG-01"))
        .andExpect(status().isOk())
        .andExpect(content().contentTypeCompatibleWith("text/csv"));

    mockMvc.perform(get("/api/v1/invest/template").param("form", "FG-01"))
        .andExpect(status().isOk())
        .andExpect(content().contentTypeCompatibleWith("text/csv"));
  }
}
`, hasProto, hasProto, javaStringLiteral(unitID), javaStringLiteral(unitID), javaStringLiteral(unitID), javaStringLiteral(unitID))

	pkgJSON := `{
  "name": "supervision-frontend",
  "private": true,
  "type": "module",
  "scripts": {
    "build": "vite build"
  },
  "dependencies": {
    "vue": "3.5.13"
  },
  "devDependencies": {
    "@vitejs/plugin-vue": "5.2.1",
    "typescript": "5.9.3",
    "vite": "6.0.7"
  }
}
`

	viteCfg := `import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

export default defineConfig({
  plugins: [vue()],
  base: './',
});
`

	var indexHTML, mainTS, appVue string
	if hasProto {
		indexHTML = buildRestoredPrototypeHTML(s.ProtoHTML)
		mainTS = `import { createApp } from 'vue';
import App from './App.vue';

const el = document.getElementById('i3-vue-bridge');
if (el) {
  createApp(App).mount(el);
}
`
		appVue = buildVueBridgeApp(unitName, title, protoFile)
	} else {
		indexHTML = fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width,initial-scale=1" />
  <title>%s · Vue 3 + Java Spring Boot 3</title>
</head>
<body>
  <div id="app"></div>
  <script type="module" src="/src/main.ts"></script>
</body>
</html>
`, unitName)

		mainTS = `import { createApp } from 'vue';
import App from './App.vue';

createApp(App).mount('#app');
`

		appVue = fmt.Sprintf(`<script setup lang="ts">
import { onMounted, ref } from 'vue';

interface InvestFormRow {
  id: string;
  formCode: string;
  formType: string;
  fundCode: string;
  projectName: string;
  amount: string;
  enterpriseId: string;
  status: string;
  optVersion: number;
}

const meta = ref<{ unitName: string; title: string; stack: string } | null>(null);
const forms = ref<InvestFormRow[]>([]);
const fundCode = ref('FUND-2026-01');
const formType = ref('FG-01');
const amount = ref('1000.00');
const err = ref('');

async function loadAll() {
  const [m, l] = await Promise.all([
    fetch('api/v1/meta').then((r) => r.json()),
    fetch('api/v1/invest/forms').then((r) => r.json()),
  ]);
  meta.value = m;
  forms.value = l.items || [];
}

async function submitForm() {
  err.value = '';
  const resp = await fetch('api/v1/invest/' + encodeURIComponent(formType.value) + '/records', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Idempotency-Key': formType.value + ':' + fundCode.value + ':' + amount.value,
    },
    body: JSON.stringify({
      formCode: formType.value,
      fundCode: fundCode.value,
      projectName: fundCode.value,
      amount: amount.value,
    }),
  });
  const data = await resp.json();
  if (!resp.ok) {
    err.value = data.error || '提交失败';
    return;
  }
  await loadAll();
}

onMounted(loadAll);
</script>

<template>
  <main style="max-width: 820px; margin: 24px auto; font-family: -apple-system, sans-serif; padding: 0 16px;">
    <h2>%s</h2>
    <p style="color: #555;">当前运行技术栈：<b>{{ meta?.stack || 'Vue 3 + Java Spring Boot 3' }}</b> · {{ meta?.title || %s }}</p>
    <section style="border: 1px solid #e2e6ee; border-radius: 10px; padding: 14px; margin: 14px 0;">
      <h3>投资台账填报（FG-01 ~ FG-07 · JDBC 真实落库）</h3>
      <div style="display: flex; gap: 8px; flex-wrap: wrap; margin-top: 8px;">
        <select v-model="formType">
          <option value="FG-01">FG-01 基金基本情况</option>
          <option value="FG-02">FG-02 合伙人明细</option>
          <option value="FG-03">FG-03 已决策待投资</option>
          <option value="FG-07">FG-07 退出台账</option>
        </select>
        <input v-model="fundCode" placeholder="基金/项目编码" />
        <input v-model="amount" placeholder="金额（十进制）" />
        <button type="button" @click="submitForm">提交填报</button>
      </div>
      <p v-if="err" style="color: #c93b3b;">{{ err }}</p>
    </section>
    <section style="border: 1px solid #e2e6ee; border-radius: 10px; padding: 14px;">
      <h3>已入库记录（{{ forms.length }}）</h3>
      <ul>
        <li v-for="row in forms" :key="row.id">
          {{ row.id }} · {{ row.formCode || row.formType }} · {{ row.projectName || row.fundCode }} · ¥{{ row.amount }} · {{ row.status }} (v{{ row.optVersion }})
        </li>
      </ul>
    </section>
  </main>
</template>
`, unitName, javaStringLiteral(title))
	}

	return []File{
		{Path: "backend/pom.xml", Content: pomXML},
		{Path: "backend/src/main/resources/application.yml", Content: appYML},
		{Path: "backend/src/main/resources/db/migration/common/V001__init_schema.sql", Content: v001SQL},
		{Path: "backend/src/main/java/com/gzw/supervision/SupervisionApplication.java", Content: appJava},
		{Path: "backend/src/main/java/com/gzw/supervision/HealthController.java", Content: healthJava},
		{Path: "backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java", Content: schemaMigrationJava},
		{Path: "backend/src/main/java/com/gzw/supervision/common/DecimalJsonConfig.java", Content: decimalConfigJava},
		{Path: "backend/src/main/java/com/gzw/supervision/invest/InvestException.java", Content: investExceptionJava},
		{Path: "backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java", Content: investRepoJava},
		{Path: "backend/src/main/java/com/gzw/supervision/invest/InvestService.java", Content: investServiceJava},
		{Path: "backend/src/main/java/com/gzw/supervision/invest/InvestController.java", Content: investControllerJava},
		{Path: "backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateRepository.java", Content: runtimeRepoJava},
		{Path: "backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java", Content: runtimeStateControllerJava},
		{Path: "backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java", Content: testJava},
		{Path: "frontend/package.json", Content: pkgJSON},
		{Path: "frontend/vite.config.js", Content: viteCfg},
		{Path: "frontend/index.html", Content: indexHTML},
		{Path: "frontend/src/main.ts", Content: mainTS},
		{Path: "frontend/src/App.vue", Content: appVue},
	}
}

// JavaVueSchemaMigrationRunner 返回支持多版本增量扫描（V001..VNNN）、校验和跟踪、
// 跨库幂等加列（H2/DM8/MySQL/PG）与独立 SEED_V001 哨兵保护的 SchemaMigrationRunner.java 源码（#IL29WL）。
func JavaVueSchemaMigrationRunner() string {
	return `package com.gzw.supervision.common;

import jakarta.annotation.PostConstruct;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.sql.SQLException;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.boot.ApplicationArguments;
import org.springframework.boot.ApplicationRunner;
import org.springframework.core.io.Resource;
import org.springframework.core.io.support.PathMatchingResourcePatternResolver;
import org.springframework.dao.DataAccessException;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Component;

/**
 * 启动期多版本增量 SQL 迁移执行器（V001..VNNN）：
 * 1) 使用 PathMatchingResourcePatternResolver 扫描 classpath*:db/migration/common/V*__*.sql，
 *    按版本号自然数字序（V001 < V002 < V010）依次执行并登记 sys_schema_migration（含 checksum）；
 * 2) 对历史已执行但发生只增不删追加的 V001，仅安全重放其中幂等 DDL（绝不 DROP 或清表）；
 * 3) 对 ALTER TABLE ... ADD COLUMN 自动兼容 H2 / 达梦 DM8 / MySQL / PostgreSQL 重复列幂等跳过，
 *    其他真实 SQL 语法错误必须抛出阻断启动；
 * 4) 种子数据受独立哨兵 SEED_V001 保护，仅在哨兵不存在且业务表为空时初始化一次，绝不覆盖真实业务数据。
 */
@Component("schemaMigrationRunner")
public class SchemaMigrationRunner implements ApplicationRunner {
  private static final Logger log = LoggerFactory.getLogger(SchemaMigrationRunner.class);
  private static final String MIGRATION_LOCATION_PATTERN = "classpath*:db/migration/common/V*__*.sql";
  private static final Pattern MIGRATION_FILE_PATTERN =
      Pattern.compile("^V(\\d+)__(.+)\\.sql$", Pattern.CASE_INSENSITIVE);
  private static final Pattern ALTER_ADD_COLUMN_PATTERN =
      Pattern.compile(
          "^ALTER\\s+TABLE\\s+\\S+\\s+ADD\\s+(?:COLUMN\\s+)?(?!CONSTRAINT\\b|PRIMARY\\b|FOREIGN\\b|UNIQUE\\b|INDEX\\b|KEY\\b).+",
          Pattern.CASE_INSENSITIVE | Pattern.DOTALL);
  private static final Pattern SAFE_IDEMPOTENT_DDL_PATTERN =
      Pattern.compile(
          "^(?:CREATE\\s+TABLE\\s+|CREATE\\s+(?:UNIQUE\\s+)?INDEX\\s+|ALTER\\s+TABLE\\s+\\S+\\s+ADD\\s+).+",
          Pattern.CASE_INSENSITIVE | Pattern.DOTALL);
  private static final Pattern DESTRUCTIVE_SQL_PATTERN =
      Pattern.compile(
          "^(?:DROP|TRUNCATE|DELETE|UPDATE)\\b.*",
          Pattern.CASE_INSENSITIVE | Pattern.DOTALL);
  private static final String SEED_SENTINEL_VERSION = "SEED_V001";

  private record MigrationScript(
      int versionNumber,
      String version,
      String description,
      String filename,
      String content,
      String checksum) {}

  private final JdbcTemplate jdbcTemplate;

  public SchemaMigrationRunner(JdbcTemplate jdbcTemplate) {
    this.jdbcTemplate = jdbcTemplate;
  }

  @PostConstruct
  public synchronized void migrate() {
    ensureMigrationTable();

    List<MigrationScript> scripts = discoverMigrationScripts();
    for (MigrationScript script : scripts) {
      applyMigrationScript(script);
    }

    seedDefaultEnterpriseAndUsersIfNeeded();
  }

  @Override
  public void run(ApplicationArguments args) {
    migrate();
  }

  private void ensureMigrationTable() {
    jdbcTemplate.execute(
        "CREATE TABLE IF NOT EXISTS sys_schema_migration ("
            + "version VARCHAR(64) PRIMARY KEY, "
            + "checksum VARCHAR(128), "
            + "description VARCHAR(255) NOT NULL, "
            + "applied_at VARCHAR(64) NOT NULL)");

    if (!hasChecksumColumn()) {
      executeAlterAddColumnIdempotent(
          "ALTER TABLE sys_schema_migration ADD COLUMN checksum VARCHAR(128)");
    }
  }

  private boolean hasChecksumColumn() {
    try {
      jdbcTemplate.queryForList("SELECT checksum FROM sys_schema_migration WHERE 1 = 0");
      return true;
    } catch (DataAccessException ex) {
      return false;
    }
  }

  private List<MigrationScript> discoverMigrationScripts() {
    PathMatchingResourcePatternResolver resolver =
        new PathMatchingResourcePatternResolver(getClass().getClassLoader());
    Resource[] resources;
    try {
      resources = resolver.getResources(MIGRATION_LOCATION_PATTERN);
    } catch (IOException ex) {
      throw new IllegalStateException("扫描 SQL 迁移脚本失败: " + MIGRATION_LOCATION_PATTERN, ex);
    }

    Map<String, MigrationScript> byVersion = new LinkedHashMap<>();
    for (Resource resource : resources) {
      String filename = resource.getFilename();
      if (filename == null || filename.isBlank()) {
        continue;
      }
      Matcher matcher = MIGRATION_FILE_PATTERN.matcher(filename);
      if (!matcher.matches()) {
        continue;
      }
      int versionNumber = Integer.parseInt(matcher.group(1));
      String version = "V" + matcher.group(1);
      String description = matcher.group(2).replace('_', ' ').trim();
      if (description.isEmpty()) {
        description = filename;
      }
      String content;
      try {
        content = resource.getContentAsString(StandardCharsets.UTF_8);
      } catch (IOException ex) {
        throw new IllegalStateException("无法读取迁移脚本: " + filename, ex);
      }
      String checksum = sha256Hex(content);
      MigrationScript script =
          new MigrationScript(versionNumber, version, description, filename, content, checksum);
      String key = version.toUpperCase(Locale.ROOT);
      MigrationScript existing = byVersion.get(key);
      if (existing != null) {
        if (existing.checksum().equals(checksum)) {
          continue;
        }
        throw new IllegalStateException(
            "检测到重复且内容冲突的迁移版本号 " + version + ": " + existing.filename() + " 与 " + filename);
      }
      byVersion.put(key, script);
    }

    List<MigrationScript> scripts = new ArrayList<>(byVersion.values());
    scripts.sort(
        Comparator.comparingInt(MigrationScript::versionNumber)
            .thenComparing(MigrationScript::version)
            .thenComparing(MigrationScript::filename));
    if (scripts.isEmpty()) {
      throw new IllegalStateException("未在 classpath 扫描到任何迁移脚本: " + MIGRATION_LOCATION_PATTERN);
    }
    return scripts;
  }

  private void applyMigrationScript(MigrationScript script) {
    List<String> existingChecksums = jdbcTemplate.query(
        "SELECT checksum FROM sys_schema_migration WHERE version = ?",
        (rs, rowNum) -> rs.getString("checksum"),
        script.version());

    if (existingChecksums.isEmpty()) {
      for (String stmt : splitStatements(script.content())) {
        executeStatement(stmt, false);
      }
      jdbcTemplate.update(
          "INSERT INTO sys_schema_migration (version, checksum, description, applied_at) VALUES (?, ?, ?, ?)",
          script.version(),
          script.checksum(),
          script.description(),
          Instant.now().toString());
      log.info("已执行 SQL 迁移版本 {} ({})", script.version(), script.filename());
      return;
    }

    String recordedChecksum = existingChecksums.get(0);
    if (script.checksum().equals(recordedChecksum)) {
      return;
    }

    if (isBaselineVersion(script)) {
      log.info("检测到基线迁移 {} 校验和变化，仅安全重放其中幂等 DDL（不执行 DROP 或清表）", script.version());
      for (String stmt : splitStatements(script.content())) {
        executeStatement(stmt, true);
      }
      jdbcTemplate.update(
          "UPDATE sys_schema_migration SET checksum = ?, description = ?, applied_at = ? WHERE version = ?",
          script.checksum(),
          script.description(),
          Instant.now().toString(),
          script.version());
      return;
    }

    if (recordedChecksum == null || recordedChecksum.isBlank()) {
      jdbcTemplate.update(
          "UPDATE sys_schema_migration SET checksum = ? WHERE version = ?",
          script.checksum(),
          script.version());
      return;
    }

    log.warn(
        "迁移版本 {} 已登记但文件 checksum 与历史记录不一致（recorded={}, current={}），为保护已有数据跳过重放",
        script.version(),
        recordedChecksum,
        script.checksum());
  }

  private static boolean isBaselineVersion(MigrationScript script) {
    return script.versionNumber() == 1 || "V001".equalsIgnoreCase(script.version());
  }

  private void executeStatement(String stmt, boolean idempotentReplay) {
    if (idempotentReplay) {
      if (isDestructiveStatement(stmt) || !isSafeIdempotentDdl(stmt)) {
        log.warn("V001 安全重放跳过非幂等或破坏性 SQL 语句: {}", summarizeSql(stmt));
        return;
      }
      try {
        jdbcTemplate.execute(stmt);
      } catch (DataAccessException ex) {
        if (isAlreadyExistsObjectError(ex)) {
          log.debug("V001 安全重放检测到表/列/索引已存在，幂等跳过: {}", summarizeSql(stmt));
          return;
        }
        throw ex;
      }
      return;
    }

    if (isAlterAddColumnStatement(stmt)) {
      executeAlterAddColumnIdempotent(stmt);
      return;
    }
    jdbcTemplate.execute(stmt);
  }

  private void executeAlterAddColumnIdempotent(String stmt) {
    try {
      jdbcTemplate.execute(stmt);
    } catch (DataAccessException ex) {
      if (isAlreadyExistsColumnError(ex)) {
        log.info("增量加列语句的目标列已存在，幂等跳过: {}", summarizeSql(stmt));
        return;
      }
      throw ex;
    }
  }

  private void seedDefaultEnterpriseAndUsersIfNeeded() {
    Integer sentinelCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM sys_schema_migration WHERE version = ?",
        Integer.class,
        SEED_SENTINEL_VERSION);
    if (sentinelCount != null && sentinelCount > 0) {
      return;
    }

    Integer existingEnts = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_enterprise", Integer.class);
    Integer existingUsers = jdbcTemplate.queryForObject("SELECT COUNT(*) FROM sys_user", Integer.class);
    boolean tablesEmpty = (existingEnts == null || existingEnts == 0)
        && (existingUsers == null || existingUsers == 0);
    if (tablesEmpty) {
      seedDefaultEnterpriseAndUsers();
    } else {
      log.info(
          "业务表已存在真实数据（sys_enterprise={}, sys_user={}），跳过默认种子写入并登记哨兵 {}",
          existingEnts,
          existingUsers,
          SEED_SENTINEL_VERSION);
    }

    jdbcTemplate.update(
        "INSERT INTO sys_schema_migration (version, checksum, description, applied_at) VALUES (?, ?, ?, ?)",
        SEED_SENTINEL_VERSION,
        sha256Hex(SEED_SENTINEL_VERSION),
        tablesEmpty
            ? "Initial default enterprise and user seed data"
            : "Seed sentinel recorded on existing non-empty database",
        Instant.now().toString());
  }

  private void seedDefaultEnterpriseAndUsers() {
    String now = Instant.now().toString();
    Integer entCount = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM sys_enterprise WHERE id = ?",
        Integer.class,
        "ENT-DEMO-01");
    if (entCount == null || entCount == 0) {
      jdbcTemplate.update(
          "INSERT INTO sys_enterprise (id, code, name, status, created_at) VALUES (?, ?, ?, ?, ?)",
          "ENT-DEMO-01",
          "DEMO-01",
          "北京中海投资管理有限公司",
          "ACTIVE",
          now);
    }

    seedUserIfAbsent("USR-ADMIN-01", "ENT-DEMO-01", "admin", "系统管理员", "ADMIN", now);
    seedUserIfAbsent("USR-REPORTER-01", "ENT-DEMO-01", "reporter-a", "企业填报员A", "REPORTER", now);
    seedUserIfAbsent("USR-APPROVER-01", "ENT-DEMO-01", "approver-a", "监管审批员A", "APPROVER", now);
  }

  private void seedUserIfAbsent(
      String id, String enterpriseId, String username, String displayName, String roleCode, String now) {
    Integer count = jdbcTemplate.queryForObject(
        "SELECT COUNT(*) FROM sys_user WHERE id = ?",
        Integer.class,
        id);
    if (count == null || count == 0) {
      jdbcTemplate.update(
          "INSERT INTO sys_user (id, enterprise_id, username, display_name, role_code, status, created_at) "
              + "VALUES (?, ?, ?, ?, ?, ?, ?)",
          id,
          enterpriseId,
          username,
          displayName,
          roleCode,
          "ACTIVE",
          now);
    }
  }

  private static boolean isAlterAddColumnStatement(String stmt) {
    return stmt != null && ALTER_ADD_COLUMN_PATTERN.matcher(stmt.trim()).matches();
  }

  private static boolean isSafeIdempotentDdl(String stmt) {
    return stmt != null && SAFE_IDEMPOTENT_DDL_PATTERN.matcher(stmt.trim()).matches();
  }

  private static boolean isDestructiveStatement(String stmt) {
    return stmt != null && DESTRUCTIVE_SQL_PATTERN.matcher(stmt.trim()).matches();
  }

  private static boolean isAlreadyExistsColumnError(Throwable ex) {
    Throwable cur = ex;
    while (cur != null) {
      if (cur instanceof SQLException sqlEx) {
        String state = sqlEx.getSQLState();
        int code = sqlEx.getErrorCode();
        if ("42S21".equalsIgnoreCase(state) || "42701".equalsIgnoreCase(state)) {
          return true;
        }
        if (code == 42121 || code == 1060 || code == -2123 || code == 2123) {
          return true;
        }
      }
      String msg = cur.getMessage();
      if (msg != null) {
        String low = msg.toLowerCase(Locale.ROOT);
        if (low.contains("duplicate column")
            || (low.contains("already exists") && (low.contains("column") || msg.contains("列")))
            || msg.contains("列名已存在")
            || msg.contains("重复的列名")
            || msg.contains("已存在同名列")
            || msg.contains("列已存在")) {
          return true;
        }
      }
      cur = cur.getCause();
    }
    return false;
  }

  private static boolean isAlreadyExistsObjectError(Throwable ex) {
    if (isAlreadyExistsColumnError(ex)) {
      return true;
    }
    Throwable cur = ex;
    while (cur != null) {
      if (cur instanceof SQLException sqlEx) {
        String state = sqlEx.getSQLState();
        int code = sqlEx.getErrorCode();
        if ("42S01".equalsIgnoreCase(state)
            || "42P07".equalsIgnoreCase(state)
            || "42710".equalsIgnoreCase(state)
            || "X0Y32".equalsIgnoreCase(state)) {
          return true;
        }
        if (code == 42101
            || code == 42111
            || code == 90045
            || code == 1050
            || code == 1061
            || code == -2103
            || code == 2103
            || code == -2110
            || code == 2110
            || code == -2124
            || code == 2124) {
          return true;
        }
      }
      String msg = cur.getMessage();
      if (msg != null) {
        String low = msg.toLowerCase(Locale.ROOT);
        if (low.contains("duplicate key name")
            || (low.contains("already exists")
                && (low.contains("table")
                    || low.contains("index")
                    || low.contains("relation")
                    || low.contains("constraint")
                    || low.contains("object")
                    || msg.contains("表")
                    || msg.contains("索引")
                    || msg.contains("对象")))
            || msg.contains("表已存在")
            || msg.contains("索引已存在")
            || msg.contains("对象已存在")) {
          return true;
        }
      }
      cur = cur.getCause();
    }
    return false;
  }

  private static String sha256Hex(String text) {
    try {
      MessageDigest digest = MessageDigest.getInstance("SHA-256");
      String normalized = text == null ? "" : text.replace("\r\n", "\n");
      byte[] hash = digest.digest(normalized.getBytes(StandardCharsets.UTF_8));
      return HexFormat.of().formatHex(hash);
    } catch (NoSuchAlgorithmException ex) {
      throw new IllegalStateException("JVM 缺少 SHA-256 摘要算法", ex);
    }
  }

  private static String summarizeSql(String stmt) {
    if (stmt == null) {
      return "";
    }
    String compact = stmt.replaceAll("\\s+", " ").trim();
    return compact.length() > 120 ? compact.substring(0, 120) + "..." : compact;
  }

  static List<String> splitStatements(String script) {
    List<String> statements = new ArrayList<>();
    if (script == null || script.isBlank()) {
      return statements;
    }
    StringBuilder current = new StringBuilder();
    boolean inSingleQuote = false;
    int len = script.length();
    for (int i = 0; i < len; i++) {
      char ch = script.charAt(i);
      if (!inSingleQuote && ch == '-' && i + 1 < len && script.charAt(i + 1) == '-') {
        while (i < len && script.charAt(i) != '\n') {
          i++;
        }
        continue;
      }
      if (ch == '\'') {
        current.append(ch);
        if (inSingleQuote && i + 1 < len && script.charAt(i + 1) == '\'') {
          current.append(script.charAt(++i));
        } else {
          inSingleQuote = !inSingleQuote;
        }
        continue;
      }
      if (!inSingleQuote && ch == ';') {
        String stmt = current.toString().trim();
        if (!stmt.isEmpty()) {
          statements.add(stmt);
        }
        current.setLength(0);
        continue;
      }
      current.append(ch);
    }
    String tail = current.toString().trim();
    if (!tail.isEmpty()) {
      statements.add(tail);
    }
    return statements;
  }
}
`
}

func javaStringLiteral(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", "")
	return `"` + r.Replace(s) + `"`
}
