package codegen

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIL2GM8LegacyRework(t *testing.T) {
	const unit = "9.PBC-Legacy"
	source := JavaListSources{Story: "US-12", Title: "档案清单", Accept: []string{"授权账号读取本库档案，空清单有效，未授权拒绝"},
		PRD: "GET /api/archives 从 archive_entry 持久表按档案库查询。", AD: "Java 21 Spring Boot 3 Vue 3 MySQL；Java 根包：org.qa.archives。",
		AT: "库管账号只读取所管库，允许合法空清单；无会话返回 403。", Versions: map[string]string{"prd": "1.0.2", "ad": "1.0.2", "proto": "1.0.2", "at": "1.0.2"},
		Prototype: `<h1>档案清单</h1><table><tr><th>编号</th><th>标题</th></tr></table><script>const sample=['prototype-only'];</script>`,
	}
	plan := JavaListPlan{Story: source.Story, Title: source.Title, Route: "/api/archives", Table: "archive_entry", Key: "id",
		Columns: []JavaListColumn{{Name: "id", Label: "编号", Type: "text"}, {Name: "title", Label: "标题", Type: "text"}, {Name: "vault", Type: "text"}},
		Roles:   map[string]string{"reader": "vault"}, Rows: []map[string]string{{"id": "A1", "title": "合成档案", "vault": "V1"}},
		Cases: []JavaListCase{{AC: 1, Role: "reader", Scope: "V1", Status: 200, IDs: []string{"A1"}},
			{AC: 1, Role: "reader", Scope: "V2", Status: 200, IDs: []string{}}, {AC: 1, Status: 403, IDs: []string{}}},
	}
	original := map[string]string{}
	for _, f := range legacyJavaVueFiles(Spec{UnitID: unit, Title: source.Title, ADText: source.AD, Accept: source.Accept, ProtoHTML: source.Prototype}) {
		original[f.Path] = f.Content
	}
	untouched, retained, err := JavaStoryFiles(unit, source, plan, JavaStoryBase{Files: original, LegacyOrigin: original})
	if err != nil {
		t.Fatal(err)
	}
	if untouched[legacyJavaMigration] != original[legacyJavaMigration] || len(retained) != 1 || retained[0] != legacyJavaMigration {
		t.Fatalf("历史迁移应用原字节并明确报告：%v", retained)
	}
	if !strings.Contains(untouched[javaSourceDir+"org/qa/archives/common/DecimalJsonConfig.java"], "package org.qa.archives.common;") ||
		!strings.Contains(untouched["backend/pom.xml"], "org.qa.archives.Application") {
		t.Fatal("缺少 AD 声明的根包或构建入口")
	}
	for name, content := range untouched {
		if name == legacyJavaMigration {
			continue
		}
		if strings.Contains(name, "com/gzw/supervision") || strings.Contains(content, "/api/v1/invest") || strings.Contains(content, "prototype-only") {
			t.Fatalf("清理后仍有可确认的模板业务：%s", name)
		}
	}
	const legal = legacyJavaPrefix + "invest/ApprovedCapitalController.java"
	const custom = legacyJavaPrefix + "common/DecimalJsonConfig.java"
	const legalMigration = javaMigrationDir + "V002__approved_capital.sql"
	modified := maps.Clone(original)
	modified[custom] = original[custom] + "\n// 用户维护的序列化阈值说明\n"
	modified[legalMigration] = "CREATE TABLE IF NOT EXISTS approved_capital (id VARCHAR(64) PRIMARY KEY);\n"
	modified[legal] = `package com.gzw.supervision.invest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;
@RestController class ApprovedCapitalController {
  private final JdbcTemplate jdbc;
  ApprovedCapitalController(JdbcTemplate jdbc) { this.jdbc = jdbc; }
  @GetMapping("/api/approved-capital") Object approved() {
    return jdbc.queryForList("SELECT id FROM approved_capital ORDER BY id", String.class);
  }
}
`
	modified["frontend/index.html"] += "\n<!-- 手写前端标记 -->\n"
	protected, kept, err := JavaStoryFiles(unit, source, plan, JavaStoryBase{Files: modified, LegacyOrigin: original, LegacyDeployed: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{legal, custom, legalMigration, legacyJavaMigration, "frontend/index.html"} {
		if protected[name] != modified[name] {
			t.Fatalf("用户或已交付的文件被替换：%s", name)
		}
	}
	if protected["frontend/stories/index.html"] == "" || len(kept) < 4 {
		t.Fatal("应保留旧入口，同时增加独立清单页并列出未清理文件")
	}
	if _, _, err := JavaStoryFiles(unit, source, plan, JavaStoryBase{Files: modified}); err == nil {
		t.Fatal("无模板来源佐证时不能删改存量文件")
	}
	if _, err := JavaRootPackage(unit, "Java 根包：com.class"); err == nil {
		t.Fatal("保留关键字不能进入 Java 根包")
	}
	if output := os.Getenv("IL2GM8_LEGACY_OUTPUT"); output != "" {
		for directory, files := range map[string]map[string]string{"before": original, "cleaned": untouched, "protected": protected} {
			for name, data := range files {
				target := filepath.Join(output, directory, name)
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
