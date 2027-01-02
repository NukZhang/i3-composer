package domain

import "testing"

func TestResolveUnitStackPriorityAndEdgeCases(t *testing.T) {
	nodePlan := NodeExecutionPlan()
	realGoFiles := map[string]string{
		"go.mod":                    "module example.com/orders\n\ngo 1.24\n",
		"main.go":                   "package main\nimport \"net/http\"\nfunc main() { http.HandleFunc(\"/api/orders\", nil) }\n",
		"internal/server/server.go": "package server\n",
	}
	goScaffoldFiles := map[string]string{
		"go.mod":  "module i3/demo\n\ngo 1.24\n",
		"main.go": "package main\nconst i3ScaffoldHealthScope = \"scaffold\"\nfunc main() {}\n",
	}
	goStubFiles := map[string]string{
		"go.mod":  "module demo\n",
		"main.go": "package main",
	}

	tests := []struct {
		name            string
		in              StackResolveInput
		wantStack       string
		wantSource      string
		wantUnsupported bool
	}{
		// P0: 历史显式 Profile 与演示种子
		{
			name:       "P0 material-inbound Profile 保持 Go",
			in:         StackResolveInput{Profile: ProfileMaterialInbound, ADText: ""},
			wantStack:  UnitStackGo,
			wantSource: StackSourceLegacyProfile,
		},
		{
			name:       "P0 DemoBilling 演示种子保持 Go",
			in:         StackResolveInput{DemoBilling: true, ADText: ""},
			wantStack:  UnitStackGo,
			wantSource: StackSourceLegacyProfile,
		},
		// P1: ExecutionPlan
		{
			name:       "P1 NodeExecutionPlan 判 typescript",
			in:         StackResolveInput{ExecutionPlan: &nodePlan},
			wantStack:  UnitStackTypeScript,
			wantSource: StackSourceExecutionPlan,
		},
		// P4: 空仓且 AD 未指定语言 → 默认企业标准 Java V5
		{
			name:       "P4 空 AD 与空仓默认 Java V5",
			in:         StackResolveInput{},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceDefaultJava,
		},
		{
			name:       "P4 普通业务 AD 未提语言默认 Java V5",
			in:         StackResolveInput{ADText: "# 架构设计\n单模块 HTTP 服务，遵循 DDD 分层与 GinCode 七维规则。"},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceDefaultJava,
		},
		{
			name:       "P4 含 GinCode/MongoDB/logo/go to 等非 Go 词不误判 Go，默认 Java V5",
			in:         StackResolveInput{ADText: "# AD\n按 GinCode 规则设计，展示 logo 图标，go to market 计划，采用 MongoDB 归档文档，不涉及 JavaScript 后端。"},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceDefaultJava,
		},
		{
			name:       "P4 仅写前端 Vue 3 + TypeScript 未指定后端语言，默认 Java V5",
			in:         StackResolveInput{ADText: "# AD\n前端采用 Vue 3 + TypeScript，核心领域包含审批单与台账。"},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceDefaultJava,
		},
		// P2: AD 显式声明 Go（中英文多种常见写法）
		{
			name:       "P2 Go HTTP 服务 + SQLite 持久化（spec_stages_test 真实用例）",
			in:         StackResolveInput{ADText: "# 单元 AD\nGo HTTP 服务 + SQLite 持久化。"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2 中文「后端 Go」",
			in:         StackResolveInput{ADText: "# AD\n后端 Go，数据落盘到 PostgreSQL 16。"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「前端 Vue 3，后端 Go」不因 Vue 3 误判 Java",
			in:         StackResolveInput{ADText: "# AD\n前端 Vue 3 + TypeScript，后端 Go。"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「Go + Gin」",
			in:         StackResolveInput{ADText: "# AD\n服务采用 Go + Gin 实现 REST API。"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「Go 1.24 单模块」",
			in:         StackResolveInput{ADText: "# AD\n采用 Go 1.24 单模块服务与 Dapr State Store。"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「开发语言：Go」",
			in:         StackResolveInput{ADText: "# AD\n开发语言：Go\n持久化：SQLite"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「Golang」",
			in:         StackResolveInput{ADText: "# AD\nBackend implemented in Golang."},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「Go 语言」",
			in:         StackResolveInput{ADText: "# AD\n采用 Go 语言实现业务接口。"},
			wantStack:  UnitStackGo,
			wantSource: StackSourceADExplicit,
		},
		// P2: AD 显式声明 Java（宽口径，不强求版本号）
		{
			name:       "P2「后端采用 Java + MyBatis-Plus」",
			in:         StackResolveInput{ADText: "# AD\n后端采用 Java + MyBatis-Plus 持久层。"},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「Maven 工程」",
			in:         StackResolveInput{ADText: "# AD\n使用 Maven 工程组织后端模块。"},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「Java 21 + Spring Boot 3.3 + Vue 3」",
			in:         StackResolveInput{ADText: "# AD\n前端 Vue 3 + TypeScript，后端 Java 21 + Spring Boot 3.3。"},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceADExplicit,
		},
		// P2: AD 显式声明 TypeScript / Node
		{
			name:       "P2「Node.js 24 + TypeScript」",
			in:         StackResolveInput{ADText: "# AD\n本单元采用 Node.js 24 + TypeScript 实现轻量 REST API。"},
			wantStack:  UnitStackTypeScript,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2「NestJS」",
			in:         StackResolveInput{ADText: "# AD\n后端基于 NestJS 构建。"},
			wantStack:  UnitStackTypeScript,
			wantSource: StackSourceADExplicit,
		},
		// P2: AD 显式声明 Python（标记 Unsupported）
		{
			name:            "P2「Python FastAPI」标记 unsupported",
			in:              StackResolveInput{ADText: "# AD\n后端采用 Python FastAPI 实现推理网关。"},
			wantStack:       UnitStackPython,
			wantSource:      StackSourceADExplicit,
			wantUnsupported: true,
		},
		{
			name:            "P2「Django」识别为 Python 而非 Go",
			in:              StackResolveInput{ADText: "# AD\n采用 Django 构建后台服务。"},
			wantStack:       UnitStackPython,
			wantSource:      StackSourceADExplicit,
			wantUnsupported: true,
		},
		// P3: 存量仓库源码特征保护（100% 保护既有 go.mod）
		{
			name:       "P3 存量业务 go.mod 且 AD 空白必须保持 Go",
			in:         StackResolveInput{ADText: "", ExistingFiles: realGoFiles},
			wantStack:  UnitStackGo,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P3 存量历史生成 Go 脚手架且 AD 未指定语言必须保持 Go",
			in:         StackResolveInput{ADText: "# AD\n通用业务单据管理。", ExistingFiles: goScaffoldFiles},
			wantStack:  UnitStackGo,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P3 存量仅靠轻量路径指纹 go.mod 且 AD 空白必须保持 Go",
			in:         StackResolveInput{ADText: "", ExistingFilePaths: []string{"go.mod"}},
			wantStack:  UnitStackGo,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P3 非脚手架存量业务 go.mod 即使 AD 提及 Java 仍锁定 Go 防止误覆写",
			in:         StackResolveInput{ADText: "# AD\n参考原 Java 系统迁移，后端已上线。", ExistingFiles: realGoFiles},
			wantStack:  UnitStackGo,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P2 显式 Java AD 可纠偏纯 Go 脚手架桩",
			in:         StackResolveInput{ADText: "# AD\n前端 Vue 3，后端 Java 21 + Spring Boot 3.3。", ExistingFiles: goStubFiles},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P2 显式 Java AD 可纠偏带标志的 Go 脚手架",
			in:         StackResolveInput{ADText: "# AD\nJava 21 + Spring Boot 3。", ExistingFiles: goScaffoldFiles},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceADExplicit,
		},
		{
			name:       "P3 存量 backend/pom.xml 判 Java",
			in:         StackResolveInput{ADText: "", ExistingFiles: map[string]string{"backend/pom.xml": "<project/>"}},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P3 存量根目录 pom.xml 判 Java",
			in:         StackResolveInput{ADText: "", ExistingFiles: map[string]string{"pom.xml": "<project/>"}},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P3 存量 pbc.yaml 判 Java",
			in:         StackResolveInput{ADText: "", ExistingFiles: map[string]string{"pbc.yaml": "apiVersion: i3/v1\n"}},
			wantStack:  UnitStackJavaVue,
			wantSource: StackSourceExistingRepo,
		},
		{
			name:       "P3 存量 tsconfig.json 判 TypeScript",
			in:         StackResolveInput{ADText: "", ExistingFiles: map[string]string{"tsconfig.json": "{}", "src/main.ts": "console.log(1)"}},
			wantStack:  UnitStackTypeScript,
			wantSource: StackSourceExistingRepo,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveUnitStack(tt.in)
			if got.Stack != tt.wantStack || got.Source != tt.wantSource || got.Unsupported != tt.wantUnsupported {
				t.Fatalf("ResolveUnitStack() = %+v, want stack=%q source=%q unsupported=%v",
					got, tt.wantStack, tt.wantSource, tt.wantUnsupported)
			}
		})
	}
}

func TestParseDBDialectDefaultsToPostgreSQL(t *testing.T) {
	tests := []struct {
		name     string
		adText   string
		contract *ADContract
		want     string
	}{
		{
			name:   "AD 与契约均未指定数据库默认 PostgreSQL",
			adText: "# AD\n订单审批与台账服务。",
			want:   DBDialectPostgreSQL,
		},
		{
			name:   "AD 显式声明 PostgreSQL 16 返回 postgresql",
			adText: "# AD\n持久化使用 PostgreSQL 16。",
			want:   DBDialectPostgreSQL,
		},
		{
			name:   "AD 显式声明 PG16 返回 postgresql",
			adText: "# AD\n数据库选型：PG16。",
			want:   DBDialectPostgreSQL,
		},
		{
			name:   "AD 显式声明 MySQL 8 返回 mysql",
			adText: "# AD\n数据库采用 MySQL 8.0 持久化。",
			want:   DBDialectMySQL,
		},
		{
			name:   "AD 显式声明 MariaDB 返回 mysql",
			adText: "# AD\n底层数据库使用 MariaDB。",
			want:   DBDialectMySQL,
		},
		{
			name:     "ADContract.Datastores 显式声明 mysql 返回 mysql",
			adText:   "# AD\n业务服务。",
			contract: &ADContract{Datastores: []ADDatastore{{Name: "orders", Kind: "MySQL 8"}}},
			want:     DBDialectMySQL,
		},
		{
			name:     "ADContract.Datastores 显式声明 postgresql 优先于正文",
			adText:   "# AD\n历史系统曾用 MySQL。",
			contract: &ADContract{Datastores: []ADDatastore{{Name: "orders", Kind: "PostgreSQL 16"}}},
			want:     DBDialectPostgreSQL,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseDBDialect(tt.adText, tt.contract); got != tt.want {
				t.Fatalf("ParseDBDialect() = %q, want %q", got, tt.want)
			}
		})
	}
}
