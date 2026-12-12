package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/codegen"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

func TestParseCheckAIReviewsJSON(t *testing.T) {
	expected := []domain.Check{
		{ID: "AT-AUTH-01", N: "登录"},
		{ID: "AT-AUTH-02", N: "无证据pass降级"},
		{ID: "AT-INV-01", N: "缺少接口"},
		{ID: "AT-INV-02", N: "遗漏条目"},
	}
	raw := "```json\n" + `[
		{"id":"AT-AUTH-01","verdict":"pass","reason":"已实现登录","evidence":"AuthController.java /api/v1/auth/login"},
		{"id":"AT-AUTH-02","verdict":"pass","reason":"看着像过","evidence":""},
		{"id":"AT-INV-01","verdict":"fail","reason":"缺少催办接口","evidence":"未见 POST /api/v1/invest/urges","bugTitle":"缺少投资催办接口","bugSteps":"后端未实现 POST /api/v1/invest/urges"}
	]` + "\n```"

	got, err := parseCheckAIReviewsJSON(raw, expected, "test-model")
	if err != nil {
		t.Fatalf("parseCheckAIReviewsJSON failed: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 items, got %d", len(got))
	}
	if got[0].Verdict != domain.CheckAIVerdictPass || !strings.Contains(got[0].Evidence, "AuthController") {
		t.Fatalf("AT-AUTH-01 should pass with evidence, got %+v", got[0])
	}
	// 无具体证据的 pass 必须强制降级为 unknown（判不了）
	if got[1].Verdict != domain.CheckAIVerdictUnknown {
		t.Fatalf("AT-AUTH-02 without evidence must downgrade to unknown, got %+v", got[1])
	}
	if got[2].Verdict != domain.CheckAIVerdictFail || got[2].BugTitle != "缺少投资催办接口" {
		t.Fatalf("AT-INV-01 should be fail with bugTitle, got %+v", got[2])
	}
	// 模型漏返回的条目必须补齐为 unknown（判不了）
	if got[3].Verdict != domain.CheckAIVerdictUnknown {
		t.Fatalf("missing AT-INV-02 must default to unknown, got %+v", got[3])
	}
}

func TestVerifyAIReviewAndBatchDecideFlow(t *testing.T) {
	prevHook := onCheckAIReviewDone
	doneCh := make(chan error, 1)
	onCheckAIReviewDone = func(pbc, commit string, done, total int, err error) {
		doneCh <- err
	}
	t.Cleanup(func() { onCheckAIReviewDone = prevHook })

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userMsg := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		var reply string
		if strings.Contains(userMsg, "AT-AUTH-01") {
			reply = `[
				{"id":"AT-AUTH-01","verdict":"pass","reason":"已实现登录","evidence":"AuthController.java /api/v1/auth/login"},
				{"id":"AT-AUTH-02","verdict":"unknown","reason":"外部 OIDC 需实景验证","evidence":"离线沙箱无外部 IdP"}
			]`
		} else {
			reply = `[
				{"id":"AT-INV-01","verdict":"pass","reason":"已落库并通过单测","evidence":"InvestWarningControllerTest.urgePersistedAfterRefresh"},
				{"id":"AT-INV-02","verdict":"fail","reason":"缺少导出接口","evidence":"未见 /api/v1/invest/export","bugTitle":"缺少投资预警导出接口","bugSteps":"需补齐导出接口与单测"}
			]`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "req-verify-ai",
			"model": "mock-verify-model",
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}},
			},
			"usage": map[string]any{"total_tokens": 120},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "mock-verify-model")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model

	ctx := context.Background()
	const pbc = "verify-ai-demo"
	_, err = h.st.Append(ctx, unitsLog, store.FactUnitCreated, "BA", store.Unit{
		ID: pbc, Name: "AI预审演示单元", Kind: string(domain.KindPBC),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.st.Append(ctx, pbc, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.Code, V: "1.0.1", Source: "手工",
		Files: map[string]string{
			"backend/src/main/java/com/gzw/AuthController.java": "class AuthController {}",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	checks := []domain.Check{
		{ID: "AT-AUTH-01", N: "登录分流", G: "未登录", W: "登录", T: "跳转门户", ST: domain.CheckTodo, Commit: "1.0.1"},
		{ID: "AT-AUTH-02", N: "外部 OIDC", G: "配置 OIDC", W: "回调", T: "换取令牌", ST: domain.CheckTodo, Commit: "1.0.1"},
		{ID: "AT-INV-01", N: "预警催办", G: "超期", W: "催办", T: "落库", ST: domain.CheckTodo, Commit: "1.0.1"},
		{ID: "AT-INV-02", N: "导出台账", G: "列表页", W: "点导出", T: "下载 xlsx", ST: domain.CheckTodo, Commit: "1.0.1"},
	}
	_, err = h.st.Append(ctx, pbc, store.FactCommitCreated, "X", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:demo"},
		Checks: checks,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) 启动 AI 协助预审
	resp, body := h.do(t, http.MethodPost, "/api/checks/ai-review?pbc="+pbc, map[string]any{
		"commit": "1.0.1", "group": "all", "onlyTodo": true,
	}, RoleBA)
	if resp.StatusCode != http.StatusAccepted || body["started"] != true {
		t.Fatalf("expected 202 started=true, got %d %v", resp.StatusCode, body)
	}

	select {
	case runErr := <-doneCh:
		if runErr != nil {
			t.Fatalf("AI pre-review failed: %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for AI pre-review")
	}

	// 2) 检查 /api/state 投影包含 4 条三态预审结果
	resp, st := h.do(t, http.MethodGet, "/api/state?pbc="+pbc, nil, RoleBA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state failed: %d", resp.StatusCode)
	}
	revs, _ := st["checkAiReviews"].(map[string]any)
	if len(revs) != 4 {
		t.Fatalf("expected 4 checkAiReviews, got %d: %v", len(revs), revs)
	}
	if revs["AT-AUTH-01"].(map[string]any)["verdict"] != "pass" ||
		revs["AT-AUTH-02"].(map[string]any)["verdict"] != "unknown" ||
		revs["AT-INV-01"].(map[string]any)["verdict"] != "pass" ||
		revs["AT-INV-02"].(map[string]any)["verdict"] != "fail" {
		t.Fatalf("unexpected verdicts: %v", revs)
	}

	// 3) 一键批量采纳 2 条 AI 建议通过的条目
	resp, batchRes := h.do(t, http.MethodPost, "/api/checks/batch-decide?pbc="+pbc, map[string]any{
		"commit": "1.0.1",
		"ids":    []string{"AT-AUTH-01", "AT-INV-01"},
		"st":     "pass",
		"source": "ai_assist",
	}, RoleBA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("batch-decide failed: %d %v", resp.StatusCode, batchRes)
	}
	passedIDs, _ := batchRes["passed"].([]any)
	if len(passedIDs) != 2 {
		t.Fatalf("expected 2 passed ids, got %v", batchRes)
	}

	// 4) 核对账本投影：2 条已变 pass，其余 2 条仍为 todo
	facts, err := h.st.Load(ctx, pbc)
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.Project(pbc, facts)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]string{}
	for _, ck := range view.Checks {
		byID[ck.ID] = ck.ST
	}
	if byID["AT-AUTH-01"] != domain.CheckPass || byID["AT-INV-01"] != domain.CheckPass ||
		byID["AT-AUTH-02"] != domain.CheckTodo || byID["AT-INV-02"] != domain.CheckTodo {
		t.Fatalf("unexpected check statuses after batch-decide: %v", byID)
	}

	// 5) 拒绝非 pass 的批量判定与错提交号
	if resp, _ := h.do(t, http.MethodPost, "/api/checks/batch-decide?pbc="+pbc, map[string]any{
		"commit": "1.0.1", "ids": []string{"AT-INV-02"}, "st": "fail",
	}, RoleBA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for batch fail, got %d", resp.StatusCode)
	}
	if resp, _ := h.do(t, http.MethodPost, "/api/checks/batch-decide?pbc="+pbc, map[string]any{
		"commit": "1.0.99", "ids": []string{"AT-AUTH-02"}, "st": "pass",
	}, RoleBA); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for stale commit, got %d", resp.StatusCode)
	}
}

func TestBuildVerifyAIEvidencePackIncludesOutlineAndTailMatch(t *testing.T) {
	longJS := buildLongWebAppJSFixture()
	v := &store.View{
		PBC:  "pbc02-project-review",
		Name: "项目评审服务",
		Kind: string(domain.KindPBC),
		Commits: []domain.Commit{{
			No:     "1.0.3",
			Tree:   domain.Tree{domain.Code: "1.0.3"},
			Digest: "sha256:verifytail",
		}},
		Versions: map[domain.Artifact][]domain.Version{
			domain.Code: {{
				T: domain.Code, V: "1.0.3", Source: domain.SourceManual,
				Files: map[string]string{
					"go.mod":     "module pbc02\n\ngo 1.24\n",
					"web/app.js": longJS,
				},
			}},
		},
	}
	checks := []domain.Check{{
		ID: "AT-EMPTY-01",
		N:  "空态区分全库为空与筛选无结果",
		G:  "用户进入评审列表",
		W:  "筛选结果为空触发 renderEmpty",
		T:  "展示 libraryTotal 空态文案与重置筛选按钮",
	}}
	pack := buildVerifyAIEvidencePack(v, "1.0.3", checks...)
	for _, want := range []string{
		"【代码符号大纲（按行号索引）】",
		"L518 function renderEmpty()",
		"function renderEmpty(libraryTotal",
	} {
		if !strings.Contains(pack, want) {
			t.Fatalf("buildVerifyAIEvidencePack 缺少 %q，实际：\n%s", want, pack)
		}
	}
}

func TestDetectDataPersistenceRisks_DetectsHighRiskPatterns(t *testing.T) {
	files := map[string]string{
		"backend/src/main/resources/application.yml": `spring:
  datasource:
    url: ${DM_JDBC_URL:jdbc:h2:mem:supervision;MODE=Oracle}
`,
		"backend/src/main/resources/application-prod.properties": `spring.datasource.url=jdbc:h2:file:${java.io.tmpdir}/supervision-db;MODE=Oracle
`,
		"backend/src/main/resources/application-sit.yml": `spring:
  datasource:
    url: jdbc:h2:file:/tmp/supervision-sit;MODE=Oracle
`,
		"backend/src/main/resources/db/migration/common/V002__story.sql": `-- 安全注释：禁止 DROP TABLE inv_record;
/* 多行注释：
   TRUNCATE TABLE sys_audit_log;
*/
DROP TABLE IF EXISTS inv_record;
TRUNCATE TABLE sys_audit_log;
`,
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java": `package com.gzw.supervision.runtime;
import java.util.*;
public class RuntimeStateController {
  private Map<String, Object> parseJson(String raw) {
    try {
      return mapper.readValue(raw, new TypeReference<>() {});
    } catch (Exception ex) {
      return new LinkedHashMap<>();
    }
  }
}
`,
		"backend/src/main/java/com/gzw/supervision/runtime/BadStateStore.java": `package com.gzw.supervision.runtime;
import java.nio.file.*;
import java.util.*;
public class BadStateStore {
  public Map<String, Object> load(Path stateFile, String raw) {
    try {
      return objectMapper.readValue(raw, Map.class);
    } catch (JsonProcessingException ex) {
      Files.deleteIfExists(stateFile);
      return Collections.emptyMap();
    }
  }
}
`,
		"src/filestore/bad_store.ts": `export function parseSnapshot(raw: string) {
  try {
    return JSON.parse(raw);
  } catch (err) {
    return {};
  }
}
`,
		"internal/filestore/wipe.go": `package filestore
import "os"
func resetState(stateFile string) error {
	return os.WriteFile(stateFile, []byte("{}"), 0o600)
}
`,
		// 名称以 test.java 小写结尾的业务文件（非 *Test.java）仍应被扫描，避免大小写误排除。
		"backend/src/main/java/com/gzw/supervision/Contest.java": `package com.gzw.supervision;
public class Contest {
  static final String URL = "jdbc:h2:mem:contest";
}
`,
	}

	risks := DetectDataPersistenceRisks(files)
	hasRule := func(file, rule string) bool {
		for _, r := range risks {
			if r.File == file && r.Rule == rule {
				return true
			}
		}
		return false
	}

	wantPairs := [][2]string{
		{"backend/src/main/resources/application.yml", DataRiskH2InMemory},
		{"backend/src/main/resources/application-prod.properties", DataRiskEphemeralTmpPath},
		{"backend/src/main/resources/application-sit.yml", DataRiskEphemeralTmpPath},
		{"backend/src/main/resources/db/migration/common/V002__story.sql", DataRiskDestructiveDDL},
		{"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java", DataRiskSilentDeserializationReturn},
		{"backend/src/main/java/com/gzw/supervision/runtime/BadStateStore.java", DataRiskSilentDeserializationReturn},
		{"backend/src/main/java/com/gzw/supervision/runtime/BadStateStore.java", DataRiskUnconditionalWipe},
		{"src/filestore/bad_store.ts", DataRiskSilentDeserializationReturn},
		{"internal/filestore/wipe.go", DataRiskUnconditionalWipe},
		{"backend/src/main/java/com/gzw/supervision/Contest.java", DataRiskH2InMemory},
	}
	for _, wp := range wantPairs {
		if !hasRule(wp[0], wp[1]) {
			t.Fatalf("期望检出 (%s, %s)，实际结果：%+v", wp[0], wp[1], risks)
		}
	}

	// V002__story.sql 中注释里的 DROP/TRUNCATE 不得误报，真实第 5、6 行均应精确落行号。
	ddlLines := map[int]bool{}
	for _, r := range risks {
		if r.File == "backend/src/main/resources/db/migration/common/V002__story.sql" && r.Rule == DataRiskDestructiveDDL {
			ddlLines[r.Line] = true
		}
	}
	if !ddlLines[5] || !ddlLines[6] || ddlLines[1] || ddlLines[3] {
		t.Fatalf("V002__story.sql 仅应命中真实 DDL 第 5/6 行而非注释行，实际行号：%v", ddlLines)
	}
}

func TestDetectDataPersistenceRisks_ExcludesTestsCommentsAndCompliantCode(t *testing.T) {
	files := map[string]string{
		// 各类测试文件：即便含 jdbc:h2:mem: / /tmp / DROP TABLE 也不得误报
		"backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java": `package com.gzw.supervision;
@SpringBootTest(properties = {"spring.datasource.url=jdbc:h2:mem:test;MODE=Oracle"})
class SupervisionApplicationTest {
  void clean() { jdbc.execute("DROP TABLE inv_record"); }
}
`,
		"backend/src/test/resources/application.yml": `spring:
  datasource:
    url: jdbc:h2:mem:testdb
`,
		"src/test/java/SampleHelper.java": `class SampleHelper { String u = "jdbc:h2:file:/tmp/test"; }`,
		"internal/store/store_test.go": `package store
func TestDrop() { _ = "DROP TABLE foo"; _ = "/tmp/test.db" }
`,
		"src/store.test.ts": `const sql = "TRUNCATE TABLE items"; const u = "jdbc:h2:mem:x";`,
		"test/persist.spec.js": `const sql = "DROP TABLE items";`,
		"README.md":            `严禁使用 jdbc:h2:mem:、${java.io.tmpdir} 或 DROP TABLE 清表。`,

		// 合规的生产配置与三技术栈代码
		"backend/src/main/resources/application.yml": `# 严禁使用 jdbc:h2:mem: 或 ${java.io.tmpdir} 或 /tmp/
spring:
  datasource:
    url: ${DM_JDBC_URL:jdbc:h2:file:${I3_SPEC_DATA_DIR:${I3_DATA_DIR:./data}}/h2/app;MODE=Oracle;DATABASE_TO_UPPER=false;AUTO_SERVER=FALSE}
server:
  shutdown: graceful
`,
		"backend/src/main/resources/db/migration/common/V002__add_remark.sql": `-- 增量迁移脚本：严禁 DROP TABLE 或 TRUNCATE TABLE
/* 不破坏既有数据 */
CREATE TABLE IF NOT EXISTS inv_urge (id VARCHAR(64) PRIMARY KEY);
ALTER TABLE inv_record ADD COLUMN remark VARCHAR(255);
`,
		"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java": `package com.gzw.supervision.runtime;
public class RuntimeStateController {
  // 严禁 catch 返回空 Map 或 jdbc:h2:mem:
  private Map<String, Object> parseJson(String raw) {
    try {
      return mapper.readValue(raw, new TypeReference<>() {});
    } catch (Exception ex) {
      log.error("反序列化失败，保留数据库原始记录", ex);
      throw new ResponseStatusException(HttpStatus.INTERNAL_SERVER_ERROR, "JSON 解析失败", ex);
    }
  }
}
`,
		"internal/filestore/store.go": `package filestore
import ("encoding/json"; "os"; "path/filepath")
func Load(dir string) (map[string]any, error) {
	// 严禁 DROP TABLE / /tmp/
	raw, err := os.ReadFile(filepath.Join(dir, "bootstrap_meta.json"))
	if err != nil { return nil, err }
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil { return nil, err }
	return out, nil
}
`,
		"src/filestore/store.ts": `import { readFile, rm, writeFile, rename } from 'node:fs/promises';
export async function loadMeta(metaPath: string) {
  try {
    const raw = await readFile(metaPath, 'utf8');
    return JSON.parse(raw);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') {
      return {};
    }
    throw err;
  }
}
export async function atomicWrite(metaPath: string, data: string) {
  const tmpPath = metaPath + '.tmp';
  await writeFile(tmpPath, data);
  try {
    await rename(tmpPath, metaPath);
  } catch (err) {
    await rm(tmpPath, { force: true });
    throw err;
  }
}
`,
	}

	if risks := DetectDataPersistenceRisks(files); len(risks) != 0 {
		t.Fatalf("测试文件、注释与合规代码不应触发误报，实际检出：%+v", risks)
	}

	// 真实 codegen.JavaVueFiles 基线中已完成 Wave 1 #IL29WL 加固的文件（application.yml、V001、RuntimeStateController、SchemaMigrationRunner、测试类）必须零误报
	scaffoldMap := map[string]string{}
	for _, f := range codegen.JavaVueFiles(codegen.Spec{
		UnitID:   "pbc-supervision",
		UnitName: "国资监管演示",
		Kind:     string(domain.KindPBC),
		Title:    "基线验收",
	}) {
		scaffoldMap[f.Path] = f.Content
	}
	for _, r := range DetectDataPersistenceRisks(scaffoldMap) {
		switch r.File {
		case "backend/src/main/resources/application.yml",
			"backend/src/main/resources/db/migration/common/V001__init_schema.sql",
			"backend/src/main/java/com/gzw/supervision/runtime/RuntimeStateController.java",
			"backend/src/main/java/com/gzw/supervision/common/SchemaMigrationRunner.java",
			"backend/src/test/java/com/gzw/supervision/SupervisionApplicationTest.java":
			t.Fatalf("已加固的 Java+Vue 基线文件 %s 不应触发误报，实际检出：%+v", r.File, r)
		}
	}
}

func TestVerifyAIInjectsPersistenceRisksIntoEvidenceAndResponse(t *testing.T) {
	// 1) verifyCheckAIInstruction 必须含跨版本数据保留红线
	for _, want := range []string{"跨版本数据保留红线", "静态数据持久化风险扫描", "jdbc:h2:mem:", "DROP TABLE", "TRUNCATE TABLE"} {
		if !strings.Contains(verifyCheckAIInstruction, want) {
			t.Fatalf("verifyCheckAIInstruction 缺少 %q", want)
		}
	}

	// 2) buildVerifyAIEvidencePack 必须注入高危静态风险并优先摘录命中文件
	v := &store.View{
		PBC:  "pbc-risk-verify",
		Name: "持久化风险验证单元",
		Kind: string(domain.KindPBC),
		Commits: []domain.Commit{{
			No: "1.0.2", Tree: domain.Tree{domain.Code: "1.0.2"}, Digest: "sha256:risk",
		}},
		Versions: map[domain.Artifact][]domain.Version{
			domain.Code: {{
				T: domain.Code, V: "1.0.2", Source: domain.SourceManual,
				Files: map[string]string{
					"backend/src/main/resources/application.yml": "spring:\n  datasource:\n    url: jdbc:h2:mem:bad_prod\n",
				},
			}},
		},
	}
	pack := buildVerifyAIEvidencePack(v, "1.0.2", domain.Check{ID: "AT-DATA-01", N: "升级后数据保留"})
	for _, want := range []string{
		"【静态数据持久化风险扫描（高危阻断门禁，共 1 项）】",
		DataRiskH2InMemory,
		"backend/src/main/resources/application.yml:L3",
		"changes_requested",
		"--- 源码：backend/src/main/resources/application.yml ---",
	} {
		if !strings.Contains(pack, want) {
			t.Fatalf("buildVerifyAIEvidencePack 缺少 %q，实际：\n%s", want, pack)
		}
	}

	// 3) POST /api/checks/ai-review 返回体应携带 persistenceRisks 供交付检查展示
	prevHook := onCheckAIReviewDone
	doneCh := make(chan error, 1)
	onCheckAIReviewDone = func(pbc, commit string, done, total int, err error) {
		doneCh <- err
	}
	t.Cleanup(func() { onCheckAIReviewDone = prevHook })

	var capturedPrompt string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if m.Role == "user" {
				capturedPrompt = m.Content
			}
		}
		reply := `[{"id":"AT-DATA-01","verdict":"fail","reason":"命中 jdbc:h2:mem: 高危数据丢失风险","evidence":"application.yml:L3","bugTitle":"禁止生产配置使用 jdbc:h2:mem:","bugSteps":"将 application.yml 改为持久化路径"}]`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "req-risk", "model": "mock-model",
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}}},
		})
	}))
	defer mockLLM.Close()

	h := newHarness(t)
	model, err := agentexec.NewChatModel(mockLLM.URL, "test-key", "mock-model")
	if err != nil {
		t.Fatal(err)
	}
	h.bff.WorkerModel = model
	ctx := context.Background()
	const pbc = "verify-risk-unit"
	_, _ = h.st.Append(ctx, unitsLog, store.FactUnitCreated, "BA", store.Unit{ID: pbc, Name: "风险单元", Kind: string(domain.KindPBC)})
	_, _ = h.st.Append(ctx, pbc, store.FactArtifactDrafted, "BA", domain.Version{
		T: domain.Code, V: "1.0.1", Source: domain.SourceManual,
		Files: map[string]string{
			"backend/src/main/resources/application.yml": "spring:\n  datasource:\n    url: jdbc:h2:file:${java.io.tmpdir}/bad\n",
		},
	})
	_, _ = h.st.Append(ctx, pbc, store.FactCommitCreated, "X", store.CommitCreated{
		Commit: domain.Commit{No: "1.0.1", Tree: domain.Tree{domain.Code: "1.0.1"}, Digest: "sha256:r1"},
		Checks: []domain.Check{{ID: "AT-DATA-01", N: "跨版本数据保留", ST: domain.CheckTodo, Commit: "1.0.1"}},
	})

	resp, body := h.do(t, http.MethodPost, "/api/checks/ai-review?pbc="+pbc, map[string]any{"commit": "1.0.1"}, RoleBA)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %v", resp.StatusCode, body)
	}
	risksAny, ok := body["persistenceRisks"].([]any)
	if !ok || len(risksAny) != 1 {
		t.Fatalf("checkAIReview 响应应包含 1 条 persistenceRisks，实际：%v", body)
	}
	select {
	case runErr := <-doneCh:
		if runErr != nil {
			t.Fatalf("runCheckAIReviewAsync failed: %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for checkAIReview")
	}
	if !strings.Contains(capturedPrompt, DataRiskEphemeralTmpPath) {
		t.Fatalf("发给 AI 预审模型的 prompt 应包含静态持久化风险，实际：\n%s", capturedPrompt)
	}
}
