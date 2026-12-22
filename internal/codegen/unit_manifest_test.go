package codegen

import (
	"strings"
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

func TestUnitPackageManifestParseAndRender(t *testing.T) {
	raw := `{
  "schemaVersion": 1,
  "unit": " archives ",
  "units": {
    "notice": ["org.qa.archives.notice.", "org.qa.archives.notice"],
    "archives": ["org.qa.archives.archive/"]
  },
  "shared": ["org.qa.archives.audit.", "org.qa.archives.audit"]
}`
	m, err := ParseUnitPackageManifest(raw)
	if err != nil {
		t.Fatalf("合法映射应解析成功：%v", err)
	}
	if m.Unit != "archives" || len(m.Units["archives"]) != 1 || m.Units["archives"][0] != "org.qa.archives.archive" {
		t.Fatalf("规范化结果不符合预期：%+v", m)
	}
	if len(m.Units["notice"]) != 1 || m.Units["notice"][0] != "org.qa.archives.notice" {
		t.Fatalf("应去重并去掉末尾点号：%+v", m.Units["notice"])
	}
	if len(m.Shared) != 1 || m.Shared[0] != "org.qa.archives.audit" {
		t.Fatalf("shared 应去重并规范化：%+v", m.Shared)
	}
	rendered1, err := RenderUnitPackageManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	rendered2, err := RenderUnitPackageManifest(m)
	if err != nil || rendered1 != rendered2 {
		t.Fatalf("渲染结果必须确定性一致：%v", err)
	}

	badCases := map[string]string{
		"空文本":      "   ",
		"非法JSON":   "{broken",
		"尾随垃圾":     `{"units":{"a":["i3/a"]}} trailing`,
		"不支持版本":    `{"schemaVersion":2,"units":{"a":["i3/a"]}}`,
		"空映射":      `{"schemaVersion":1,"units":{}}`,
		"空单元名":     `{"schemaVersion":1,"units":{" ":["i3/a"]}}`,
		"空包列表":     `{"schemaVersion":1,"units":{"a":["", "..."]}}`,
		"包路径含空白":   `{"schemaVersion":1,"units":{"a":["org.qa. bad"]}}`,
		"跨单元包冲突":   `{"schemaVersion":1,"units":{"a":["org.qa.x"],"b":["org.qa.x."]}}`,
		"单元与公共包冲突": `{"schemaVersion":1,"units":{"a":["org.qa.x"]},"shared":["org.qa.x"]}`,
	}
	for name, body := range badCases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseUnitPackageManifest(body); err == nil {
				t.Fatalf("%s 必须返回解析错误", name)
			}
		})
	}
}

// 验收标准 1 + 2：有工程级 i3-units.json 映射时，新增公共模块名（不在历史白名单内）不得误报。
func TestCrossUnitExplicitManifestAllowsNewCommonModulesWithoutWhitelist(t *testing.T) {
	t.Run("Java同根包多单元新增公共模块不误报", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "archives",
			Units: map[string][]string{
				"archives": {"org.qa.archives.archive"},
				"notice":   {"org.qa.archives.notice"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			UnitPackageManifestFile: manifest,
			"backend/src/main/java/org/qa/archives/archive/ArchiveService.java": `package org.qa.archives.archive;

import org.qa.archives.telemetry.AuditTracer;
import org.qa.archives.platform.ClockSupport;
import org.qa.archives.security.TenantGuard;

public class ArchiveService {}
`,
		}
		rep := CheckCrossUnit("archives", nil, files)
		if len(rep.Violations) != 0 {
			t.Fatalf("新增公共模块（telemetry/platform/security）不应误报：%v", rep.Messages())
		}
		if rep.Basis != CrossUnitBasisManifest || rep.Unknown || !rep.OK() {
			t.Fatalf("完整显式映射且无违规应明确给出 manifest 结论：%+v", rep)
		}
		if !strings.Contains(rep.Note, UnitPackageManifestFile) || !strings.Contains(rep.Note, "不依赖包名白名单") {
			t.Fatalf("报告应写明显式映射依据：%s", rep.Note)
		}
	})

	t.Run("V4/V5共享pbc根包新增公共模块不误报", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "vendor",
			Units: map[string][]string{
				"vendor": {"pbc.modules.supplier"},
				"order":  {"pbc.modules.order"},
			},
			Shared: []string{"pbc.infrastructure", "pbc.shared"},
		})
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			UnitPackageManifestFile: manifest,
			"backend/src/main/java/pbc/Application.java": `package pbc;

import pbc.telemetry.MetricsRegistry;
import pbc.shared.exception.ApiErrors;

public class Application {}
`,
			"backend/src/main/java/pbc/modules/supplier/controller/SupplierController.java": `package pbc.modules.supplier.controller;

import pbc.audit.AuditLogger;
import pbc.infrastructure.dapr.Dapr;

public class SupplierController {}
`,
		}
		rep := CheckCrossUnit("vendor", nil, files)
		if len(rep.Violations) != 0 || !rep.OK() {
			t.Fatalf("V4/V5 新增公共模块（telemetry/audit）不应误报：%+v", rep)
		}
	})

	t.Run("Shared更长前缀优先于较宽单元根包", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "notice",
			Units: map[string][]string{
				"archives": {"org.qa.archives"},
				"notice":   {"org.qa.archives.notice"},
			},
			Shared: []string{"org.qa.archives.audit"},
		})
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			UnitPackageManifestFile: manifest,
			"backend/src/main/java/org/qa/archives/notice/NoticeService.java": `package org.qa.archives.notice;

import org.qa.archives.audit.AuditLog;

public class NoticeService {}
`,
		}
		rep := CheckCrossUnit("notice", nil, files)
		if len(rep.Violations) != 0 || !rep.OK() {
			t.Fatalf("Shared 更长前缀应优先判为公共模块：%+v", rep)
		}
	})

	t.Run("Go自定义模块路径与新增公共包不误报", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "fee",
			Units: map[string][]string{
				"fee":    {"github.com/acme/fee"},
				"notice": {"github.com/acme/notice"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			UnitPackageManifestFile: manifest,
			"app/service.go": `package app

import (
	"github.com/acme/fee/domain"
	"github.com/acme/telemetry/trace"
	"github.com/acme/feedback/helper"
)

var _ = domain.ID
var _ = trace.Start
var _ = helper.OK
`,
		}
		rep := CheckCrossUnit("fee", nil, files)
		if len(rep.Violations) != 0 || !rep.OK() {
			t.Fatalf("Go 新增公共包与相似前缀包不应误报：%+v", rep)
		}
	})
}

// 验收标准 1 + 3：真引用别的单元包仍准确拦截并点名来源、引用路径与目标单元（含多包映射、历史白名单同名单元与内部包）。
func TestCrossUnitExplicitManifestBlocksAndNamesRealViolations(t *testing.T) {
	t.Run("Java拦截未声明跨单元引用并点名来源与目标单元（含历史白名单同名单元invest）", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "fee",
			Units: map[string][]string{
				"fee":    {"com.gzw.supervision.fee"},
				"invest": {"com.gzw.supervision.invest"},
				"notice": {"com.gzw.supervision.notice"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		srcPath := "backend/src/main/java/com/gzw/supervision/fee/FeeService.java"
		files := map[string]string{
			UnitPackageManifestFile: manifest,
			srcPath: `package com.gzw.supervision.fee;

import com.gzw.supervision.invest.InvestRepository;
import static com.gzw.supervision.notice.NoticeHelper.send;
import com.gzw.supervision.noticeable.SafeUtil;
/*
import com.gzw.supervision.notice.CommentedOut;
*/
public class FeeService {}
`,
		}
		rep := CheckCrossUnit("fee", nil, files)
		if rep.OK() || len(rep.Violations) != 2 {
			t.Fatalf("应精确拦住 invest 与 notice 两条跨单元引用（跳过前缀相似与块注释），实际：%+v", rep)
		}
		seenTarget := map[string]CrossUnitViolation{}
		for _, v := range rep.Violations {
			seenTarget[v.TargetUnit] = v
			if v.Source != srcPath {
				t.Fatalf("违规记录应点名来源文件 %s，实际 %+v", srcPath, v)
			}
			if !strings.Contains(v.Message, srcPath) || !strings.Contains(v.Message, v.TargetUnit) {
				t.Fatalf("违规文案应点名来源与目标单元：%s", v.Message)
			}
		}
		if _, ok := seenTarget["invest"]; !ok {
			t.Fatalf("显式映射不再依赖历史白名单，invest 单元应被拦住：%+v", rep.Violations)
		}
		if _, ok := seenTarget["notice"]; !ok {
			t.Fatalf("import static 跨单元引用应被拦住：%+v", rep.Violations)
		}
	})

	t.Run("V4/V5多单元与多包映射跨单元拦截", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "pm",
			Units: map[string][]string{
				"pm":    {"pbc.modules.project", "pbc.modules.member"},
				"order": {"pbc.modules.order", "pbc.modules.fulfillment"},
			},
			Shared: []string{"pbc.infrastructure", "pbc.shared"},
		})
		if err != nil {
			t.Fatal(err)
		}
		srcPath := "backend/src/main/java/pbc/modules/project/service/ProjectService.java"
		files := map[string]string{
			UnitPackageManifestFile: manifest,
			srcPath: `package pbc.modules.project.service;

import pbc.modules.member.domain.Member;
import pbc.modules.fulfillment.service.ShipService;

public class ProjectService {}
`,
		}
		rep := CheckCrossUnit("pm", nil, files)
		if len(rep.Violations) != 1 || rep.Violations[0].TargetUnit != "order" || rep.Violations[0].Source != srcPath {
			t.Fatalf("本单元多包放行、其它单元第二个包必须拦截并点名 order：%+v", rep)
		}
	})

	t.Run("已声明依赖放行公开包但始终拦截内部包（Go与Java双语）", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "fee",
			Units: map[string][]string{
				"fee":    {"github.com/acme/fee", "org.qa.archives.fee"},
				"notice": {"github.com/acme/notice", "org.qa.archives.notice"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		deps := []domain.ADDependency{{Unit: "notice", Kind: domain.ADDepEvent, Ref: "notice.sent"}}

		clean := map[string]string{
			UnitPackageManifestFile: manifest,
			"app/notify.go":         "package app\n\nimport \"github.com/acme/notice/client\"\n",
			"backend/src/main/java/org/qa/archives/fee/Notify.java": "package org.qa.archives.fee;\nimport org.qa.archives.notice.api.NoticeFacade;\npublic class Notify {}\n",
		}
		if rep := CheckCrossUnit("fee", deps, clean); len(rep.Violations) != 0 || !rep.OK() {
			t.Fatalf("已声明依赖的公开包应放行：%+v", rep)
		}

		leaked := map[string]string{
			UnitPackageManifestFile: manifest,
			"app/leak.go":           "package app\n\nimport \"github.com/acme/notice/internal/db\"\n",
			"backend/src/main/java/org/qa/archives/fee/Leak.java": "package org.qa.archives.fee;\nimport org.qa.archives.notice.internal.SecretRepo;\npublic class Leak {}\n",
		}
		rep := CheckCrossUnit("fee", deps, leaked)
		if len(rep.Violations) != 2 {
			t.Fatalf("Go 与 Java 内部包即使已声明依赖也必须拦截：%+v", rep)
		}
		for _, v := range rep.Violations {
			if !v.Internal || v.TargetUnit != "notice" || !strings.Contains(v.Message, "内部包") {
				t.Fatalf("应标明内部包违规并点名 notice：%+v", v)
			}
		}
	})
}

// 验收标准 4：无映射既有工程保持兼容（历史白名单保留），且报告必须写明判定依据与「判不了」，不默默判绿。
func TestCrossUnitLegacyWithoutManifestKeepsCompatAndStatesUnknown(t *testing.T) {
	files := map[string]string{
		"backend/src/main/java/com/gzw/supervision/domain/Bill.java": `package com.gzw.supervision.domain;

import com.gzw.supervision.common.DecimalJsonConfig;
import com.gzw.supervision.invest.InvestRepository;

public class Bill {}
`,
	}
	rep := CheckCrossUnit("fee", nil, files)
	if len(rep.Violations) != 0 {
		t.Fatalf("无映射既有工程应保留历史白名单兼容（common/invest 不拦截）：%+v", rep)
	}
	if rep.Basis != CrossUnitBasisLegacy || !rep.Unknown || rep.OK() {
		t.Fatalf("无映射工程不能默默判绿，必须标 legacy + Unknown=true：%+v", rep)
	}
	if !strings.Contains(rep.Note, UnitPackageManifestFile) || !strings.Contains(rep.Note, "判不了") {
		t.Fatalf("报告须写明缺少映射与判不了：%s", rep.Note)
	}

	ApplyCrossUnitNote(files, rep)
	note := files["README.cross-unit.md"]
	if !strings.Contains(note, "兼容启发式") || !strings.Contains(note, "判不了") {
		t.Fatalf("交付说明须写清判定依据与判不了：%s", note)
	}

	// 无映射既有工程中，已知形状的跨单元违规仍须拦截。
	files["backend/src/main/java/com/gzw/supervision/domain/Leak.java"] = "package com.gzw.supervision.domain;\nimport com.gzw.supervision.ghost.Repo;\npublic class Leak {}\n"
	repWithLeak := CheckCrossUnit("fee", nil, files)
	if len(repWithLeak.Violations) != 1 || repWithLeak.Violations[0].TargetUnit != "ghost" || !repWithLeak.Unknown {
		t.Fatalf("无映射既有工程仍应拦截已知形状违规并保留 Unknown 依据：%+v", repWithLeak)
	}
}

func TestCrossUnitInvalidOrIncompleteManifestStatesUnknown(t *testing.T) {
	t.Run("损坏JSON不判绿且兜底拦截已知违规", func(t *testing.T) {
		files := map[string]string{
			UnitPackageManifestFile: "{corrupt",
			"domain/leak.go":        "package domain\n\nimport \"i3/notice/internal/db\"\n",
		}
		rep := CheckCrossUnit("fee", nil, files)
		if rep.Basis != CrossUnitBasisUnknown || !rep.Unknown || rep.OK() {
			t.Fatalf("损坏映射必须标 unknown + Unknown=true：%+v", rep)
		}
		if !strings.Contains(rep.Note, "判不了") || !strings.Contains(rep.Note, "不是合法 JSON") {
			t.Fatalf("说明应点出解析失败与判不了：%s", rep.Note)
		}
		if len(rep.Violations) != 1 || rep.Violations[0].TargetUnit != "notice" {
			t.Fatalf("损坏映射时仍应通过兼容启发式兜底拦截明显跨单元内部包：%+v", rep)
		}
	})

	t.Run("仅单单元映射时不误报新公共模块但报告判不了", func(t *testing.T) {
		manifest, err := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "vendor",
			Units:         map[string][]string{"vendor": {"pbc.modules.supplier"}},
			Shared:        []string{"pbc.infrastructure", "pbc.shared"},
		})
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			UnitPackageManifestFile:                      manifest,
			"backend/src/main/java/pbc/Application.java": "package pbc;\nimport pbc.telemetry.Metrics;\npublic class Application {}\n",
		}
		rep := CheckCrossUnit("vendor", nil, files)
		if len(rep.Violations) != 0 {
			t.Fatalf("单单元映射下新公共模块不应误报：%v", rep.Messages())
		}
		if rep.Basis != CrossUnitBasisManifest || !rep.Unknown || rep.OK() {
			t.Fatalf("缺少其它单元映射时不能判绿，应标 Unknown=true：%+v", rep)
		}
		if !strings.Contains(rep.Note, "判不了") {
			t.Fatalf("报告应说明未登记其它单元导致判不了：%s", rep.Note)
		}
	})

	t.Run("无源码文件时判不了", func(t *testing.T) {
		manifest, _ := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Unit:          "fee",
			Units:         map[string][]string{"fee": {"i3/fee"}, "notice": {"i3/notice"}},
		})
		rep := CheckCrossUnit("fee", nil, map[string]string{UnitPackageManifestFile: manifest, "README.md": "# doc\n"})
		if !rep.Unknown || rep.OK() || !strings.Contains(rep.Note, "判不了") {
			t.Fatalf("无源码可扫时不能判绿：%+v", rep)
		}
	})

	t.Run("映射缺少当前单元时拦截已登记单元但标判不了", func(t *testing.T) {
		manifest, _ := RenderUnitPackageManifest(UnitPackageManifest{
			SchemaVersion: 1,
			Units:         map[string][]string{"notice": {"org.qa.archives.notice"}},
		})
		files := map[string]string{
			UnitPackageManifestFile:                                manifest,
			"backend/src/main/java/org/qa/archives/archive/A.java": "package org.qa.archives.archive;\nimport org.qa.archives.notice.NoticeRepo;\npublic class A {}\n",
		}
		rep := CheckCrossUnit("archives", nil, files)
		if len(rep.Violations) != 1 || rep.Violations[0].TargetUnit != "notice" {
			t.Fatalf("已登记单元违规仍应拦截：%+v", rep)
		}
		if !rep.Unknown || !strings.Contains(rep.Note, "缺少当前单元") {
			t.Fatalf("缺少当前单元映射应标 Unknown 并说明原因：%+v", rep)
		}
	})
}

func TestCheckCrossUnitADWithManifest(t *testing.T) {
	m := &UnitPackageManifest{
		SchemaVersion: 1,
		Unit:          "fee",
		Units: map[string][]string{
			"fee":    {"com.gzw.supervision.fee"},
			"invest": {"com.gzw.supervision.invest"},
		},
	}
	adCommon := "# AD\n```java\nimport com.gzw.supervision.telemetry.AuditLog;\n```\n"
	rep := CheckCrossUnitAD("fee", nil, adCommon, m)
	if len(rep.Violations) != 0 || rep.Unknown || !rep.OK() {
		t.Fatalf("AD 正文按显式映射不应误报新增公共模块：%+v", rep)
	}

	adLeak := "# AD\n```java\nimport com.gzw.supervision.invest.InvestRepository;\n```\n"
	repLeak := CheckCrossUnitAD("fee", nil, adLeak, m)
	if len(repLeak.Violations) != 1 || repLeak.Violations[0].TargetUnit != "invest" || repLeak.Violations[0].Source != "AD 正文" {
		t.Fatalf("AD 正文按显式映射应拦截并点名 invest：%+v", repLeak)
	}

	// 无映射时回退兼容启发式且标 Unknown。
	repLegacy := CheckCrossUnitAD("fee", nil, adLeak, nil)
	if repLegacy.Basis != CrossUnitBasisLegacy || !repLegacy.Unknown || repLegacy.OK() {
		t.Fatalf("无映射 AD 扫描应标 legacy + Unknown：%+v", repLegacy)
	}
}
