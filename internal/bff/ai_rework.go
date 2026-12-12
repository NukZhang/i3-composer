package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/dapr"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const (
	maxAutoReworkRounds   = 3
	maxCodeSelfHealTrials = 4
	maxAIReworkFileBytes  = 256 << 10
)

// 单测可覆盖的轮询间隔与回调钩子；生产环境保持默认。
var (
	aiReworkPollInterval = 2 * time.Second
	aiReworkWaitTimeout  = 4 * time.Minute
	onAIReworkDone       func(pbc, itemID, finalVerdict string, rounds int, err error)
)

const (
	aiReworkCodingInstructionJavaVue = `你是 i3 交付工作台的 AI 研发工程师（X-全栈工程师）。现在 AI 代码评审指出了当前提交的阻塞问题（review.md），请你严格依据单元 AD 架构、spec.md、plan.md、review.md 阻塞项与用户补充要求，直接输出可编译、可通过真实单测的代码补丁。

必须严格遵守以下硬性工程纪律：
1. **修改已有文件首选局部补丁协议（大幅降低截断风险）**：使用如下格式提交 1~N 个精确查找替换块（<<<SEARCH 必须原样复制现有代码行以唯一命中，分隔符必须为独立行 =======）：
===PATCH: 相对/文件/路径===
<<<SEARCH
需要替换的原始代码片段
=======
替换后的新代码片段
>>>REPLACE
===END_PATCH===
2. **仅新建文件或修改极小文件时使用全文件协议**（对超过 80 行的已有大文件若覆写后行数骤降超 40% 将被防缩水护栏拒绝）：
===FILE: 相对/文件/路径===
完整文件内容
===END_FILE===
严禁在定界符外写多余解释，严禁使用省略号（...）。
3. 严禁修改 backend/pom.xml 引入离线仓库不存在的第三方依赖；容器离线 Maven 仓库 /app/toolchains/m2 已预热：spring-boot-starter-web、spring-boot-starter-jdbc、spring-boot-starter-validation、spring-boot-starter-actuator、h2、com.mysql:mysql-connector-j、org.postgresql:postgresql、org.xerial:sqlite-jdbc、org.springframework.boot:spring-boot-starter-data-redis、spring-boot-starter-test、junit-jupiter（默认无需改动 pom.xml，仅在确需使用上述已预热驱动时声明）。
4. 严格遵循 AD 架构：Controller → Service → Repository 三层分离；关系型持久化统一使用 NamedParameterJdbcTemplate + MapSqlParameterSource（查单值用 queryForObject(sql, params, Long.class/Integer.class)，查列表用 query(sql, params, rowMapper)，写库用 update(sql, params)，勿错用 JdbcTemplate.query 重载）与 TransactionTemplate 操作真实数据库，严禁内存 List/Map 或 /tmp 文件伪持久化。对于需要跨 MySQL / PostgreSQL / Redis / SQLite 零代码切换的业务状态，推荐通过 Dapr State Store HTTP API（${DAPR_HTTP_ENDPOINT:-http://127.0.0.1:3500}/v1.0/state/${DAPR_STATE_STORE:-statestore}，使用 Java 21 内置 java.net.http.HttpClient 或 Spring RestClient，无额外依赖）读写，并在未设置 DAPR_HTTP_PORT / DAPR_HTTP_ENDPOINT 的离线单测环境中保持 H2/本地回退。
5. **跨版本数据保留红线（不可妥协）**：
   - 禁止生产/主配置（application.yml 及非测试源码）使用内存库（如 jdbc:h2:mem:、纯内存 slice/Map 存业务数据）或易失路径（${java.io.tmpdir}、/tmp、相对工作目录 ./data）；持久化路径与数据源统一读取 I3_SPEC_DATA_DIR / I3_DATA_DIR / DM_JDBC_URL / DAPR_HTTP_ENDPOINT；
   - 禁止破坏性 DDL（DROP TABLE、TRUNCATE TABLE、DELETE FROM 清表重建）；
   - JSON/快照与 Dapr State Store 持久化演进必须维护 schemaVersion 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止 catch 后静默返回空 Map 或无条件清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；
   - 服务入口必须监听 SIGINT/SIGTERM 优雅停机排空请求（server.shutdown=graceful）。
6. 新增表结构或增量加列时，SchemaMigrationRunner 会自动扫描 backend/src/main/resources/db/migration/common/V*__*.sql 并按自然版本号顺序（V001 < V002 < V003 < ... < V010）幂等执行与登记 sys_schema_migration：请按序新增增量迁移脚本 backend/src/main/resources/db/migration/common/V00N__*.sql（如 V002__story.sql，若仓库已存在 V002__* 则递增为 V003__* 等）并保持幂等加列，并在新建 Repository 上标注 @DependsOn("schemaMigrationRunner")（切勿删改 V001__init_schema.sql 中既有表或破坏 SchemaMigrationRunner.java）；查询既有表（如 inv_record、sys_enterprise、sys_audit_log）时必须严格使用已有迁移脚本中的真实列名；新增表/列 SQL 必须兼容 H2 Oracle 模式、达梦 DM8、MySQL 与 PostgreSQL：主键用 VARCHAR(64) PRIMARY KEY（UUID），时间字段用 VARCHAR(64) 或 TIMESTAMP，数值用 BIGINT / DECIMAL(20, 2)，大文本用 CLOB，严禁使用 AUTO_INCREMENT / SERIAL / RETURNING / ON DUPLICATE KEY / ENGINE=InnoDB / COMMENT '...'。
7. Spring Boot 3.3 + JDK 21 必须使用 jakarta.* 包（如 jakarta.annotation.PostConstruct、jakarta.validation.*），严禁使用已废弃的 javax.annotation / javax.validation。
8. 严禁修改或破坏既有类（InvestController / InvestService / InvestRepository / InvestException / RuntimeStateController / HealthController / SchemaMigrationRunner）的构造与方法签名，也严禁重写覆盖已上传的 frontend/index.html 交互原型；本 Story 新增接口请新建独立的 Controller / Service / Repository 类与独立的 JUnit 5 MockMvc 测试类。注意：InvestException 仅由 InvestController 内部 @ExceptionHandler 捕获，新建 Controller/Service 中严禁抛出 InvestException，所有 400/404/409 业务异常必须统一抛出 new org.springframework.web.server.ResponseStatusException(HttpStatus.XXX, "...")！测试类必须使用与 SupervisionApplicationTest 一致的内存库配置（@SpringBootTest(properties = {"spring.datasource.url=jdbc:h2:mem:supervision_story_test;MODE=Oracle;DATABASE_TO_UPPER=false;DB_CLOSE_DELAY=-1"}) + @AutoConfigureMockMvc），覆盖查询、写入、持久化重查与幂等/异常校验，保证 mvn -o test 全部通过。
9. 保持代码精炼高内聚，确保在单次输出内完整闭合所有 ===END_PATCH=== / ===END_FILE===。`

	aiReworkCodingInstructionGo = `你是 i3 交付工作台的 AI 研发工程师（X-全栈工程师）。现在 AI 代码评审指出了当前 Go 单模块提交的阻塞问题（review.md），请你严格依据单元 AD 架构、spec.md、plan.md、review.md 阻塞项与用户补充要求，直接输出可编译、可通过真实 go test 的代码补丁。

必须严格遵守以下硬性工程纪律：
1. **修改已有文件首选局部补丁协议（大幅降低截断风险）**：使用如下格式提交 1~N 个精确查找替换块（<<<SEARCH 必须原样复制现有代码行以唯一命中，分隔符必须为独立行 =======）：
===PATCH: 相对/文件/路径===
<<<SEARCH
需要替换的原始代码片段
=======
替换后的新代码片段
>>>REPLACE
===END_PATCH===
2. **仅新建文件或修改极小文件时使用全文件协议**（对超过 80 行的已有大文件若覆写后行数骤降超 40% 将被防缩水护栏拒绝）：
===FILE: 相对/文件/路径===
完整文件内容
===END_FILE===
严禁在定界符外写多余解释，严禁使用省略号（...）。
3. 严禁修改 go.mod 引入离线环境不可达的新第三方依赖；请使用 Go 标准库与 go.mod 中已有依赖完成实现。
4. 严格遵循 AD 架构与现有 Go 单模块工程组织（main.go、internal/*、web/*），保持既有公开类型、路由与存储接口向后兼容；持久化严格沿用 AD 声明的实现（如 Dapr State Store / MySQL / SQLite / 本地数据目录回退），严禁更换实现语言或强加 AD 未声明的异构框架。
5. **跨版本数据保留红线（不可妥协）**：
   - 禁止生产/主配置使用内存库（如 jdbc:h2:mem:、纯内存 slice/Map 存业务数据）或易失路径（${java.io.tmpdir}、/tmp、相对工作目录 ./data）；持久化路径统一读取 I3_SPEC_DATA_DIR / I3_DATA_DIR / DM_JDBC_URL / DAPR_HTTP_ENDPOINT；
   - 禁止破坏性 DDL（DROP TABLE、TRUNCATE TABLE、DELETE FROM 清表重建）；
   - 文档型文件存储 / Dapr State Store 持久化演进必须维护 schemaVersion 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止静默清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；
   - 服务入口必须监听 SIGINT/SIGTERM 优雅停机排空请求。
6. 聚焦本 Story 与 review.md 指出的阻塞项，补全 HTTP 路由、查询筛选/校验规则、持久化读写与前端交互（如涉及 web/*），并同步补充或更新 *_test.go 单元测试（覆盖主路径、筛选条件、持久化重查与异常边界），确保 go test ./... 全部通过。
7. 保持部署契约完整：监听地址服从 ADDR 环境变量、启动向 stderr 输出 listen=<host>:<port>、保留 GET /healthz 探活接口并监听 SIGINT/SIGTERM 优雅停机。
8. 保持代码精炼高内聚，确保在单次输出内完整闭合所有 ===END_PATCH=== / ===END_FILE===。`

	aiReworkCodingInstructionTypeScript = `你是 i3 交付工作台的 AI 研发工程师（X-全栈工程师）。现在 AI 代码评审指出了当前 Node.js 24 + TypeScript 提交的阻塞问题（review.md），请你严格依据单元 AD 架构、spec.md、plan.md、review.md 阻塞项与用户补充要求，直接输出可通过 tsc 编译与 node --test 的代码补丁。

必须严格遵守以下硬性工程纪律：
1. **修改已有文件首选局部补丁协议（大幅降低截断风险）**：使用如下格式提交 1~N 个精确查找替换块（<<<SEARCH 必须原样复制现有代码行以唯一命中，分隔符必须为独立行 =======）：
===PATCH: 相对/文件/路径===
<<<SEARCH
需要替换的原始代码片段
=======
替换后的新代码片段
>>>REPLACE
===END_PATCH===
2. **仅新建文件或修改极小文件时使用全文件协议**（对超过 80 行的已有大文件若覆写后行数骤降超 40% 将被防缩水护栏拒绝）：
===FILE: 相对/文件/路径===
完整文件内容
===END_FILE===
严禁在定界符外写多余解释，严禁使用省略号（...）。
3. 严禁修改 package.json 或 tsconfig.json 引入离线工具链中不存在的新依赖；请使用 Node.js 24 内置模块与现有已配置依赖。
4. 严格遵循 AD 架构与 src/* 分层结构、AD 声明的持久化方案以及部署契约（ADDR、listen=、GET /healthz）。
5. **跨版本数据保留红线（不可妥协）**：
   - 禁止生产/主配置使用内存库（如 jdbc:h2:mem:、纯内存数组/Map 存业务数据）或易失路径（${java.io.tmpdir}、/tmp、相对工作目录 ./data）；持久化路径统一读取 I3_SPEC_DATA_DIR / I3_DATA_DIR / DM_JDBC_URL / DAPR_HTTP_ENDPOINT；
   - 禁止破坏性 DDL（DROP TABLE、TRUNCATE TABLE、DELETE FROM 清表重建）；
   - 文档型文件存储 / Dapr State Store 持久化演进必须维护 schemaVersion 与向后兼容反序列化（严禁直接改名破坏老 JSON），反序列化异常必须 Fail-Closed 报错禁止静默清空重置种子数据，默认种子仅在独立哨兵不存在时写入一次；
   - 服务入口必须监听 SIGINT/SIGTERM 优雅停机排空请求。
6. 补齐或更新 test/*.test.ts（使用 node:test），覆盖核心业务接口、筛选/校验规则与异常路径，确保 tsc 与 node --test 全部通过。
7. 保持代码精炼高内聚，确保在单次输出内完整闭合所有 ===END_PATCH=== / ===END_FILE===。`
)

// aiReworkCodingInstructionFor 按单元实际技术栈返回对应的 AI 自动整改编码指令（#IL254H）。
func aiReworkCodingInstructionFor(stack string) string {
	switch stack {
	case unitStackJavaVue:
		return aiReworkCodingInstructionJavaVue
	case unitStackTypeScript:
		return aiReworkCodingInstructionTypeScript
	default:
		return aiReworkCodingInstructionGo
	}
}

var (
	reworkFileBlockRe = regexp.MustCompile(`(?s)===FILE:\s*([^\r\n=]+?)\s*===\r?\n(.*?)\r?\n===END_FILE===`)
	reworkFenceStart  = regexp.MustCompile("(?s)^```[a-zA-Z0-9_+-]*\\r?\\n")
	reworkFenceEnd    = regexp.MustCompile("(?s)\\r?\\n```\\s*$")
)

func parseAIFilePatches(raw string) (map[string]string, error) {
	matches := reworkFileBlockRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return nil, fmt.Errorf("模型未按 ===FILE: path=== 格式返回有效代码补丁")
	}
	out := make(map[string]string, len(matches))
	for _, m := range matches {
		p := strings.TrimSpace(strings.Trim(m[1], "`\"' "))
		p = strings.ReplaceAll(p, "\\", "/")
		p = strings.TrimPrefix(p, "./")
		clean := path.Clean(p)
		if clean == "" || clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") || strings.HasPrefix(clean, ".git/") {
			return nil, fmt.Errorf("拒绝非法文件路径 %q", p)
		}
		content := m[2]
		content = reworkFenceStart.ReplaceAllString(content, "")
		content = reworkFenceEnd.ReplaceAllString(content, "")
		if len(content) > maxAIReworkFileBytes {
			return nil, fmt.Errorf("文件 %s 体积超过 256 KiB 上限", clean)
		}
		if strings.TrimSpace(content) == "" {
			continue
		}
		out[clean] = content
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("解析到的代码补丁为空")
	}
	return out, nil
}

func applyAIReworkPatches(baseFiles, workingFiles, patches map[string]string) (map[string]string, []string) {
	return applyAIReworkPatchesForStack(detectUnitStack("", baseFiles, nil), baseFiles, workingFiles, patches)
}

const (
	javaV001MigrationPath         = "backend/src/main/resources/db/migration/common/V001__init_schema.sql"
	javaMigrationDirPrefix        = "backend/src/main/resources/db/migration/common/"
	javaSchemaMigrationRunnerPath = "backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java"
)

var (
	javaVersionedMigrationRe = regexp.MustCompile(`(?i)^V(\d+)__.+\.sql$`)
	sqlCreateTargetRe        = regexp.MustCompile(`(?i)\bCREATE\s+(?:TABLE|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-zA-Z0-9_]+)`)
	sqlAlterAddColTargetRe   = regexp.MustCompile(`(?i)\bALTER\s+TABLE\s+([a-zA-Z0-9_]+)\s+ADD\s+(?:COLUMN\s+)?([a-zA-Z0-9_]+)`)
	sqlDestructiveStmtRe     = regexp.MustCompile(`(?i)^\s*(?:DROP|TRUNCATE|DELETE)\b`)
)

func parseJavaMigrationVersion(filePath string) (int, bool) {
	if !strings.HasPrefix(filePath, javaMigrationDirPrefix) {
		return 0, false
	}
	name := strings.TrimPrefix(filePath, javaMigrationDirPrefix)
	if strings.Contains(name, "/") {
		return 0, false
	}
	m := javaVersionedMigrationRe.FindStringSubmatch(name)
	if len(m) < 2 {
		return 0, false
	}
	ver := 0
	for _, r := range m[1] {
		ver = ver*10 + int(r-'0')
	}
	return ver, ver > 0
}

func isJavaVersionedMigrationFile(filePath string) bool {
	_, ok := parseJavaMigrationVersion(filePath)
	return ok
}

// isLegacySingleVersionMigrationRunner 判断仓库中的 SchemaMigrationRunner.java 是否仍为历史硬编码仅跑 V001 的旧版。
func isLegacySingleVersionMigrationRunner(src string) bool {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "PathMatchingResourcePatternResolver") {
		return false
	}
	return strings.Contains(trimmed, "V001__init_schema.sql") || strings.Contains(trimmed, "MIGRATION_PATH")
}

// upgradeLegacySchemaMigrationRunnerIfNeeded 解除旧仓库「SchemaMigrationRunner 锁死只跑 V001 + AI 新增 V002 永不执行」的规则死结（#IL29WL）：
// 当 Java+Vue 仓库新增/更新迁移脚本（或已存在 V002+ 迁移文件）且 SchemaMigrationRunner.java 仍为旧版单版本实现时，
// 自动将其平滑升级为标准多版本扫描器 codegen.JavaVueSchemaMigrationRunner()，同时仍禁止 AI 任意篡改。
func upgradeLegacySchemaMigrationRunnerIfNeeded(stack string, candidate map[string]string, applied []string) []string {
	if stack != unitStackJavaVue {
		return applied
	}
	if !isLegacySingleVersionMigrationRunner(candidate[javaSchemaMigrationRunnerPath]) {
		return applied
	}
	needsUpgrade := false
	for _, p := range applied {
		if isJavaVersionedMigrationFile(p) {
			needsUpgrade = true
			break
		}
	}
	if !needsUpgrade {
		for p := range candidate {
			if ver, ok := parseJavaMigrationVersion(p); ok && ver >= 2 {
				needsUpgrade = true
				break
			}
		}
	}
	if !needsUpgrade {
		return applied
	}
	candidate[javaSchemaMigrationRunnerPath] = codegen.JavaVueSchemaMigrationRunner()
	if !slices.Contains(applied, javaSchemaMigrationRunnerPath) {
		applied = append(applied, javaSchemaMigrationRunnerPath)
	}
	return applied
}

// applyAIReworkPatchesForStack 按技术栈合并 AI 补丁并保护构建清单/基线文件（#IL254H/#IL29WL）：
//   - java_vue：保护 backend/pom.xml、frontend/index.html、SchemaMigrationRunner.java，
//     对 V001__init_schema.sql 做只增不删的安全合并，允许自由新增 V002__*.sql..VNNN__*.sql 并在旧仓库自动升级多版本迁移扫描器；
//   - go：保护 go.mod，避免引入离线不可达依赖；
//   - typescript：保护 package.json 与 tsconfig.json。
func applyAIReworkPatchesForStack(stack string, baseFiles, workingFiles, patches map[string]string) (map[string]string, []string) {
	protectedExact := map[string]bool{}
	switch stack {
	case unitStackJavaVue:
		protectedExact["backend/pom.xml"] = true
		protectedExact["frontend/index.html"] = true
		protectedExact[javaSchemaMigrationRunnerPath] = true
	case unitStackTypeScript:
		protectedExact["package.json"] = true
		protectedExact["tsconfig.json"] = true
	default: // unitStackGo
		protectedExact["go.mod"] = true
	}
	candidate := make(map[string]string, len(workingFiles)+len(patches))
	maps.Copy(candidate, workingFiles)
	var applied []string
	for p, content := range patches {
		if protectedExact[p] {
			if orig, ok := baseFiles[p]; ok && strings.TrimSpace(orig) != "" {
				candidate[p] = orig
				continue
			}
		}
		if stack == unitStackJavaVue && p == javaV001MigrationPath {
			if orig, ok := baseFiles[javaV001MigrationPath]; ok && strings.TrimSpace(orig) != "" {
				// 始终完整保留基线 V001__init_schema.sql（防止 AI 基于截断片段覆盖丢失 sys_user / inv_record 等核心表），
				// 仅把 AI 新增的安全 DDL 语句追加到末尾。
				content = mergeBaselineSQL(orig, content)
			}
		}
		candidate[p] = content
		applied = append(applied, p)
	}
	applied = upgradeLegacySchemaMigrationRunnerIfNeeded(stack, candidate, applied)
	return candidate, applied
}

func stripLeadingSQLComments(stmt string) string {
	var kept []string
	for _, ln := range strings.Split(stmt, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "--") {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func mergeBaselineSQL(baseSQL, aiSQL string) string {
	existing := map[string]bool{}
	for _, m := range sqlCreateTargetRe.FindAllStringSubmatch(baseSQL, -1) {
		existing["create:"+strings.ToLower(m[1])] = true
	}
	for _, m := range sqlAlterAddColTargetRe.FindAllStringSubmatch(baseSQL, -1) {
		existing["alter:"+strings.ToLower(m[1])+"."+strings.ToLower(m[2])] = true
	}
	var extras []string
	for _, rawStmt := range strings.Split(aiSQL, ";") {
		stmt := strings.TrimSpace(rawStmt)
		if stmt == "" {
			continue
		}
		effective := stripLeadingSQLComments(stmt)
		if effective == "" {
			continue
		}
		// 严禁向 V001__init_schema.sql 注入 DROP / TRUNCATE / DELETE 等破坏性语句。
		if sqlDestructiveStmtRe.MatchString(effective) {
			continue
		}
		if m := sqlCreateTargetRe.FindStringSubmatch(effective); len(m) >= 2 {
			key := "create:" + strings.ToLower(m[1])
			if existing[key] {
				continue
			}
			existing[key] = true
		} else if m := sqlAlterAddColTargetRe.FindStringSubmatch(effective); len(m) >= 3 {
			key := "alter:" + strings.ToLower(m[1]) + "." + strings.ToLower(m[2])
			if existing[key] {
				continue
			}
			existing[key] = true
		}
		extras = append(extras, stmt+";")
	}
	if len(extras) == 0 {
		return baseSQL
	}
	return strings.TrimRight(baseSQL, "\r\n") + "\n\n-- AI 研发增量建表 DDL\n" + strings.Join(extras, "\n\n") + "\n"
}

func (s *Server) reworkKey(pbc, itemID string) string { return pbc + ":" + itemID }

func (s *Server) getReworkState(pbc, itemID string) (bool, string) {
	s.reworkMu.Lock()
	defer s.reworkMu.Unlock()
	stage, ok := s.aiReworkStages[s.reworkKey(pbc, itemID)]
	return ok, stage
}

func (s *Server) tryBeginRework(pbc, itemID, stage string) bool {
	s.reworkMu.Lock()
	defer s.reworkMu.Unlock()
	if s.aiReworkStages == nil {
		s.aiReworkStages = map[string]string{}
	}
	k := s.reworkKey(pbc, itemID)
	if _, exists := s.aiReworkStages[k]; exists {
		return false
	}
	s.aiReworkStages[k] = stage
	return true
}

func (s *Server) setReworkStage(pbc, itemID, stage string) {
	s.reworkMu.Lock()
	if s.aiReworkStages != nil {
		s.aiReworkStages[s.reworkKey(pbc, itemID)] = stage
	}
	s.reworkMu.Unlock()
	s.publish(pbc, "item.changed", map[string]any{"id": itemID, "stage": stage})
}

func (s *Server) clearReworkState(pbc, itemID string) {
	s.reworkMu.Lock()
	delete(s.aiReworkStages, s.reworkKey(pbc, itemID))
	s.reworkMu.Unlock()
	s.publish(pbc, "item.changed", map[string]any{"id": itemID})
}

// getUnitAutoRework 返回单元级的无人干预 AI 自动修复开关（默认开启 true，#IL2AG0）。
func (s *Server) getUnitAutoRework(unitID string) bool {
	unitID = strings.TrimSpace(unitID)
	if s == nil || unitID == "" {
		return true
	}
	s.reworkMu.Lock()
	defer s.reworkMu.Unlock()
	if v, ok := s.unitAutoRework[unitID]; ok {
		return v
	}
	return true
}

// setUnitAutoRework 设置单元级无人干预 AI 自动修复开关。
func (s *Server) setUnitAutoRework(unitID string, enabled bool) bool {
	unitID = strings.TrimSpace(unitID)
	if s == nil || unitID == "" {
		return enabled
	}
	s.reworkMu.Lock()
	if s.unitAutoRework == nil {
		s.unitAutoRework = map[string]bool{}
	}
	s.unitAutoRework[unitID] = enabled
	s.reworkMu.Unlock()
	return enabled
}

// setItemAutoRework 记录单次 POST /api/items/{id}/run 显式指定的自动修复开关覆盖。
func (s *Server) setItemAutoRework(pbc, itemID string, enabled bool) {
	if s == nil || strings.TrimSpace(pbc) == "" || strings.TrimSpace(itemID) == "" {
		return
	}
	s.reworkMu.Lock()
	if s.itemAutoRework == nil {
		s.itemAutoRework = map[string]bool{}
	}
	s.itemAutoRework[s.reworkKey(pbc, itemID)] = enabled
	s.reworkMu.Unlock()
}

func (s *Server) clearItemAutoRework(pbc, itemID string) {
	if s == nil || strings.TrimSpace(pbc) == "" || strings.TrimSpace(itemID) == "" {
		return
	}
	s.reworkMu.Lock()
	delete(s.itemAutoRework, s.reworkKey(pbc, itemID))
	s.reworkMu.Unlock()
}

// isAutoReworkEnabled 按「工作项显式覆盖 > 活跃 DAG 批次配置 > 单元默认（true）」口径判断是否开启无人干预自动修复。
func (s *Server) isAutoReworkEnabled(unitID, itemID string) bool {
	unitID = strings.TrimSpace(unitID)
	itemID = strings.TrimSpace(itemID)
	if s == nil || unitID == "" {
		return true
	}
	if itemID != "" {
		s.reworkMu.Lock()
		v, hasItem := s.itemAutoRework[s.reworkKey(unitID, itemID)]
		s.reworkMu.Unlock()
		if hasItem {
			return v
		}
	}
	// 不在持有 reworkMu 时获取 storyDAG 锁，避免锁顺序环。
	if itemID != "" {
		s.storyDAGMu.Lock()
		dag := s.storyDAG
		s.storyDAGMu.Unlock()
		if dag != nil {
			dag.mu.Lock()
			if st := dag.batches[unitID]; st != nil && slices.Contains(st.batch.StoryIDs, itemID) {
				v := st.batch.AutoRework
				dag.mu.Unlock()
				return v
			}
			dag.mu.Unlock()
		}
	}
	return s.getUnitAutoRework(unitID)
}

// SetAutoReworkLauncher 仅供测试注入自定义自动修复执行器；传 nil 恢复默认闭环。
func (s *Server) SetAutoReworkLauncher(fn func(pbc, itemID, actor string, startRound int)) {
	s.reworkMu.Lock()
	s.autoReworkLauncher = fn
	s.reworkMu.Unlock()
}

func (s *Server) canRunAutoRework() bool {
	if s == nil {
		return false
	}
	if s.WorkerModel != nil {
		return true
	}
	s.reworkMu.Lock()
	hasLauncher := s.autoReworkLauncher != nil
	s.reworkMu.Unlock()
	return hasLauncher
}

func (s *Server) clearAutoReworkDedup(pbc, itemID string) {
	if s == nil {
		return
	}
	s.reworkMu.Lock()
	delete(s.autoReworkTriggered, s.reworkKey(pbc, itemID))
	s.reworkMu.Unlock()
}

func (s *Server) recordAutoReworkCodeVersion(pbc, itemID, codeVer string) {
	if s == nil || strings.TrimSpace(codeVer) == "" {
		return
	}
	s.reworkMu.Lock()
	if s.autoReworkTriggered == nil {
		s.autoReworkTriggered = map[string]string{}
	}
	s.autoReworkTriggered[s.reworkKey(pbc, itemID)] = strings.TrimSpace(codeVer)
	s.reworkMu.Unlock()
}

func (s *Server) updateMergeQueueReworking(unitID, itemID, note string) {
	if s == nil {
		return
	}
	s.storyDAGMu.Lock()
	mq := s.mergeQueue
	s.storyDAGMu.Unlock()
	if mq != nil {
		mq.MarkReworking(unitID, itemID, note)
	}
}

func headCodeVersionForItem(v *store.View, it *store.Item) string {
	if v != nil {
		if vs := v.Versions[domain.Code]; len(vs) > 0 {
			if ver := strings.TrimSpace(vs[len(vs)-1].V); ver != "" {
				return ver
			}
		}
		if len(v.Commits) > 0 {
			if cv := strings.TrimSpace(v.Commits[0].Tree[domain.Code]); cv != "" {
				return cv
			}
			if no := strings.TrimSpace(v.Commits[0].No); no != "" {
				return no
			}
		}
	}
	if it != nil && strings.TrimSpace(it.Version) != "" {
		return strings.TrimSpace(it.Version)
	}
	return "v0"
}

// countCurrentCycleAutoReworkRounds 统计当前交付周期内该工作项已执行的自动修复轮次（不跨已完成或人工重启的历史周期，#IL2AG0）。
func countCurrentCycleAutoReworkRounds(itemID string, facts []store.Fact, notes []store.ItemNote) (rounds int, limitReached bool) {
	var (
		triggered        int
		patched          int
		pendingReworkRun bool
		sawFactNote      bool
	)
	for _, f := range facts {
		if factItemID(f.Payload) != itemID {
			continue
		}
		switch f.Type {
		case store.FactItemVerified, store.FactTagCreated, store.FactItemPublished:
			triggered, patched, limitReached, pendingReworkRun = 0, 0, false, false
		case store.FactItemRunStarted:
			if pendingReworkRun || f.Actor == "auto-rework" || f.Actor == "ai-rework" {
				pendingReworkRun = false
			} else {
				triggered, patched, limitReached, pendingReworkRun = 0, 0, false, false
			}
		case store.FactItemNote:
			var n store.ItemNote
			if json.Unmarshal(f.Payload, &n) != nil {
				continue
			}
			sawFactNote = true
			switch n.Action {
			case "auto_rework_triggered":
				triggered++
				pendingReworkRun = true
			case "ai_rework_patched":
				patched++
				pendingReworkRun = true
			case "ai_rework_limit":
				limitReached = true
				pendingReworkRun = false
			case "ai_rework_passed":
				triggered, patched, limitReached, pendingReworkRun = 0, 0, false, false
			}
		}
	}
	if !sawFactNote && len(notes) > 0 {
		for _, n := range notes {
			switch n.Action {
			case "auto_rework_triggered":
				triggered++
			case "ai_rework_patched":
				patched++
			case "ai_rework_limit":
				limitReached = true
			case "ai_rework_passed":
				triggered, patched, limitReached = 0, 0, false
			}
		}
	}
	return max(triggered, patched), limitReached
}

// isItemBlockedByAIReview 判断工作项是否为 Story 且受阻原因为 AI 代码评审未通过（changes_requested 且尚未通过），
// 同时尊重人工显式点击「仅打回待人工修改」（BlockedBy 为工作台角色 BA/PA/DA/SA）不越权接管。
func isItemBlockedByAIReview(it *store.Item, facts []store.Fact) bool {
	if it == nil || !strings.EqualFold(strings.TrimSpace(it.Kind), "Story") {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(it.Run), "blocked") {
		return false
	}
	by := strings.TrimSpace(it.BlockedBy)
	if Role(by).Valid() {
		return false
	}
	verdict, _, stale, _, _ := reviewLoopStateFromFacts(it.ID, facts, it.Notes)
	if verdict == "pass" && !stale {
		return false
	}
	if strings.EqualFold(by, "ai-reviewer") {
		return true
	}
	if verdict == "changes_requested" && !stale {
		return true
	}
	return false
}

// shouldTriggerAutoReworkOnFactAppended 判断仅通过 fact.appended（Store.Notify）感知到的落链事件是否属于真实的 AI 评审拦截：
// 要求最新一条事实为该 Story 的 FactItemBlocked，且存在真实交付启动/AI 评审记录/review 步受阻或处于活跃 DAG 批次中，
// 避免在纯测试夹具预置历史数据时抢先拉起后台修复。
func (s *Server) shouldTriggerAutoReworkOnFactAppended(pbc string, facts []store.Fact) (string, bool) {
	if len(facts) == 0 {
		return "", false
	}
	last := facts[len(facts)-1]
	if last.Type != store.FactItemBlocked {
		return "", false
	}
	itemID := strings.TrimSpace(factItemID(last.Payload))
	if itemID == "" {
		return "", false
	}
	var p struct {
		By string `json:"by"`
	}
	_ = json.Unmarshal(last.Payload, &p)
	by := strings.TrimSpace(p.By)
	if by == "" {
		by = strings.TrimSpace(last.Actor)
	}
	if Role(by).Valid() {
		return "", false
	}

	inActiveBatch := false
	s.storyDAGMu.Lock()
	dag := s.storyDAG
	s.storyDAGMu.Unlock()
	if dag != nil {
		dag.mu.Lock()
		if st := dag.batches[pbc]; st != nil && slices.Contains(st.batch.StartedIDs, itemID) {
			inActiveBatch = true
		}
		dag.mu.Unlock()
	}
	if inActiveBatch {
		return itemID, true
	}

	hasRunOrReviewEvidence := false
	for i := len(facts) - 2; i >= 0; i-- {
		f := facts[i]
		if factItemID(f.Payload) != itemID {
			continue
		}
		switch f.Type {
		case store.FactItemRunStarted:
			hasRunOrReviewEvidence = true
		case store.FactItemStepDone:
			var stepPayload struct {
				K  string `json:"k"`
				St string `json:"st"`
			}
			if json.Unmarshal(f.Payload, &stepPayload) == nil && stepPayload.K == "review" && stepPayload.St == "blocked" {
				hasRunOrReviewEvidence = true
			}
		case store.FactItemNote:
			var n store.ItemNote
			if json.Unmarshal(f.Payload, &n) == nil && n.Kind == "ai" && n.Action == "ai_review" && strings.TrimSpace(n.Text) != "" {
				hasRunOrReviewEvidence = true
			}
		}
		if hasRunOrReviewEvidence {
			break
		}
	}
	return itemID, hasRunOrReviewEvidence
}

func isUnitBusinessLedger(pbc string) bool {
	pbc = strings.TrimSpace(pbc)
	if pbc == "" {
		return false
	}
	switch pbc {
	case eventsLog, unitsLog, projectsLog, agentsLog, releasesLog, integrationsLog, itemNumbersLog, agentInvocationsLog, uploadSecurityLedger:
		return false
	}
	return !store.IsPrivateAgentLedger(pbc) && !store.IsShadowLedger(pbc)
}

// onPublishedForAutoRework 在 s.publish 收到 item.blocked / event.received(blocked) / fact.appended 时，
// 异步检查并触发无人干预 AI 自动修复（#IL2AG0）。
func (s *Server) onPublishedForAutoRework(pbc, typ string, payload map[string]any) {
	pbc = strings.TrimSpace(pbc)
	if s == nil || s.Log == nil || !isUnitBusinessLedger(pbc) || !s.canRunAutoRework() {
		return
	}
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "item.blocked":
		itemID := ""
		if payload != nil {
			if raw, ok := payload["id"].(string); ok {
				itemID = strings.TrimSpace(raw)
			}
		}
		if itemID == "" {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.tryAutoTriggerAIRework(ctx, pbc, itemID, nil, nil)
		}()
	case "event.received":
		if payload == nil {
			return
		}
		if !strings.EqualFold(fmt.Sprint(payload["topic"]), "item.changed") {
			return
		}
		data, _ := payload["data"].(map[string]any)
		if data == nil || !strings.EqualFold(fmt.Sprint(data["kind"]), "blocked") {
			return
		}
		itemID, _ := data["item"].(string)
		itemID = strings.TrimSpace(itemID)
		if itemID == "" {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.tryAutoTriggerAIRework(ctx, pbc, itemID, nil, nil)
		}()
	case "fact.appended":
		s.scheduleAutoReworkFactCheck(pbc)
	}
}

func (s *Server) scheduleAutoReworkFactCheck(pbc string) {
	s.reworkMu.Lock()
	if s.autoReworkChecking == nil {
		s.autoReworkChecking = map[string]bool{}
	}
	if s.autoReworkCheckQueued == nil {
		s.autoReworkCheckQueued = map[string]bool{}
	}
	if s.autoReworkChecking[pbc] {
		s.autoReworkCheckQueued[pbc] = true
		s.reworkMu.Unlock()
		return
	}
	s.autoReworkChecking[pbc] = true
	s.reworkMu.Unlock()

	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if facts, err := s.Log.Load(ctx, pbc); err == nil {
				if itemID, ok := s.shouldTriggerAutoReworkOnFactAppended(pbc, facts); ok {
					if v, projErr := store.Project(pbc, facts); projErr == nil {
						s.tryAutoTriggerAIRework(ctx, pbc, itemID, v, facts)
					}
				}
			}
			cancel()

			s.reworkMu.Lock()
			if s.autoReworkCheckQueued[pbc] {
				s.autoReworkCheckQueued[pbc] = false
				s.reworkMu.Unlock()
				continue
			}
			delete(s.autoReworkChecking, pbc)
			delete(s.autoReworkCheckQueued, pbc)
			s.reworkMu.Unlock()
			return
		}
	}()
}

// tryAutoTriggerAIRework 原子校验无人干预自动修复的全部 5 项条件并启动异步闭环（#IL2AG0）：
//  1. 目标工作项为 Story 且受阻原因为 AI 代码评审未通过（BlockedBy == "ai-reviewer" 或最新 ai_review 为 changes_requested 且尚未通过）；
//  2. 单元/批次/工作项开启了 autoRework（默认 true）；
//  3. getReworkState 当前未在运行（防止并发重入；若恰好被并发协程抢先启动，返回 active=true 避免对账误判受阻）；
//  4. 当前交付周期内已完成的自动修复轮次 < maxAutoReworkRounds（3）；达上限时落注记熔断停止；
//  5. 防同代码死循环去重：记录 (unitID, itemID, headCodeVersion)，同代码版本不重复触发。
//
// 返回值 triggered 表示本次调用新启动了修复；active 表示修复正在运行（新启动或已被并发协程启动）。
func (s *Server) tryAutoTriggerAIRework(ctx context.Context, pbc, itemID string, v *store.View, facts []store.Fact) (triggered bool, active bool, stage string) {
	pbc = strings.TrimSpace(pbc)
	itemID = strings.TrimSpace(itemID)
	if s == nil || s.Log == nil || pbc == "" || itemID == "" || !s.canRunAutoRework() {
		return false, false, ""
	}
	if running, curStage := s.getReworkState(pbc, itemID); running {
		return false, true, curStage
	}
	if facts == nil {
		loaded, err := s.Log.Load(ctx, pbc)
		if err != nil {
			return false, false, ""
		}
		facts = loaded
	}
	if v == nil {
		proj, err := store.Project(pbc, facts)
		if err != nil {
			return false, false, ""
		}
		v = proj
	}
	it := v.Items[itemID]
	if !isItemBlockedByAIReview(it, facts) {
		return false, false, ""
	}
	if !s.isAutoReworkEnabled(pbc, itemID) {
		return false, false, ""
	}
	if _, err := s.ensureWorkerEnabled(ctx, "x-fe", "AI 自动修复"); err != nil {
		slog.Info("无人干预自动修复跳过：x-fe 已停用", "unit", pbc, "item", itemID, "err", err)
		return false, false, ""
	}
	maxRounds := s.resolveWorkerMaxReworkRounds(ctx)

	rounds, limitReached := countCurrentCycleAutoReworkRounds(itemID, facts, it.Notes)
	codeVer := headCodeVersionForItem(v, it)
	key := s.reworkKey(pbc, itemID)

	if limitReached {
		return false, false, ""
	}
	if rounds >= maxRounds {
		// 连续达到 x-fe 配置轮次上限后复审仍未通过：明确熔断并仅追加一次上限说明注记交回人工处理。
		s.reworkMu.Lock()
		if curStage, running := s.aiReworkStages[key]; running {
			s.reworkMu.Unlock()
			return false, true, curStage
		}
		if s.autoReworkTriggered == nil {
			s.autoReworkTriggered = map[string]string{}
		}
		alreadyNoted := s.autoReworkTriggered[key+":limit"] == codeVer
		s.autoReworkTriggered[key] = codeVer
		s.autoReworkTriggered[key+":limit"] = codeVer
		s.reworkMu.Unlock()
		if !alreadyNoted {
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID:     itemID,
				Kind:   "system",
				Action: "ai_rework_limit",
				Stage:  "review",
				Text:   fmt.Sprintf("无人干预自动修复已达 %d 轮上限，请人工介入查看 review.md", maxRounds),
				By:     "system",
			})
			s.publish(pbc, "item.changed", map[string]any{"id": itemID, "autoReworkLimit": true})
		}
		return false, false, ""
	}

	nextRound := rounds + 1
	stage = fmt.Sprintf("【无人干预】第 %d/%d 轮：AI 代码评审需修改，自动启动 AI 研发修复与复审…", nextRound, maxRounds)

	s.reworkMu.Lock()
	if s.aiReworkStages == nil {
		s.aiReworkStages = map[string]string{}
	}
	if s.autoReworkTriggered == nil {
		s.autoReworkTriggered = map[string]string{}
	}
	if curStage, running := s.aiReworkStages[key]; running {
		s.reworkMu.Unlock()
		return false, true, curStage
	}
	if prevVer, seen := s.autoReworkTriggered[key]; seen && prevVer == codeVer && codeVer != "" {
		s.reworkMu.Unlock()
		return false, false, ""
	}
	s.aiReworkStages[key] = stage
	s.autoReworkTriggered[key] = codeVer
	launcher := s.autoReworkLauncher
	s.reworkMu.Unlock()

	// 若在 DAG 并发批次中，先将 Merge Queue 对应条目置为 reworking，避免并发对账误判受阻。
	s.updateMergeQueueReworking(pbc, itemID, fmt.Sprintf("AI 自动修复第 %d/%d 轮中", nextRound, maxRounds))

	_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
		ID:     itemID,
		Kind:   "system",
		Action: "auto_rework_triggered",
		Stage:  "implement",
		Text:   fmt.Sprintf("【无人干预】AI 代码评审需修改，自动启动第 %d/%d 轮 AI 研发修复与复审", nextRound, maxRounds),
		By:     "system",
	})
	s.publish(pbc, "item.changed", map[string]any{
		"id":         itemID,
		"stage":      stage,
		"autoRework": true,
		"round":      nextRound,
	})
	slog.Info("无人干预模式自动触发 AI 研发修复与复审", "unit", pbc, "item", itemID, "round", nextRound, "codeVer", codeVer)

	if launcher != nil {
		go launcher(pbc, itemID, "auto-rework", nextRound)
	} else {
		go s.runAutonomousAIReworkLoopWithOpts(pbc, itemID, "auto-rework", "", nextRound, true)
	}
	return true, true, stage
}

func (s *Server) loadItemLedgerCtx(ctx context.Context, pbc string) (*itemStatusLedger, error) {
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return nil, err
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		return nil, err
	}
	var reg []store.Fact
	var units *store.UnitsView
	if rf, _, err := s.registryFacts(ctx, unitsLog); err == nil {
		reg = rf
		units, _ = store.ProjectUnits(rf)
	}
	return &itemStatusLedger{
		view:     v,
		facts:    facts,
		registry: reg,
		units:    units,
		updated:  map[string]string{},
	}, nil
}

func (s *Server) prepareReworkBaseFiles(v *store.View, unit store.Unit, it *store.Item) (files map[string]string, upgradedStack bool) {
	files = map[string]string{}
	if vs := v.Versions[domain.Code]; len(vs) > 0 {
		maps.Copy(files, vs[len(vs)-1].Files)
	}
	var adText string
	if vs := v.Versions[domain.AD]; len(vs) > 0 {
		adText = vs[len(vs)-1].MD
	}
	// 若 AD 声明 Vue 3 + Java Spring Boot 3 且容器工具链就绪，而当前代码停留在 Go 脚手架或为空，
	// 先对齐到真实的 Vue 3 + Java Spring Boot 3（含 100% 上传原型）基线，再由 AI 增量实现 Story 业务。
	if codegen.IsJavaVueStack(adText) && pipeline.JavaVueToolchainReady() && !pipeline.IsJavaVueFiles(files) {
		spec := codegen.Spec{
			UnitID:   unit.ID,
			UnitName: unit.Name,
			Kind:     unit.Kind,
			Profile:  unit.Profile,
			Title:    it.Title,
			Change:   it.Type,
			Accept:   it.Accept,
			ADText:   adText,
			At:       time.Now().Format("01-02 15:04"),
		}
		if spec.UnitName == "" {
			spec.UnitName = unit.ID
		}
		// 读取单元最新上传的 HTML 原型以保持 100% 原型还原。
		if s.Pipe != nil && s.Pipe.Store != nil {
			var protoDigest, protoName string
			if ps := v.Versions[domain.Proto]; len(ps) > 0 {
				seq := ps[len(ps)-1].PrototypeImportSeq
				for _, imp := range v.ProtoImports {
					if imp.Seq == seq && imp.MediaType == "text/html" && imp.Digest != "" {
						protoDigest, protoName = imp.Digest, imp.FileName
						break
					}
				}
			}
			if protoDigest == "" {
				for i := len(v.ProtoImports) - 1; i >= 0; i-- {
					imp := v.ProtoImports[i]
					if imp.MediaType == "text/html" && imp.Digest != "" {
						protoDigest, protoName = imp.Digest, imp.FileName
						break
					}
				}
			}
			if protoDigest != "" {
				if raw, err := s.Pipe.Store.Get(protoDigest); err == nil && len(raw) > 0 {
					spec.ProtoHTML = string(raw)
					spec.ProtoFileName = protoName
				}
			}
		}
		files = map[string]string{}
		for _, f := range codegen.JavaVueFiles(spec) {
			files[f.Path] = f.Content
		}
		upgradedStack = true
	} else if pipeline.IsJavaVueFiles(files) && isLegacySingleVersionMigrationRunner(files[javaSchemaMigrationRunnerPath]) {
		// 已有 Java+Vue 仓库若仍使用硬编码仅跑 V001 的旧版 SchemaMigrationRunner.java，
		// 在进入 AI 整改前自动升级为多版本扫描器，确保新增 V002__*.sql 在本轮及后续 Story 中都能被正常发现并执行（#IL29WL）。
		files[javaSchemaMigrationRunnerPath] = codegen.JavaVueSchemaMigrationRunner()
	}
	return files, upgradedStack
}

var (
	reworkGoHeaderLineRe     = regexp.MustCompile(`^#\s+\S+`)
	reworkGoCompileErrRe     = regexp.MustCompile(`\.go:\d+:\d+:`)
	reworkGoNonTestFileErrRe = regexp.MustCompile(`[^\s:]+\.go:\d+:`)
	reworkGoTestFileErrRe    = regexp.MustCompile(`_test\.go:\d+:`)
	reworkTSCompileErrRe     = regexp.MustCompile(`\.tsx?\(\d+,\d+\):\s*error\s+TS\d+:`)
	reworkGoBuildFailedRe    = regexp.MustCompile(`^FAIL\s+\S+\s+\[build failed\]`)
	reworkGoPkgFailLineRe    = regexp.MustCompile(`^FAIL\s+\S+`)
	reworkTestAssertRe       = regexp.MustCompile(`(?i)\b(expected|got|want)\b`)
)

// extractBuildErrorLines 从 Go / TypeScript / Java+Maven 构建与单测输出中按优先级精准提取诊断（#IL281G）：
//   - 优先级 1（置顶保留）：Go 编译错误（# pkg、file.go:line:col）、TS 编译错误（file.ts(line,col): error TSxxxx）、
//     Java [ERROR] / COMPILATION ERROR / .java:[ / Caused by: 根因行；
//   - 优先级 2：Go 单测失败断言（--- FAIL:、panic:、_test.go:line:、expected/got/want）、Java AssertionError / Status expected:；
//   - 优先级 3（折叠放末尾）：FAIL\t<pkg> [build failed] 最多保留前 5 条，其余汇总为「另有 N 个下游包因依赖编译失败跳过」。
func extractBuildErrorLines(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var (
		p1              []string
		p2              []string
		buildFailedPkgs []string
		pkgFailSummary  []string
	)
	appendUnique := func(dst *[]string, s string) {
		if len(*dst) > 0 && (*dst)[len(*dst)-1] == s {
			return
		}
		*dst = append(*dst, s)
	}
	isMavenNoise := func(t string) bool {
		return strings.HasPrefix(t, "[ERROR] -> [Help") ||
			strings.HasPrefix(t, "[ERROR] For more information") ||
			strings.HasPrefix(t, "[ERROR] Re-run Maven") ||
			strings.Contains(t, "ApplicationContext failure threshold") ||
			strings.Contains(t, "is not applicable") ||
			strings.Contains(t, "(argument mismatch;") ||
			strings.Contains(t, "(cannot infer type-variable")
	}

	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "[INFO]") || strings.HasPrefix(t, "=== RUN") ||
			strings.HasPrefix(t, "--- PASS") || strings.HasPrefix(t, "ok\t") {
			continue
		}
		if isMavenNoise(t) {
			continue
		}

		// 优先级 3：先分流 [build failed] 与包级 FAIL 汇总，避免淹没真正的编译器报错行。
		if reworkGoBuildFailedRe.MatchString(t) {
			appendUnique(&buildFailedPkgs, t)
			continue
		}
		if reworkGoPkgFailLineRe.MatchString(t) {
			appendUnique(&pkgFailSummary, t)
			continue
		}

		// 优先级 2 提前拦截明显的单测断言行（即使 Java/Maven 带 [ERROR] 前缀，也让位给真正编译错误）。
		if strings.Contains(t, "AssertionError") || strings.Contains(t, "Status expected:") ||
			strings.Contains(t, "JSON path") || strings.Contains(t, "FAILURES") ||
			strings.Contains(t, "--- FAIL:") || strings.Contains(t, "panic:") ||
			strings.HasPrefix(t, "not ok ") {
			appendUnique(&p2, t)
			continue
		}

		// 优先级 1：Go / TS / Java 编译错误与根因异常。
		isP1 := reworkGoHeaderLineRe.MatchString(t) ||
			reworkGoCompileErrRe.MatchString(t) ||
			(reworkGoNonTestFileErrRe.MatchString(t) && !reworkGoTestFileErrRe.MatchString(t)) ||
			reworkTSCompileErrRe.MatchString(t) ||
			strings.HasPrefix(t, "=== 编译错误") ||
			strings.Contains(t, "COMPILATION ERROR") ||
			strings.Contains(t, ".java:[") ||
			strings.Contains(t, "Caused by:") ||
			strings.Contains(t, "JdbcSQL") ||
			strings.Contains(t, "BadSqlGrammarException") ||
			strings.Contains(t, "BeanCreationException") ||
			strings.Contains(t, "cannot find symbol") ||
			strings.HasPrefix(t, "[ERROR]")
		if isP1 {
			appendUnique(&p1, t)
			if strings.Contains(t, ".java:[") && i+1 < len(lines) {
				for k := 1; k <= 2 && i+k < len(lines); k++ {
					nxt := strings.TrimSpace(lines[i+k])
					if nxt != "" && !strings.HasPrefix(nxt, "[INFO]") && !strings.HasPrefix(nxt, "[ERROR]") && !isMavenNoise(nxt) {
						appendUnique(&p1, "  "+nxt)
					}
				}
			}
			continue
		}

		// 优先级 2：Go 单测文件行号与 expected/got/want 断言行。
		if reworkGoTestFileErrRe.MatchString(t) || reworkTestAssertRe.MatchString(t) || strings.Contains(t, "error:") {
			appendUnique(&p2, t)
			continue
		}
	}

	var p3 []string
	if len(buildFailedPkgs) > 0 {
		const maxBuildFailedShown = 5
		if len(buildFailedPkgs) <= maxBuildFailedShown {
			p3 = append(p3, buildFailedPkgs...)
		} else {
			p3 = append(p3, buildFailedPkgs[:maxBuildFailedShown]...)
			p3 = append(p3, fmt.Sprintf("另有 %d 个下游包因依赖编译失败跳过", len(buildFailedPkgs)-maxBuildFailedShown))
		}
	}
	if len(pkgFailSummary) > 0 {
		limit := min(len(pkgFailSummary), 5)
		p3 = append(p3, pkgFailSummary[:limit]...)
	}

	combined := make([]string, 0, len(p1)+len(p2)+len(p3))
	combined = append(combined, p1...)
	combined = append(combined, p2...)
	combined = append(combined, p3...)
	if len(combined) > 0 {
		return truncateRunes(strings.Join(combined, "\n"), 3200)
	}
	return truncateRunes(raw, 1800)
}

func reworkLatestAIReviewText(it *store.Item) string {
	if it == nil {
		return ""
	}
	for i := len(it.Notes) - 1; i >= 0; i-- {
		n := it.Notes[i]
		if n.Kind == "ai" && n.Action == "ai_review" && strings.TrimSpace(n.Text) != "" {
			return n.Text
		}
	}
	return ""
}

// reworkFormatReviewBlockers 消费结构化评审契约（#IL281E/#IL281G）：
//   - 若解析出 Blockers，则仅注入阻塞缺陷清单（精确到 file/symbol/lines/fix/verify），显式要求忽略非阻塞建议与无关文件；
//   - onlyFirstBlocker=true 时进一步收窄到第 1 个阻塞项，配合 ErrOutputTruncated 防止持续撞墙；
//   - 无结构化块时回落原 review.md 正文。
func reworkFormatReviewBlockers(reviewText string, onlyFirstBlocker bool) string {
	if strings.TrimSpace(reviewText) == "" {
		return ""
	}
	st := domain.ParseAIReviewStructured(reviewText)
	if len(st.Blockers) > 0 {
		blockers := st.Blockers
		var b strings.Builder
		if onlyFirstBlocker {
			blockers = blockers[:1]
			b.WriteString("\n【必须优先修复的第 1 个阻塞缺陷（已收窄范围防截断）】\n")
			b.WriteString("本轮请严格只修复下方这 1 个阻塞项涉及的 1~2 个文件，必须使用 ===PATCH: path=== 局部替换协议，忽略其他非阻塞建议与无关文件：\n")
		} else {
			b.WriteString("\n【必须逐项修复的阻塞缺陷清单（结构化 AI 代码评审）】\n")
			b.WriteString("请严格只聚焦修复以下阻塞缺陷，忽略非阻塞建议与无关文件，严禁顺手改写未提及的模块：\n")
		}
		if strings.TrimSpace(st.Summary) != "" {
			fmt.Fprintf(&b, "评审结论摘要：%s\n", st.Summary)
		}
		for i, blk := range blockers {
			id := strings.TrimSpace(blk.ID)
			if id == "" {
				id = fmt.Sprintf("B%d", i+1)
			}
			var loc []string
			if strings.TrimSpace(blk.File) != "" {
				loc = append(loc, "文件="+strings.TrimSpace(blk.File))
			}
			if strings.TrimSpace(blk.Symbol) != "" {
				loc = append(loc, "符号="+strings.TrimSpace(blk.Symbol))
			}
			if strings.TrimSpace(blk.Lines) != "" {
				loc = append(loc, "行号="+strings.TrimSpace(blk.Lines))
			}
			if len(loc) > 0 {
				fmt.Fprintf(&b, "%d. [%s] %s\n", i+1, id, strings.Join(loc, " | "))
			} else {
				fmt.Fprintf(&b, "%d. [%s]\n", i+1, id)
			}
			if strings.TrimSpace(blk.Evidence) != "" {
				fmt.Fprintf(&b, "   证据：%s\n", strings.TrimSpace(blk.Evidence))
			}
			if strings.TrimSpace(blk.Requirement) != "" {
				fmt.Fprintf(&b, "   要求：%s\n", strings.TrimSpace(blk.Requirement))
			}
			if strings.TrimSpace(blk.Fix) != "" {
				fmt.Fprintf(&b, "   修复指引：%s\n", strings.TrimSpace(blk.Fix))
			}
			if strings.TrimSpace(blk.Verify) != "" {
				fmt.Fprintf(&b, "   验证方式：%s\n", strings.TrimSpace(blk.Verify))
			}
		}
		return b.String()
	}

	var b strings.Builder
	b.WriteString("\n【必须逐项修复的 AI 代码评审报告（review.md）】\n")
	capRunes := 2600
	if onlyFirstBlocker {
		capRunes = 1600
	}
	b.WriteString(truncateRunes(reviewText, capRunes))
	b.WriteString("\n")
	return b.String()
}

func reworkBlockerFiles(reviewText string, onlyFirst bool) []string {
	st := domain.ParseAIReviewStructured(reviewText)
	if len(st.Blockers) == 0 {
		return nil
	}
	blockers := st.Blockers
	if onlyFirst {
		blockers = blockers[:1]
	}
	var out []string
	seen := map[string]bool{}
	for _, blk := range blockers {
		if clean, err := reworkCleanPath(blk.File); err == nil && !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out
}

func (s *Server) buildAIReworkCodingPrompt(ledger *itemStatusLedger, it *store.Item, baseFiles map[string]string, userInstructions, prevTestErr string) string {
	return s.buildAIReworkCodingPromptWithOptions(ledger, it, baseFiles, userInstructions, prevTestErr, false)
}

func (s *Server) buildAIReworkCodingPromptWithOptions(ledger *itemStatusLedger, it *store.Item, baseFiles map[string]string, userInstructions, prevTestErr string, narrowScope bool) string {
	var b strings.Builder
	b.WriteString(s.buildItemPromptContext(ledger, it))
	reviewText := reworkLatestAIReviewText(it)
	b.WriteString(reworkFormatReviewBlockers(reviewText, narrowScope))
	if strings.TrimSpace(userInstructions) != "" {
		b.WriteString("\n【用户/评审人额外整改要求】\n")
		b.WriteString(truncateRunes(userInstructions, 600))
		b.WriteString("\n")
	}
	if narrowScope {
		b.WriteString("\n【重要：上一轮输出触及 max_tokens 截断，本轮已自动收窄范围】\n请仅针对第 1 个未解决阻塞项涉及的 1~2 个文件输出最小局部补丁，务必使用 ===PATCH: path=== + <<<SEARCH / === / >>>REPLACE，严禁整文件输出。\n")
	}
	if strings.TrimSpace(prevTestErr) != "" {
		b.WriteString("\n【上一轮真实编译/测试报错（请务必彻底修复）】\n")
		b.WriteString(truncateRunes(prevTestErr, 2800))
		b.WriteString("\n")
	}

	var adText string
	if ledger != nil && ledger.view != nil {
		if vs := ledger.view.Versions[domain.AD]; len(vs) > 0 {
			adText = vs[len(vs)-1].MD
		}
	}
	stack := detectUnitStack(adText, baseFiles, itemExecutionPlan(ledger.view, it))
	paths := slices.Sorted(maps.Keys(baseFiles))
	b.WriteString("\n【当前工程代码基线】\n")
	fmt.Fprintf(&b, "识别工程技术栈：%s\n文件总数：%d\n文件清单：%s\n", stack, len(paths), strings.Join(paths, "、"))
	persistenceRisks := DetectDataPersistenceRisks(baseFiles)
	if riskSection := FormatDataPersistenceRisksSection(persistenceRisks); riskSection != "" {
		b.WriteString("\n" + riskSection + "\n")
	}

	budget := 26000
	if narrowScope {
		budget = 14000
	}
	keywords := collectCodeContextKeywords(it)
	included := map[string]bool{}
	writeFile := func(p string, capRunes int) {
		if included[p] || p == "frontend/index.html" || isReviewNoiseFile(p) {
			return
		}
		content, ok := baseFiles[p]
		if !ok || strings.TrimSpace(content) == "" || budget <= 0 {
			return
		}
		included[p] = true
		if capRunes > budget {
			capRunes = budget
		}
		snip := extractRelevantCodeExcerpt(content, keywords, capRunes)
		fmt.Fprintf(&b, "\n--- 现有文件：%s ---\n%s\n", p, snip)
		budget -= len([]rune(snip))
	}

	// 结构化评审点名的阻塞文件与静态门禁检出的高危持久化文件优先注入，便于精准生成 <<<SEARCH 块（#IL2A1F）。
	blockerFiles := reworkBlockerFiles(reviewText, narrowScope)
	for _, bf := range blockerFiles {
		writeFile(bf, 4800)
	}
	for _, risk := range persistenceRisks {
		writeFile(risk.File, 3600)
	}
	if narrowScope && len(blockerFiles) > 0 {
		// 截断后收窄范围：仅额外补充最小清单文件，避免无关文件挤占上下文诱发再次超限。
		switch stack {
		case unitStackJavaVue:
			writeFile("backend/src/main/resources/db/migration/common/V001__init_schema.sql", 2400)
		case unitStackTypeScript:
			writeFile("package.json", 600)
			writeFile("tsconfig.json", 600)
		default:
			writeFile("go.mod", 600)
		}
		return b.String()
	}

	switch stack {
	case unitStackJavaVue:
		priority := []string{
			"backend/src/main/resources/db/migration/common/V001__init_schema.sql",
			"backend/pom.xml",
			"backend/src/main/resources/application.yml",
			"backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java",
			"backend/src/main/java/com/gzw/supervision/invest/InvestRepository.java",
			"backend/src/main/java/com/gzw/supervision/invest/InvestService.java",
			"backend/src/main/java/com/gzw/supervision/invest/InvestController.java",
			"backend/src/main/java/com/gzw/supervision/invest/InvestException.java",
			"backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java",
		}
		// 始终最先完整注入 V001__init_schema.sql 与已有增量迁移脚本（V002+），确保首轮与自愈重试都能看到完整表名、列名与当前最高迁移版本号。
		writeFile(javaV001MigrationPath, 3600)
		for _, p := range paths {
			if p != javaV001MigrationPath && isJavaVersionedMigrationFile(p) {
				writeFile(p, 1800)
			}
		}
		// 自愈重试时优先把本轮新增/修改的业务与测试文件完整喂给模型，便于对照 [ERROR] 行号定点修复。
		if strings.TrimSpace(prevTestErr) != "" {
			for _, p := range paths {
				if !slices.Contains(priority, p) && (strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".sql") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".vue")) {
					writeFile(p, 2600)
				}
			}
		}
		for _, p := range priority {
			writeFile(p, 1600)
		}
		for _, p := range paths {
			if budget <= 400 {
				break
			}
			if strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".sql") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".vue") {
				writeFile(p, 1400)
			}
		}

	case unitStackTypeScript:
		writeFile("package.json", 800)
		writeFile("tsconfig.json", 600)
		for _, p := range paths {
			if strings.HasPrefix(p, "src/") && (strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".js")) && !strings.HasSuffix(p, ".test.ts") {
				writeFile(p, 3200)
			}
		}
		for _, p := range paths {
			if strings.HasSuffix(p, ".test.ts") || strings.HasPrefix(p, "test/") {
				writeFile(p, 2400)
			}
		}
		for _, p := range paths {
			if budget <= 400 {
				break
			}
			if strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".vue") {
				writeFile(p, 1800)
			}
		}

	default: // unitStackGo
		writeFile("go.mod", 600)
		writeFile("main.go", 2800)
		for _, p := range paths {
			if strings.HasPrefix(p, "internal/") && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				writeFile(p, 3200)
			}
		}
		for _, p := range paths {
			if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				writeFile(p, 2800)
			}
		}
		writeFile("web/app.js", 2400)
		for _, p := range paths {
			if strings.HasPrefix(p, "web/") && (strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".html")) {
				writeFile(p, 2000)
			}
		}
		writeFile("main_test.go", 2200)
		for _, p := range paths {
			if strings.HasSuffix(p, "_test.go") {
				writeFile(p, 2200)
			}
		}
	}
	return b.String()
}

func (s *Server) startOrdinaryItemDelivery(ctx context.Context, pbc, itemID, actor string) (string, error) {
	s.unitRegistryMu.Lock()
	defer s.unitRegistryMu.Unlock()

	reg, _, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return "", err
	}
	units, err := store.ProjectUnits(reg)
	if err != nil {
		return "", err
	}
	if _, removed := units.Removed[pbc]; removed {
		return "", fmt.Errorf("单元 %s 已作废", pbc)
	}
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return "", err
	}
	v, err := store.Project(pbc, facts)
	if err != nil {
		return "", err
	}
	it := v.Items[itemID]
	if it == nil {
		return "", fmt.Errorf("工作项 %s 不存在", itemID)
	}
	in := wf.Input{
		ItemID: it.ID, PBC: it.PBC, Title: it.Title, Type: it.Type, Env: it.Env, Mode: it.Mode,
		Ledger: s.Log.Prefix(), Unit: &wf.UnitInfo{ID: it.PBC, Name: it.PBC, Kind: string(domain.KindPBC)},
		RunSpecStages:      it.Repair == nil,
		SkipDirectMainSync: s.storyHasActiveWorktreeBatch(pbc, itemID) || s.unitHasActiveWorktreeBatch(pbc),
	}
	for _, u := range units.Units {
		if u.ID == in.PBC {
			in.Unit = &wf.UnitInfo{ID: u.ID, Name: u.Name, Kind: u.Kind, AgentID: u.AgentID, Profile: u.Profile}
			break
		}
	}
	inst := s.instanceID(pbc + "_" + it.ID)
	claim := &wf.OrdinaryStart{
		OpID:     fmt.Sprintf("%s/ordinary/%d", inst, v.Seq+1),
		By:       actor,
		AfterSeq: v.Seq,
	}
	in.OrdinaryStart = claim
	in.RepairStart = &wf.RepairStart{OpID: claim.OpID, By: claim.By}

	if err := s.Dapr.StartWorkflow(ctx, s.Comp, s.wfName(), inst, in); err != nil {
		if errors.Is(err, dapr.ErrConflict) {
			return "", fmt.Errorf("%s 已有一个未结束的交付实例", itemID)
		}
		return "", err
	}
	started, err := wf.RecordOrdinaryStart(ctx, s.Log, v, in)
	if err != nil {
		return "", err
	}
	if !started {
		return "", fmt.Errorf("工作项 %s 未取得启动凭据", itemID)
	}
	s.publish(pbc, "item.run.started", map[string]any{"id": itemID})
	return inst, nil
}

func (s *Server) waitForItemDeliveryDone(ctx context.Context, pbc, itemID string) (*store.Item, error) {
	deadline := time.Now().Add(aiReworkWaitTimeout)
	for {
		facts, err := s.Log.Load(ctx, pbc)
		if err != nil {
			return nil, err
		}
		v, err := store.Project(pbc, facts)
		if err != nil {
			return nil, err
		}
		it := v.Items[itemID]
		if it == nil {
			return nil, fmt.Errorf("工作项 %s 不存在", itemID)
		}
		if it.Run != "running" {
			return it, nil
		}
		if time.Now().After(deadline) {
			return it, fmt.Errorf("等待交付流水线完成超时")
		}
		select {
		case <-ctx.Done():
			return it, ctx.Err()
		case <-time.After(aiReworkPollInterval):
		}
	}
}

func (s *Server) runAIReviewCtx(ctx context.Context, pbc, itemID string) (verdict, summary string, err error) {
	if _, err := s.ensureWorkerEnabled(ctx, "x-reviewer", "AI 代码评审"); err != nil {
		return "", "", err
	}
	if s.WorkerModel == nil {
		return "", "", fmt.Errorf("尚未配置大模型")
	}
	ledger, err := s.loadItemLedgerCtx(ctx, pbc)
	if err != nil {
		return "", "", err
	}
	it := ledger.view.Items[itemID]
	if it == nil {
		return "", "", fmt.Errorf("工作项 %s 不存在", itemID)
	}
	s.setReviewStage(pbc, itemID, "正在启动 AI 代码评审，准备源码符号大纲与测试证据…")
	defer s.clearReviewStage(pbc, itemID)
	stack := unitStackFromView(ledger.view, it)
	prompt := s.buildItemCodeReviewContext(ledger, it)
	var files map[string]string
	if codeVer, _, ok := reviewResolveCodeSnapshot(ledger.view); ok {
		files = codeVer.Files
	}
	res, err := s.runReviewerToolLoop(ctx, pbc, itemID, it.Title, stack, prompt, files, ledger.view.Test, func(step int, tools []string) {
		s.setReviewStage(pbc, itemID, formatReviewStepStage(step, tools))
	})
	if err != nil {
		return "", "", err
	}
	if err := s.appendItemNote(ctx, pbc, "ai:"+res.Model, store.ItemNote{
		ID:        itemID,
		Kind:      "ai",
		Action:    "ai_review",
		Stage:     "review",
		Text:      res.Text,
		Model:     res.Model,
		Tokens:    res.Tokens,
		Ms:        res.Ms,
		RequestID: res.RequestID,
		By:        res.Model,
	}); err != nil {
		return "", "", err
	}
	verdict, summary = domain.ParseAIReviewVerdict(res.Text)
	return verdict, summary, nil
}

// runAutonomousAIReworkLoop 在后台执行「AI 改代码 → 真跑编译测试自愈 → 落草稿 → 跑交付流水线 → 自动 AI 复审」闭环，
// 最多自动迭代 maxAutoReworkRounds 轮，直到 AI 代码评审结论为「通过」才放行至 STEP 5（#IL1Y9D）。
func (s *Server) runAutonomousAIReworkLoop(pbc, itemID, actor, userInstructions string) {
	s.runAutonomousAIReworkLoopWithOpts(pbc, itemID, actor, userInstructions, 1, false)
}

func (s *Server) runAutonomousAIReworkLoopWithOpts(pbc, itemID, actor, userInstructions string, startRound int, unattended bool) {
	if startRound < 1 {
		startRound = 1
	}
	stagePrefix := ""
	if unattended {
		stagePrefix = "【无人干预】"
	}
	var (
		finalVerdict string
		roundsDone   int
		finalErr     error
	)
	defer func() {
		s.clearReworkState(pbc, itemID)
		if hook := onAIReworkDone; hook != nil {
			hook(pbc, itemID, finalVerdict, roundsDone, finalErr)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// 动态读取 x-fe 平台员工配置的自动修复轮次上限（合法范围 1..5，缺省 3），支持运行期生效（#IL2BZ4）。
	maxRounds := s.resolveWorkerMaxReworkRounds(ctx)

	for round := startRound; round <= maxRounds; round++ {
		roundsDone = round
		s.setReworkStage(pbc, itemID, fmt.Sprintf("%s第 %d/%d 轮：AI 研发正在阅读评审报告并修改代码…", stagePrefix, round, maxRounds))
		s.updateMergeQueueReworking(pbc, itemID, fmt.Sprintf("AI 自动修复第 %d/%d 轮中", round, maxRounds))

		ledger, err := s.loadItemLedgerCtx(ctx, pbc)
		if err != nil {
			finalErr = err
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("AI 自动整改第 %d 轮读取账本失败：%v", round, err), By: "system",
			})
			return
		}
		it := ledger.view.Items[itemID]
		if it == nil {
			finalErr = fmt.Errorf("工作项 %s 不存在", itemID)
			return
		}
		s.recordAutoReworkCodeVersion(pbc, itemID, headCodeVersionForItem(ledger.view, it))
		unit := store.Unit{ID: pbc, Name: pbc, Kind: string(domain.KindPBC)}
		if ledger.units != nil {
			for _, u := range ledger.units.Units {
				if u.ID == pbc {
					unit = u
					break
				}
			}
		}

		baseFiles, upgradedStack := s.prepareReworkBaseFiles(ledger.view, unit, it)
		execPlan := itemExecutionPlan(ledger.view, it)
		var adText string
		if vs := ledger.view.Versions[domain.AD]; len(vs) > 0 {
			adText = vs[len(vs)-1].MD
		}
		stack := detectUnitStack(adText, baseFiles, execPlan)
		if upgradedStack {
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_progress", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮：检测到原提交偏离 AD 架构，AI 研发已自动对齐至 Vue 3 + Java Spring Boot 3 基线（含 100%% 原型还原），正在按评审意见实现业务代码…", round),
				By:   "system",
			})
		}

		// 按 x-fe 归口申请并发槽位与活跃任务；编码与补丁降级阶段复用同一份 feRT，
		// 并在发起下游交付流水线前立即归还 x-fe 槽位，避免与工作流内生成阶段争抢同一信号量导致死锁（#IL2BZ4）。
		feRT, finishFE, feErr := s.prepareWorkerRun(ctx, "x-fe", pbc, itemID, "AI 自动修复",
			fmt.Sprintf("%s第 %d/%d 轮：%s", stagePrefix, round, maxRounds, it.Title))
		if feErr != nil {
			finalErr = feErr
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮 AI 自动修复无法执行：%v", round, feErr), By: "system",
			})
			return
		}

		// 1) 首选 Tool Calling 局部精准编辑闭环自愈 Agent；若网关不支持工具、未产生改动或未通过服务端复核，
		// 平滑回落至带防缩水护栏与防毒化回滚的 4-trial 局部补丁降级路径（#IL281G）。
		var (
			acceptedFiles map[string]string
			changedPaths  []string
			lastTestErr   string
			preTestOut    wf.TestOut
			patchModel    string
			patchTokens   int
		)

		agentRes := s.reworkRunAgentRoundWithRuntime(ctx, ledger, unit, it, stack, round, maxRounds, baseFiles, execPlan, userInstructions, feRT)
		patchModel = agentRes.Model
		patchTokens = agentRes.Tokens
		if agentRes.AcceptedFiles != nil {
			acceptedFiles = agentRes.AcceptedFiles
			changedPaths = agentRes.ChangedPaths
			preTestOut = agentRes.PreTestOut
		} else {
			lastTestErr = agentRes.LastTestErr
			if ctx.Err() == nil {
				initialRawText := ""
				// 当上游网关不支持 tools（ToolCallsCount==0）并已直接返回文本补丁时，复用该文本作为降级首轮尝试，避免重复调用模型。
				if !agentRes.UsedTools && agentRes.LoopErr == nil && strings.TrimSpace(agentRes.RawText) != "" {
					initialRawText = agentRes.RawText
				}
				fbRes := s.reworkRunFallbackPatchLoopWithRuntime(
					ctx, ledger, unit, it, stack, round, maxRounds,
					baseFiles, execPlan, userInstructions,
					initialRawText, patchModel, patchTokens, lastTestErr, feRT,
				)
				patchModel = fbRes.Model
				patchTokens = fbRes.Tokens
				lastTestErr = fbRes.LastTestErr
				if fbRes.AcceptedFiles != nil {
					acceptedFiles = fbRes.AcceptedFiles
					changedPaths = fbRes.ChangedPaths
					preTestOut = fbRes.PreTestOut
				}
			}
		}

		// 若本轮 AI 补丁未过编译，但刚从错误 Go 脚手架切回已通过自测的 AD Java+Vue 基线，先落基线保证至少修复技术栈偏离。
		if acceptedFiles == nil && upgradedStack && reworkHasPipeTest(s) {
			if baseOut, baseErr := reworkRunPipeTest(ctx, s, pbc, fmt.Sprintf("ai-rework-base-r%d", round), domain.ParseKind(unit.Kind), baseFiles, execPlan); baseErr == nil {
				acceptedFiles = baseFiles
				preTestOut = baseOut
				changedPaths = slices.Sorted(maps.Keys(baseFiles))
				_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
					ID: itemID, Kind: "system", Action: "ai_rework_progress", Stage: "implement",
					Text: fmt.Sprintf("AI 增量补丁编译未通过（%s），已先落账通过 %d/%d 真库测试的 AD Vue 3 + Java Spring Boot 3 完整基线并进入复审。",
						truncateRunes(lastTestErr, 200), baseOut.Pass, baseOut.Total),
					By: "system",
				})
			}
		}

		if acceptedFiles == nil {
			finishFE(false, patchTokens)
			finalErr = fmt.Errorf("AI 研发自动整改未通过编译测试：%s", truncateRunes(lastTestErr, 300))
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮本轮自动整改未通过编译/测试，未写入新草稿，原提交代码保持完好不受影响（真实报错：%s）。可补充说明后再次点击「AI 研发自动整改并复审」。",
					round, truncateRunes(lastTestErr, 420)),
				By: "system",
			})
			return
		}

		// 2) 将 AI 整改后的真实源码落账为新草稿（SourceAIRework 不会被流水线脚手架覆盖）
		nextV, err := domain.NextVersion(domain.Latest(ledger.view.Versions, domain.Code))
		if err != nil {
			finishFE(false, patchTokens)
			finalErr = err
			return
		}
		latestFn := func(t domain.Artifact) string { return domain.Latest(ledger.view.Versions, t) }
		codeVer := domain.Version{
			T:      domain.Code,
			V:      nextV,
			At:     time.Now().Format("01-02 15:04"),
			By:     "x-fe",
			Source: domain.SourceAIRework,
			DF:     domain.DeriveRefs(domain.Code, latestFn),
			St:     domain.StDraft,
			Note:   fmt.Sprintf("AI 研发第 %d 轮按 %s 评审意见自动整改（%d 个文件）", round, itemID, len(changedPaths)),
			Files:  acceptedFiles,
		}
		if _, err := s.Log.Append(ctx, pbc, store.FactArtifactDrafted, "ai:"+patchModel, codeVer); err != nil {
			finishFE(false, patchTokens)
			finalErr = err
			return
		}
		// 编码与草稿落账完成，立即释放 x-fe 槽位并上报真实 token 消耗，再触发下游交付流水线。
		finishFE(true, patchTokens)
		testNote := ""
		if preTestOut.Total > 0 {
			testNote = fmt.Sprintf("，沙箱预检测试 %d/%d 通过", preTestOut.Pass, preTestOut.Total)
		}
		_ = s.appendItemNote(ctx, pbc, "ai:"+patchModel, store.ItemNote{
			ID: itemID, Kind: "system", Action: "ai_rework_patched", Stage: "implement",
			Text: fmt.Sprintf("第 %d 轮 AI 研发已完成代码整改并落草稿 CODE %s（涉及 %d 个文件：%s%s），正在自动发起交付构建与测试…",
				round, nextV, len(changedPaths), truncateRunes(strings.Join(changedPaths, "、"), 220), testNote),
			Model: patchModel, Tokens: patchTokens, By: "x-fe",
		})
		s.publish(pbc, "artifact.drafted", map[string]any{"t": domain.Code, "v": nextV})

		// 3) 自动重新发起真实交付流水线（提交 → 测试 → AI 代码评审 → 构建产物 + digest → GitLab 同步）
		s.setReworkStage(pbc, itemID, fmt.Sprintf("%s第 %d/%d 轮：已落码 CODE %s，交付流水线测试与 AI 评审中…", stagePrefix, round, maxRounds, nextV))
		inst, err := s.startOrdinaryItemDelivery(ctx, pbc, itemID, actor)
		if err != nil {
			finalErr = err
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮代码草稿 CODE %s 已落账，但自动启动交付流水线失败：%v", round, nextV, err),
				By:   "system",
			})
			return
		}
		slog.Info("AI 研发自动整改已启动交付流水线", "unit", pbc, "item", itemID, "round", round, "code", nextV, "instance", inst)

		// 4) 等待交付流水线跑完（#IL28MS：流水线已在测试后、构建前内置 AI 代码评审门禁）
		finishedItem, err := s.waitForItemDeliveryDone(ctx, pbc, itemID)
		if err != nil {
			finalErr = err
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮等待交付流水线结果失败：%v", round, err), By: "system",
			})
			return
		}
		// 核查本轮交付是否已产出最新 SpecReview 结论，避免重复跑两次 AI 代码评审，
		// 并在评审 Fail-Fast 拦截构建（run=blocked）时直接承接结论进入下一轮自动整改（#IL28MS）。
		var (
			verdict        string
			summary        string
			hasFreshReview bool
			alreadyBlocked bool
		)
		if postFacts, lerr := s.Log.Load(ctx, pbc); lerr == nil {
			verdict, summary, hasFreshReview = freshReviewAfterLatestRun(itemID, postFacts)
		}
		if finishedItem.Run == "blocked" && hasFreshReview && verdict == "changes_requested" {
			alreadyBlocked = true
		} else if finishedItem.Run != "waiting" && finishedItem.Run != "verified" {
			finalErr = fmt.Errorf("交付流水线未通过（run=%s, blocked=%s, failed=%s）", finishedItem.Run, finishedItem.Blocked, finishedItem.Failed)
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮交付流水线受阻/失败（%s），将自动停止并停留在 STEP 4。", round, strings.TrimSpace(finishedItem.Blocked+finishedItem.Failed)),
				By:   "system",
			})
			return
		}

		// 5) 复用交付流水线刚产出的最新 AI 评审结论；若本轮流水线未执行评审（或被跳过），再补调 runAIReviewCtx
		if !hasFreshReview {
			s.setReworkStage(pbc, itemID, fmt.Sprintf("%s第 %d/%d 轮交付完成，正在自动执行 AI 代码复审…", stagePrefix, round, maxRounds))
			verdict, summary, err = s.runAIReviewCtx(ctx, pbc, itemID)
			if err != nil {
				finalErr = err
				_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
					ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "review",
					Text: fmt.Sprintf("第 %d 轮交付已完成，但自动 AI 代码复审失败：%v（可点击「立即 AI 代码复审」重试）", round, err),
					By:   "system",
				})
				return
			}
		}
		finalVerdict = verdict
		s.triggerDefaultGitLabSpecSync(pbc, itemID, actor, fmt.Sprintf("ai_rework_r%d", round))

		if verdict == "pass" {
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_passed", Stage: "review",
				Text: fmt.Sprintf("闭环通过！第 %d 轮 AI 研发自动整改与复审均已通过（%s），已放行至 STEP 5，请确认验收并打 tag。", round, summary),
				By:   "system",
			})
			return
		}

		// 复审结论为待核查/无法确认（needs_verification / unknown）时缺少明确可自动修复的阻塞项，
		// 立即停止自动重改并落说明 note 交由人工复核，不再白白空转后续轮次（#IL281G）。
		if verdict == "needs_verification" || verdict == "unknown" || verdict != "changes_requested" {
			verdictLabel := "待人工核查（判不了）"
			if verdict == "unknown" {
				verdictLabel = "结论无法确认（unknown）"
			} else if verdict != "needs_verification" {
				verdictLabel = fmt.Sprintf("非明确阻塞结论（%s）", verdict)
			}
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_limit", Stage: "review",
				Text: fmt.Sprintf("第 %d 轮 AI 复审结论为「%s」（%s），缺少明确可自动修复的阻塞缺陷，已立即停止自动重改并交由人工复核。", round, verdictLabel, summary),
				By:   "system",
			})
			return
		}

		// 仅 verdict == "changes_requested"（有明确阻塞缺陷）且未达上限时，才自动进入下一轮整改。
		// 记录本轮已产出代码版本 nextV，防止退出后同代码版本被事件重复拉起。
		s.recordAutoReworkCodeVersion(pbc, itemID, nextV)
		if round < maxRounds {
			// 若用户在无人干预执行中途手动关闭了 autoRework，停止自动进入下一轮并交回人工。
			if unattended && !s.isAutoReworkEnabled(pbc, itemID) {
				_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
					ID: itemID, Kind: "system", Action: "ai_rework_limit", Stage: "review",
					Text: fmt.Sprintf("第 %d 轮 AI 复审仍需修改（%s），检测到自动修复开关已关闭，已停止后续自动整改并交回人工处理。", round, summary),
					By:   "system",
				})
				return
			}
			s.updateMergeQueueReworking(pbc, itemID, fmt.Sprintf("AI 自动修复第 %d/%d 轮中", round+1, maxRounds))
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "review_rework", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮 AI 复审仍提示需修改（%s），系统自动进入第 %d/%d 轮 AI 研发整改…", round, summary, round+1, maxRounds),
				By:   "system",
			})
			// 若交付流水线尚未将工作项标为 blocked（如非内置评审的补审路径），补落 item.blocked 以便下一轮启动新交付并记录审计轨迹
			if !alreadyBlocked {
				_, _ = s.Log.Append(ctx, pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
					"id":     itemID,
					"reason": fmt.Sprintf("第 %d 轮 AI 复审仍需修改，自动进入第 %d 轮整改：%s", round, round+1, summary),
					"by":     "ai-reviewer",
				})
			}
			continue
		}

		limitText := fmt.Sprintf("已完成 %d 轮 AI 自动整改与复审，最新评审仍有待完善项（%s），已停在 STEP 4 拦截验收；可补充要求后继续触发 AI 整改。", maxRounds, summary)
		if unattended {
			if strings.TrimSpace(summary) != "" {
				limitText = fmt.Sprintf("无人干预自动修复已达 %d 轮上限，请人工介入查看 review.md（最新评审摘要：%s）", maxRounds, summary)
			} else {
				limitText = fmt.Sprintf("无人干预自动修复已达 %d 轮上限，请人工介入查看 review.md", maxRounds)
			}
		}
		_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
			ID: itemID, Kind: "system", Action: "ai_rework_limit", Stage: "review",
			Text: limitText,
			By:   "system",
		})
	}
}

// freshReviewAfterLatestRun 检查最近一次 item.run.started 之后是否已产出该工作项的 ai_review 结论（#IL28MS）。
// 命中时直接复用交付流水线内置 SpecReview 产出的 verdict/summary，避免 AI 整改闭环重复调用两次评审模型。
func freshReviewAfterLatestRun(itemID string, facts []store.Fact) (verdict, summary string, ok bool) {
	for i := len(facts) - 1; i >= 0; i-- {
		f := facts[i]
		switch f.Type {
		case store.FactItemRunStarted:
			var p struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(f.Payload, &p) == nil && p.ID == itemID {
				return "", "", false
			}
		case store.FactItemNote:
			var n store.ItemNote
			if json.Unmarshal(f.Payload, &n) == nil && n.ID == itemID && n.Action == "ai_review" && strings.TrimSpace(n.Text) != "" {
				v, s := domain.ParseAIReviewVerdict(n.Text)
				return v, s, true
			}
		}
	}
	return "", "", false
}
