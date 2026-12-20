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
5. 不得跨 PBC 直接写库；PBC 间的协作只通过接口或事件表达。`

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
- 字段名、枚举与引用必须严格按上面的输出字段契约与本轮相关字段契约，不要自拟字段名。
修正请求：
%s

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
4. 给出领域概念（concepts，四色语义可空表示待确认）与概念关系（conceptRelations）。
5. 不得把数据库、缓存、消息队列、网关这类技术组件当领域或子域。`
	case ADDesignStageC:
		return `本阶段任务：
1. 为每个 PBC 划分聚合（aggregates），写聚合根、实体、值对象。
2. 每个命令（commands）、不变量（invariants）、状态迁移（stateMachine）都必须回指业务规则 ID（ruleIds / ruleId）。
3. 领域服务（domainServices）与领域事件（domainEvents）写在所属聚合下。
4. 跨聚合协作以 ID 引用表达，不要把领域关系画成数据库外键。`
	case ADDesignStageD:
		return `本阶段任务：
1. 为每个 PBC 给出独立服务组件（components，必须写 ownerPbcId）与数据存储/中间件（datastores / middleware，必须有主）。
2. 接口（apis）必须有方向：南北向（north_south）是端/外部系统对 PBC 的契约，东西向（east_west）是 PBC 之间的协作契约；
   apiSpecs 记录归属与消费方，method 大写、path 以 / 开头。
3. 事件（events / eventSpecs）：每个订阅主题必须有发布方，写生产者、消费者、方向与载荷摘要。
4. 物理表（tables）必须关联聚合（aggregateId）与所属 PBC（pbcId），表的 PBC 必须与聚合的 PBC 相同。
5. 系统级时序（systemSequences）从 BRD 角色的业务动作出发；PBC 内时序（pbcSequences）只讲本 PBC 内部协作。`
	case ADDesignStageE:
		return `本阶段任务：
1. 从 BRD 场景推导用例（useCases，关联 actorIds 与 requirementIds）。
2. 关键用例给出活动流（activityFlows），覆盖主成功路径、拒绝/非法状态、幂等/重复提交、异步失败与重试。
3. 每条需求至少被一个 acceptanceScenario（Given/When/Then）或用例覆盖，并用 traceLinks 写明追溯。
4. 断言写业务可观察的结果，不写实现细节；不要声称任何测试已执行。`
	case ADDesignStageF:
		return `本阶段任务：
1. 通读已完成的设计，只针对具体问题给修订建议与待确认问题（openQuestions）。
2. 不要重画已完成的边界与契约；确需变更时写进 openQuestions 并说明影响范围。
3. 补齐缺失的追溯边（traceLinks）与活动流（activityFlows）。
4. 不新增 PBC、聚合、表或接口。`
	}
	return ""
}
