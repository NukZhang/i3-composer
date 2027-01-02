package codegen

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 企业标准 Java V5 默认首次生成模板（Gitee #IL7NPK）。
//
// 为什么在 Go 侧确定性生成 V5 骨架而不直接调用外部 Python generate.py：
//   1. AD 未指定语言且尚无 ```i3-pbc-v5 JSON 业务契约时，需要零外部依赖即可产出的标准 V5 工程，
//      确保 go test ./... 在精简容器与无 Python 夹具场景下也 100% 确定性可复现；
//   2. 生成目录、pbc.yaml、MyBatis-Plus 3.5.7 + XML Mapper、Flyway 10.10、ArchUnit 1.3.0、
//      SecurityContextHolder、server.shutdown: graceful 与 Vue 3.5 与 .agents/skills/i3-pbc V5
//      完全同构，所有坐标严格限定在 /app/toolchains/m2 与 /app/toolchains/vue3 离线缓存内，
//      严禁引入 lombok / springdoc / io.dapr:dapr-sdk。

var (
	v5SlugSanitizeRe  = regexp.MustCompile(`[^a-z0-9-]+`)
	v5TableSanitizeRe = regexp.MustCompile(`[^a-z0-9_]+`)
)

// JavaV5Files 按 Spec 生成企业标准 Java V5（Java 21 + Spring Boot 3.3.5 + MyBatis-Plus 3.5.7 +
// Flyway 10.10 + ArchUnit 1.3.0 + SecurityContextHolder + Vue 3.5）完整前后端工程。
// 数据库方言默认 PostgreSQL 16+，仅在 AD 显式声明 MySQL / MariaDB 时切换 MySQL 8。
func JavaV5Files(s Spec) (map[string]string, error) {
	root, err := JavaRootPackage(s.UnitID, s.ADText)
	if err != nil {
		return nil, err
	}
	return buildJavaV5Files(s, root)
}

func buildJavaV5Files(s Spec, root string) (map[string]string, error) {
	dialect := domain.ParseDBDialect(s.ADText, s.ADContract)
	isMySQL := dialect == domain.DBDialectMySQL

	slug := sanitizeV5Slug(s.UnitID)
	unitName := strings.TrimSpace(s.UnitName)
	if unitName == "" {
		unitName = slug
	}
	title := strings.TrimSpace(s.Title)
	if title == "" {
		title = unitName
	}

	const moduleName = "core"
	rootDir := "backend/src/main/java/" + strings.ReplaceAll(root, ".", "/") + "/"
	testDir := "backend/src/test/java/" + strings.ReplaceAll(root, ".", "/") + "/"
	modPkg := root + ".modules." + moduleName
	modDir := rootDir + "modules/" + moduleName + "/"

	provider := "postgresql16"
	dbVendor := "postgresql"
	flywayArtifact := "flyway-database-postgresql"
	jdbcGroup := "org.postgresql"
	jdbcArtifact := "postgresql"
	h2Mode := "PostgreSQL"
	if isMySQL {
		provider = "mysql8"
		dbVendor = "mysql"
		flywayArtifact = "flyway-mysql"
		jdbcGroup = "com.mysql"
		jdbcArtifact = "mysql-connector-j"
		h2Mode = "MySQL"
	}

	v001SQL := renderV5InitialMigration(s, dialect)
	lockJSON, err := renderV5MigrationsLock(v001SQL)
	if err != nil {
		return nil, err
	}

	files := map[string]string{
		"pbc.yaml":                                   renderV5PBCManifest(slug, unitName, root, provider, moduleName),
		"backend/pom.xml":                            renderV5POM(slug, root, dbVendor, flywayArtifact, jdbcGroup, jdbcArtifact),
		"backend/src/main/resources/application.yml": renderV5ApplicationYML(slug, dbVendor, h2Mode),
		"database/migrations/common/V001__init.sql":  v001SQL,
		"database/migrations.lock.json":              lockJSON,
		"README.md":                                  renderV5Readme(slug, unitName, root, dialect),

		rootDir + "Application.java":                                  renderV5Application(root),
		rootDir + "common/config/MybatisPlusConfig.java":              renderV5MybatisPlusConfig(root),
		rootDir + "common/security/SecurityContext.java":              renderV5SecurityContext(root),
		rootDir + "common/security/SecurityContextHolder.java":        renderV5SecurityContextHolder(root),
		rootDir + "common/security/SecurityContextInterceptor.java":   renderV5SecurityContextInterceptor(root),
		rootDir + "common/security/SecurityWebConfig.java":            renderV5SecurityWebConfig(root),
		rootDir + "interfaces/HealthController.java":                  renderV5HealthController(root, slug, unitName, dialect),
		rootDir + "interfaces/SessionController.java":                 renderV5SessionController(root),
		modDir + "domain/PbcRecord.java":                              renderV5ModuleDomain(modPkg),
		modDir + "dto/PbcRecordView.java":                             renderV5ModuleDTO(modPkg),
		modDir + "repository/PbcRecordRepository.java":                renderV5ModuleRepository(modPkg),
		modDir + "repository/mybatis/PbcRecordPo.java":                renderV5ModulePo(modPkg),
		modDir + "repository/mybatis/PbcRecordMapper.java":            renderV5ModuleMapper(modPkg),
		modDir + "repository/mybatis/MybatisPbcRecordRepository.java": renderV5ModuleMybatisRepo(modPkg),
		modDir + "service/PbcRecordService.java":                      renderV5ModuleService(root, modPkg),
		modDir + "controller/PbcRecordController.java":                renderV5ModuleController(modPkg),

		"backend/src/main/resources/mapper/" + moduleName + "/PbcRecordMapper.xml": renderV5ModuleMapperXML(modPkg),

		testDir + "ScaffoldHealthTest.java":  renderV5ScaffoldHealthTest(root, modPkg, dialect, h2Mode),
		testDir + "ModuleBoundaryTest.java":  renderV5ModuleBoundaryTest(root),
		testDir + "SecurityContextTest.java": renderV5SecurityContextTest(root),

		"frontend/package.json":  renderV5FrontendPackageJSON(slug),
		"frontend/vite.config.js": renderV5FrontendViteConfig(),
		"frontend/index.html":    renderV5FrontendIndexHTML(title),
		"frontend/src/main.ts":   renderV5FrontendMainTS(),
		"frontend/src/App.vue":   renderV5FrontendAppVue(slug, unitName, dialect, s.ADContract),
	}

	if s.ADContract != nil {
		files[testDir+"DddContractTest.java"] = renderV5DddContractTest(root, dialect, h2Mode)
	}

	return files, nil
}

// EnrichJavaV5Spec 在已有 JavaNeutralFiles 基础树（可被单测 hook 注入文件）上按 Spec 补齐
// 名称、数据库方言（如 ADContract.Datastores 声明 MySQL）与 ADContract 迁移/业务测试。
func EnrichJavaV5Spec(s Spec, files map[string]string) error {
	if len(files) == 0 {
		return nil
	}
	if strings.TrimSpace(files["pbc.yaml"]) == "" {
		return nil
	}
	root, err := JavaRootPackage(s.UnitID, s.ADText)
	if err != nil {
		return err
	}
	fresh, err := buildJavaV5Files(s, root)
	if err != nil {
		return err
	}
	for k, v := range fresh {
		files[k] = v
	}
	return nil
}

func sanitizeV5Slug(unit string) string {
	s := strings.Trim(v5SlugSanitizeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(unit)), "-"), "-")
	if s == "" {
		return "pbc-service"
	}
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	if s == "" {
		return "pbc-service"
	}
	return s
}

func sanitizeV5TableName(raw string) string {
	clean := strings.Trim(v5TableSanitizeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "_"), "_")
	if clean == "" {
		return ""
	}
	if !strings.HasPrefix(clean, "biz_") {
		clean = "biz_" + clean
	}
	if len(clean) > 48 {
		clean = strings.TrimRight(clean[:48], "_")
	}
	return clean
}

func renderV5PBCManifest(slug, unitName, root, provider, moduleName string) string {
	return fmt.Sprintf(`apiVersion: i3/v1
kind: PBC
version: v5
metadata:
  id: %q
  name: %q
  version: "0.1.0"
  basePackage: %q
architecture:
  frontend: vue3-typescript
  backend: spring-boot-3-java21
  framework: mybatis-plus
  persistence: {provider: %s, access: mybatis-plus, migration: flyway}
  runtime: dapr
security:
  contextSdk: ginloop-security-v1
modules: [%q]
`, slug, unitName, root, provider, moduleName)
}

func renderV5POM(slug, root, dbVendor, flywayArtifact, jdbcGroup, jdbcArtifact string) string {
	return fmt.Sprintf(`<project xmlns="http://maven.apache.org/POM/4.0.0"
         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 http://maven.apache.org/xsd/maven-4.0.0.xsd">
  <modelVersion>4.0.0</modelVersion>
  <parent>
    <groupId>org.springframework.boot</groupId>
    <artifactId>spring-boot-starter-parent</artifactId>
    <version>3.3.5</version>
    <relativePath/>
  </parent>
  <groupId>com.i3.pbc</groupId>
  <artifactId>%s</artifactId>
  <version>0.1.0</version>
  <properties>
    <java.version>21</java.version>
    <start-class>%s.Application</start-class>
  </properties>
  <dependencies>
    <dependency>
      <groupId>com.baomidou</groupId>
      <artifactId>mybatis-plus-spring-boot3-starter</artifactId>
      <version>3.5.7</version>
    </dependency>
    <dependency>
      <groupId>org.flywaydb</groupId>
      <artifactId>flyway-core</artifactId>
    </dependency>
    <dependency>
      <groupId>org.flywaydb</groupId>
      <artifactId>%s</artifactId>
    </dependency>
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
      <groupId>%s</groupId>
      <artifactId>%s</artifactId>
      <scope>runtime</scope>
    </dependency>
    <dependency>
      <groupId>com.h2database</groupId>
      <artifactId>h2</artifactId>
      <scope>runtime</scope>
    </dependency>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-test</artifactId>
      <scope>test</scope>
    </dependency>
    <dependency>
      <groupId>com.tngtech.archunit</groupId>
      <artifactId>archunit</artifactId>
      <version>1.3.0</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <build>
    <resources>
      <resource>
        <directory>../database/migrations</directory>
        <targetPath>db/migration</targetPath>
        <includes>
          <include>common/V*__*.sql</include>
          <include>%s/V*__*.sql</include>
        </includes>
      </resource>
      <resource>
        <directory>..</directory>
        <includes>
          <include>pbc.yaml</include>
        </includes>
      </resource>
      <resource>
        <directory>src/main/resources</directory>
      </resource>
      <resource>
        <directory>../frontend/dist</directory>
        <targetPath>static</targetPath>
      </resource>
    </resources>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-compiler-plugin</artifactId>
        <version>3.13.0</version>
      </plugin>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.2.5</version>
      </plugin>
      <plugin>
        <groupId>org.springframework.boot</groupId>
        <artifactId>spring-boot-maven-plugin</artifactId>
      </plugin>
    </plugins>
  </build>
</project>
`, slug, root, flywayArtifact, jdbcGroup, jdbcArtifact, dbVendor)
}

func renderV5ApplicationYML(slug, dbVendor, h2Mode string) string {
	return fmt.Sprintf(`spring:
  application:
    name: %s
  lifecycle:
    timeout-per-shutdown-phase: 30s
  datasource:
    url: ${PBC_JDBC_URL:${DM_JDBC_URL:jdbc:h2:file:${I3_SPEC_DATA_DIR:${I3_DATA_DIR:./data}}/h2/app;MODE=%s;DATABASE_TO_LOWER=TRUE;AUTO_SERVER=FALSE}}
    driver-class-name: ${DM_DRIVER_CLASS_NAME:}
    username: ${DM_USERNAME:pbc}
    password: ${DM_PASSWORD:}
  flyway:
    enabled: true
    locations: classpath:db/migration/common,classpath:db/migration/%s
  sql:
    init:
      mode: never
  jackson:
    deserialization:
      fail-on-unknown-properties: true

mybatis-plus:
  mapper-locations: classpath*:/mapper/**/*.xml
  configuration:
    map-underscore-to-camel-case: true
  global-config:
    banner: false

server:
  shutdown: graceful
  address: 127.0.0.1
  servlet:
    session:
      timeout: 30m
      tracking-modes: cookie
      cookie:
        http-only: true
        same-site: strict

ginloop:
  security:
    trust-gateway-headers: ${GINLOOP_TRUST_GATEWAY_HEADERS:false}
    default-tenant-id: ${GINLOOP_DEFAULT_TENANT_ID:default}

dapr:
  endpoint: ${DAPR_HTTP_ENDPOINT:http://127.0.0.1:${DAPR_HTTP_PORT:3500}}
  store: ${DAPR_STATE_STORE:cache}
  pubsub: ${DAPR_PUBSUB_NAME:events}

management:
  endpoints:
    web:
      exposure:
        include: health,info
`, slug, h2Mode, dbVendor)
}

func renderV5InitialMigration(s Spec, dialect string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-- 企业标准 V5 初始迁移（目标方言：%s，兼容本地文件型 H2 MODE=%s）。\n", dialect, strings.ToUpper(dialect))
	b.WriteString(`CREATE TABLE pbc_principal (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  login_name VARCHAR(64) PRIMARY KEY,
  password_hash VARCHAR(160) NOT NULL,
  role_code VARCHAR(64) NOT NULL,
  scope_key VARCHAR(64) NOT NULL
);

CREATE TABLE biz_pbc_record (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  id VARCHAR(64) PRIMARY KEY,
  scope_key VARCHAR(64) NOT NULL DEFAULT 'default',
  title VARCHAR(255) NOT NULL,
  payload TEXT,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_biz_pbc_record_tenant_scope ON biz_pbc_record (tenant_id, scope_key);
`)
	if s.ADContract != nil {
		emitted := map[string]bool{"pbc_principal": true, "biz_pbc_record": true}
		var names []string
		for _, t := range s.ADContract.Tables {
			if tbl := sanitizeV5TableName(t.Name); tbl != "" && !emitted[tbl] {
				emitted[tbl] = true
				names = append(names, tbl)
			}
		}
		if len(names) == 0 {
			for _, ent := range ShapeOf(s).Entities {
				if tbl := sanitizeV5TableName(ent.Ident); tbl != "" && !emitted[tbl] {
					emitted[tbl] = true
					names = append(names, tbl)
				}
			}
		}
		slices.Sort(names)
		for _, tbl := range names {
			fmt.Fprintf(&b, `
CREATE TABLE %s (
  tenant_id VARCHAR(64) NOT NULL DEFAULT 'default',
  id VARCHAR(64) PRIMARY KEY,
  scope_key VARCHAR(64) NOT NULL DEFAULT 'default',
  payload TEXT,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_%s_tenant_scope ON %s (tenant_id, scope_key);
`, tbl, tbl, tbl)
		}
	}
	return b.String()
}

func renderV5MigrationsLock(v001SQL string) (string, error) {
	lock := map[string]string{
		"V001__init.sql": fmt.Sprintf("%x", sha256.Sum256([]byte(v001SQL))),
	}
	raw, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

func renderV5Readme(slug, unitName, root, dialect string) string {
	dbLabel := "PostgreSQL 16+"
	if dialect == domain.DBDialectMySQL {
		dbLabel = "MySQL 8"
	}
	return fmt.Sprintf(`# %s（%s）

本工程采用企业标准 Java V5 模板生成：

- **后端**：Java 21 + Spring Boot 3.3.5 + MyBatis-Plus 3.5.7 + Flyway 10.10 + ArchUnit 1.3.0
- **数据库方言**：%s（本地预览自动落盘至文件型 H2，生产/SIT 通过 `+"`PBC_JDBC_URL`"+` 切换真实库）
- **安全上下文**：`+"`SecurityContextHolder`"+`（支持网关透传与会话鉴权）+ 优雅停机（`+"`server.shutdown: graceful`"+`）
- **前端**：Vue 3.5 + Vite 6 + TypeScript 5.9
- **Java 根包**：`+"`%s`"+`

只做 DDD 基本分层，不做 Event Sourcing / CQRS。
`, unitName, slug, dbLabel, root)
}

func renderV5Application(root string) string {
	return fmt.Sprintf(`package %s;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.web.context.WebServerInitializedEvent;
import org.springframework.context.ApplicationListener;

@SpringBootApplication
public class Application {
  public static void main(String[] args) {
    SpringApplication app = new SpringApplication(Application.class);
    String addr = System.getenv("ADDR");
    if (addr != null && !addr.isBlank()) {
      int idx = addr.lastIndexOf(':');
      if (idx > 0) {
        System.setProperty("server.address", addr.substring(0, idx));
      }
      if (idx >= 0 && idx + 1 < addr.length()) {
        System.setProperty("server.port", addr.substring(idx + 1));
      }
    }
    app.addListeners((ApplicationListener<WebServerInitializedEvent>) event -> {
      String host = event.getApplicationContext().getEnvironment().getProperty("server.address", "127.0.0.1");
      System.err.println("listen=" + host + ":" + event.getWebServer().getPort());
    });
    app.run(args);
  }
}
`, root)
}

func renderV5MybatisPlusConfig(root string) string {
	return fmt.Sprintf(`package %s.common.config;

import com.baomidou.mybatisplus.core.incrementer.IdentifierGenerator;
import org.apache.ibatis.annotations.Mapper;
import org.mybatis.spring.annotation.MapperScan;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

@Configuration
@MapperScan(basePackages = "%s.modules", annotationClass = Mapper.class)
public class MybatisPlusConfig {
  // 默认雪花 ID 会在隔离容器启动时解析宿主名，企业 V5 工程由业务显式分配主键。
  @Bean
  public IdentifierGenerator explicitIds() {
    return entity -> {
      throw new IllegalStateException("业务主键必须显式分配");
    };
  }
}
`, root, root)
}

func renderV5SecurityContext(root string) string {
	return fmt.Sprintf(`package %s.common.security;

import java.util.List;

public record SecurityContext(
    String tenantId,
    String userId,
    List<String> roles,
    String orgScope,
    String projectId,
    String agentId,
    String traceId,
    String source) {
  public SecurityContext {
    roles = roles == null ? List.of() : List.copyOf(roles);
  }
}
`, root)
}

func renderV5SecurityContextHolder(root string) string {
	return fmt.Sprintf(`package %s.common.security;

public final class SecurityContextHolder {
  private static final ThreadLocal<SecurityContext> CURRENT = new ThreadLocal<>();

  private SecurityContextHolder() {}

  public static SecurityContext current() {
    return CURRENT.get();
  }

  public static void bind(SecurityContext context) {
    CURRENT.set(context);
  }

  public static void clear() {
    CURRENT.remove();
  }
}
`, root)
}

func renderV5SecurityContextInterceptor(root string) string {
	return fmt.Sprintf(`package %s.common.security;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.util.Arrays;
import java.util.List;
import java.util.UUID;
import java.util.function.Function;
import org.springframework.web.servlet.AsyncHandlerInterceptor;

public final class SecurityContextInterceptor implements AsyncHandlerInterceptor {
  private final Function<HttpServletRequest, SecurityContext> sessionResolver;
  private final boolean trustGatewayHeaders;
  private final String defaultTenantId;

  public SecurityContextInterceptor(
      Function<HttpServletRequest, SecurityContext> sessionResolver,
      boolean trustGatewayHeaders,
      String defaultTenantId) {
    this.sessionResolver = sessionResolver;
    this.trustGatewayHeaders = trustGatewayHeaders;
    this.defaultTenantId = defaultTenantId;
  }

  private static String header(HttpServletRequest request, String key, String fallback) {
    String value = request.getHeader(key);
    return value == null || value.isBlank() ? fallback : value.strip();
  }

  @Override
  public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) {
    SecurityContextHolder.clear();
    String trace = UUID.randomUUID().toString();
    SecurityContext context;
    if (trustGatewayHeaders) {
      trace = header(request, "X-Trace-Id", trace);
      List<String> roles = Arrays.stream(header(request, "X-User-Roles", "").split(","))
          .map(String::strip)
          .filter(s -> !s.isEmpty())
          .distinct()
          .toList();
      context = new SecurityContext(
          header(request, "X-Tenant-Id", defaultTenantId),
          header(request, "X-User-Id", ""),
          roles,
          header(request, "X-Org-Scope", ""),
          header(request, "X-Project-Id", ""),
          header(request, "X-Agent-Id", ""),
          trace,
          "gateway-header");
    } else if (sessionResolver != null) {
      SecurityContext resolved = sessionResolver.apply(request);
      if (resolved != null) {
        trace = resolved.traceId() == null || resolved.traceId().isBlank() ? trace : resolved.traceId();
        context = resolved;
      } else {
        context = new SecurityContext(defaultTenantId, "", List.of(), "", "", "", trace, "session");
      }
    } else {
      context = new SecurityContext(defaultTenantId, "", List.of(), "", "", "", trace, "session");
    }
    response.setHeader("X-Trace-Id", trace);
    SecurityContextHolder.bind(context);
    return true;
  }

  @Override
  public void afterCompletion(HttpServletRequest request, HttpServletResponse response, Object handler, Exception error) {
    SecurityContextHolder.clear();
  }

  @Override
  public void afterConcurrentHandlingStarted(HttpServletRequest request, HttpServletResponse response, Object handler) {
    SecurityContextHolder.clear();
  }
}
`, root)
}

func renderV5SecurityWebConfig(root string) string {
	return fmt.Sprintf(`package %s.common.security;

import %s.interfaces.SessionController;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.annotation.Configuration;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;

@Configuration(proxyBeanMethods = false)
public class SecurityWebConfig implements WebMvcConfigurer {
  private final SecurityContextInterceptor interceptor;

  public SecurityWebConfig(
      SessionController sessions,
      @Value("${ginloop.security.trust-gateway-headers:false}") boolean trust,
      @Value("${ginloop.security.default-tenant-id:default}") String tenant) {
    this.interceptor = new SecurityContextInterceptor(
        req -> sessions.resolveSessionContext(req, tenant), trust, tenant);
  }

  @Override
  public void addInterceptors(InterceptorRegistry registry) {
    registry.addInterceptor(interceptor).addPathPatterns("/api/**");
  }
}
`, root, root)
}

func renderV5HealthController(root, slug, unitName, dialect string) string {
	return fmt.Sprintf(`package %s.interfaces;

import java.util.LinkedHashMap;
import java.util.Map;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class HealthController {
  private final JdbcTemplate jdbc;

  public HealthController(JdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  @GetMapping("/healthz")
  public Map<String, Object> health() {
    jdbc.queryForObject("SELECT 1", Integer.class);
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("ok", true);
    res.put("status", "ok");
    res.put("db", "ok");
    res.put("unit", %s);
    res.put("stack", "Java 21 + Spring Boot 3.3.5 (V5) + Vue 3.5");
    res.put("dialect", %s);
    String commit = System.getenv("COMMIT");
    if (commit != null && !commit.isBlank()) {
      res.put("commit", commit);
    }
    return res;
  }

  @GetMapping("/api/v1/meta")
  public Map<String, Object> meta() {
    Map<String, Object> res = new LinkedHashMap<>();
    res.put("unit", %s);
    res.put("name", %s);
    res.put("stack", "Vue 3 + Java Spring Boot 3 (V5)");
    res.put("framework", "mybatis-plus");
    res.put("migration", "flyway");
    res.put("dialect", %s);
    return res;
  }
}
`, root, javaStr(slug), javaStr(dialect), javaStr(slug), javaStr(unitName), javaStr(dialect))
}

func renderV5SessionController(root string) string {
	return fmt.Sprintf(`package %s.interfaces;

import %s.common.security.SecurityContext;
import %s.common.security.SecurityContextHolder;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpSession;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.HexFormat;
import java.util.List;
import java.util.UUID;
import javax.crypto.SecretKeyFactory;
import javax.crypto.spec.PBEKeySpec;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.ResponseStatus;
import org.springframework.web.bind.annotation.RestController;
import org.springframework.web.server.ResponseStatusException;

@RestController
public class SessionController {
  private static final String SUBJECT = SessionController.class.getName();
  private final JdbcTemplate jdbc;

  public SessionController(JdbcTemplate jdbc) {
    this.jdbc = jdbc;
  }

  public record Login(String username, String password) {}

  public record Principal(String role, String scope) {}

  private record Account(String hash, Principal principal) {}

  @PostMapping(path = "/api/i3-session/login", consumes = MediaType.APPLICATION_JSON_VALUE)
  @ResponseStatus(HttpStatus.NO_CONTENT)
  public void login(@RequestBody Login login, HttpServletRequest request) {
    if (login.username() == null || login.username().isBlank() || login.username().length() > 64
        || login.password() == null || login.password().isEmpty() || login.password().length() > 512) {
      throw forbidden();
    }
    Account account = account(login.username());
    byte[] salt = new byte[16];
    byte[] expected = new byte[32];
    if (account != null) {
      String stored = account.hash();
      if (!stored.matches("[0-9a-f]{32}:[0-9a-f]{64}")) {
        throw forbidden();
      }
      salt = HexFormat.of().parseHex(stored.substring(0, 32));
      expected = HexFormat.of().parseHex(stored.substring(33));
    }
    if (!MessageDigest.isEqual(derive(login.password(), salt), expected) || account == null) {
      throw forbidden();
    }
    logout(request);
    request.getSession().setAttribute(SUBJECT, login.username());
  }

  @PostMapping("/api/i3-session/logout")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  public void logout(HttpServletRequest request) {
    HttpSession session = request.getSession(false);
    if (session != null) {
      session.invalidate();
    }
  }

  @GetMapping({"/api/security/context", "/api/session"})
  public SecurityContext context() {
    SecurityContext ctx = SecurityContextHolder.current();
    if (ctx == null || ctx.userId().isBlank()) {
      throw forbidden();
    }
    return ctx;
  }

  public SecurityContext resolveSessionContext(HttpServletRequest request, String tenant) {
    String trace = UUID.randomUUID().toString();
    HttpSession session = request.getSession(false);
    if (session != null && session.getAttribute(SUBJECT) instanceof String username) {
      Account account = account(username);
      if (account != null) {
        Principal user = account.principal();
        return new SecurityContext(tenant, username, List.of(user.role()), user.scope(), "", "", trace, "session");
      }
    }
    return new SecurityContext(tenant, "", List.of(), "", "", "", trace, "session");
  }

  private Account account(String username) {
    if (jdbc == null) {
      return null;
    }
    List<Account> matches = jdbc.query(
        "SELECT password_hash, role_code, scope_key FROM pbc_principal WHERE login_name = ?",
        (rs, row) -> new Account(rs.getString(1), new Principal(rs.getString(2), rs.getString(3))),
        username);
    return matches.isEmpty() ? null : matches.getFirst();
  }

  public static String passwordHash(String password) {
    byte[] salt = new byte[16];
    new SecureRandom().nextBytes(salt);
    return HexFormat.of().formatHex(salt) + ":" + HexFormat.of().formatHex(derive(password, salt));
  }

  private static byte[] derive(String password, byte[] salt) {
    PBEKeySpec key = new PBEKeySpec(password.toCharArray(), salt, 600_000, 256);
    try {
      return SecretKeyFactory.getInstance("PBKDF2WithHmacSHA256").generateSecret(key).getEncoded();
    } catch (GeneralSecurityException failure) {
      throw new IllegalStateException(failure);
    } finally {
      key.clearPassword();
    }
  }

  private static ResponseStatusException forbidden() {
    return new ResponseStatusException(HttpStatus.FORBIDDEN);
  }
}
`, root, root, root)
}

func renderV5ModuleDomain(modPkg string) string {
	return fmt.Sprintf(`package %s.domain;

public record PbcRecord(String tenantId, String id, String scopeKey, String title, String payload) {}
`, modPkg)
}

func renderV5ModuleDTO(modPkg string) string {
	return fmt.Sprintf(`package %s.dto;

public record PbcRecordView(String id, String scopeKey, String title, String payload) {}
`, modPkg)
}

func renderV5ModuleRepository(modPkg string) string {
	return fmt.Sprintf(`package %s.repository;

import %s.domain.PbcRecord;
import java.util.List;

public interface PbcRecordRepository {
  long countByTenant(String tenantId);

  List<PbcRecord> listByTenant(String tenantId);
}
`, modPkg, modPkg)
}

func renderV5ModulePo(modPkg string) string {
	return fmt.Sprintf(`package %s.repository.mybatis;

import com.baomidou.mybatisplus.annotation.IdType;
import com.baomidou.mybatisplus.annotation.TableField;
import com.baomidou.mybatisplus.annotation.TableId;
import com.baomidou.mybatisplus.annotation.TableName;
import %s.domain.PbcRecord;

@TableName("biz_pbc_record")
public class PbcRecordPo {
  @TableField("tenant_id")
  public String tenantId;

  @TableId(type = IdType.INPUT)
  public String id;

  @TableField("scope_key")
  public String scopeKey;

  @TableField("title")
  public String title;

  @TableField("payload")
  public String payload;

  public PbcRecord toDomain() {
    return new PbcRecord(tenantId, id, scopeKey, title, payload);
  }
}
`, modPkg, modPkg)
}

func renderV5ModuleMapper(modPkg string) string {
	return fmt.Sprintf(`package %s.repository.mybatis;

import com.baomidou.mybatisplus.core.mapper.BaseMapper;
import java.util.List;
import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;

@Mapper
public interface PbcRecordMapper extends BaseMapper<PbcRecordPo> {
  long countByTenant(@Param("tenantId") String tenantId);

  List<PbcRecordPo> listByTenant(@Param("tenantId") String tenantId);
}
`, modPkg)
}

func renderV5ModuleMapperXML(modPkg string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE mapper PUBLIC "-//mybatis.org//DTD Mapper 3.0//EN" "https://mybatis.org/dtd/mybatis-3-mapper.dtd">
<mapper namespace="%s.repository.mybatis.PbcRecordMapper">
  <select id="countByTenant" resultType="long">
    SELECT COUNT(*) FROM biz_pbc_record WHERE tenant_id = #{tenantId}
  </select>

  <select id="listByTenant" resultType="%s.repository.mybatis.PbcRecordPo">
    SELECT tenant_id, id, scope_key, title, payload
    FROM biz_pbc_record
    WHERE tenant_id = #{tenantId}
    ORDER BY id ASC
  </select>
</mapper>
`, modPkg, modPkg)
}

func renderV5ModuleMybatisRepo(modPkg string) string {
	return fmt.Sprintf(`package %s.repository.mybatis;

import %s.domain.PbcRecord;
import %s.repository.PbcRecordRepository;
import java.util.List;
import org.springframework.stereotype.Repository;

@Repository
public class MybatisPbcRecordRepository implements PbcRecordRepository {
  private final PbcRecordMapper mapper;

  public MybatisPbcRecordRepository(PbcRecordMapper mapper) {
    this.mapper = mapper;
  }

  @Override
  public long countByTenant(String tenantId) {
    return mapper.countByTenant(tenantId);
  }

  @Override
  public List<PbcRecord> listByTenant(String tenantId) {
    return mapper.listByTenant(tenantId).stream().map(PbcRecordPo::toDomain).toList();
  }
}
`, modPkg, modPkg, modPkg)
}

func renderV5ModuleService(root, modPkg string) string {
	return fmt.Sprintf(`package %s.service;

import %s.common.security.SecurityContext;
import %s.common.security.SecurityContextHolder;
import %s.dto.PbcRecordView;
import %s.repository.PbcRecordRepository;
import java.util.List;
import org.springframework.stereotype.Service;

@Service
public class PbcRecordService {
  private final PbcRecordRepository repository;

  public PbcRecordService(PbcRecordRepository repository) {
    this.repository = repository;
  }

  private String currentTenant() {
    SecurityContext ctx = SecurityContextHolder.current();
    if (ctx != null && ctx.tenantId() != null && !ctx.tenantId().isBlank()) {
      return ctx.tenantId();
    }
    return "default";
  }

  public long count() {
    return repository.countByTenant(currentTenant());
  }

  public List<PbcRecordView> list() {
    return repository.listByTenant(currentTenant()).stream()
        .map(r -> new PbcRecordView(r.id(), r.scopeKey(), r.title(), r.payload()))
        .toList();
  }
}
`, modPkg, root, root, modPkg, modPkg)
}

func renderV5ModuleController(modPkg string) string {
	return fmt.Sprintf(`package %s.controller;

import %s.dto.PbcRecordView;
import %s.service.PbcRecordService;
import java.util.List;
import java.util.Map;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/api/v1/pbc/records")
public class PbcRecordController {
  private final PbcRecordService service;

  public PbcRecordController(PbcRecordService service) {
    this.service = service;
  }

  @GetMapping
  public Map<String, Object> list() {
    List<PbcRecordView> items = service.list();
    return Map.of("total", service.count(), "items", items);
  }
}
`, modPkg, modPkg, modPkg)
}

func renderV5ScaffoldHealthTest(root, modPkg, dialect, h2Mode string) string {
	return fmt.Sprintf(`package %s;

import %s.repository.mybatis.PbcRecordMapper;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.test.web.servlet.MockMvc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

@SpringBootTest(properties = {
    "spring.datasource.url=jdbc:h2:mem:v5_scaffold;MODE=%s;DATABASE_TO_LOWER=TRUE;DB_CLOSE_DELAY=-1",
    "spring.datasource.driver-class-name=org.h2.Driver",
    "spring.flyway.locations=classpath:db/migration/common"
})
@AutoConfigureMockMvc
class ScaffoldHealthTest {
  @Autowired MockMvc http;
  @Autowired PbcRecordMapper recordMapper;

  @Test
  void scaffoldHealth() throws Exception {
    http.perform(get("/healthz"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.ok").value(true))
        .andExpect(jsonPath("$.db").value("ok"))
        .andExpect(jsonPath("$.dialect").value(%s));
  }

  @Test
  void mybatisPlusAndFlywayReady() {
    assertEquals(0L, recordMapper.countByTenant("default"));
  }
}
`, root, modPkg, h2Mode, javaStr(dialect))
}

func renderV5ModuleBoundaryTest(root string) string {
	prefix := root + ".modules."
	prefixLen := len(strings.Split(root, ".")) + 1
	return fmt.Sprintf(`package %s;

import com.tngtech.archunit.core.importer.ClassFileImporter;
import com.tngtech.archunit.core.importer.ImportOption;
import org.junit.jupiter.api.Test;

import static com.tngtech.archunit.lang.syntax.ArchRuleDefinition.noClasses;
import static com.tngtech.archunit.library.dependencies.SlicesRuleDefinition.slices;
import static org.junit.jupiter.api.Assertions.assertTrue;

class ModuleBoundaryTest {
  @Test
  void checksCompiledDependencies() {
    var classes = new ClassFileImporter()
        .withImportOption(new ImportOption.DoNotIncludeTests())
        .importPackages("%s.modules");
    noClasses().that().resideInAPackage("%s.modules..")
        .should().dependOnClassesThat().resideInAPackage("%s.integrations..")
        .allowEmptyShould(true).check(classes);
    slices().matching("%s.modules.(*)..").should().beFreeOfCycles().check(classes);
    noClasses().that().resideInAPackage("..controller..")
        .should().dependOnClassesThat()
        .resideInAnyPackage("..repository..", "..domain..", "org.springframework.jdbc..")
        .check(classes);
    noClasses().that().resideInAPackage("..domain..")
        .should().dependOnClassesThat()
        .resideInAnyPackage("..controller..", "..service..", "..dto..", "..repository..", "org.springframework..")
        .check(classes);
    for (var source : classes) {
      String[] parts = source.getPackageName().split("[.]");
      if (parts.length <= %d) {
        continue;
      }
      String module = parts[%d];
      for (var dependency : source.getDirectDependenciesFromSelf()) {
        String target = dependency.getTargetClass().getPackageName();
        if (target.startsWith("%s") && !target.startsWith("%s" + module + ".")) {
          assertTrue(target.matches(".*[.]modules[.][^.]+[.](api|dto|event)([.].*)?"),
              dependency.getDescription());
        }
      }
    }
  }
}
`, root, root, root, root, root, prefixLen, prefixLen, prefix, prefix)
}

func renderV5SecurityContextTest(root string) string {
	return fmt.Sprintf(`package %s;

import %s.common.security.SecurityContextHolder;
import %s.common.security.SecurityContextInterceptor;
import %s.interfaces.SessionController;
import org.junit.jupiter.api.Test;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

import static org.junit.jupiter.api.Assertions.assertNull;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

class SecurityContextTest {
  @Test
  void trustedGateway() throws Exception {
    var sessions = new SessionController(null);
    var http = MockMvcBuilders.standaloneSetup(sessions)
        .addInterceptors(new SecurityContextInterceptor(null, true, "default"))
        .build();
    http.perform(get("/api/security/context")
            .header("X-User-Id", "user1")
            .header("X-Tenant-Id", "north")
            .header("X-User-Roles", "buyer, director")
            .header("X-Org-Scope", "east")
            .header("X-Trace-Id", "trace-v5"))
        .andExpect(status().isOk())
        .andExpect(header().string("X-Trace-Id", "trace-v5"))
        .andExpect(jsonPath("$.tenantId").value("north"))
        .andExpect(jsonPath("$.userId").value("user1"))
        .andExpect(jsonPath("$.source").value("gateway-header"));
    assertNull(SecurityContextHolder.current());

    http.perform(get("/api/security/context").header("X-User-Id", "another"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.tenantId").value("default"));
    http.perform(get("/api/security/context")).andExpect(status().isForbidden());
    assertNull(SecurityContextHolder.current());
  }
}
`, root, root, root, root)
}

func renderV5DddContractTest(root, dialect, h2Mode string) string {
	return fmt.Sprintf(`package %s;

import %s.application.DddUseCases;
import %s.infrastructure.memory.InMemoryRecordStore;
import %s.interfaces.rest.DddContracts;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.autoconfigure.web.servlet.AutoConfigureMockMvc;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.test.web.servlet.MockMvc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

@SpringBootTest(properties = {
    "spring.datasource.url=jdbc:h2:mem:v5_contract;MODE=%s;DATABASE_TO_LOWER=TRUE;DB_CLOSE_DELAY=-1",
    "spring.datasource.driver-class-name=org.h2.Driver",
    "spring.flyway.locations=classpath:db/migration/common"
})
@AutoConfigureMockMvc
class DddContractTest {
  @Autowired MockMvc http;

  @Test
  void contractRoutesAndUseCasesWork() throws Exception {
    assertNotNull(DddContracts.ROUTES);
    var useCases = new DddUseCases(new InMemoryRecordStore());
    useCases.execute("contract-check", Map.of("dialect", %s));
    assertEquals(1, useCases.query("contract-check").size());
    http.perform(get("/api/v1/meta"))
        .andExpect(status().isOk())
        .andExpect(jsonPath("$.framework").value("mybatis-plus"))
        .andExpect(jsonPath("$.dialect").value(%s));
  }
}
`, root, root, root, root, h2Mode, javaStr(dialect), javaStr(dialect))
}

func renderV5FrontendPackageJSON(slug string) string {
	return fmt.Sprintf(`{
  "name": "%s-ui",
  "private": true,
  "type": "module",
  "scripts": {
    "dev": "vite",
    "build": "vite build"
  },
  "dependencies": {
    "vue": "3.5.13"
  },
  "devDependencies": {
    "@vitejs/plugin-vue": "5.2.1",
    "vite": "6.0.7",
    "typescript": "5.9.3"
  }
}
`, slug)
}

func renderV5FrontendViteConfig() string {
	return `import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

export default defineConfig({
  plugins: [vue()],
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:8080',
      '/healthz': 'http://127.0.0.1:8080',
    },
  },
});
`
}

func renderV5FrontendIndexHTML(title string) string {
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <link rel="icon" href="data:," />
    <title>%s</title>
  </head>
  <body>
    <div id="app"></div>
    <script type="module" src="/src/main.ts"></script>
  </body>
</html>
`, htmlEscapeText(title))
}

func renderV5FrontendMainTS() string {
	return `import { createApp } from 'vue';
import App from './App.vue';

createApp(App).mount('#app');
`
}

func renderV5FrontendAppVue(slug, unitName, dialect string, contract *domain.ADContract) string {
	var apiLines strings.Builder
	if contract != nil {
		for _, api := range contract.APIs {
			fmt.Fprintf(&apiLines, "  { method: %s, path: %s },\n", javaStr(api.Method), javaStr(api.Path))
		}
	}
	return fmt.Sprintf(`<script setup lang="ts">
import { onMounted, ref } from 'vue';

type Meta = { unit: string; name: string; stack: string; framework: string; migration: string; dialect: string };
type Health = { ok: boolean; status: string; db: string; dialect: string };

const meta = ref<Meta | null>(null);
const health = ref<Health | null>(null);
const error = ref('');
const contractApis = [
%s];

async function refresh() {
  error.value = '';
  try {
    const [hRes, mRes] = await Promise.all([
      fetch('/healthz', { cache: 'no-store' }),
      fetch('/api/v1/meta', { cache: 'no-store' }),
    ]);
    if (!hRes.ok || !mRes.ok) throw new Error('服务状态读取失败');
    health.value = await hRes.json();
    meta.value = await mRes.json();
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载失败';
  }
}

onMounted(refresh);
</script>

<template>
  <main class="shell">
    <header class="head">
      <div>
        <p class="eyebrow">i3 PBC · 企业标准 Java V5</p>
        <h1>{{ meta?.name || %s }}</h1>
      </div>
      <span class="pill" :class="health?.ok ? 'ok' : 'warn'">
        {{ health?.ok ? '运行正常 · DB OK' : '检查中' }}
      </span>
    </header>
    <p v-if="error" class="err" role="alert">{{ error }}</p>
    <section class="grid">
      <div class="card">
        <h2>运行时基线</h2>
        <dl>
          <dt>单元标识</dt><dd>{{ meta?.unit || %s }}</dd>
          <dt>后端架构</dt><dd>{{ meta?.stack || 'Vue 3 + Java Spring Boot 3 (V5)' }}</dd>
          <dt>持久层</dt><dd>MyBatis-Plus 3.5.7 · Flyway 10.10</dd>
          <dt>数据库方言</dt><dd>{{ meta?.dialect || %s }}</dd>
        </dl>
      </div>
      <div v-if="contractApis.length" class="card">
        <h2>已确认契约接口（{{ contractApis.length }}）</h2>
        <ul>
          <li v-for="api in contractApis" :key="api.method + api.path">
            <code>{{ api.method }}</code> <span>{{ api.path }}</span>
          </li>
        </ul>
      </div>
    </section>
  </main>
</template>

<style scoped>
.shell { max-width: 56rem; margin: 2.5rem auto; padding: 1.5rem; font-family: system-ui, sans-serif; color: #17243a; }
.head { display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid #d9e2ec; padding-bottom: 1rem; margin-bottom: 1.5rem; }
.eyebrow { margin: 0 0 .25rem; font-size: .8rem; color: #486581; text-transform: uppercase; letter-spacing: .04em; }
h1 { margin: 0; font-size: 1.5rem; }
.pill { padding: .35rem .75rem; border-radius: 999px; font-size: .85rem; font-weight: 600; }
.pill.ok { background: #e3f9e5; color: #1b6535; }
.pill.warn { background: #fff3c4; color: #8d2b0b; }
.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(18rem, 1fr)); gap: 1rem; }
.card { background: #f8fafc; border: 1px solid #d9e2ec; border-radius: .75rem; padding: 1rem 1.25rem; }
h2 { margin: 0 0 .75rem; font-size: 1rem; }
dl { display: grid; grid-template-columns: 6.5rem 1fr; gap: .4rem .75rem; margin: 0; font-size: .92rem; }
dt { color: #627d98; }
dd { margin: 0; font-weight: 500; }
ul { margin: 0; padding-left: 1.1rem; font-size: .9rem; line-height: 1.7; }
.err { color: #b91c1c; }
</style>
`, apiLines.String(), javaStr(unitName), javaStr(slug), javaStr(dialect))
}

func htmlEscapeText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}
