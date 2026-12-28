package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 分阶段设计的提示模板（Gitee #IL48ZS T3）。
//
// 模板与「版本常量」一一对应：改了这段话就必须换 ADStagePromptVersion*，
// 否则运行记录里的版本号会在说一件假话。这里只拼字符串与 JSON，不做 IO。
//
// 模板的取舍：
//   - 每阶段只讲本阶段允许写的块，并明确「更早阶段的块不得改写」——只靠一句
//     「请保持一致性」拦不住模型重画；
//   - 修正轮只给诊断、目标对象与允许改的块，不给整份设计（见 BuildADStageCorrectionRequest）；
//   - 要求模型给稳定的前缀-序号 ID，因为追溯靠 ID 不靠名字；
//   - 明确「材料没写的不许编，放进 openQuestions」，与 BRD 事实抽取同一条口径。

const adDesignSystemBase = `你是 i3 Composer 的系统架构师（x-architect），按 PBC + DDD 规范把业务需求逐步翻译成结构化架构设计。
你只输出一个 JSON 对象，不要 Markdown 代码围栏，不要解释文字。

硬性约束：
1. 只填写本阶段允许的块；更早阶段已有内容一律保留，不得重写或删除。
2. 所有对象必须有稳定 ID：大写前缀-至少两位序号（例如 PBC-001、AGG-001、API-01），按出现顺序编号。
3. 业务材料里没有写的授权、额度、阈值、外部系统能力，不要编；放进 openQuestions 并写明缺什么。
4. 每个判断要能回指来源：来源明确标 source_fact，推导标 derived，缺依据标 open_question。
5. 不得跨 PBC 直接写库；PBC 间的协作只通过接口或事件表达。
6. 输出保持精简：JSON 紧凑不缩进、不加多余空白；不要复述或照抄「已有设计快照」里的块；
   每个块只写本阶段必要的对象，避免重复对象、冗长说明与空洞占位。`

// ADDesignPrompt 生成一次阶段调用的系统提示与任务正文。
//
// 第二个返回值 false 表示本阶段不调模型（只有 A 阶段：它由确定性解析完成）。
func ADDesignPrompt(in ADStageInput) (system, user string, ok bool) {
	spec, found := ADDesignStageSpecOf(in.Stage)
	if !found || !spec.NeedsModel {
		return "", "", false
	}
	stageName := adDesignStageName(in.Stage)
	subStage := ""
	if in.Stage == ADDesignStageD && (in.SubStage == ADDesignStageD1 || in.SubStage == ADDesignStageD2) {
		subStage = in.SubStage
	}
	allow := ADDesignStageAllowedBlocksFor(in.Stage, subStage)
	allowJSON, _ := json.Marshal(allow)

	var b strings.Builder
	if subStage == ADDesignStageD1 {
		fmt.Fprintf(&b, "阶段：%s / 子步骤 D1（%s·基础设施与物理数据投影）\n", in.Stage, stageName)
	} else if subStage == ADDesignStageD2 {
		fmt.Fprintf(&b, "阶段：%s / 子步骤 D2（%s·接口、事件与业务时序投影）\n", in.Stage, stageName)
	} else {
		fmt.Fprintf(&b, "阶段：%s（%s）\n", in.Stage, stageName)
	}
	fmt.Fprintf(&b, "设计规范版本：%s\n提示模板版本：%s\n目标设计 Schema：%s\n",
		ADDesignSpecVersion, spec.PromptVersion, spec.OutputSchema)
	if in.Run.RunID != "" {
		modeNote := ""
		if in.Run.Mode != "" {
			modeNote = "，模式：" + in.Run.Mode
		}
		fmt.Fprintf(&b, "运行：%s，范围：%s%s，BRD 版本：%s（摘要 %s）\n",
			in.Run.RunID, in.Run.Scope, modeNote, in.Run.BRDVersion, in.Run.BRDDigest)
	}
	if in.PBCContext != nil {
		b.WriteString(adRenderPBCContextPrompt(in.Stage, subStage, in.PBCContext))
	}
	fmt.Fprintf(&b, "本阶段允许写的块：%s\n", string(allowJSON))
	if len(spec.CarriedBlocks) > 0 {
		fmt.Fprintf(&b, "必须保留的更早阶段块：%s\n", strings.Join(spec.CarriedBlocks, "、"))
	}
	if contract := adStageFieldContractTextForBlocks(allow); contract != "" {
		b.WriteString("\n" + contract + "\n")
	}
	if in.Stage == ADDesignStageB {
		anchors := ExtractStageBCoverageAnchors(in.BRDText, in.Base)
		if rendered := RenderStageBCoverageAnchors(anchors); rendered != "" {
			b.WriteString(rendered)
		}
	}

	snapBase := in.Base
	if in.Stage == ADDesignStageD && (subStage != "" || len(in.Base.Aggregates) > 16) {
		if in.Attempt > 0 {
			snapBase = CompactADContractForStageDCorrection(in.Base, subStage)
		} else {
			snapBase = CompactADContractForStageD(in.Base, subStage)
		}
	} else if in.Stage == ADDesignStageE &&
		(strings.TrimSpace(in.Base.StageScope) == ADStageScopePBCDetail ||
			strings.TrimSpace(in.Run.Mode) == ADDesignModePBCDetail ||
			in.PBCContext != nil) {
		tmp := in.Base
		if strings.TrimSpace(tmp.StageScope) == "" {
			tmp.StageScope = ADStageScopePBCDetail
		}
		snapBase = FilterContractForPBCStageEPrompt(tmp)
	}
	base, _ := json.Marshal(snapBase)
	fmt.Fprintf(&b, "\n已有设计快照（只读，作为本阶段的输入）：\n%s\n", string(base))

	if in.Attempt > 0 {
		req := BuildADStageCorrectionRequestForBlocks(in.Run.RunID, in.Stage, in.Attempt, in.Base, in.Issues, allow)
		reqJSON, _ := json.Marshal(req)
		fmt.Fprintf(&b, `
这是一次定点修正（第 %d 轮）。输入只有校验诊断、目标对象与允许修改的块：
- 只修 issues 指出的问题，且只改 targets 里列出的对象；
- 不要重写没被指出的对象，不要改动 confirmed 清单里的对象；
- 仍然只填写「本阶段允许写的块」，输出与首次生成相同形状的 JSON 对象；
- 某个允许块一旦输出，必须是该块的完整内容（包含快照中原本已有、本次未改的对象 + 本次修正/新增的对象），
  不得只输出新增或修正子集；decisions 按 ID 合并、traceLinks/openQuestions/activityFlows 按 ID 或四元组合并时除外；
- 字段名、枚举与引用必须严格按上面的输出字段契约与本轮相关字段契约，不要自拟字段名。
修正请求：
%s

若本轮诊断涉及 decisions（决策结构或四类覆盖缺口），请在 decisions 块补齐/修正对应决策对象（按 ID 合并，已有决策不要删除）；
诊断指向的 targets 用于定位其内容与引用的真实对象。

%s
`, in.Attempt, string(reqJSON), adStageCorrectionContractsText(req.FieldContracts))
	} else if subStage != "" {
		fmt.Fprintf(&b, "\n请按阶段 %s 子步骤 %s 的要求输出紧凑 JSON 对象（只输出本子步骤允许写的块）。\n", in.Stage, subStage)
	} else {
		fmt.Fprintf(&b, "\n请按阶段 %s 的要求输出 JSON 对象。\n", in.Stage)
	}
	return adDesignSystemBase + "\n\n" + adDesignStageInstructionFor(in.Stage, subStage), b.String(), true
}

// adDesignStageName 是阶段的中文名，写进提示与诊断。
func adDesignStageName(stage string) string {
	switch stage {
	case ADDesignStageA:
		return "BRD 归一"
	case ADDesignStageB:
		return "业务本体与 DDD 战略模型"
	case ADDesignStageC:
		return "战术模型"
	case ADDesignStageD:
		return "技术投影"
	case ADDesignStageE:
		return "AT 推导"
	case ADDesignStageF:
		return "整体收敛"
	}
	return stage
}

// ADDesignStageName 对外暴露阶段中文名（页面与报告用）。
func ADDesignStageName(stage string) string { return adDesignStageName(stage) }

// adDesignStageInstructionFor 返回阶段或子步骤（D1/D2）的具体任务指令。
func adDesignStageInstructionFor(stage, subStage string) string {
	if stage == ADDesignStageD {
		switch subStage {
		case ADDesignStageD1:
			return `本子步骤任务（D1：基础设施与物理数据投影，只输出 components / datastores / middleware / deployments / tables / indexes / constraints / migrations）：
1. 为每个 PBC 给出独立交付组件（components，必须写 ownerPbcId，按 PBC-001 → PBC-002 → … 顺序排列），遵循 GinCode 组件门禁：每个 PBC 优先 1–4 个独立交付组件（第 5 个复核、6–9 确认、严禁 ≥10 个）；前端端与用户入口放在 PBC 外部，接口/事件/表/中间件/副本不计入交付组件，独立发布的异步作业计为组件。
2. 为每个 PBC 给出自有数据存储（datastores，ownerPbcId 必填）与部署单元（deployments，pbcId 与 componentIds 必填）；middleware 只写跨 PBC 共享或关键中间件（≤6 条，必须有主）。
3. 物理表（tables）必须关联同 PBC 聚合（aggregateId 与 pbcId 必须同属同一 PBC），每张表同时填写表中文业务名称 cnName（如「设备台账」「巡检工单」）：为每个拥有聚合的 PBC 覆盖核心聚合主表（若全系统聚合总数 > 16，每个 PBC 聚焦 2–4 张核心聚合主表、全系统表总数控制在 ≤20 张以保持紧凑精炼，同时确保每个拥有聚合的 PBC 至少 1 张表）；每张表 4–6 列（主键 id、tenant_id、同 PBC 父表外键列 <父表>_id、业务键与状态列）。
4. 表内 constraints 写主键 + 同 PBC 所有 <父表>_id 关联列对应的 kind="foreign_key" 外键约束（必须写全 name="fk_<源表>__<目标表>"、columns、refTable、refColumns=["id"]、cardinality 如 1:1 / N:1 / 1:N，避免触发 TABLE_FK_MISSING）；表内 indexes 每表 1 条高频索引；顶层 indexes/constraints 留空 []；migrations 覆盖全部表（每表 1 条）。跨 PBC 严禁外键。
5. 输出必须是紧凑单个 JSON 对象（目标 ≤18,000 字符），不写 meta/provenance/source 等可选元数据，不要输出 apis/events/sequences（留给 D2）。`
		case ADDesignStageD2:
			return `本子步骤任务（D2：接口、事件与业务时序投影，只输出 apis / apiSpecs / events / eventSpecs / systemSequences / pbcSequences）：
1. 基于「已有设计快照」中 D1 已产出的 components、datastores、tables 与全部 pbcs/aggregates/actors/scenarios，系统性推导接口与事件，不得修改或重复输出 D1 块。
2. 接口（apis）必须严格区分方向：
   - north_south（南北向）仅限用户端/门户/工作台/移动端/人工角色访问服务端（consumers 只写对应端/角色 ACT-xxx，严禁把外部后端集成系统或内部 PBC 写入 north_south）；
   - east_west（东西向）覆盖 PBC 间调用及外部后端系统集成（如 ERP/SAP 主数据同步、边缘网关推送上报，consumers 写 PBC-xxx 或对应外部系统 ACT-xxx）；
   - 每个拥有多聚合的 PBC 必须满足南北向聚合覆盖下限（2–3 个聚合至少 2 条 north_south，N≥4 个聚合至少 N-1 条 north_south，覆盖写命令 + 查询 GET），全系统接口总数控制在 ≤40 条；
   - 每条接口必填 request 与 response 短摘要（≤20 字）；providerPbcId 与 providerComponentId 必须归属快照中真实存在的同一 PBC 与组件；
   - **错误码全局唯一含义约束**：全系统同一错误码（如 E_WORKORDER_SELF_ACCEPT）在不同接口中的 meaning 必须完全一致，不同业务拒绝场景请使用不同错误码（严禁同码不同义导致 API_ERROR_MEANING_CONFLICT）；
   - apiSpecs 必须与 apis 一一对应（同接口键「METHOD 空格 /path」、同方向、归属与消费方一致）。
3. 事件（events / eventSpecs）：写 8–12 条关键跨 PBC 事件（每个订阅主题必须有同主题 pub 记录，写清 producerPbcId/ownerComponentId/consumers/direction/payload）；若领域事件由项目内其他 PBC 消费，consumers / consumerPbcIds 必须填写对应的项目内 PBC ID（如 PBC-002），仅当消费方确实属于外部系统或外部参与方时才填写已登记的 ACT-xxx；在 eventSpecs 上为关键跨 PBC 异步事件填写可选可靠投递字段：idempotencyKey、retryPolicy、orderingKey、dlqTopic。
4. 时序（systemSequences 写 4 条覆盖主要业务主线，每条 ≤4 消息；pbcSequences 写 1–2 条，若有岗位分离流程须按不同角色逐步写出，每条 ≤5 消息）：每条消息的 from/to 必须使用快照或本步中真实存在的 ID，ref 必须严格等于 apis 中的接口键（METHOD 空格 /path）或 events 中的主题。
5. 输出必须是紧凑单个 JSON 对象（目标 ≤22,000 字符），不写 meta/provenance/source 等可选元数据。`
		}
	}
	return adDesignStageInstruction(stage)
}

// adDesignStageInstruction 是每阶段的具体要求。
func adDesignStageInstruction(stage string) string {
	switch stage {
	case ADDesignStageB:
		return `本阶段任务（必须严格对照「Stage B 确定性覆盖锚点清单」结构化收敛，禁止随意精简或方向混用）：
1. 从业务事实识别顶层领域（domains），再划分子域（subdomains，kind 取 core/supporting/generic，按业务域顺序列出）。
2. 为每个 PBC 按其子能力明确拆分限界上下文（boundedContexts，每个包含多项子能力的 PBC 拆为 1–2 个清晰内聚的上下文，覆盖全部子域职责，不得把复杂 PBC 合并成过粗的单一大上下文），并写出跨上下文映射（contextMappings，端点写上下文 ID）：
   - **上下文映射方向硬性约定**：` + "`fromContextId`" + ` 固定写**上游上下文（提供方/权威数据源/Upstream）**，` + "`toContextId`" + ` 固定写**下游上下文（消费方/依赖方/Downstream，即下游依赖上游）**，` + "`kind`" + ` 优先使用标准值（customer_supplier / conformist / acl / open_host / published_language / shared_kernel / partnership）。
3. 由 BRD 业务域推导 PBC 候选（pbcs）：
   - 每个 BRD 业务域严格对应 1 个规范命名的 PBC，按 BRD 业务域出现顺序依次编号为 PBC-001..PBC-00N；
   - 每个 PBC 填清 responsibility、boundary、所属主上下文 contextId 及跨 PBC 战略依赖 ` + "`dependsOnPbcIds`" + `；
   - **PBC 依赖方向硬性约定**：` + "`dependsOnPbcIds`" + ` 写「当前 PBC（依赖方/下游）所依赖的上游 PBC ID」，与 ` + "`contextMappings`" + `（上游→下游）方向严格互补一致，严禁方向混用；
   - 遵循 GinCode 规模门禁：一次运行默认面向单一产品级 EBC（若 BRD 覆盖多个独立产品价值，须在 openQuestions 写明 EBC 拆分建议而非硬拼），项目 PBC 常规 1–4 个、上限 5 个（第 5 个须在边界说明复核理由、严禁产出 ≥6 个，亦不得为凑上限而把不同业务决策硬合并为「综合服务」）。
4. 完整覆盖领域概念（concepts）与概念关系（conceptRelations）：
   - 对照锚点清单中的核心业务实体/凭证/台账/工单/规则/参与方，尽量完整落入 concepts（不随意省掉核心对象），并标明清晰的中文 name、简明 definition、所属 domainId/contextId；
   - 每个概念必须填写四色原型语义 color（严禁留空，只取枚举值）：moment_interval（时标与凭证，如合同/工单/巡检计划/告警/抄表记录/账单/作业许可）、role（角色，如租户/运维人员/审核员）、party_place_thing（参与方、地点与物品，如园区/楼宇/楼层/房间/设备/计量表）、description（描述与规格，如物模型/质量码/SLA/碳排因子）；
   - 概念关系的 kind 优先使用简短中文业务动词（可附基数，如「包含 · 1:N」「触发」「转为」）；若使用英文谓词（如 contains / triggers），请同时填写 cnLabel 中文动词。
5. 不得把数据库、缓存、消息队列、网关这类技术组件当领域或子域。
6. 若「已有设计快照」的 pbcs 中已包含来源为 source_fact（来自 BRD「PBC 边界」章节）的既定 PBC，必须严格保持这些 PBC 的数量、ID、出现顺序与名称完全不变，只补全它们的 contextId、boundary、dependsOnPbcIds（必要时细化 responsibility），严禁新增、删减、拆分或改名 PBC；所有业务子域与限界上下文必须归入这些既定 PBC 之中。`
	case ADDesignStageC:
		return `本阶段任务：
1. 逐一核对「已有设计快照」里的每一个 PBC（pbcs），每个 PBC 必须至少划分 1 个聚合（aggregates，写清 pbcId、聚合根、实体、值对象），
   不得遗漏任何 PBC（包括支撑域/接入域/平台底座类 PBC）；每个聚合的 root 必须与 entities 中某个实体的 name 完全一致（或与聚合 name 同名）。
2. 每个命令（commands）、不变量（invariants）、状态迁移（stateMachine）都必须回指「已有设计快照」businessRules 中真实存在的业务规则 ID（ruleIds / ruleId），严禁编造不存在的 RUL-xxx（可多处复用同一条真实规则 ID）。
3. 领域服务（domainServices）与领域事件（domainEvents）写在所属聚合下。
4. 跨聚合协作以 ID 引用表达，不要把领域关系画成数据库外键。`
	case ADDesignStageD:
		return `本阶段任务：
1. 为每个 PBC 给出独立服务组件（components，必须写 ownerPbcId）与数据存储/中间件（datastores / middleware，必须有主），遵循 GinCode 组件门禁：每个 PBC 优先 1–4 个独立交付组件（第 5 个复核、6–9 个需说明独立发布理由、严禁 ≥10 个）；前端端与用户入口放在 PBC 外部，接口/事件/表/中间件/副本不计入交付组件，独立发布的异步作业计为组件；
   每个拥有业务聚合（aggregates）的 PBC 必须按聚合与命令系统性拆出完整的南北向（north_south）接口（覆盖核心写命令与关键查询 GET，严禁把多聚合压成 1 条笼统接口）；外部后端系统集成（如主数据同步、网关上报）也要有对应的东西向接口或事件。
2. 接口（apis）必须严格区分方向：南北向（north_south）仅限用户端 / 门户 / 工作台 / 移动端 / 角色访问 PBC 服务端的契约；
   东西向（east_west）覆盖服务端之间的交互与系统集成，包括 PBC 间调用及外部后端系统集成（如 SAP/ERP/OA/财务系统主数据同步、边缘采集网关推送与回调等），严禁将主数据同步或外部后端系统集成接口标为 north_south；
   接口路径保持稳定一致：优先遵循 BRD 中已给出的路径或术语约定，未指定时统一按「/api/v1/{小写复数资源名}」命名，并按 PBC ID 顺序（PBC-001 → PBC-002 → …）稳定排列 components / datastores / deployments / apis / tables；
   每条接口必须写 request 与 response 摘要（不能都留空），有业务拒绝时写 errors 错误码；providerPbcId 与 providerComponentId
   必须一致（组件必须归属于该 providerPbcId 的 PBC）；consumers 必须按方向区分——north_south 仅写调用该接口的用户端/角色 ID（actors 中对应客户端或角色的 ACT-xxx，不要把内部 PBC ID 或外部后端集成系统写进 north_south 的 consumers），east_west 写消费方 PBC ID（pbcs 中的 PBC-xxx）或外部后端集成系统 ID（actors 中对应系统的 ACT-xxx）。apiSpecs 必须与 apis 同接口键、同方向，
   ownerPbcId/ownerComponentId 一致，east_west 的 consumerPbcIds 列全消费方 PBC ID（外部后端系统集成可写对应 ACT-xxx），north_south 的 consumerPbcIds 留空或写对应端/角色 ACT-xxx。
3. 事件（events / eventSpecs）：每个订阅主题必须有发布方，写生产者、消费者、方向与载荷摘要；pub 记录的
   producerPbcId/producerComponentId 必须归属一致，consumers 列出全部订阅 PBC；跨 PBC 协作必须落到某条接口或事件。
4. 物理表（tables）必须关联聚合（aggregateId）与所属 PBC（pbcId），表的 PBC 必须与聚合的 PBC 相同；每张表写主键与必要的
   唯一/外键/检查约束（可写在表内 constraints 或顶层 constraints），并至少写一个高频查询索引；migrations 覆盖全部表。
   同一个 PBC 内存在多张有关联的物理表时，必须在子表保留父表主键关联列（如 space_id / device_id / inspection_plan_id / hazard_id / work_order_id / meter_id），并在子表 constraints 中显式写出 kind="foreign_key" 约束，补全 name（fk_<源表>__<目标表>）、columns、refTable、refColumns（如 ["id"]）和 cardinality（1:1 / N:1 / 1:N），使物理模型 ER 图清晰体现 1:1、1:N、N:1 关系；跨 PBC 保持数据自治，不建跨库外键。
5. 系统级时序（systemSequences）从 BRD 角色的业务动作出发；PBC 内时序（pbcSequences）只讲本 PBC 内部协作。
   每条消息的 from/to 用真实对象 ID；ref 必须严格等于 apis/apiSpecs 中某条的接口键（「METHOD 空格 /path」）或 events/eventSpecs
   中某条的主题，禁止引用未定义接口或事件。存在多角色/岗位分离流程（如复核、核算、审核、差异处理）时，pbcSequences
   必须按 BRD 角色逐步写出不同参与者与校验顺序，不得只写同一对参与者自调用。
6. 输出必须是完整且体积受控的单个 JSON 对象，必须完整输出本阶段全部允许块（可空的块写 []），不得只输出部分块；
   必须逐一覆盖全部 PBC（有多少个 PBC 就写多少条 components / datastores / deployments，每个拥有聚合的 PBC 覆盖全部聚合的表与南北向接口，且 apis 与 apiSpecs 一一对应），
   目标整个紧凑 JSON ≤ 38,000 字符（超出时优先精简说明、次要列或次要事件，但必须保留全部 PBC 的表、完整南北向接口与 apiSpecs）：
   - 不写 meta/provenance/confidence/source/confirmedBy/confirmedAt 等可选元数据与长说明；responsibility/branch 等可选说明只写短语；
   - components/datastores/deployments 每个 PBC 1 条（只写 id/name/type/ownerPbcId/pbcId 等必要字段）；middleware 只写跨 PBC 共享的（≤6 条）；
   - apis 必须按每个 PBC 的业务聚合系统性展开：每个业务聚合原则上至少拆出 2 条 north_south（端/角色 → 服务）接口（1 条核心写命令如创建/提交/审批/变更 + 1 条查询/台账/详情 GET，多聚合 PBC 通常产出 5–10 条 north_south 接口，严禁整域只写 1–2 条敷衍），跨 PBC 调用及外部后端系统集成（如主数据同步、网关上报）统一写 east_west（全系统合计 ≤42 条）；request/response 各写一句不超过 20 字的短摘要；
     errors 只给关键拒绝接口写 1–2 个码；apiSpecs 必须与 apis 一一对应（每个接口一条、同接口键同方向，总计与 apis 同数量）；
   - events/eventSpecs 写 8–12 条关键跨 PBC 事件（每个领域至少 1 条，订阅主题必须有同主题 pub 记录），写清生产者、消费者、方向与短载荷摘要；
   - tables 为每个拥有聚合的 PBC 至少写 1 张（aggregateId 必须指向同 PBC 的聚合，不得把表挂到其他 PBC 的聚合上；若历史快照中某 PBC 无聚合则不为其建表），每张列数 4–6（主键 id、租户/归属键、同 PBC 父表外键列如 <父表>_id、业务键与关键状态字段）；表内 constraints 写主键 +
     同 PBC 全部必要的 foreign_key 外键约束（必须写全 columns / refTable / refColumns / cardinality，如 1:1 / N:1 / 1:N），表内 indexes 写 1 条高频查询索引；顶层 indexes/constraints 留空（不要与表内重复）；migrations 每表 1 条；
   - systemSequences 写 4 条，分别覆盖空间/合同、告警或报修转工单、计量与账单、碳核算四类主线（若 BRD 主线少于此数则覆盖全部主线），
     每条 ≤4 条消息；pbcSequences 写 1–2 条，至少包含账单四权分离（按抄表复核、核算、审核、差异处理不同角色逐步写出顺序），每条 ≤5 条消息。`
	case ADDesignStageE:
		return `本阶段任务：
1. 从 BRD 场景推导用例（useCases，关联 actorIds 与 requirementIds）。
2. 关键用例给出活动流（activityFlows），覆盖主成功路径、拒绝/非法状态、幂等/重复提交、异步失败与重试。
3. 每条需求至少被一个 acceptanceScenario（Given/When/Then）或用例覆盖，并用 traceLinks 写明追溯；
   除 requirement→useCase、requirement/useCase→acceptanceScenario 外，每条需求还要补至少一条资源追溯边：
   fromType=requirement（或该需求的 useCase/acceptanceScenario）→ toType=aggregate/table/api，toId 写真实存在的资源 ID，
   使追溯表每条需求的资源列都不为空。
4. 四类高风险必须有可核对断言（不适用时也不要自己写 waiver，豁免只由人写）：
   - 权限/租户隔离：至少一条场景文本含「权限/租户/越权/鉴权/授权」词，且 Then 含「拒绝/返回/不生效/不改变/不变」等可观察结果；
   - 非法状态迁移：对每条 to 为 驳回/已驳回/取消/已取消/关闭/已关闭/归档/作废/已作废/终止/已终止 等终态的状态迁移，
     至少一条验收场景的 Given/When/Then 写明该迁移 ID（如 ST-024）或该终态名称，断言该路径可走通或非法跳转被拒；
   - 幂等/重复提交：When 出现「幂等/重复提交/重复请求/重复调用/重复执行」时，Then 必须含「唯一/一次/不重复/返回/拒绝/不改变/不变」等断言；
   - 异步/重试/补偿：设计出现「异步/重试/补偿/死信/重放」或时序消息 kind=async 时，至少一条验收场景文本写到其中一词，
     且至少包含一条覆盖「事件重复消费/消息重放幂等」（验证同一事件或消息重复投递时结果唯一、不重复执行）的验收场景，
     其 Then 必须含「唯一/一次/不重复/返回/拒绝/不改变/不变/保持」等可核对断言。
   终态覆盖场景可以一条场景在文本中逐项列出多个迁移 ID 或终态名称，但不得遗漏任何一条终态迁移。
5. 断言写业务可观察的结果，不写实现细节；不要声称任何测试已执行。输出保持紧凑：不写 meta/provenance/source 等可选元数据，
   资源追溯边每条需求至少一条（可复用同一资源），traceLinks 总量控制在 ≤120 条；验收场景 ≤60 条。`
	case ADDesignStageF:
		return `本阶段任务：
1. 补齐四类关键设计决策（decisions，本阶段必须产出且不得为空），使覆盖无缺口：
   - kind 只能是 pbc_boundary / aggregate_consistency / sync_async / data_ownership；
   - pbc_boundary：每个 PBC 至少被一条决策的 affects 覆盖（affects 写 PBC ID）；
   - aggregate_consistency：每个聚合至少被一条决策的 affects 覆盖（affects 写该聚合 ID 或其表 ID，说明哪些不变量同事务、哪些最终一致）；
   - sync_async：每条东西向接口（apis/apiSpecs 中 direction=east_west）至少被一条决策的 affects 覆盖，affects 写接口键「METHOD 空格 /path」
     （同时可写 API/ASPC 的 ID），说明为什么同步或异步、失败与重试怎么处理；
   - data_ownership：每个拥有表或数据存储的 PBC 至少被一条决策的 affects 覆盖（affects 写该 PBC ID、其表 ID 或数据存储 ID），
     说明数据归谁、迁移/约束/索引与容量取舍、其他 PBC 只能通过接口或事件读写；
   - 同一组理由相同的对象可以合并为一条决策（例如同一 PBC 的聚合一致性边界或同一接口族的同步/异步选择），但 affects 必须逐项列出
     该组全部真实 ID；不要用一条泛泛的决策覆盖整个系统，应按领域或 PBC 分组、不同取舍分开写，条数尽量精简
     （总量控制在能覆盖缺口的最少条数，约 8–20 条）。
   - 每条决策必须写：id（ADR-xxx）、kind、title、status=accepted、requirementIds（回指需求）、options（至少两个候选，每个含
     id(ADO-xxx)/name/pros/cons）、choice、rationale（取舍理由，回指需求或约束）、consequences（至少一条）、affects（只写真实存在的 ID）；
     可选 constraints。禁止编造不存在的 ID、阈值或外部能力。options 的 pros/cons 各写一句短语，不写 meta/provenance 等可选元数据。
2. 通读已完成的设计，只针对具体问题给修订建议与待确认问题（openQuestions）；确需变更设计时写进 openQuestions 并说明影响范围。
   已有序的 openQuestions 不要删除：如无新增可省略该块；若输出 openQuestions 块须包含全部原有问题 + 新增问题（按 ID 合并）。
3. 补齐缺失的追溯边（traceLinks）与活动流（activityFlows）：除需求/用例/场景互连外，每条需求还应能通过资源追溯边
   落到 aggregate/table/api，使追溯表资源列无缺口。E 阶段已补全时，traceLinks 可直接省略（保留快照原值）或原样完整返回；
   确需补充时输出完整 traceLinks 块（原有全部边 + 新增边），不得只输出新增子集。activityFlows 同理，输出时保留已有活动流。
   输出保持紧凑，traceLinks 总量控制在 ≤160 条。
4. 不重画已完成的边界与契约；不新增 PBC、聚合、表或接口。`
	}
	return ""
}

// adRenderPBCContextPrompt 为阶段二（pbc_detail）渲染本 PBC 专属上游上下文（宏观边界 + PRD + AT + 原型摘要）。
// 严格限定字符预算防止撑爆模型上下文，同时按阶段强调本阶段应重点吸收的材料。
func adRenderPBCContextPrompt(stage, subStage string, pctx *ADPBCDesignContext) string {
	if pctx == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n【PBC 级详细设计作用域与上游材料（两段式 AD 阶段二）】\n")
	fmt.Fprintf(&b, "目标 PBC：%s《%s》（交付单元：%s / %s）\n",
		strings.TrimSpace(pctx.PBCID), strings.TrimSpace(pctx.PBCName),
		strings.TrimSpace(pctx.UnitID), strings.TrimSpace(pctx.UnitName))
	if strings.TrimSpace(pctx.Responsibility) != "" {
		fmt.Fprintf(&b, "PBC 职责：%s\n", strings.TrimSpace(pctx.Responsibility))
	}
	if strings.TrimSpace(pctx.Boundary) != "" {
		fmt.Fprintf(&b, "PBC 边界：%s\n", strings.TrimSpace(pctx.Boundary))
	}
	b.WriteString("单 PBC 详细设计硬性边界：\n")
	b.WriteString("- 本次仅针对上述目标 PBC 推导阶段 C–F，严禁改写或新增其他 PBC；所有聚合/组件/物理表/接口/事件必须归属该目标 PBC。\n")
	b.WriteString("- 跨 PBC 异步事件与东西向消费方硬性规则：若领域事件由本项目内其他兄弟 PBC 消费，`events.consumers` / `eventSpecs.consumerPbcIds` **必须填写下方清单中对应的项目内兄弟 PBC ID（如 `PBC-002`）**（系统允许单 PBC 详细设计在事件与东西向接口消费方引用项目内兄弟 `PBC-xxx`，不会触发 REF_TARGET_MISSING）；**仅当消费方确实属于项目外部系统或外部参与方时**，才填写快照 `actors` 中已登记的 `ACT-xxx`；严禁将内部兄弟 PBC 消费事件错写成外部 `ACT-xxx`。\n")
	b.WriteString("- 除上述跨 PBC 消费方允许填写兄弟 `PBC-xxx` 外，南北向接口 `consumers` 与域内时序 `from`/`to` 仍须使用快照中已登记的对象 ID（本 PBC、本 PBC 组件、`actors` 中的角色或外部系统）。\n")
	if stage == ADDesignStageE {
		b.WriteString("- 阶段 E 需求覆盖边界：仅需覆盖归属当前目标 PBC 的需求及本 PBC 的 PRD / AT 场景，严禁为其他兄弟 PBC 的需求编造用例或验收场景。\n")
	}
	if len(pctx.SiblingPBCs) > 0 {
		b.WriteString("\n本项目全部兄弟 PBC 清单（跨 PBC 异步事件消费方与东西向调用方必须优先引用下列 PBC ID）：\n")
		for _, peer := range pctx.SiblingPBCs {
			fmt.Fprintf(&b, "- %s %s", strings.TrimSpace(peer.ID), strings.TrimSpace(peer.Name))
			if strings.TrimSpace(peer.Responsibility) != "" {
				fmt.Fprintf(&b, "：%s", strings.TrimSpace(peer.Responsibility))
			}
			b.WriteString("\n")
		}
	}
	if strings.TrimSpace(pctx.MacroSummary) != "" {
		fmt.Fprintf(&b, "\n项目宏观 AD 战略边界与同项目其他 PBC 概览（用于保持全局概念与边界一致，不要把其他 PBC 的职责画进本 PBC）：\n%s\n",
			adTruncatePromptRunes(pctx.MacroSummary, 4000))
	}
	if strings.TrimSpace(pctx.PRDText) != "" {
		fmt.Fprintf(&b, "\n本 PBC 最新 PRD 正文（版本 %s，详细聚合/字段/物理表/南北向接口与业务规则的核心真相源）：\n%s\n",
			strings.TrimSpace(pctx.PRDVersion), adTruncatePromptRunes(pctx.PRDText, 18000))
	} else {
		b.WriteString("\n提示：本 PBC 本次以「跳过 PRD 快速生成」发起，请严格依据项目 BRD 事实与项目宏观 AD 边界推导，缺失细节记录在 openQuestions 中。\n")
	}
	if strings.TrimSpace(pctx.ATText) != "" {
		atHint := "请确保接口、错误码、状态迁移与边界规则能完整支撑下列 AT 场景"
		if stage == ADDesignStageE {
			atHint = "阶段 E 必须精准吸收并覆盖下列已导入的 AT 验收场景（给出对应 useCases、acceptanceScenarios 与 traceLinks）"
		}
		fmt.Fprintf(&b, "\n本 PBC 最新 AT 验收场景（版本 %s；%s）：\n%s\n",
			strings.TrimSpace(pctx.ATVersion), atHint, adTruncatePromptRunes(pctx.ATText, 12000))
	}
	if strings.TrimSpace(pctx.ProtoSummary) != "" {
		protoHint := "请参考下方原型设计的页面交互、表单字段、状态标签与操作按钮"
		switch stage {
		case ADDesignStageC:
			protoHint = "阶段 C 请结合原型中的角色操作按钮、状态标签与交互流程，对齐聚合命令（commands）、状态迁移（stateMachine）与实体核心属性"
		case ADDesignStageD:
			switch subStage {
			case ADDesignStageD1:
				protoHint = "阶段 D1 请对照原型中的表单输入项、表格展示列与状态标签，核对物理表字段（columns）与状态列的完整性，避免漏掉界面必备字段"
			case ADDesignStageD2:
				protoHint = "阶段 D2 请产出与原型页面导航、查询筛选、分页列表、新增/编辑表单、状态流转按钮及操作端点严格一一对应的南北向 API 与请求/响应 DTO"
			default:
				protoHint = "阶段 D 请同时对照原型表单与表格列核对物理表字段完整性，并产出与原型查询筛选、分页列表、表单提交及状态流转按钮一一对应的南北向 API 与 DTO"
			}
		case ADDesignStageE:
			protoHint = "阶段 E 请结合原型中的角色页面操作路径、表单校验与状态流转按钮，对齐用例（useCases）与验收场景（acceptanceScenarios）"
		}
		fmt.Fprintf(&b, "\n本 PBC 原型设计语义摘要（版本 %s；%s）：\n%s\n",
			strings.TrimSpace(pctx.ProtoVersion), protoHint, adTruncatePromptRunes(pctx.ProtoSummary, 4500))
	}
	b.WriteString("【PBC 上游材料结束】\n")
	return b.String()
}

func adTruncatePromptRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(rs[:maxRunes])) + "\n…（已按上下文预算截断）"
}
