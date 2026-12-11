package bff

import (
	"context"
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
	aiReworkCodingInstructionJavaVue = `你是 i3 交付工作台的 AI 研发工程师（X-全栈工程师）。现在 AI 代码评审指出了当前提交的阻塞问题（review.md），请你严格依据单元 AD 架构、spec.md、plan.md、review.md 评审意见与用户补充要求，直接输出可编译、可通过真实单测的完整代码文件补丁。

必须严格遵守以下硬性工程纪律：
1. 只输出需要「新增或修改」的完整文件，严禁使用省略号（...）或局部 diff 片段；未改动的文件无需输出。
2. 每个文件必须使用且仅使用如下定界格式（不要在定界符外写多余解释）：
===FILE: 相对/文件/路径===
完整文件内容
===END_FILE===
3. 严禁修改 backend/pom.xml 引入离线仓库不存在的第三方依赖；容器离线 Maven 仓库 /app/toolchains/m2 已预热：spring-boot-starter-web、spring-boot-starter-jdbc、spring-boot-starter-validation、spring-boot-starter-actuator、h2、com.mysql:mysql-connector-j、org.postgresql:postgresql、org.xerial:sqlite-jdbc、org.springframework.boot:spring-boot-starter-data-redis、spring-boot-starter-test、junit-jupiter（默认无需改动 pom.xml，仅在确需使用上述已预热驱动时声明）。
4. 严格遵循 AD 架构：Controller → Service → Repository 三层分离；关系型持久化统一使用 NamedParameterJdbcTemplate + MapSqlParameterSource（查单值用 queryForObject(sql, params, Long.class/Integer.class)，查列表用 query(sql, params, rowMapper)，写库用 update(sql, params)，勿错用 JdbcTemplate.query 重载）与 TransactionTemplate 操作真实数据库，严禁内存 List/Map 或 /tmp 文件伪持久化。对于需要跨 MySQL / PostgreSQL / Redis / SQLite 零代码切换的业务状态，推荐通过 Dapr State Store HTTP API（${DAPR_HTTP_ENDPOINT:-http://127.0.0.1:3500}/v1.0/state/${DAPR_STATE_STORE:-statestore}，使用 Java 21 内置 java.net.http.HttpClient 或 Spring RestClient，无额外依赖）读写，并在未设置 DAPR_HTTP_PORT / DAPR_HTTP_ENDPOINT 的离线单测环境中保持 H2/本地回退。
5. 新增表结构时，必须在新建 Repository 的 @PostConstruct 中幂等执行 CREATE TABLE IF NOT EXISTS（并可同步新增 backend/src/main/resources/db/migration/common/V002__story.sql 记录迁移脚本，切勿删改 V001__init_schema.sql 中既有表或破坏 SchemaMigrationRunner.java）；查询既有表（如 inv_record、sys_enterprise、sys_audit_log）时必须严格使用下方 V001__init_schema.sql 中的真实列名；新增表 SQL 必须兼容 H2 Oracle 模式与达梦 DM8：主键用 VARCHAR(64) PRIMARY KEY（UUID），时间字段用 VARCHAR(64) 或 TIMESTAMP，数值用 BIGINT / DECIMAL(20, 2)，大文本用 CLOB，严禁使用 AUTO_INCREMENT / SERIAL / RETURNING / ON DUPLICATE KEY / ENGINE=InnoDB / COMMENT '...'。
6. Spring Boot 3.3 + JDK 21 必须使用 jakarta.* 包（如 jakarta.annotation.PostConstruct、jakarta.validation.*），严禁使用已废弃的 javax.annotation / javax.validation。
7. 严禁修改或破坏既有类（InvestController / InvestService / InvestRepository / InvestException / RuntimeStateController / HealthController / SchemaMigrationRunner）的构造与方法签名，也严禁重写覆盖已上传的 frontend/index.html 交互原型；本 Story 新增接口请新建独立的 Controller / Service / Repository 类与独立的 JUnit 5 MockMvc 测试类。注意：InvestException 仅由 InvestController 内部 @ExceptionHandler 捕获，新建 Controller/Service 中严禁抛出 InvestException，所有 400/404/409 业务异常必须统一抛出 new org.springframework.web.server.ResponseStatusException(HttpStatus.XXX, "...")！测试类必须使用与 SupervisionApplicationTest 一致的内存库配置（@SpringBootTest(properties = {"spring.datasource.url=jdbc:h2:mem:supervision_story_test;MODE=Oracle;DATABASE_TO_UPPER=false;DB_CLOSE_DELAY=-1"}) + @AutoConfigureMockMvc），覆盖查询、写入、持久化重查与幂等/异常校验，保证 mvn -o test 全部通过。
8. 保持代码精炼高内聚（一般只输出 4~6 个核心增量文件，单文件尽量控制在 120 行以内，不写冗余样板注释），确保在单次输出内完整闭合所有 ===END_FILE===。`

	aiReworkCodingInstructionGo = `你是 i3 交付工作台的 AI 研发工程师（X-全栈工程师）。现在 AI 代码评审指出了当前 Go 单模块提交的阻塞问题（review.md），请你严格依据单元 AD 架构、spec.md、plan.md、review.md 评审意见与用户补充要求，直接输出可编译、可通过真实 go test 的完整代码文件补丁。

必须严格遵守以下硬性工程纪律：
1. 只输出需要「新增或修改」的完整文件，严禁使用省略号（...）或局部 diff 片段；未改动的文件无需输出。
2. 每个文件必须使用且仅使用如下定界格式（不要在定界符外写多余解释）：
===FILE: 相对/文件/路径===
完整文件内容
===END_FILE===
3. 严禁修改 go.mod 引入离线环境不可达的新第三方依赖；请使用 Go 标准库与 go.mod 中已有依赖完成实现。
4. 严格遵循 AD 架构与现有 Go 单模块工程组织（main.go、internal/*、web/*），保持既有公开类型、路由与存储接口向后兼容；持久化严格沿用 AD 声明的实现（如 Dapr State Store / MySQL / SQLite / 本地数据目录回退），严禁更换实现语言或强加 AD 未声明的异构框架。
5. 聚焦本 Story 与 review.md 指出的阻塞项，补全 HTTP 路由、查询筛选/校验规则、持久化读写与前端交互（如涉及 web/*），并同步补充或更新 *_test.go 单元测试（覆盖主路径、筛选条件、持久化重查与异常边界），确保 go test ./... 全部通过。
6. 保持部署契约完整：监听地址服从 ADDR 环境变量、启动向 stderr 输出 listen=<host>:<port>、保留 GET /healthz 探活接口。
7. 保持代码精炼高内聚，确保在单次输出内完整闭合所有 ===END_FILE===。`

	aiReworkCodingInstructionTypeScript = `你是 i3 交付工作台的 AI 研发工程师（X-全栈工程师）。现在 AI 代码评审指出了当前 Node.js 24 + TypeScript 提交的阻塞问题（review.md），请你严格依据单元 AD 架构、spec.md、plan.md、review.md 评审意见与用户补充要求，直接输出可通过 tsc 编译与 node --test 的完整代码文件补丁。

必须严格遵守以下硬性工程纪律：
1. 只输出需要「新增或修改」的完整文件，严禁使用省略号（...）或局部 diff 片段；未改动的文件无需输出。
2. 每个文件必须使用且仅使用如下定界格式（不要在定界符外写多余解释）：
===FILE: 相对/文件/路径===
完整文件内容
===END_FILE===
3. 严禁修改 package.json 或 tsconfig.json 引入离线工具链中不存在的新依赖；请使用 Node.js 24 内置模块与现有已配置依赖。
4. 严格遵循 AD 架构与 src/* 分层结构、AD 声明的持久化方案以及部署契约（ADDR、listen=、GET /healthz）。
5. 补齐或更新 test/*.test.ts（使用 node:test），覆盖核心业务接口、筛选/校验规则与异常路径，确保 tsc 与 node --test 全部通过。
6. 保持代码精炼高内聚，确保在单次输出内完整闭合所有 ===END_FILE===。`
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

// applyAIReworkPatchesForStack 按技术栈合并 AI 补丁并保护构建清单/基线文件（#IL254H）：
//   - java_vue：保护 backend/pom.xml、frontend/index.html、SchemaMigrationRunner.java，并增量合并 V001__init_schema.sql；
//   - go：保护 go.mod，避免引入离线不可达依赖；
//   - typescript：保护 package.json 与 tsconfig.json。
func applyAIReworkPatchesForStack(stack string, baseFiles, workingFiles, patches map[string]string) (map[string]string, []string) {
	const v001Path = "backend/src/main/resources/db/migration/common/V001__init_schema.sql"
	protectedExact := map[string]bool{}
	switch stack {
	case unitStackJavaVue:
		protectedExact["backend/pom.xml"] = true
		protectedExact["frontend/index.html"] = true
		protectedExact["backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java"] = true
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
		if stack == unitStackJavaVue && p == v001Path {
			if orig, ok := baseFiles[v001Path]; ok && strings.TrimSpace(orig) != "" {
				// 始终完整保留基线 V001__init_schema.sql（防止 AI 基于截断片段覆盖丢失 sys_user / inv_record 等核心表），
				// 仅把 AI 新增的 DDL 语句追加到末尾。
				content = mergeBaselineSQL(orig, content)
			}
		}
		candidate[p] = content
		applied = append(applied, p)
	}
	return candidate, applied
}

var sqlCreateTargetRe = regexp.MustCompile(`(?i)\bCREATE\s+(?:TABLE|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-zA-Z0-9_]+)`)

func mergeBaselineSQL(baseSQL, aiSQL string) string {
	existing := map[string]bool{}
	for _, m := range sqlCreateTargetRe.FindAllStringSubmatch(baseSQL, -1) {
		existing[strings.ToLower(m[1])] = true
	}
	var extras []string
	for _, rawStmt := range strings.Split(aiSQL, ";") {
		stmt := strings.TrimSpace(rawStmt)
		if stmt == "" {
			continue
		}
		// 跳过纯注释片段
		hasCode := false
		for _, ln := range strings.Split(stmt, "\n") {
			t := strings.TrimSpace(ln)
			if t != "" && !strings.HasPrefix(t, "--") {
				hasCode = true
				break
			}
		}
		if !hasCode {
			continue
		}
		if m := sqlCreateTargetRe.FindStringSubmatch(stmt); len(m) >= 2 {
			if existing[strings.ToLower(m[1])] {
				continue
			}
			existing[strings.ToLower(m[1])] = true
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
	}
	return files, upgradedStack
}

// extractBuildErrorLines 从冗长的 mvn/vite/go 输出中精准提取 [ERROR]/FAIL/Exception/Caused by 行，
// 让 AI 自愈修复和前端日志第一时间看到真正报错的文件、行号与原因，而不被 [INFO] 噪声淹没。
func extractBuildErrorLines(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var causedBy []string
	var picked []string
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.Contains(t, "Caused by:") ||
			strings.Contains(t, "JdbcSQL") ||
			strings.Contains(t, "BadSqlGrammarException") ||
			strings.Contains(t, "BeanCreationException") ||
			strings.Contains(t, "Status expected:") ||
			strings.Contains(t, "JSON path") {
			causedBy = append(causedBy, t)
			continue
		}
		isErr := strings.HasPrefix(t, "[ERROR]") ||
			strings.Contains(t, "COMPILATION ERROR") ||
			strings.Contains(t, "FAILURES") ||
			strings.Contains(t, "AssertionError") ||
			strings.Contains(t, "cannot find symbol") ||
			strings.Contains(t, "error:") ||
			strings.Contains(t, "FAIL\t")
		if !isErr {
			continue
		}
		// 跳过 Maven 末尾泛泛提示行、ApplicationContext 重复跳过提示与 javac 超长重载候选列表
		if strings.HasPrefix(t, "[ERROR] -> [Help") ||
			strings.HasPrefix(t, "[ERROR] For more information") ||
			strings.HasPrefix(t, "[ERROR] Re-run Maven") ||
			strings.Contains(t, "ApplicationContext failure threshold") ||
			strings.Contains(t, "is not applicable") ||
			strings.Contains(t, "(argument mismatch;") ||
			strings.Contains(t, "(cannot infer type-variable") {
			continue
		}
		picked = append(picked, t)
		if strings.Contains(t, ".java:[") && i+1 < len(lines) {
			for k := 1; k <= 2 && i+k < len(lines); k++ {
				nxt := strings.TrimSpace(lines[i+k])
				if nxt != "" && !strings.HasPrefix(nxt, "[INFO]") && !strings.HasPrefix(nxt, "[ERROR]") {
					picked = append(picked, "  "+nxt)
				}
			}
		}
	}
	if len(causedBy) > 0 || len(picked) > 0 {
		combined := append(causedBy, picked...)
		return truncateRunes(strings.Join(combined, "\n"), 2200)
	}
	return truncateRunes(raw, 1800)
}

func (s *Server) buildAIReworkCodingPrompt(ledger *itemStatusLedger, it *store.Item, baseFiles map[string]string, userInstructions, prevTestErr string) string {
	var b strings.Builder
	b.WriteString(s.buildItemPromptContext(ledger, it))
	// 附带最新一份 review.md 全文（截断至 2600 字以内）
	for i := len(it.Notes) - 1; i >= 0; i-- {
		n := it.Notes[i]
		if n.Kind == "ai" && n.Action == "ai_review" && strings.TrimSpace(n.Text) != "" {
			b.WriteString("\n【必须逐项修复的 AI 代码评审报告（review.md）】\n")
			b.WriteString(truncateRunes(n.Text, 2600))
			b.WriteString("\n")
			break
		}
	}
	if strings.TrimSpace(userInstructions) != "" {
		b.WriteString("\n【用户/评审人额外整改要求】\n")
		b.WriteString(truncateRunes(userInstructions, 600))
		b.WriteString("\n")
	}
	if strings.TrimSpace(prevTestErr) != "" {
		b.WriteString("\n【上一轮真实编译/测试报错（请务必彻底修复）】\n")
		b.WriteString(truncateRunes(prevTestErr, 2400))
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

	budget := 26000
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
		// 始终最先完整注入 V001__init_schema.sql，确保首轮与自愈重试都能看到真实表名和列名。
		writeFile("backend/src/main/resources/db/migration/common/V001__init_schema.sql", 3600)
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
	stack := unitStackFromView(ledger.view, it)
	prompt := s.buildItemCodeReviewContext(ledger, it)
	comp, err := s.WorkerModel.Complete(ctx, aiReviewInstructionFor(stack), prompt)
	if err != nil {
		return "", "", err
	}
	if err := s.appendItemNote(ctx, pbc, "ai:"+comp.Model, store.ItemNote{
		ID:        itemID,
		Kind:      "ai",
		Action:    "ai_review",
		Stage:     "review",
		Text:      comp.Text,
		Model:     comp.Model,
		Tokens:    comp.Tokens,
		Ms:        comp.Ms,
		RequestID: comp.RequestID,
		By:        comp.Model,
	}); err != nil {
		return "", "", err
	}
	verdict, summary = domain.ParseAIReviewVerdict(comp.Text)
	return verdict, summary, nil
}

// runAutonomousAIReworkLoop 在后台执行「AI 改代码 → 真跑编译测试自愈 → 落草稿 → 跑交付流水线 → 自动 AI 复审」闭环，
// 最多自动迭代 maxAutoReworkRounds 轮，直到 AI 代码评审结论为「通过」才放行至 STEP 5（#IL1Y9D）。
func (s *Server) runAutonomousAIReworkLoop(pbc, itemID, actor, userInstructions string) {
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

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	for round := 1; round <= maxAutoReworkRounds; round++ {
		roundsDone = round
		s.setReworkStage(pbc, itemID, fmt.Sprintf("第 %d/%d 轮：AI 研发正在阅读评审报告并修改代码…", round, maxAutoReworkRounds))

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
		var adText string
		if vs := ledger.view.Versions[domain.AD]; len(vs) > 0 {
			adText = vs[len(vs)-1].MD
		}
		stack := detectUnitStack(adText, baseFiles, itemExecutionPlan(ledger.view, it))
		if upgradedStack {
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_progress", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮：检测到原提交偏离 AD 架构，AI 研发已自动对齐至 Vue 3 + Java Spring Boot 3 基线（含 100%% 原型还原），正在按评审意见实现业务代码…", round),
				By:   "system",
			})
		}

		// 1) AI 研发生成代码补丁 + 真实离线编译测试自愈（最多 3 次尝试；失败时保留上次补丁文件并回传精准 [ERROR] 行供 AI 定点修复）
		var (
			acceptedFiles map[string]string
			changedPaths  []string
			lastTestErr   string
			preTestOut    wf.TestOut
			patchModel    string
			patchTokens   int
		)
		workingFiles := make(map[string]string, len(baseFiles))
		maps.Copy(workingFiles, baseFiles)
		allChangedSet := map[string]bool{}

		for trial := 1; trial <= maxCodeSelfHealTrials; trial++ {
			if trial > 1 {
				s.setReworkStage(pbc, itemID, fmt.Sprintf("第 %d 轮：AI 正在根据真实编译/测试报错自动修复（第 %d/%d 次）…", round, trial, maxCodeSelfHealTrials))
			}
			prompt := s.buildAIReworkCodingPrompt(ledger, it, workingFiles, userInstructions, lastTestErr)
			comp, err := s.WorkerModel.CompleteWithMaxTokens(ctx, aiReworkCodingInstructionFor(stack), prompt, 12288)
			if err != nil {
				lastTestErr = fmt.Sprintf("调用模型生成整改代码失败：%v", err)
				continue
			}
			patchModel = comp.Model
			patchTokens += comp.Tokens
			patches, err := parseAIFilePatches(comp.Text)
			if err != nil {
				lastTestErr = fmt.Sprintf("模型输出格式解析失败：%v", err)
				continue
			}
			candidate, applied := applyAIReworkPatchesForStack(stack, baseFiles, workingFiles, patches)
			for _, p := range applied {
				allChangedSet[p] = true
			}
			changedPaths = slices.Sorted(maps.Keys(allChangedSet))

			if s.Pipe != nil {
				s.setReworkStage(pbc, itemID, fmt.Sprintf("第 %d 轮：AI 已改 %d 个文件，正在沙箱真跑编译与单测…", round, len(changedPaths)))
				testOut, testErr := s.Pipe.Test(ctx, pbc, fmt.Sprintf("ai-rework-r%d-t%d", round, trial), domain.ParseKind(unit.Kind), candidate)
				if testErr != nil {
					// 保留本轮已写出的文件到 workingFiles，下一轮让 AI 直接看报错行定点修复！
					workingFiles = candidate
					rawErr := testOut.Output
					if strings.TrimSpace(rawErr) == "" {
						rawErr = testErr.Error()
					}
					lastTestErr = extractBuildErrorLines(rawErr)
					if len(testOut.Failures) > 0 {
						lastTestErr += "\n失败用例：" + strings.Join(testOut.Failures, "；")
					}
					_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
						ID: itemID, Kind: "system", Action: "ai_rework_progress", Stage: "implement",
						Text: fmt.Sprintf("第 %d 轮自测尝试 %d/%d 未通过（改动 %d 个文件），核心报错：%s",
							round, trial, maxCodeSelfHealTrials, len(changedPaths), truncateRunes(lastTestErr, 420)),
						By: "system",
					})
					continue
				}
				preTestOut = testOut
			}
			acceptedFiles = candidate
			break
		}

		// 若本轮 AI 补丁未过编译，但刚从错误 Go 脚手架切回已通过自测的 AD Java+Vue 基线，先落基线保证至少修复技术栈偏离。
		if acceptedFiles == nil && upgradedStack && s.Pipe != nil {
			if baseOut, baseErr := s.Pipe.Test(ctx, pbc, fmt.Sprintf("ai-rework-base-r%d", round), domain.ParseKind(unit.Kind), baseFiles); baseErr == nil {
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
			finalErr = fmt.Errorf("AI 研发自动整改未通过编译测试：%s", truncateRunes(lastTestErr, 300))
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮 AI 研发尝试 %d 次均未通过编译/测试，已保留现场并停在 STEP 4（最后报错：%s）。可补充说明后再次点击「AI 研发自动整改并复审」。",
					round, maxCodeSelfHealTrials, truncateRunes(lastTestErr, 400)),
				By: "system",
			})
			return
		}

		// 2) 将 AI 整改后的真实源码落账为新草稿（SourceAIRework 不会被流水线脚手架覆盖）
		nextV, err := domain.NextVersion(domain.Latest(ledger.view.Versions, domain.Code))
		if err != nil {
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
			finalErr = err
			return
		}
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

		// 3) 自动重新发起真实交付流水线（提交 → 测试 → 构建 Fat JAR + digest → GitLab 同步）
		s.setReworkStage(pbc, itemID, fmt.Sprintf("第 %d 轮：已落码 CODE %s，交付流水线构建测试中…", round, nextV))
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

		// 4) 等待交付流水线跑完
		finishedItem, err := s.waitForItemDeliveryDone(ctx, pbc, itemID)
		if err != nil {
			finalErr = err
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮等待交付流水线结果失败：%v", round, err), By: "system",
			})
			return
		}
		if finishedItem.Run != "waiting" && finishedItem.Run != "verified" {
			finalErr = fmt.Errorf("交付流水线未通过（run=%s, blocked=%s, failed=%s）", finishedItem.Run, finishedItem.Blocked, finishedItem.Failed)
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮交付流水线受阻/失败（%s），将自动停止并停留在 STEP 4。", round, strings.TrimSpace(finishedItem.Blocked+finishedItem.Failed)),
				By:   "system",
			})
			return
		}

		// 5) 交付流水线跑完后自动发起新一轮 AI 代码复审
		s.setReworkStage(pbc, itemID, fmt.Sprintf("第 %d 轮交付完成，正在自动执行 AI 代码复审…", round))
		verdict, summary, err := s.runAIReviewCtx(ctx, pbc, itemID)
		if err != nil {
			finalErr = err
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "ai_rework_error", Stage: "review",
				Text: fmt.Sprintf("第 %d 轮交付已完成，但自动 AI 代码复审失败：%v（可点击「立即 AI 代码复审」重试）", round, err),
				By:   "system",
			})
			return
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

		// 评审仍有问题：若未达上限，自动进入下一轮整改直到评审通过！
		if round < maxAutoReworkRounds {
			_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
				ID: itemID, Kind: "system", Action: "review_rework", Stage: "implement",
				Text: fmt.Sprintf("第 %d 轮 AI 复审仍提示需修改（%s），系统自动进入第 %d/%d 轮 AI 研发整改…", round, summary, round+1, maxAutoReworkRounds),
				By:   "system",
			})
			// 落 item.blocked 以便下一轮启动新交付并记录审计轨迹
			_, _ = s.Log.Append(ctx, pbc, store.FactItemBlocked, "ai-reviewer", map[string]any{
				"id":     itemID,
				"reason": fmt.Sprintf("第 %d 轮 AI 复审仍需修改，自动进入第 %d 轮整改：%s", round, round+1, summary),
				"by":     "ai-reviewer",
			})
			continue
		}

		_ = s.appendItemNote(ctx, pbc, "system", store.ItemNote{
			ID: itemID, Kind: "system", Action: "ai_rework_limit", Stage: "review",
			Text: fmt.Sprintf("已完成 %d 轮 AI 自动整改与复审，最新评审仍有待完善项（%s），已停在 STEP 4 拦截验收；可补充要求后继续触发 AI 整改。", maxAutoReworkRounds, summary),
			By:   "system",
		})
	}
}
