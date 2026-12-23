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
	allow := ADDesignStageAllowedBlocks(in.Stage)
	allowJSON, _ := json.Marshal(allow)

	var b strings.Builder
	fmt.Fprintf(&b, "阶段：%s（%s）\n", in.Stage, stageName)
	fmt.Fprintf(&b, "设计规范版本：%s\n提示模板版本：%s\n目标设计 Schema：%s\n",
		ADDesignSpecVersion, spec.PromptVersion, spec.OutputSchema)
	if in.Run.RunID != "" {
		fmt.Fprintf(&b, "运行：%s，范围：%s，BRD 版本：%s（摘要 %s）\n",
			in.Run.RunID, in.Run.Scope, in.Run.BRDVersion, in.Run.BRDDigest)
	}
	fmt.Fprintf(&b, "本阶段允许写的块：%s\n", string(allowJSON))
	if len(spec.CarriedBlocks) > 0 {
		fmt.Fprintf(&b, "必须保留的更早阶段块：%s\n", strings.Join(spec.CarriedBlocks, "、"))
	}
	if contract := adStageFieldContractText(in.Stage); contract != "" {
		b.WriteString("\n" + contract + "\n")
	}

	base, _ := json.Marshal(in.Base)
	fmt.Fprintf(&b, "\n已有设计快照（只读，作为本阶段的输入）：\n%s\n", string(base))

	if in.Attempt > 0 {
		req := BuildADStageCorrectionRequest(in.Run.RunID, in.Stage, in.Attempt, in.Base, in.Issues)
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
	} else {
		fmt.Fprintf(&b, "\n请按阶段 %s 的要求输出 JSON 对象。\n", in.Stage)
	}
	return adDesignSystemBase + "\n\n" + adDesignStageInstruction(in.Stage), b.String(), true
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

// adDesignStageInstruction 是每阶段的具体要求。
func adDesignStageInstruction(stage string) string {
	switch stage {
	case ADDesignStageB:
		return `本阶段任务：
1. 从业务事实里识别顶层领域（domains），再划分子域（subdomains，kind 取 core/supporting/generic）。
2. 为每个子域给出限界上下文（boundedContexts），并写上下文映射（contextMappings，端点写上下文 ID）。
3. 由业务能力推导 PBC 候选（pbcs）：职责、边界、所属上下文；PBC 是部署边界，不要求与子域一一对应。
4. 给出领域概念（concepts）与概念关系（conceptRelations）：每个概念必须填写四色原型语义 color（严禁留空，只取枚举值）：moment_interval（时标与凭证，如合同/工单/巡检计划/告警/抄表记录/账单/作业许可）、role（角色，如租户/运维人员/审核员）、party_place_thing（参与方、地点与物品，如园区/楼宇/楼层/房间/设备/计量表）、description（描述与规格，如物模型/质量码/SLA/碳排因子）。
5. 不得把数据库、缓存、消息队列、网关这类技术组件当领域或子域。
6. 若「已有设计快照」的 pbcs 中已包含来源为 source_fact（来自 BRD「PBC 边界」章节）的既定 PBC，必须严格保持这些 PBC 的数量、ID 与名称完全不变，只补全它们的 contextId、boundary、dependsOnPbcIds（必要时细化 responsibility），严禁新增、删减、拆分或改名 PBC；所有业务子域与限界上下文必须归入这些既定 PBC 之中。`
	case ADDesignStageC:
		return `本阶段任务：
1. 逐一核对「已有设计快照」里的每一个 PBC（pbcs），每个 PBC 必须至少划分 1 个聚合（aggregates，写清 pbcId、聚合根、实体、值对象），
   不得遗漏任何 PBC（包括支撑域/接入域/平台底座类 PBC）；每个聚合的 root 必须与 entities 中某个实体的 name 完全一致（或与聚合 name 同名）。
2. 每个命令（commands）、不变量（invariants）、状态迁移（stateMachine）都必须回指「已有设计快照」businessRules 中真实存在的业务规则 ID（ruleIds / ruleId），严禁编造不存在的 RUL-xxx（可多处复用同一条真实规则 ID）。
3. 领域服务（domainServices）与领域事件（domainEvents）写在所属聚合下。
4. 跨聚合协作以 ID 引用表达，不要把领域关系画成数据库外键。`
	case ADDesignStageD:
		return `本阶段任务：
1. 为每个 PBC 给出独立服务组件（components，必须写 ownerPbcId）与数据存储/中间件（datastores / middleware，必须有主）；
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
     且 Then 含「唯一/一次/不重复/返回/拒绝/不改变/不变/保持」等可核对断言。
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
