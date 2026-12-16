package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	DSHCodingEngine     = "dsh-debian"
	SpecDraft           = "draft"
	SpecClarification   = "clarification"
	SpecReview          = "review"
	SpecReturned        = "returned"
	SpecApproved        = "approved"
	SpecRunning         = "running"
	SpecVerified        = "verified"
	SpecBlocked         = "blocked"
	SpecFileStorage     = "file"
	SpecDaprStorage     = "dapr"
	SpecMySQLStorage    = "mysql"
	SpecPostgresStorage = "postgres"
	SpecRedisStorage    = "redis"
	SpecSQLiteStorage   = "sqlite"
	SpecGoExecutor      = "go"
)

// IsSupportedSpecStorage 校验规格交付声明的存储类型。
// 除向后兼容的 file（本地目录）外，dapr/mysql/postgres/redis/sqlite 均通过
// Dapr State Store HTTP API 对接后端存储，以便在不同存储组件间零代码切换。
func IsSupportedSpecStorage(storage string) bool {
	switch storage {
	case SpecFileStorage, SpecDaprStorage, SpecMySQLStorage, SpecPostgresStorage, SpecRedisStorage, SpecSQLiteStorage:
		return true
	default:
		return false
	}
}

// ServiceSpec 把可执行的业务规则和人所见的验收场景绑在同一份输入里。
type ServiceSpec struct {
	Entity    string         `json:"entity"`
	Fields    []SpecField    `json:"fields"`
	Scenarios []SpecScenario `json:"scenarios"`
}

type SpecField struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Required *bool    `json:"required"`
	Values   []string `json:"values,omitempty"`
}

type SpecScenario struct {
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Given          string            `json:"given"`
	When           string            `json:"when"`
	Then           string            `json:"then"`
	Action         string            `json:"action"`
	LookupExisting *bool             `json:"lookupExisting,omitempty"`
	Input          map[string]string `json:"input"`
	ExpectedStatus int               `json:"expectedStatus"`
}

type SpecQuestion struct {
	Key    string `json:"key"`
	Prompt string `json:"prompt"`
}

type SpecDocuments struct {
	Spec      string `json:"spec,omitempty"`
	Plan      string `json:"plan,omitempty"`
	DataModel string `json:"dataModel,omitempty"`
	Contracts string `json:"contracts,omitempty"`
	Tasks     string `json:"tasks,omitempty"`
}

// CodingRun 固定批准后的执行器与输入摘要，后续工具结果只补在这一轮。
type CodingRun struct {
	Engine    string `json:"engine"`
	DesignSHA string `json:"designSha"`
	Model     string `json:"model,omitempty"`
	Version   string `json:"version,omitempty"`
	Session   string `json:"session,omitempty"`
	Sandbox   string `json:"sandbox,omitempty"`
}

func (d SpecDocuments) Digest() string {
	data, _ := json.Marshal(d)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

type SpecTrace struct {
	ID             string `json:"id"`
	Task           string `json:"task"`
	Implementation string `json:"implementation"`
	Test           string `json:"test"`
	Result         string `json:"result,omitempty"`
}

// SpecDelivery 是工作项当前的规格轮次。版本同时绑定人在何时决定了什么和机器读了哪版。
type SpecDelivery struct {
	Round            int            `json:"round"`
	Revision         int            `json:"revision"`
	Stage            string         `json:"stage"`
	Spec             ServiceSpec    `json:"spec"`
	Questions        []SpecQuestion `json:"questions,omitempty"`
	Docs             SpecDocuments  `json:"docs"`
	Trace            []SpecTrace    `json:"trace,omitempty"`
	Executor         string         `json:"executor,omitempty"`
	Stack            string         `json:"stack,omitempty"`
	Execution        *ExecutionPlan `json:"execution,omitempty"`
	Storage          string         `json:"storage,omitempty"`
	Architecture     string         `json:"architecture,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	BaseCommit       string         `json:"baseCommit,omitempty"`
	CodeChange       *CodeChange    `json:"codeChange,omitempty"`
	Commit           string         `json:"commit,omitempty"`
	Instance         string         `json:"instance,omitempty"`
	ApprovedBy       string         `json:"approvedBy,omitempty"`
	ApprovedRevision int            `json:"approvedRevision,omitempty"`
	Coding           *CodingRun     `json:"coding,omitempty"`
	SpecSHA          string         `json:"specSha,omitempty"`
	PlanSHA          string         `json:"planSha,omitempty"`
	Tree             Tree           `json:"tree,omitempty"`
}

var specFieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
var specScenarioID = regexp.MustCompile(`^AC-[0-9]{1,6}$`)

func SpecTestName(id string) string {
	return "Test" + strings.ReplaceAll(id, "-", "")
}

// Questions 区分缺少人的决定和非法结构，避免把空规则当成允许任意值。
func (s ServiceSpec) Questions() ([]SpecQuestion, error) {
	if len(s.Fields) > 16 || len(s.Scenarios) > 24 {
		return nil, fmt.Errorf("首版每个规格最多 16 个字段和 24 个场景")
	}
	var questions []SpecQuestion
	ask := func(key, prompt string) {
		questions = append(questions, SpecQuestion{Key: key, Prompt: prompt})
	}
	if strings.TrimSpace(s.Entity) == "" {
		ask("entity", "这条流程要登记什么业务对象？")
	}
	if len(s.Fields) == 0 {
		ask("fields", "登记时需要哪些字段？")
	}
	fields := make(map[string]bool, len(s.Fields))
	for i, f := range s.Fields {
		key := fmt.Sprintf("fields.%d.", i)
		if f.Name == "" {
			ask(key+"name", fmt.Sprintf("第 %d 个字段的标识是什么？", i+1))
		} else if !specFieldName.MatchString(f.Name) || fields[f.Name] {
			return nil, fmt.Errorf("字段 %q 的标识不合法或重复", f.Name)
		} else {
			fields[f.Name] = true
		}
		if strings.TrimSpace(f.Label) == "" {
			ask(key+"label", fmt.Sprintf("字段 %s 的业务名称是什么？", f.Name))
		}
		if f.Required == nil {
			ask(key+"required", fmt.Sprintf("字段 %s 是否必填？", f.Name))
		}
		switch f.Kind {
		case "":
			ask(key+"kind", fmt.Sprintf("字段 %s 是文本还是枚举？", f.Name))
		case "text":
			if len(f.Values) != 0 {
				return nil, fmt.Errorf("文本字段 %s 不能声明枚举值", f.Name)
			}
		case "enum":
			if len(f.Values) == 0 {
				ask(key+"values", fmt.Sprintf("字段 %s 允许哪些值？", f.Name))
			}
			values := make(map[string]bool, len(f.Values))
			for _, val := range f.Values {
				if val == "" || val != strings.TrimSpace(val) || values[val] {
					return nil, fmt.Errorf("字段 %s 的允许值为空、含首尾空白或重复", f.Name)
				}
				values[val] = true
			}
		default:
			return nil, fmt.Errorf("首版不支持字段类型 %q", f.Kind)
		}
	}
	if len(s.Scenarios) == 0 {
		ask("scenarios", "请添加登记和查询的验收场景")
	}
	ids := make(map[string]bool, len(s.Scenarios))
	coverage := make(map[int]bool)
	for i, scenario := range s.Scenarios {
		key := fmt.Sprintf("scenarios.%d.", i)
		if !specScenarioID.MatchString(scenario.ID) || ids[scenario.ID] {
			return nil, fmt.Errorf("场景编号 %q 要采用 AC-数字且不能重复", scenario.ID)
		}
		ids[scenario.ID] = true
		for _, input := range []struct{ key, value, prompt string }{
			{"title", scenario.Title, "场景叫什么？"},
			{"given", scenario.Given, "执行前需要什么条件？"},
			{"when", scenario.When, "要执行什么操作？"},
			{"then", scenario.Then, "预期的业务结果是什么？"},
		} {
			if strings.TrimSpace(input.value) == "" {
				ask(key+input.key, scenario.ID+" "+input.prompt)
			}
		}
		var statuses []int
		switch scenario.Action {
		case "":
			ask(key+"action", scenario.ID+" 要验证登记还是查询？")
		case "register":
			statuses = []int{201, 400}
		case "lookup":
			statuses = []int{200, 404}
			if scenario.LookupExisting == nil {
				ask(key+"lookupExisting", scenario.ID+" 查询前，该编号对应的记录是否已经登记？")
			}
		default:
			return nil, fmt.Errorf("场景 %s 使用了不支持的操作", scenario.ID)
		}
		status := scenario.ExpectedStatus
		switch {
		case status == 0:
			ask(key+"expectedStatus", scenario.ID+" 预期返回什么结果？")
		case len(statuses) != 0 && !slices.Contains(statuses, status):
			return nil, fmt.Errorf("场景 %s 的预期状态与操作不匹配", scenario.ID)
		case len(statuses) != 0:
			coverage[status] = true
		}
		for _, input := range slices.Sorted(maps.Keys(scenario.Input)) {
			if !fields[input] {
				return nil, fmt.Errorf("场景 %s 引用了未声明的字段 %q", scenario.ID, input)
			}
		}
		lookupSeeded := scenario.Action == "lookup" && scenario.LookupExisting != nil && *scenario.LookupExisting
		if scenario.Action == "lookup" && scenario.LookupExisting != nil {
			if !lookupSeeded && len(scenario.Input) != 0 {
				ask(key+"input", scenario.ID+" 查询未登记的编号无需准备登记字段，请清空场景输入")
			}
			if (status == 200 && !lookupSeeded) || (status == 404 && lookupSeeded) {
				ask(key+"expectedStatus", scenario.ID+" 查询前的记录状态与预期冲突，请确认哪项正确")
			}
		}
		if (scenario.Action == "register" || lookupSeeded) && status != 0 && len(s.Fields) > 0 {
			if known, bad := fixtureValidity(s.Fields, scenario.Input); known {
				switch {
				case scenario.Action == "register" && status == 400 && !bad:
					ask(key+"input", scenario.ID+" 输入满足所有规则，请提供会被拒绝的登记样例")
				case status != 400 && bad:
					ask(key+"input", scenario.ID+" 输入不符合字段规则，请修正登记样例或补充规则")
				}
			}
		}
	}
	for _, example := range []struct {
		status int
		prompt string
	}{
		{201, "请补充登记成功的场景"}, {400, "请补充违反规则时拒绝登记的场景"},
		{200, "请补充按编号查到登记的场景"}, {404, "请补充按编号查无登记的场景"},
	} {
		if len(s.Scenarios) > 0 && !coverage[example.status] {
			ask(fmt.Sprintf("scenarios.coverage.%d", example.status), example.prompt)
		}
	}
	return questions, nil
}

func fixtureValidity(fields []SpecField, input map[string]string) (known, invalid bool) {
	for _, field := range fields {
		if field.Required == nil || field.Kind == "" || (field.Kind == "enum" && len(field.Values) == 0) {
			return false, false
		}
		value, exists := input[field.Name]
		if (*field.Required && (!exists || strings.TrimSpace(value) == "")) ||
			(exists && field.Kind == "enum" && !slices.Contains(field.Values, value)) {
			invalid = true
		}
	}
	return true, invalid
}

// AcceptanceMarkdown 供规格和随提交固化的 AT 共用同一组验收编号和样例。
func (s ServiceSpec) AcceptanceMarkdown() string {
	var out strings.Builder
	out.WriteString("# 业务场景验收\n")
	writeSpecScenarios(&out, s.Scenarios)
	return out.String()
}

// PrepareSpecDelivery 根据完整的当前输入推导待回答的问题及候选方案。
func PrepareSpecDelivery(state SpecDelivery, title string, accept []string) (SpecDelivery, error) {
	questions, err := state.Spec.Questions()
	if err != nil {
		return SpecDelivery{}, err
	}
	state.Questions = questions
	state.Stage, state.Reason, state.Executor = SpecClarification, "", ""
	state.Architecture = ""
	state.Execution = nil
	state.Docs = SpecDocuments{Spec: renderServiceSpec(title, accept, state.Spec, questions)}
	state.Trace = nil
	state.SpecSHA, state.PlanSHA = specSHA(state.Docs.Spec), ""
	if len(questions) > 0 {
		return state, nil
	}
	if state.Storage == "" {
		state.Storage = SpecFileStorage
	}
	if !IsSupportedSpecStorage(state.Storage) {
		state.Stage, state.Reason = SpecReturned, fmt.Sprintf("不支持存储 %q，可选：file、dapr、mysql、postgres、redis、sqlite，请调整技术约束后重出方案", state.Storage)
		return state, nil
	}
	state.Stage, state.Executor = SpecReview, SpecGoExecutor
	if state.Stack == SpecTypeScriptExecutor {
		plan := NodeExecutionPlan()
		state.Executor, state.Architecture, state.Execution = SpecTypeScriptExecutor, NodeLayeredV1, &plan
		state.Docs.Plan = renderNodePlan(state.Storage, plan)
		state.PlanSHA = specSHA(state.Docs.Plan)
		state.prepareDesign()
		return state, nil
	}
	if state.Stack != "" && state.Stack != SpecGoExecutor {
		return state, fmt.Errorf("不支持的技术栈 %q", state.Stack)
	}
	state.Architecture = GoLayeredV1
	state.Docs.Plan = renderGoPlan(state.Storage)
	state.PlanSHA = specSHA(state.Docs.Plan)
	state.prepareDesign()
	return state, nil
}

func renderNodePlan(storage string, plan ExecutionPlan) string {
	// 保持 file 存储的既有文案完全不变，避免改变历史账本的 PlanSHA。
	if storage == SpecFileStorage {
		return fmt.Sprintf("# 技术方案\n\nTypeScript · Node.js 24 LTS · HTTP · 文件存储\n\n"+
			"- 入口 src/main.ts，领域、HTTP 和文件存储适配器分层。\n"+
			"- Node.js %s，TypeScript %s，@types/node %s。\n"+
			"- 构建工具依赖锁定为 %s。服务运行只使用 Node 内置模块。\n"+
			"- 编译：%s\n- 测试：%s\n- 启动：%s\n- 产物：编译后 ZIP 的 SHA-256。\n",
			plan.Runtime, plan.Compiler, plan.Types, plan.LockSHA, plan.Build, plan.Test, plan.Start)
	}
	return fmt.Sprintf("# 技术方案\n\nTypeScript · Node.js 24 LTS · HTTP · Dapr State Store（%s）\n\n"+
		"- 入口 src/main.ts，领域、HTTP、Dapr State Store 与本地文件回退适配器分层。\n"+
		"- 运行期通过 Dapr State Store HTTP API（${DAPR_HTTP_ENDPOINT:-http://127.0.0.1:3500}/v1.0/state/${DAPR_STATE_STORE:-statestore}）对接 %s；无 Sidecar 时自动回退本地文件目录以保障单测与预览。\n"+
		"- Node.js %s，TypeScript %s，@types/node %s。\n"+
		"- 构建工具依赖锁定为 %s。服务运行只使用 Node 内置模块（含原生 fetch）。\n"+
		"- 编译：%s\n- 测试：%s\n- 启动：%s\n- 产物：编译后 ZIP 的 SHA-256。\n",
		storage, storage, plan.Runtime, plan.Compiler, plan.Types, plan.LockSHA, plan.Build, plan.Test, plan.Start)
}

func renderGoPlan(storage string) string {
	// 保持 file 存储的既有文案完全不变，避免改变历史账本的 PlanSHA。
	if storage == SpecFileStorage {
		return "# 技术方案\n\nGo 标准库 · HTTP · 文件存储\n\n" +
			"- 实体与校验由已确认规格决定；分层按 DDD 基本分层（domain / application / interfaces / infrastructure）。\n" +
			"- 不做 Event Sourcing，不做 CQRS：状态由仓储直接读写，事件只用于跨单元通知。\n" +
			"- 应用入口 cmd/service 组装领域、HTTP 和文件存储。\n" +
			"- 领域通过 Repository 接口使用存储，文件存储按单元与环境隔离数据。\n" +
			"- 用 Go 工具链执行对应验收场景并构建可执行文件。\n" +
			"- 提交时记录 " + GoLayeredV1 + " 结构检查，失败会阻止打 tag。\n"
	}
	return fmt.Sprintf("# 技术方案\n\nGo 标准库 · HTTP · Dapr State Store（%s）\n\n"+
		"- 实体与校验由已确认规格决定。\n"+
		"- 应用入口 cmd/service 组装领域、HTTP、Dapr State Store 与本地文件回退适配器。\n"+
		"- 领域通过 Repository 接口使用存储：检测到 DAPR_HTTP_ENDPOINT 或 DAPR_HTTP_PORT 时经 Dapr State Store HTTP API 对接 %s，未启用 Sidecar 时回退本地文件目录。\n"+
		"- 用 Go 工具链执行对应验收场景并构建可执行文件。\n"+
		"- 提交时记录 %s 结构检查，失败会阻止打 tag。\n",
		storage, storage, GoLayeredV1)
}

func specSHA(body string) string {
	sum := sha256.Sum256([]byte(body))
	return fmt.Sprintf("sha256:%x", sum)
}

func renderServiceSpec(title string, accept []string, spec ServiceSpec, questions []SpecQuestion) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n业务对象：%s\n\n## 工作项验收口径\n\n", title, spec.Entity)
	for _, line := range accept {
		fmt.Fprintf(&out, "- %s\n", line)
	}
	out.WriteString("\n## 数据与约束\n\n")
	for _, field := range spec.Fields {
		need := "待确认"
		if field.Required != nil {
			need = "可选"
			if *field.Required {
				need = "必填"
			}
		}
		fmt.Fprintf(&out, "- %s (%s) · %s · %s", field.Label, field.Name, field.Kind, need)
		if len(field.Values) > 0 {
			fmt.Fprintf(&out, " · %s", strings.Join(field.Values, "、"))
		}
		out.WriteByte('\n')
	}
	out.WriteString("\n## 验收场景\n")
	writeSpecScenarios(&out, spec.Scenarios)
	if len(questions) > 0 {
		out.WriteString("\n## 待澄清\n\n")
		for _, question := range questions {
			fmt.Fprintf(&out, "- [NEEDS CLARIFICATION] %s\n", question.Prompt)
		}
	}
	return out.String()
}

func writeSpecScenarios(out *strings.Builder, scenarios []SpecScenario) {
	singleLine := strings.NewReplacer("\r", " ", "\n", " ")
	for _, scenario := range scenarios {
		input, _ := json.Marshal(scenario.Input)
		fmt.Fprintf(out, "\n### %s %s\n- Given %s\n- When %s\n- Then %s\n",
			scenario.ID, singleLine.Replace(scenario.Title), singleLine.Replace(scenario.Given),
			singleLine.Replace(scenario.When), singleLine.Replace(scenario.Then))
		if scenario.Action != "" {
			fmt.Fprintf(out, "- 可执行操作：%s\n- 输入：`%s`\n", scenario.Action, input)
		}
		if scenario.Action == "lookup" && scenario.LookupExisting != nil {
			precondition := "未登记"
			if *scenario.LookupExisting {
				precondition = "已登记"
			}
			fmt.Fprintf(out, "- 查询前的记录状态：%s\n", precondition)
		}
		if scenario.ExpectedStatus != 0 {
			fmt.Fprintf(out, "- 预期 HTTP 状态：%d\n", scenario.ExpectedStatus)
		}
	}
}
