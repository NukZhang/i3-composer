package bff

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/agentexec"
	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 本文件实现 Super Agent 的多轮 Tool Calling 执行器、30 项受控业务工具集以及 L2 拍板执行闭环（#IL26GQ / #IL2A49 / #IL41ZO / #IL4913）。
//
// 所有读写工具严格复用 BFF / Store 既有权威入口，绝不绕过账本 CAS、准入或门禁校验：
//   - L0 只读工具（8 项）：list_projects / get_project_overview / get_unit_state / get_artifact_content / list_items / get_item_detail / get_backlog_generation / analyze_story_dependencies；
//   - L0/L1 低风险写工具（14 项）：create_backlog_item / generate_backlog / confirm_backlog_generation / materialize_backlog_items / answer_backlog_conflict /
//     review_item / update_item_inputs / save_artifact_draft / add_item_note / trigger_item_ai_step / navigate_workbench /
//     create_workspace / create_project / create_unit（后三项是对话内从零开项目的一层，见 superagent_projects.go，Gitee #IL31O0；
//     前四项补的是对话内推进 Backlog 与评审的一段，见 superagent_delivery.go / superagent_stage.go，Gitee #IL2RJD；
//     materialize_backlog_items 把「确认 Backlog」接到「工作项存在」，见 backlog_materialize.go，Gitee #IL46D0）；
//   - L2 高影响拍板工具（8 项）：propose_start_item_run / propose_decide_check / propose_tag_unit / start_story_batch，
//     以及四个「人的确认闸门」confirm_brd / accept_artifact / lock_backlog_inputs / propose_release
//     （见 superagent_gates.go，Gitee #IL41ZO）。它们都只挂起 Decision 确认卡，经人批准后由
//     executeApprovedDecisionAction 真正落账执行。

type superAgentExecutor struct {
	srv     *Server
	version string
}

func newSuperAgentExecutor(s *Server) *superAgentExecutor {
	modelName := "default"
	if s != nil && s.WorkerModel != nil {
		modelName = s.WorkerModel.Name()
	}
	return &superAgentExecutor{
		srv:     s,
		version: artifacts.DigestOf([]byte("superagent-tools/v1/" + modelName)),
	}
}

func (e *superAgentExecutor) Version() string { return e.version }

func (e *superAgentExecutor) Run(ctx context.Context, req domain.ProjectSessionRun, _ func(domain.SessionRuntimeBinding) error) (string, error) {
	if e.srv == nil || e.srv.WorkerModel == nil {
		return "", errors.New("未配置大模型客户端")
	}
	systemPrompt := buildSuperAgentSystemPrompt(req)
	tools := superAgentToolDefs()
	handler := func(toolCtx context.Context, call agentexec.ToolCall) (string, error) {
		return e.srv.dispatchSuperAgentTool(toolCtx, req, call)
	}
	return e.srv.WorkerModel.RunToolLoop(ctx, agentexec.ToolLoopConfig{
		// Model 是每轮参数（Gitee #IL2D3K）：留空沿用部署默认模型。
		Model:        req.Model,
		SystemPrompt: systemPrompt,
		History:      req.History,
		Input:        agentexec.ComposeUserInput(req.Input, req.Attachments),
		Tools:        tools,
		Handler:      handler,
		MaxSteps:     agentexec.DefaultMaxToolSteps,
	})
}

func buildSuperAgentSystemPrompt(req domain.ProjectSessionRun) string {
	var b strings.Builder
	b.WriteString("你是 i3 Composer 交付工作台的 Super Agent，负责与用户通过对话协作查询状态、起草制品、拆建工作项、推进交付及治理发布。\n")
	b.WriteString("请严格遵守以下原则：\n")
	b.WriteString("1. **先查后答、绝不编造**：凡涉及项目、交付单元、工作项、制品、Backlog 生成进度、测试、构建、门禁、Tag、Story 依赖图或发布状态，必须先调用只读工具（含 get_backlog_generation / analyze_story_dependencies）获取账本真实数据；缺少证据时如实说明「判不了」。\n")
	b.WriteString("2. **低风险任务直接执行**：创建工作项（create_backlog_item）、按锁定输入异步发起 Backlog 生成（generate_backlog）、查询生成进度（get_backlog_generation）、确认/拒绝 Backlog 草稿（confirm_backlog_generation）、按已确认草稿生成工作项（materialize_backlog_items）、答复 Backlog 待确认项（answer_backlog_conflict）、跑一次 AI 代码评审（review_item）、更新工作项输入（update_item_inputs）、保存文档草稿（save_artifact_draft）、追加批注（add_item_note）、触发单步 AI 辅助（trigger_item_ai_step）、引导工作台跳转定位（navigate_workbench）可直接调用并向用户汇报结果。\n")
	b.WriteString("3. **高影响操作必须提请 L2 拍板**：启动单条工作项交付流水线（propose_start_item_run）、按 DAG 批量并行启动多个 Story 交付（start_story_batch）、记录验收通过/打回结论（propose_decide_check）、给单元打 Tag 进发布池（propose_tag_unit）、确认 BRD 版本（confirm_brd）、接受制品为当前版（accept_artifact）、锁定 Backlog 输入快照（lock_backlog_inputs）、发起项目级发布（propose_release）必须调用对应工具生成挂起的 L2 确认卡，等用户在页面点击「批准执行」，不得声称已直接执行。\n")
	b.WriteString("4. **从零到打 tag 的完整链路**：按 建单元（create_unit）→ 确认 BRD（confirm_brd，L2；必须指明版本）→ 保存/接受制品（save_artifact_draft 存草稿，accept_artifact 接受为当前版，L2）→ 锁定 Backlog 输入（lock_backlog_inputs，L2，锁定是人的确认动作，工具不代锁）→ 异步生成 Backlog（generate_backlog，缺输入如实说哪一类缺）→ 查询生成进度（get_backlog_generation，待草稿就绪且 canConfirm=true 后再确认，切勿在 queued/running 时盲重试确认）→ 确认 Backlog（confirm_backlog_generation）→ **按草稿生成工作项（materialize_backlog_items）** → 启动执行（propose_start_item_run，L2）→ 看阶段（get_unit_state / get_item_detail 里的 stage 与 stages 说明卡在哪一步）→ 评审（review_item）→ 打 tag（propose_tag_unit，L2）→ 发布（propose_release，L2）推进；每一步都真实落账，并在汇报里写清「做了什么、结果如何、去哪儿看」（用工具返回的 NavTarget 引导）。\n")
	b.WriteString("4.1 **确认 Backlog 之后要生成工作项才能启动执行**：materialize_backlog_items 只收 unitId + generationId，按已确认那一版草稿逐条生成工作项，验收口径取自该 Story 已关联的 Given/When/Then 用例，数据范围取自用例的「数据」字段或锁定 AD 里真实出现的库表（推不出来就报失败并说明缺什么，不要自己编表名），责任人用与导入一致的默认值（BA 业务 / SA 系统）。工具是幂等的：同一版重复调用只会跳过已生成的那几条。任何一条 failed 都要如实告诉用户是哪条、缺什么，不要跳过不提。\n")
	b.WriteString("4.2 **需要人从几个方案里选一个时，把选项摆进卡片**：如发布环境这类多选一的决定，用 propose_release 这类带选项的工具把候选项交给卡片，不要替人选，也不要把「选哪个环境」写进问题正文让人打字回答。人点了哪一项，结论里会带回 optionKey，你据此继续。\n")
	b.WriteString("5. **从零开项目**：当前会话没有绑定项目时，不要要求用户先去交付工作台。用户说要立项/开项目，就用 create_project 建项目（name 必填，≤40 字；ws 可空；start=brd 时顺带建 0.1 的 BRD 草稿；仓库绑定只引用已登记的 credentialId，绝不要让用户在对话里贴 token）。需要先有一个工作空间归拢项目时用 create_workspace（name ≤40 字，use 可为 org 或 team）。项目建好后当前会话会自动绑定到新项目，之后可直接 create_unit 建交付单元、save_artifact_draft 写 BRD、create_backlog_item 拆工作项。工具返回里 projectId / workspaceId / unitId 是唯一可信的 ID 来源，绝不编造。\n")
	b.WriteString("6. **页面与对话联动**：如果用户正在查看某个项目、单元或工作项（见下方页面上下文），且口头提到「当前项目/这个单元/这条工作项/当前文档」，请优先使用页面上下文中的对应 ID；在完成建单、保存草稿或需要用户查看结果时，可用清晰简洁的简体中文 Markdown 汇报，必要时配合 navigate_workbench 引导跳转。\n")

	var ctxLines []string
	if strings.TrimSpace(req.Role) != "" {
		ctxLines = append(ctxLines, "- 当前操作角色："+req.Role)
	}
	if strings.TrimSpace(req.ProjectID) != "" {
		ctxLines = append(ctxLines, "- 当前会话绑定项目："+req.ProjectID)
	} else {
		// 空对话起点（Gitee #IL31O0）：没有项目不是「缺参数」，而是「还没立项」。
		// 明说这一点，模型才不会先要求用户去交付工作台建项目。
		ctxLines = append(ctxLines, "- 当前会话尚未绑定项目：这是空对话起点。用户要开项目时直接调用 create_project（必要时先 create_workspace），建好后会话会自动绑定。")
	}
	if pc := req.PageContext; pc != nil {
		if pc.View != "" {
			ctxLines = append(ctxLines, "- 当前工作台视图："+pc.View)
		}
		if pc.ProjectID != "" {
			ctxLines = append(ctxLines, "- 页面选中项目："+pc.ProjectID)
		}
		if pc.UnitID != "" {
			ctxLines = append(ctxLines, "- 页面选中交付单元："+pc.UnitID)
		}
		if pc.ItemID != "" {
			ctxLines = append(ctxLines, "- 页面选中工作项："+pc.ItemID)
		}
		if pc.Artifact != "" {
			ctxLines = append(ctxLines, "- 页面当前制品："+pc.Artifact)
		}
		if pc.URL != "" {
			ctxLines = append(ctxLines, "- 页面 URL："+pc.URL)
		}
	}
	if len(ctxLines) > 0 {
		b.WriteString("\n【当前上下文】\n")
		b.WriteString(strings.Join(ctxLines, "\n"))
		b.WriteString("\n")
	}
	if strings.TrimSpace(req.Rules) != "" {
		b.WriteString("\n")
		b.WriteString(req.Rules)
		b.WriteString("\n")
	}
	return b.String()
}

func superAgentToolDefs() []agentexec.ToolDef {
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return []agentexec.ToolDef{
		{
			Name:        "create_workspace",
			Description: "新建工作空间（项目可以归入它）。同名工作空间已存在时直接沿用，不重复创建。需要 ActPbc 权限。",
			Parameters: obj(map[string]any{
				"name": str("工作空间名称，不超过 40 字"),
				"use":  str("可选用途：org（按客户/园区）或 team（按团队），也可留空"),
			}, "name"),
		},
		{
			Name:        "create_project",
			Description: "在对话里新建项目并让当前会话绑定到它（无需切到交付工作台）。同一会话内同名同参数的重试复用同一个项目。需要 ActPbc 权限。",
			Parameters: obj(map[string]any{
				"name":  str("项目名称，不超过 40 字"),
				"ws":    str("可选，归属的工作空间 ID（先用 create_workspace 建或从 list_projects 里选）"),
				"start": str("可选，填 brd 表示建项目时顺带建 0.1 的空白 BRD 草稿"),
				"repo": map[string]any{
					"type":        "object",
					"description": "可选，仓库绑定。只引用已登记的 Git 凭据（credentialId），不要在对话里传 token 明文。",
					"properties": map[string]any{
						"provider":     str("github / gitlab / gitee"),
						"repo":         str("仓库地址（GitHub 为 owner/repo，GitLab 为项目路径或数字 ID）"),
						"branch":       str("可选，分支；留空由仓库默认分支决定"),
						"subdir":       str("可选，代码在仓库里的根路径"),
						"autoPr":       map[string]any{"type": "boolean", "description": "可选，交付后是否自动开 PR/MR"},
						"credentialId": str("已在配置页登记的 Git 凭据 ID"),
					},
					"required": []string{"provider", "repo", "credentialId"},
				},
			}, "name"),
		},
		{
			Name:        "create_unit",
			Description: "在指定项目下新建交付单元（PBC 或 Agent）。proj 留空时用当前会话绑定的项目；同项目同名同构单元已存在时直接沿用。需要 ActPbc 权限。",
			Parameters: obj(map[string]any{
				"proj":           str("项目 ID；留空用当前会话绑定项目"),
				"name":           str("单元名称，不超过 40 字"),
				"kind":           str("可选构成：pbc（默认）或 agent"),
				"id":             str("可选，自定义单元 ID（小写字母开头的 a-z0-9-，2–24 位）；留空自动生成"),
				"agentId":        str("agent 单元必填：交付的 Agent ID"),
				"code":           str("可选，单元编码，默认 PBC-<ID>"),
				"responsibility": str("可选，职责说明，不超过 240 字"),
			}, "name"),
		},
		{
			Name:        "list_projects",
			Description: "列出工作台全部未归档项目及其下交付单元概况（ID、名称、类型、HEAD、最新 Tag）。",
			Parameters:  obj(map[string]any{}),
		},
		{
			Name:        "get_project_overview",
			Description: "查询指定项目的 BRD 版本、交付单元列表、各单元最新提交/Tag/状态及工作项统计。",
			Parameters:  obj(map[string]any{"projectId": str("项目 ID，例如 p1")}, "projectId"),
		},
		{
			Name:        "get_unit_state",
			Description: "查询指定交付单元当前 HEAD 提交版本号、已发布 Tag 列表（tags/latestTag）、制品版本、测试通过数、门禁状态、验收清单、Backlog 工作项概览，以及每个工作项当前停在五步（prepare/clarify/plan/build/verify）中的哪一步与各阶段项数（判不了时是 unknown 并说明原因）。",
			Parameters:  obj(map[string]any{"unitId": str("交付单元 ID，例如 fee")}, "unitId"),
		},
		{
			Name:        "get_artifact_content",
			Description: "读取指定单元或项目的最新制品正文（BRD/PRD/AD/AT/Backlog/Proto），超长自动截断并标明总长度。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID（读 BRD 时也可填项目 ID 或该项目的任意单元 ID）"),
				"kind":   str("制品类型：BRD / PRD / AD / AT / Backlog / Proto"),
			}, "unitId", "kind"),
		},
		{
			Name:        "list_items",
			Description: "列出指定交付单元的全部或按状态过滤的 Backlog 工作项（归一化执行阶段、节点、Tag 与准入状态，与详情页/需求池完全同源）。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"status": str("可选状态过滤，支持归一化阶段（todo / doing / stuck / done）或执行态（idea / running / waiting / verified / tagged / published / blocked / failed）"),
			}, "unitId"),
		},
		{
			Name:        "get_item_detail",
			Description: "查看指定工作项完整详情（描述、准入输入、五步阶段进度 stages 与当前 stage、验收标准、最近执行与评审结论、评审是否阻断打 tag 的 verifyBlock、近期批注与事实）。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"itemId": str("工作项 ID，例如 US-01"),
			}, "unitId", "itemId"),
		},
		{
			Name:        "create_backlog_item",
			Description: "在指定交付单元的 Backlog 真实创建一条新的工作项（直接落账并推送 SSE 刷新前端）。",
			Parameters: obj(map[string]any{
				"unitId":      str("交付单元 ID"),
				"title":       str("工作项标题（不超过 80 字）"),
				"type":        str("可选类型：feature / new / defect / backlog / doc，默认 feature"),
				"description": str("可选需求背景或补充描述"),
				"mode":        str("可选交付模式：fast / standard，默认 fast"),
			}, "unitId", "title"),
		},
		{
			Name:        "update_item_inputs",
			Description: "更新指定工作项的标题、描述及 STEP 0 准入输入（验收条件 acceptance、数据范围 data、验收人 acceptBy、合规背责人 complyBy），落账并推送 SSE，同时返回最新准入判定结果。",
			Parameters: obj(map[string]any{
				"unitId":      str("交付单元 ID"),
				"itemId":      str("工作项 ID"),
				"title":       str("可选新标题（未开始执行时生效）"),
				"description": str("可选补充描述"),
				"acceptance":  str("可选验收条件，多条用换行分隔或传字符串数组（推荐「当……则……」或 Given/When/Then 格式）"),
				"data": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "可选数据范围库表/字段清单（如 [\"fee.bill.amount\"]；亦兼容逗号/分号/换行分隔的字符串）",
				},
				"acceptBy": str("可选验收人，如「BA 业务」"),
				"complyBy": str("可选合规背责人，如「SA 系统」"),
			}, "unitId", "itemId"),
		},
		{
			Name:        "save_artifact_draft",
			Description: "保存指定交付单元的制品草稿（PRD/AD/AT/Backlog/Proto）或项目 BRD 草稿，落账并推送 SSE。",
			Parameters: obj(map[string]any{
				"unitId":  str("交付单元 ID（保存 BRD 时可传单元 ID 或项目 ID）"),
				"kind":    str("制品类型：BRD / PRD / AD / AT / Backlog / Proto"),
				"content": str("完整的 Markdown 或原型正文内容"),
				"summary": str("可选变更说明摘要"),
			}, "unitId", "kind", "content"),
		},
		{
			Name:        "add_item_note",
			Description: "向指定工作项追加协作批注或评审意见（写入工作项账本并推送 SSE）。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"itemId": str("工作项 ID"),
				"text":   str("批注或评审意见正文"),
			}, "unitId", "itemId", "text"),
		},
		{
			Name:        "trigger_item_ai_step",
			Description: "触发指定工作项的单步 AI Spec Kit 辅助（specify / clarify / plan / review）。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"itemId": str("工作项 ID"),
				"step":   str("阶段名：specify / clarify / plan / review"),
				"text":   str("可选额外要求或澄清内容"),
			}, "unitId", "itemId", "step"),
		},
		{
			Name:        "generate_backlog",
			Description: "按当前已锁定的输入快照异步发起 Backlog 生成。输入未就绪或快照未锁定/已过期时如实返回缺口，不发起生成，也不替人锁定快照。生成为异步执行，草稿就绪前确认会被拒，发起后请使用 get_backlog_generation 查询进度，待就绪后再调用 confirm_backlog_generation。",
			Parameters:  obj(map[string]any{"unitId": str("交付单元 ID")}, "unitId"),
		},
		{
			Name:        "get_backlog_generation",
			Description: "只读查询指定 Backlog 生成任务的当前状态与进度（queued / running / generated / confirmed / rejected / failed）、Story/Task/Test 计数、阶段进度、失败原因、是否可重试（canRetry）及是否可确认（canConfirm）。在 generate_backlog 发起后、confirm_backlog_generation 确认前用于核对草稿是否已就绪。",
			Parameters: obj(map[string]any{
				"unitId":       str("交付单元 ID"),
				"generationId": str("Backlog 生成记录 ID（generate_backlog 返回的 generationId）"),
			}, "unitId", "generationId"),
		},
		{
			Name:        "confirm_backlog_generation",
			Description: "确认或拒绝一版 Backlog 草稿（confirm=pass 确认 / reject 拒绝，拒绝必须给 note）。若生成仍处于 queued 或 running，将返回可机读的进行中状态与等待建议（status / inProgress / retryAfterMs），需先通过 get_backlog_generation 查询进度并在草稿就绪后再确认；核对清单未通过时如实返回原因，不假装已确认。",
			Parameters: obj(map[string]any{
				"unitId":       str("交付单元 ID"),
				"generationId": str("Backlog 生成记录 ID（generate_backlog 返回的 generationId）"),
				"confirm":      str("pass（确认）或 reject（拒绝）"),
				"note":         str("可选说明；reject 时必填，会原样作为拒绝理由落账"),
			}, "unitId", "generationId", "confirm"),
		},
		{
			Name:        "materialize_backlog_items",
			Description: "把已确认的 Backlog 草稿按 Story 生成工作项（含验收口径、数据范围、责任人），幂等、可重跑；尚未确认的草稿会被拒。返回逐条 created / skipped / failed 与原因。",
			Parameters: obj(map[string]any{
				"unitId":       str("交付单元 ID"),
				"generationId": str("Backlog 生成记录 ID（confirm_backlog_generation 确认过的那一版）"),
			}, "unitId", "generationId"),
		},
		{
			Name:        "answer_backlog_conflict",
			Description: "集中答复一条 Backlog 待确认项，答复落账后返回还剩几条阻塞项、这一版能否确认。",
			Parameters: obj(map[string]any{
				"unitId":       str("交付单元 ID"),
				"generationId": str("Backlog 生成记录 ID"),
				"conflictId":   str("待确认项编号（如 CF-XXXXXXXX）"),
				"answer":       str("答复正文：写清按哪一侧口径执行"),
			}, "unitId", "generationId", "conflictId", "answer"),
		},
		{
			Name:        "review_item",
			Description: "对工作项跑一次 AI 代码评审，返回结论（pass / changes_requested / needs_verification / unknown）与阻断项清单；正等着打 tag 时同时给出打 tag 会不会被拦住。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"itemId": str("工作项 ID"),
			}, "unitId", "itemId"),
		},
		{
			Name:        "navigate_workbench",
			Description: "在对话中生成一条工作台导航卡片，引导前端或用户直接跳转到指定页面、单元、工作项或制品。打开单个工作项详情页时请使用 view=\"item\" 并传入 itemId。",
			Parameters: obj(map[string]any{
				"view":      str("目标视图：home / projects / brd / plan / proto / build / verify / orch / item / workers / notify / trace（打开单个工作项时填 item）"),
				"projectId": str("可选项目 ID"),
				"unitId":    str("可选交付单元 ID"),
				"itemId":    str("可选工作项 ID"),
				"artifact":  str("可选制品名，如 prd / ad / at / backlog / brd"),
				"label":     str("可选按钮展示文案，如「在工作台打开 US-01」"),
			}, "view"),
		},
		{
			Name:        "propose_start_item_run",
			Description: "发起 L2 拍板确认卡，提请用户批准启动指定工作项的交付流水线（不会绕过人审直接启动）。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"itemId": str("工作项 ID"),
				"reason": str("发起执行的理由与影响说明"),
			}, "unitId", "itemId", "reason"),
		},
		{
			Name:        "propose_decide_check",
			Description: "发起 L2 拍板确认卡，提请用户批准记录指定工作项/验收项的验收结论（通过或打回）。",
			Parameters: obj(map[string]any{
				"unitId":  str("交付单元 ID"),
				"itemId":  str("工作项或验收项 ID"),
				"verdict": str("验收结论：pass（通过）或 fail（不通过/打回）"),
				"note":    str("验收依据、问题说明或批注"),
			}, "unitId", "itemId", "verdict", "note"),
		},
		{
			Name:        "propose_tag_unit",
			Description: "发起 L2 拍板确认卡，提请用户批准给指定交付单元打 Tag 并进入发布编排池。",
			Parameters: obj(map[string]any{
				"unitId":  str("交付单元 ID"),
				"version": str("建议或目标版本标识/说明"),
				"note":    str("打 Tag 的理由与核验说明"),
			}, "unitId", "version", "note"),
		},
		{
			Name:        "analyze_story_dependencies",
			Description: "只读分析指定交付单元 User Story 之间的显式前置依赖、环路、拓扑并行波次、隐式共享数据冲突、当前可并行启动集合以及单元合入模式（mergeMode）。",
			Parameters: obj(map[string]any{
				"unit": str("交付单元 ID，例如 fee"),
				"storyIds": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "可选，指定要分析的 Story ID 列表；为空时自动分析该单元全部未完成 Story",
				},
			}, "unit"),
		},
		{
			Name:        "start_story_batch",
			Description: "发起 L2 拍板确认卡，提请用户批准按 Story DAG 依赖拓扑批量并行启动多个 User Story 交付；审批通过后自动启动入度为 0 的并行 Story 并将有依赖的 Story 排入等待队列。",
			Parameters: obj(map[string]any{
				"unit": str("交付单元 ID，例如 fee"),
				"storyIds": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "可选，指定要批量交付的 Story ID 列表；为空时自动选取该单元全部未完成 Story",
				},
				"maxParallel": map[string]any{
					"type":        "integer",
					"description": "可选最大并行数，默认 3",
				},
				"mergeMode": str("可选合入模式：auto（默认，自动 Squash 合入 main）或 manual（PR 就绪后等待人工确认合入）"),
				"reason":    str("可选批量启动理由与并行说明"),
			}, "unit"),
		},
		// 四个「人的确认闸门」（Gitee #IL41ZO）：都是 L2 确认卡，批准后由既有 HTTP 入口落地。
		{
			Name:        "confirm_brd",
			Description: "发起 L2 拍板确认卡，提请用户批准确认某一版 BRD 为当前口径。version 必填，不接受「默认最新」。",
			Parameters: obj(map[string]any{
				"proj":    str("项目 ID；留空用当前会话绑定项目"),
				"version": str("要确认的 BRD 版本号（如 v0.3），必须是最新草稿"),
				"reason":  str("可选确认理由；评审结论为有阻断项时必填"),
			}, "version"),
		},
		{
			Name:        "accept_artifact",
			Description: "发起 L2 拍板确认卡，提请用户把指定单元的某一版 PRD/AD/AT 接受为当前版本。AI 生成草稿也能被接受，但接受后来源仍是 AI 生成，不会变成人工口径。前置不满足（如 AD 尚未接受就要接受 AT）会如实返回原因。",
			Parameters: obj(map[string]any{
				"unitId":   str("交付单元 ID"),
				"artifact": str("制品类型：PRD / AD / AT"),
				"version":  str("要接受的版本号，必填"),
				"reason":   str("可选接受理由"),
			}, "unitId", "artifact", "version"),
		},
		{
			Name:        "lock_backlog_inputs",
			Description: "发起 L2 拍板确认卡，提请用户锁定单元当前的 Backlog 五类输入快照。锁定是人的确认动作：批准后由既有锁定入口落快照，返回 snapshotSeq / snapshotHash 可直接用于 generate_backlog。",
			Parameters: obj(map[string]any{
				"unitId": str("交付单元 ID"),
				"token":  str("可选，前置检查给出的核对凭据；给了会核对当前输入仍是这一组"),
			}, "unitId"),
		},
		{
			Name:        "propose_release",
			Description: "发起 L2 拍板确认卡，提请用户把一批已打 tag 的单元发布出去。环境（SIT / UAT / 预发 / 生产）由人在卡片上选，不要传 env；mode=gray 时按 canary 分批放量。",
			Parameters: obj(map[string]any{
				"proj":  str("项目 ID；留空用当前会话绑定项目"),
				"units": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "要发布的单元 ID 清单（必须都已打 tag）"},
				"mode":  str("可选发布方式：full（默认，全量）或 gray（分批放量）"),
				"canary": map[string]any{
					"type":        "object",
					"description": "可选，gray 时必填：batches（每批 units 或 percent）、intervalSeconds、onFailure（stop / continue）",
					"properties": map[string]any{
						"batches": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"units":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									"percent": map[string]any{"type": "integer", "description": "累计占比（1–100）"},
								},
							},
						},
						"intervalSeconds": map[string]any{"type": "integer", "description": "批间间隔秒数，0–300"},
						"onFailure":       str("失败策略：stop（默认，停在已放量比例）或 continue"),
					},
				},
				"note": str("可选发布说明"),
			}, "units"),
		},
	}
}

type superAgentToolOutcome struct {
	Payload        any
	EvidenceKind   string // 默认 "tool"；制品写入用 "artifact"；导航用 "navigation"
	EvidenceName   string // 默认工具名；制品写入用制品名
	EvidenceState  string // 默认 "completed"；可机读拒单等未达成态传 "failed"，避免页面误显成功
	EvidenceStatus string // 默认 "ok"；与 EvidenceState 配套，失败态传 "error"
	Digest         string // artifact 必填 sha256 摘要
	Summary        string
	NavTarget      *store.SessionNavTarget
	NotifyUnit     string // 写操作完成后需触发 SSE 的单元账本
}

func (s *Server) dispatchSuperAgentTool(ctx context.Context, req domain.ProjectSessionRun, call agentexec.ToolCall) (string, error) {
	role := Role(strings.TrimSpace(req.Role))
	if !role.Valid() {
		role = RoleBA
	}
	outcome, err := s.executeSuperAgentTool(ctx, req, role, call)
	evID := makeEvidenceID(call.ID)
	evKind := outcome.EvidenceKind
	if evKind == "" {
		evKind = "tool"
	}
	evName := outcome.EvidenceName
	if evName == "" {
		evName = call.Name
	}
	if err != nil {
		// 工具失败同样落可核对证据，便于页面回看与审计，并把错误回传给模型做优雅解释。
		_, _ = s.RecordSessionEvidence(ctx, req.SessionID, agentexec.SuperAgentID, store.SessionEvidence{
			Kind:      "tool",
			ID:        evID,
			Name:      call.Name,
			ToolName:  call.Name,
			State:     "failed",
			Status:    "error",
			Summary:   fmt.Sprintf("调用 %s 失败：%v", call.Name, err),
			NavTarget: outcome.NavTarget,
		})
		return "", err
	}
	evState := outcome.EvidenceState
	if evState == "" {
		evState = "completed"
	}
	evStatus := outcome.EvidenceStatus
	if evStatus == "" {
		evStatus = "ok"
	}
	ev := store.SessionEvidence{
		Kind:      evKind,
		ID:        evID,
		Name:      evName,
		ToolName:  call.Name,
		State:     evState,
		Status:    evStatus,
		Digest:    outcome.Digest,
		Summary:   outcome.Summary,
		NavTarget: outcome.NavTarget,
	}
	if ev.Summary == "" {
		ev.Summary = "已完成 " + call.Name
	}
	_, _ = s.RecordSessionEvidence(ctx, req.SessionID, agentexec.SuperAgentID, ev)
	if outcome.NotifyUnit != "" {
		s.NotifyChange(outcome.NotifyUnit)
	}
	encoded, mErr := json.Marshal(outcome.Payload)
	if mErr != nil {
		return "", mErr
	}
	return string(encoded), nil
}

func makeEvidenceID(callID string) string {
	clean := strings.TrimSpace(callID)
	if clean != "" && len(clean) <= 100 && sessionEvidenceKeySafe(clean) {
		return "ev-" + clean + "-" + strings.ToLower(rand.Text()[:6])
	}
	return "ev-" + strings.ToLower(rand.Text()[:14])
}

func sessionEvidenceKeySafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return false
		}
	}
	return len(s) > 0
}

// invokeAsRole 以给定角色签发内部请求。headers 用于补请求头（如建项目要的 Idempotency-Key），
// 多个 map 按顺序合并，后写的覆盖先写的。
func (s *Server) invokeAsRole(ctx context.Context, role Role, method, targetPath string, body any, headers ...map[string]string) (int, []byte, error) {
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetPath, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, extra := range headers {
		for name, value := range extra {
			req.Header.Set(name, value)
		}
	}
	cookieRec := httptest.NewRecorder()
	s.Sess.Issue(cookieRec, role)
	for _, ck := range cookieRec.Result().Cookies() {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes(), nil
}

func extractAPIError(status int, raw []byte) error {
	var body struct {
		Error   string `json:"error"`
		Reasons []struct {
			Missing string `json:"missing"`
			Fix     string `json:"fix"`
		} `json:"reasons"`
	}
	if json.Unmarshal(raw, &body) == nil && strings.TrimSpace(body.Error) != "" {
		msg := strings.TrimSpace(body.Error)
		if len(body.Reasons) > 0 {
			var extras []string
			for _, r := range body.Reasons {
				if r.Missing != "" {
					extras = append(extras, r.Missing)
				} else if r.Fix != "" {
					extras = append(extras, r.Fix)
				}
			}
			if len(extras) > 0 {
				msg += "（" + strings.Join(extras, "；") + "）"
			}
		}
		return errors.New(msg)
	}
	return fmt.Errorf("接口返回 HTTP %d", status)
}

func (s *Server) lookupUnitProject(ctx context.Context, unitID string) (store.Unit, bool, error) {
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return store.Unit{}, false, err
	}
	for _, u := range uv.Units {
		if u.ID == unitID {
			return u, true, nil
		}
	}
	return store.Unit{}, false, nil
}

func decodeToolArgs(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = "{}"
	}
	if err := json.Unmarshal([]byte(trimmed), dst); err != nil {
		return fmt.Errorf("工具参数 JSON 解析失败：%w", err)
	}
	return nil
}

func (s *Server) executeSuperAgentTool(ctx context.Context, req domain.ProjectSessionRun, role Role, call agentexec.ToolCall) (superAgentToolOutcome, error) {
	switch call.Name {
	case "create_workspace":
		return s.toolCreateWorkspace(ctx, req, call.Arguments)
	case "create_project":
		return s.toolCreateProject(ctx, req, call.Arguments)
	case "create_unit":
		return s.toolCreateUnit(ctx, req, call.Arguments)
	case "list_projects":
		return s.toolListProjects(ctx)
	case "get_project_overview":
		return s.toolGetProjectOverview(ctx, role, call.Arguments)
	case "get_unit_state":
		return s.toolGetUnitState(ctx, role, call.Arguments)
	case "get_artifact_content":
		return s.toolGetArtifactContent(ctx, role, call.Arguments)
	case "list_items":
		return s.toolListItems(ctx, role, call.Arguments)
	case "get_item_detail":
		return s.toolGetItemDetail(ctx, role, call.Arguments)
	case "create_backlog_item":
		return s.toolCreateBacklogItem(ctx, req, role, call.Arguments)
	case "generate_backlog":
		return s.toolGenerateBacklog(ctx, req, call.Arguments)
	case "get_backlog_generation":
		return s.toolGetBacklogGeneration(ctx, role, call.Arguments)
	case "confirm_backlog_generation":
		return s.toolConfirmBacklogGeneration(ctx, req, call.Arguments)
	case "materialize_backlog_items":
		return s.toolMaterializeBacklogItems(ctx, req, call.Arguments)
	case "answer_backlog_conflict":
		return s.toolAnswerBacklogConflict(ctx, req, call.Arguments)
	case "review_item":
		return s.toolReviewItem(ctx, req, call.Arguments)
	case "update_item_inputs":
		return s.toolUpdateItemInputs(ctx, role, call.Arguments)
	case "save_artifact_draft":
		return s.toolSaveArtifactDraft(ctx, role, call.Arguments)
	case "add_item_note":
		return s.toolAddItemNote(ctx, role, call.Arguments)
	case "trigger_item_ai_step":
		return s.toolTriggerItemAIStep(ctx, role, call.Arguments)
	case "navigate_workbench":
		return s.toolNavigateWorkbench(ctx, call.Arguments)
	case "propose_start_item_run":
		return s.toolProposeStartItemRun(ctx, req, call.Arguments)
	case "propose_decide_check":
		return s.toolProposeDecideCheck(ctx, req, call.Arguments)
	case "propose_tag_unit":
		return s.toolProposeTagUnit(ctx, req, call.Arguments)
	case "analyze_story_dependencies":
		return s.toolAnalyzeStoryDependencies(ctx, role, call.Arguments)
	case "start_story_batch":
		return s.toolProposeStartStoryBatch(ctx, req, role, call.Arguments)
	// 四个「人的确认闸门」（Gitee #IL41ZO）：同样只挂 L2 卡，批准后由既有 HTTP 入口落地。
	// 注意与同名的手动入口区分：这些 name 与 executeApprovedDecisionAction 里的 actionKind
	// 是两套命名空间，工具名多了 propose_/动词前缀，只有 actionKind 才进执行 switch。
	case "confirm_brd":
		return s.toolConfirmBRD(ctx, req, call.Arguments)
	case "accept_artifact":
		return s.toolAcceptArtifact(ctx, req, call.Arguments)
	case "lock_backlog_inputs":
		return s.toolLockBacklogInputs(ctx, req, call.Arguments)
	case "propose_release":
		return s.toolProposeRelease(ctx, req, call.Arguments)
	default:
		return superAgentToolOutcome{}, fmt.Errorf("未知工具：%s", call.Name)
	}
}

func (s *Server) toolListProjects(ctx context.Context) (superAgentToolOutcome, error) {
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	type unitBrief struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		Head      string   `json:"head,omitempty"`
		HeadTag   string   `json:"headTag,omitempty"`
		LatestTag string   `json:"latestTag,omitempty"`
		Tags      []string `json:"tags,omitempty"`
	}
	type projectBrief struct {
		ID    string      `json:"id"`
		Name  string      `json:"name"`
		WS    string      `json:"ws,omitempty"`
		Owner string      `json:"owner,omitempty"`
		Units []unitBrief `json:"units"`
	}
	unitsByProj := map[string][]unitBrief{}
	for _, u := range uv.Units {
		ub := unitBrief{ID: u.ID, Name: u.Name, Kind: u.Kind}
		if facts, err := s.Log.Load(ctx, u.ID); err == nil {
			if v, err := store.Project(u.ID, facts); err == nil {
				if len(v.Commits) > 0 {
					ub.Head = v.Commits[0].No
					ub.HeadTag = v.Commits[0].Tag
				}
				if len(v.Tags) > 0 {
					ub.Tags = append([]string(nil), v.Tags...)
					ub.LatestTag = v.Tags[len(v.Tags)-1]
				} else if ub.HeadTag != "" {
					ub.LatestTag = ub.HeadTag
				}
			}
		}
		unitsByProj[u.Proj] = append(unitsByProj[u.Proj], ub)
	}
	projects := make([]projectBrief, 0, len(pv.Projects))
	for _, p := range pv.Projects {
		if p.Archived {
			continue
		}
		us := unitsByProj[p.ID]
		if us == nil {
			us = []unitBrief{}
		}
		projects = append(projects, projectBrief{
			ID: p.ID, Name: p.Name, WS: p.Ws, Owner: p.Owner, Units: us,
		})
	}
	return superAgentToolOutcome{
		Payload: map[string]any{"projects": projects, "count": len(projects)},
		Summary: fmt.Sprintf("查询到 %d 个活跃项目", len(projects)),
		NavTarget: &store.SessionNavTarget{
			View: "projects", Label: "查看项目列表",
		},
	}, nil
}

func (s *Server) toolGetProjectOverview(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		ProjectID string `json:"projectId"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.ProjectID = strings.TrimSpace(args.ProjectID)
	if args.ProjectID == "" {
		return superAgentToolOutcome{}, errors.New("缺少 projectId")
	}
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	var proj *store.ProjectRow
	for i := range pv.Projects {
		if pv.Projects[i].ID == args.ProjectID {
			proj = &pv.Projects[i]
			break
		}
	}
	if proj == nil {
		return superAgentToolOutcome{}, fmt.Errorf("项目 %s 不存在", args.ProjectID)
	}
	var overview map[string]any
	if code, body, err := s.invokeAsRole(ctx, role, http.MethodGet, "/api/projects/"+url.PathEscape(args.ProjectID)+"/overview", nil); err == nil && code == http.StatusOK {
		_ = json.Unmarshal(body, &overview)
	}
	var brdVer string
	if facts, err := s.sharedLog().Load(ctx, unitsLog); err == nil {
		if brd, err := store.ProjectBRD(facts, args.ProjectID); err == nil && brd != nil {
			brdVer = brd.V
		}
	}
	uv, err := s.loadUnits(ctx)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	units := make([]map[string]any, 0)
	for _, u := range uv.Units {
		if u.Proj != args.ProjectID {
			continue
		}
		entry := map[string]any{"id": u.ID, "name": u.Name, "kind": u.Kind}
		if facts, err := s.Log.Load(ctx, u.ID); err == nil {
			if v, err := store.Project(u.ID, facts); err == nil {
				if len(v.Commits) > 0 {
					entry["head"] = v.Commits[0].No
					entry["headTag"] = v.Commits[0].Tag
				}
				tags := append([]string(nil), v.Tags...)
				if tags == nil {
					tags = []string{}
				}
				entry["tags"] = tags
				if len(tags) > 0 {
					entry["latestTag"] = tags[len(tags)-1]
				} else if len(v.Commits) > 0 && v.Commits[0].Tag != "" {
					entry["latestTag"] = v.Commits[0].Tag
				}
				entry["itemCount"] = len(v.Items)
				entry["tagCount"] = len(tags)
				if v.Test != nil {
					entry["test"] = map[string]any{"pass": v.Test.Pass, "total": v.Test.Total, "commit": v.Test.Commit}
				}
			}
		}
		units = append(units, entry)
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"projectId":  proj.ID,
			"name":       proj.Name,
			"archived":   proj.Archived,
			"brdVersion": brdVer,
			"units":      units,
			"overview":   overview,
		},
		Summary: fmt.Sprintf("已读取项目 %s（%s）概览，共 %d 个交付单元", proj.Name, proj.ID, len(units)),
		NavTarget: &store.SessionNavTarget{
			View: "projects", ProjectID: proj.ID, Label: "查看项目 " + proj.Name,
		},
	}, nil
}

func (s *Server) toolGetUnitState(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	if args.UnitID == "" {
		return superAgentToolOutcome{}, errors.New("缺少 unitId")
	}
	u, ok, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !ok {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodGet, "/api/state?pbc="+url.QueryEscape(args.UnitID), nil)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var st map[string]any
	if err := json.Unmarshal(body, &st); err != nil {
		return superAgentToolOutcome{}, err
	}
	// 精简输出：保留 HEAD 版本号、单元级 Tag、制品版本、测试、门禁、工作项列表摘要，避免把超大制品正文塞进上下文。
	// 注意：/api/state 的投影把提交按新→旧放在 commits[0] 而非顶层 head 字段，此处与工作台顶栏统一口径提取。
	var head, headTag string
	var commitCount int
	if commits, ok := st["commits"].([]any); ok {
		commitCount = len(commits)
		if len(commits) > 0 {
			if first, ok := commits[0].(map[string]any); ok {
				head, _ = first["no"].(string)
				headTag, _ = first["tag"].(string)
			}
		}
	}
	if head == "" {
		head, _ = st["head"].(string)
	}
	tags := make([]string, 0)
	if rawTags, ok := st["tags"].([]any); ok {
		for _, rawTag := range rawTags {
			if tag, ok := rawTag.(string); ok {
				if trimmed := strings.TrimSpace(tag); trimmed != "" {
					tags = append(tags, trimmed)
				}
			}
		}
	}
	latestTag := ""
	if len(tags) > 0 {
		latestTag = tags[len(tags)-1]
	} else if headTag != "" {
		latestTag = headTag
	}
	artVersions := map[string]string{}
	if versions, ok := st["versions"].(map[string]any); ok {
		for k, v := range versions {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				if last, ok := arr[len(arr)-1].(map[string]any); ok {
					if ver, ok := last["v"].(string); ok {
						artVersions[k] = ver
					}
				}
			}
		}
	}
	items, itemSummary, err := s.projectSuperAgentItems(ctx, role, u.ID, "")
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	// 阶段分布按全量算，不受任何过滤影响：各阶段各有多少项是「这个单元推进到哪」的整体回答。
	var stageCounts superAgentStageCounts
	for _, it := range items {
		stageCounts.add(it.Stage)
	}
	// 判不了阶段时把原因汇总一次，免得每个 item 重复同一句话把输出撑大。
	if stageCounts.Unknown > 0 {
		for _, it := range items {
			if it.StageUnknown != "" {
				stageCounts.UnknownReason = it.StageUnknown
				break
			}
		}
	}
	compact := map[string]any{
		"unitId":           u.ID,
		"unitName":         u.Name,
		"projectId":        u.Proj,
		"kind":             u.Kind,
		"head":             head,
		"headTag":          headTag,
		"latestTag":        latestTag,
		"tags":             tags,
		"commitCount":      commitCount,
		"artifactVersions": artVersions,
		"test":             st["test"],
		"gates":            st["gates"],
		"checks":           st["checks"],
		"itemSummary":      itemSummary,
		"stageSummary":     stageCounts,
		"stageKeys":        domain.ItemStageKeys(),
		"items":            items,
	}
	return superAgentToolOutcome{
		Payload: compact,
		Summary: fmt.Sprintf("已读取交付单元 %s（%s）状态与门禁证据", u.Name, u.ID),
		NavTarget: &store.SessionNavTarget{
			View: "plan", ProjectID: u.Proj, UnitID: u.ID, Label: "查看单元 " + u.Name,
		},
	}, nil
}

func normalizeArtifactKind(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "brd":
		return "brd", true
	case "prd":
		return string(domain.PRD), true
	case "ad":
		return string(domain.AD), true
	case "at":
		return string(domain.AT), true
	case "backlog":
		return string(domain.Backlog), true
	case "proto", "prototype":
		return string(domain.Proto), true
	default:
		return "", false
	}
}

func (s *Server) toolGetArtifactContent(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		Kind   string `json:"kind"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	kind, ok := normalizeArtifactKind(args.Kind)
	if !ok {
		return superAgentToolOutcome{}, fmt.Errorf("不支持的制品类型 %q（可选 BRD/PRD/AD/AT/Backlog/Proto）", args.Kind)
	}
	const maxRunes = 6000
	if kind == "brd" {
		projectID := args.UnitID
		if u, found, err := s.lookupUnitProject(ctx, args.UnitID); err == nil && found && u.Proj != "" {
			projectID = u.Proj
		}
		if projectID == "" {
			return superAgentToolOutcome{}, errors.New("读取 BRD 需要提供 unitId 或 projectId")
		}
		code, body, err := s.invokeAsRole(ctx, role, http.MethodGet, "/api/brd?proj="+url.QueryEscape(projectID), nil)
		if err != nil {
			return superAgentToolOutcome{}, err
		}
		if code != http.StatusOK {
			return superAgentToolOutcome{}, extractAPIError(code, body)
		}
		var brd struct {
			V    string `json:"v"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(body, &brd)
		content, total, truncated := clipRunes(brd.Text, maxRunes)
		return superAgentToolOutcome{
			Payload: map[string]any{
				"projectId": projectID, "kind": "BRD", "version": brd.V,
				"content": content, "totalLength": total, "truncated": truncated,
			},
			Summary: fmt.Sprintf("已读取项目 %s 的 BRD（%s，共 %d 字）", projectID, brd.V, total),
			NavTarget: &store.SessionNavTarget{
				View: "brd", ProjectID: projectID, Artifact: "brd", Label: "查看 BRD",
			},
		}, nil
	}

	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	facts, err := s.Log.Load(ctx, u.ID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	v, err := store.Project(u.ID, facts)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	vs := v.Versions[domain.Artifact(kind)]
	if len(vs) == 0 {
		return superAgentToolOutcome{
			Payload: map[string]any{"unitId": u.ID, "projectId": u.Proj, "kind": strings.ToUpper(kind), "exists": false},
			Summary: fmt.Sprintf("单元 %s 尚未生成 %s 制品", u.ID, strings.ToUpper(kind)),
			NavTarget: &store.SessionNavTarget{
				View: "plan", ProjectID: u.Proj, UnitID: u.ID, Artifact: kind, Label: "前往方案页",
			},
		}, nil
	}
	last := vs[len(vs)-1]
	content, total, truncated := clipRunes(last.MD, maxRunes)
	navView := "plan"
	if kind == string(domain.Proto) {
		navView = "proto"
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"unitId": u.ID, "projectId": u.Proj, "kind": strings.ToUpper(kind),
			"version": last.V, "status": last.St, "source": last.Source,
			"content": content, "totalLength": total, "truncated": truncated,
		},
		Summary: fmt.Sprintf("已读取单元 %s 的 %s（%s，共 %d 字）", u.ID, strings.ToUpper(kind), last.V, total),
		NavTarget: &store.SessionNavTarget{
			View: navView, ProjectID: u.Proj, UnitID: u.ID, Artifact: kind, Label: fmt.Sprintf("查看 %s %s", strings.ToUpper(kind), last.V),
		},
	}, nil
}

func clipRunes(text string, limit int) (string, int, bool) {
	rs := []rune(text)
	if len(rs) <= limit {
		return text, len(rs), false
	}
	return string(rs[:limit]) + "\n…（已截断）", len(rs), true
}

// superAgentItemSummary 是 Super Agent 工具集（list_items / get_unit_state）共用的工作项精简摘要，
// 与 /api/items/{id} 及 /api/inbox 使用同一条权威投影与归一化状态链，不含大块 notes[] / steps[] 明细。
type superAgentItemSummary struct {
	ID           string           `json:"id"`
	Title        string           `json:"title"`
	Kind         string           `json:"kind"`
	Parent       string           `json:"parent,omitempty"`
	Type         string           `json:"type"`
	Mode         string           `json:"mode"`
	Run          string           `json:"run"`
	St           string           `json:"st"`
	Phase        domain.ItemPhase `json:"phase"`
	PhaseText    string           `json:"phaseText"`
	Node         string           `json:"node"`
	Reason       string           `json:"reason,omitempty"`
	Version      string           `json:"version,omitempty"`
	Tag          string           `json:"tag,omitempty"`
	Owner        string           `json:"owner"`
	PT           int              `json:"pt"`
	AdmitPass    bool             `json:"admitPass"`
	AdmitMissing []string         `json:"admitMissing,omitempty"`
	// Stage / StageLabel 是这一项当前停在五步里的哪一步（Gitee #IL2RJD）。
	// 取自与工作项详情页同一份 buildItemGuidance；不跑代码链路的项与判不出来的项
	// 一律写 unknown 并把原因放进 StageUnknown，不按 run 硬映射成一个阶段。
	Stage        string `json:"stage"`
	StageLabel   string `json:"stageLabel,omitempty"`
	StageUnknown string `json:"stageUnknown,omitempty"`
}

// superAgentStageCounts 是单元级「各阶段各有多少项」的计数。
// 键与 domain.ItemStageKeys() 对齐，另有 unknown 一档：判不出来的项不许被算进任何一步。
type superAgentStageCounts struct {
	Total   int `json:"total"`
	Prepare int `json:"prepare"`
	Clarify int `json:"clarify"`
	Plan    int `json:"plan"`
	Build   int `json:"build"`
	Verify  int `json:"verify"`
	Unknown int `json:"unknown"`
	// UnknownReason 是 unknown 那一档的一条说明（取第一项的原因）：判不了要说清为什么，
	// 但不必把同一句话在每个工作项上重复一遍。
	UnknownReason string `json:"unknownReason,omitempty"`
}

func (c *superAgentStageCounts) add(stage string) {
	c.Total++
	switch stage {
	case domain.ItemStagePrepare:
		c.Prepare++
	case domain.ItemStageClarify:
		c.Clarify++
	case domain.ItemStagePlan:
		c.Plan++
	case domain.ItemStageBuild:
		c.Build++
	case domain.ItemStageVerify:
		c.Verify++
	default:
		c.Unknown++
	}
}

// superAgentItemCounts 是按归一化阶段汇总的工作项计数，供 get_unit_state 快速概览。
type superAgentItemCounts struct {
	Total  int `json:"total"`
	Todo   int `json:"todo"`
	Doing  int `json:"doing"`
	Stuck  int `json:"stuck"`
	Done   int `json:"done"`
	Tagged int `json:"tagged"`
}

// loadSuperAgentItemLedger 走 s.loadState（含 Dapr 终态对账 reconcileRuns）并构造与 getItem / inbox 同源的 itemStatusLedger。
func (s *Server) loadSuperAgentItemLedger(ctx context.Context, pbc string) (*itemStatusLedger, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return nil, err
	}
	view, err := s.loadState(req, pbc)
	if err != nil {
		return nil, err
	}
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return nil, err
	}
	registry, ledgerName, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return nil, err
	}
	seqs := map[string]int{}
	for _, u := range units.Units {
		if u.ID != "" {
			seqs[u.ID+"\x00"+u.Proj] = u.RegistrySeq
		}
	}
	return &itemStatusLedger{
		view:        view,
		facts:       facts,
		registry:    registry,
		ledger:      ledgerName,
		units:       units,
		registrySeq: seqs,
		updated:     itemUpdatedAt(facts),
		generations: map[string][]store.BacklogGeneration{},
	}, nil
}

// projectSuperAgentItems 按权威投影链生成归一化工作项摘要及按 phase 统计计数，供 list_items 与 get_unit_state 共用。
//
// 每一项同时带上「当前停在五步里的哪一步」（Gitee #IL2RJD）：阶段取自与工作项详情页同一份
// buildItemGuidance（domain.ItemStages + 同一批判据），不按 run / st 硬映射；判不出来写 unknown
// 并把原因带回去，页面上「判不了」的口径在这里也成立。
func (s *Server) projectSuperAgentItems(ctx context.Context, role Role, unitID, statusFilter string) ([]superAgentItemSummary, superAgentItemCounts, error) {
	ledger, err := s.loadSuperAgentItemLedger(ctx, unitID)
	if err != nil {
		return nil, superAgentItemCounts{}, err
	}
	v := ledger.view
	c := reqCtx{Role: role, Signed: true, PBC: unitID}
	// buildItemGuidance 只用到请求的上下文（读账本与回看 Backlog 生成记录），
	// 工具调用没有真实的 HTTP 请求，这里用一个带同一上下文的只读请求顶替。
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return nil, superAgentItemCounts{}, err
	}

	rawItems := make([]*store.Item, 0, len(v.Items))
	for _, it := range v.Items {
		if it != nil {
			rawItems = append(rawItems, it)
		}
	}
	sort.Slice(rawItems, func(i, j int) bool {
		return compareSuperAgentItemOrder(rawItems[i], rawItems[j]) < 0
	})

	rows := make([]superAgentItemSummary, 0, len(rawItems))
	var counts superAgentItemCounts
	for _, it := range rawItems {
		eff := s.applyLiveReviewState(unitID, effectiveTaskItem(v, it))
		st := itemStatus(ledger, eff, c)
		admitRes := domain.Admit(s.admitInput(v, eff))

		counts.Total++
		switch st.Phase {
		case domain.ItemPhaseTodo:
			counts.Todo++
		case domain.ItemPhaseDoing:
			counts.Doing++
		case domain.ItemPhaseStuck:
			counts.Stuck++
		case domain.ItemPhaseDone:
			counts.Done++
		}
		if eff.Run == "tagged" || strings.TrimSpace(eff.Tag) != "" {
			counts.Tagged++
		}

		if !matchesItemStatusFilter(statusFilter, eff, st) {
			continue
		}
		stage, stageLabel, stageUnknown := s.superAgentItemStage(req, ledger, eff, st)
		rows = append(rows, superAgentItemSummary{
			ID:           eff.ID,
			Title:        eff.Title,
			Kind:         eff.Kind,
			Parent:       eff.Parent,
			Type:         eff.Type,
			Mode:         eff.Mode,
			Run:          eff.Run,
			St:           eff.St,
			Phase:        st.Phase,
			PhaseText:    st.PhaseText,
			Node:         st.Node,
			Reason:       st.Reason,
			Version:      eff.Version,
			Tag:          eff.Tag,
			Owner:        eff.Owner,
			PT:           eff.PT,
			AdmitPass:    admitRes.Pass,
			AdmitMissing: admitMissingLabels(admitRes),
			Stage:        stage,
			StageLabel:   stageLabel,
			StageUnknown: stageUnknown,
		})
	}
	return rows, counts, nil
}

// matchesItemStatusFilter 按归一化 phase 或精确 run 过滤：
// 当过滤条件是四档 phase（todo/doing/stuck/done）时只认归一化后的 st.Phase，
// 严禁回退匹配裸 eff.St，防止 failed/waiting 因历史 st="done" 混入 done（#IL29HN）。
func matchesItemStatusFilter(filter string, eff *store.Item, st domain.ItemStatus) bool {
	if filter == "" {
		return true
	}
	switch filter {
	case string(domain.ItemPhaseTodo),
		string(domain.ItemPhaseDoing),
		string(domain.ItemPhaseStuck),
		string(domain.ItemPhaseDone):
		return string(st.Phase) == filter
	default:
		return strings.ToLower(strings.TrimSpace(eff.Run)) == filter
	}
}

func admitMissingLabels(res domain.AdmitResult) []string {
	if len(res.Reasons) == 0 {
		return nil
	}
	missing := make([]string, 0, len(res.Reasons))
	for _, r := range res.Reasons {
		label := strings.TrimSpace(r.Label)
		if label == "" {
			label = strings.TrimSpace(r.Key)
		}
		if label != "" {
			missing = append(missing, label)
		}
	}
	return missing
}

// compareSuperAgentItemOrder 按 Story 优先 + 自然编号序（US-01..US-09, US-10..US-20）排序。
func compareSuperAgentItemOrder(a, b *store.Item) int {
	aStory := strings.EqualFold(strings.TrimSpace(a.Kind), "Story")
	bStory := strings.EqualFold(strings.TrimSpace(b.Kind), "Story")
	if aStory != bStory {
		if aStory {
			return -1
		}
		return 1
	}
	return compareNaturalID(a.ID, b.ID)
}

func compareNaturalID(a, b string) int {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		da := a[i] >= '0' && a[i] <= '9'
		db := b[j] >= '0' && b[j] <= '9'
		if da && db {
			i0, j0 := i, j
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			sa := strings.TrimLeft(a[i0:i], "0")
			sb := strings.TrimLeft(b[j0:j], "0")
			if len(sa) != len(sb) {
				if len(sa) < len(sb) {
					return -1
				}
				return 1
			}
			if sa != sb {
				if sa < sb {
					return -1
				}
				return 1
			}
			continue
		}
		if a[i] != b[j] {
			if a[i] < b[j] {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	if i < len(a) {
		return 1
	}
	if j < len(b) {
		return -1
	}
	return strings.Compare(a, b)
}

func (s *Server) toolListItems(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		Status string `json:"status"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	filter := strings.ToLower(strings.TrimSpace(args.Status))
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	rows, _, err := s.projectSuperAgentItems(ctx, role, u.ID, filter)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	return superAgentToolOutcome{
		Payload: map[string]any{"unitId": u.ID, "projectId": u.Proj, "count": len(rows), "items": rows},
		Summary: fmt.Sprintf("查询到单元 %s 下 %d 条工作项", u.ID, len(rows)),
		NavTarget: &store.SessionNavTarget{
			View: "build", ProjectID: u.Proj, UnitID: u.ID, Label: "查看 Backlog 工作项",
		},
	}, nil
}

func (s *Server) toolGetItemDetail(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		ItemID string `json:"itemId"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	if args.UnitID == "" || args.ItemID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 itemId 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodGet,
		"/api/items/"+url.PathEscape(args.ItemID)+"?pbc="+url.QueryEscape(args.UnitID), nil)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var detail map[string]any
	if err := json.Unmarshal(body, &detail); err != nil {
		return superAgentToolOutcome{}, err
	}
	if notes, ok := detail["notes"].([]any); ok && len(notes) > 6 {
		detail["notes"] = notes[len(notes)-6:]
	}
	if facts, ok := detail["facts"].([]any); ok && len(facts) > 10 {
		detail["facts"] = facts[len(facts)-10:]
	}
	// 五步进度（Gitee #IL2RJD）：直接用页面详情同源的 guidance.pipeline，再折成紧凑五行；
	// Verify 是否被评审阻断走 domain.VerifyReviewBlock 的同一判据。判不出来就写 unknown 与原因，
	// 不按执行态硬映射成某个阶段。
	g, guidanceOK := superAgentGuidance(detail)
	if guidanceOK {
		stages := superAgentStages(g.Pipeline)
		detail["stages"] = stages
		var eff store.Item
		if item, ok := detail["item"].(map[string]any); ok {
			flat, _ := json.Marshal(item)
			_ = json.Unmarshal(flat, &eff)
		}
		if key, label, reason := superAgentCurrentStage(stages, superAgentHasWorkflow(&eff)); reason != "" {
			detail["stage"] = stageKeyUnknown
			detail["stageUnknown"] = reason
		} else {
			detail["stage"] = key
			detail["stageLabel"] = label
		}
		if block, unknown := superAgentVerifyReviewBlock(&eff, g); block != "" {
			detail["verifyBlock"] = block
		} else if unknown != "" {
			detail["verifyBlockUnknown"] = unknown
		}
	} else {
		detail["stages"] = []superAgentStageRow{}
		detail["stage"] = stageKeyUnknown
		detail["stageUnknown"] = "接口没有返回 guidance：判不了五步进度"
	}
	return superAgentToolOutcome{
		Payload: detail,
		Summary: fmt.Sprintf("已读取工作项 %s（单元 %s）详情与交付进度", args.ItemID, u.ID),
		NavTarget: &store.SessionNavTarget{
			View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID, Label: "打开工作项 " + args.ItemID,
		},
	}, nil
}

func (s *Server) toolCreateBacklogItem(ctx context.Context, req domain.ProjectSessionRun, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID      string `json:"unitId"`
		Title       string `json:"title"`
		Type        string `json:"type"`
		Description string `json:"description"`
		Mode        string `json:"mode"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.Title = strings.TrimSpace(args.Title)
	if args.UnitID == "" || args.Title == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 title 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	payload := map[string]any{
		"title": args.Title,
		"type":  strings.TrimSpace(args.Type),
		"mode":  strings.TrimSpace(args.Mode),
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/tasks?pbc="+url.QueryEscape(u.ID), payload)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusCreated && code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.ID == "" {
		return superAgentToolOutcome{}, errors.New("建单响应缺少工作项 ID")
	}
	if desc := strings.TrimSpace(args.Description); desc != "" {
		_ = s.appendItemNote(ctx, u.ID, role.String(), store.ItemNote{
			ID: created.ID, Kind: "ai", Action: "note",
			Text: "【Super Agent 建单说明】\n" + desc, By: agentexec.SuperAgentID,
		})
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"ok": true, "itemId": created.ID, "unitId": u.ID, "projectId": u.Proj, "title": args.Title,
			"sessionId": req.SessionID,
		},
		Summary:    fmt.Sprintf("已在单元 %s 创建工作项 %s：%s", u.ID, created.ID, args.Title),
		NotifyUnit: u.ID,
		NavTarget: &store.SessionNavTarget{
			View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: created.ID,
			Label: "在工作台打开 " + created.ID,
		},
	}, nil
}

func (s *Server) toolUpdateItemInputs(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID      string          `json:"unitId"`
		ItemID      string          `json:"itemId"`
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Acceptance  json.RawMessage `json:"acceptance"`
		Accept      json.RawMessage `json:"accept"`
		Data        json.RawMessage `json:"data"`
		AcceptBy    string          `json:"acceptBy"`
		ComplyBy    string          `json:"complyBy"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	if args.UnitID == "" || args.ItemID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 itemId 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	v, err := s.loadState(req, u.ID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	it := v.Items[args.ItemID]
	if it == nil {
		return superAgentToolOutcome{}, fmt.Errorf("工作项 %s 不存在", args.ItemID)
	}

	var updatedFields []string
	if title := strings.TrimSpace(args.Title); title != "" && title != it.Title {
		if len([]rune(title)) > 80 {
			return superAgentToolOutcome{}, errors.New("标题不能超过 80 字")
		}
		if !s.itemIsUnstarted(ctx, u.ID, v, it) {
			return superAgentToolOutcome{}, errors.New(errItemStartedReadOnlyMsg)
		}
		if _, err := s.Log.Append(ctx, u.ID, store.FactItemUpdated, role.String(), store.ItemUpdated{
			ID: args.ItemID, Title: title,
		}); err != nil {
			return superAgentToolOutcome{}, err
		}
		s.publish(u.ID, "item.updated", map[string]any{"id": args.ItemID, "title": title})
		updatedFields = append(updatedFields, "标题")
	}

	accept := cleanInputs(append(parseAcceptanceArg(args.Acceptance), parseAcceptanceArg(args.Accept)...))
	data := parseDataArg(args.Data)
	acceptBy := strings.TrimSpace(args.AcceptBy)
	complyBy := strings.TrimSpace(args.ComplyBy)
	if len(accept) > 0 || len(data) > 0 || acceptBy != "" || complyBy != "" {
		body := map[string]any{
			"accept":   accept,
			"data":     data,
			"acceptBy": acceptBy,
			"complyBy": complyBy,
		}
		code, respBody, err := s.invokeAsRole(ctx, role, http.MethodPost,
			"/api/items/"+url.PathEscape(args.ItemID)+"/inputs?pbc="+url.QueryEscape(u.ID), body)
		if err != nil {
			return superAgentToolOutcome{}, err
		}
		if code != http.StatusOK {
			return superAgentToolOutcome{}, extractAPIError(code, respBody)
		}
		if len(accept) > 0 {
			updatedFields = append(updatedFields, "验收条件")
		}
		if len(data) > 0 {
			updatedFields = append(updatedFields, "数据范围")
		}
		if acceptBy != "" {
			updatedFields = append(updatedFields, "验收人")
		}
		if complyBy != "" {
			updatedFields = append(updatedFields, "合规背责人")
		}
	}

	if desc := strings.TrimSpace(args.Description); desc != "" {
		if err := s.appendItemNote(ctx, u.ID, role.String(), store.ItemNote{
			ID: args.ItemID, Kind: "ai", Action: "note",
			Text: "【更新工作项描述】\n" + desc, By: agentexec.SuperAgentID,
		}); err != nil {
			return superAgentToolOutcome{}, err
		}
		updatedFields = append(updatedFields, "描述说明")
	}
	if len(updatedFields) == 0 {
		return superAgentToolOutcome{}, errors.New("请至少提供 title、description、acceptance、data、acceptBy 或 complyBy 中的一项更新内容")
	}

	// 补录落账后按最新权威投影重算 STEP 0 准入结论，便于 Super Agent 一次性确认是否全部补绿。
	admitPass := false
	admitMissing := []string{}
	if latestView, err := s.loadState(req, u.ID); err == nil {
		if latestItem := latestView.Items[args.ItemID]; latestItem != nil {
			eff := s.applyLiveReviewState(u.ID, effectiveTaskItem(latestView, latestItem))
			admitRes := domain.Admit(s.admitInput(latestView, eff))
			admitPass = admitRes.Pass
			if labels := admitMissingLabels(admitRes); len(labels) > 0 {
				admitMissing = labels
			}
		}
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"ok":           true,
			"unitId":       u.ID,
			"projectId":    u.Proj,
			"itemId":       args.ItemID,
			"updated":      updatedFields,
			"admitPass":    admitPass,
			"admitMissing": admitMissing,
		},
		Summary:    fmt.Sprintf("已更新工作项 %s 的%s", args.ItemID, strings.Join(updatedFields, "、")),
		NotifyUnit: u.ID,
		NavTarget: &store.SessionNavTarget{
			View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID, Label: "查看工作项 " + args.ItemID,
		},
	}, nil
}

func parseAcceptanceArg(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var arr []string
	if json.Unmarshal(raw, &arr) == nil {
		return cleanInputs(arr)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return cleanInputs(strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n"))
	}
	return nil
}

// parseDataArg 兼容数组与逗号/分号/换行分隔字符串，解析工作项的数据范围库表与字段声明。
func parseDataArg(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var arr []string
	if json.Unmarshal(raw, &arr) == nil {
		var out []string
		for _, item := range arr {
			out = append(out, splitDataItems(item)...)
		}
		return cleanInputs(out)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return cleanInputs(splitDataItems(s))
	}
	return nil
}

func splitDataItems(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', '，', ';', '；', '、', '\n', '\r':
			return true
		default:
			return false
		}
	})
}

func (s *Server) toolSaveArtifactDraft(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID  string `json:"unitId"`
		Kind    string `json:"kind"`
		Content string `json:"content"`
		Summary string `json:"summary"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	if strings.TrimSpace(args.Content) == "" {
		return superAgentToolOutcome{}, errors.New("content 不能为空")
	}
	kind, ok := normalizeArtifactKind(args.Kind)
	if !ok {
		return superAgentToolOutcome{}, fmt.Errorf("不支持的制品类型 %q（可选 BRD/PRD/AD/AT/Backlog/Proto）", args.Kind)
	}
	note := strings.TrimSpace(args.Summary)
	if note == "" {
		note = "Super Agent 对话起草"
	}
	digest := artifacts.DigestOf([]byte(args.Content))

	if kind == "brd" {
		projectID := args.UnitID
		if u, found, err := s.lookupUnitProject(ctx, args.UnitID); err == nil && found && u.Proj != "" {
			projectID = u.Proj
		}
		if projectID == "" {
			return superAgentToolOutcome{}, errors.New("保存 BRD 需要提供 unitId 或 projectId")
		}
		code, body, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/brd?proj="+url.QueryEscape(projectID), map[string]any{
			"text": args.Content, "note": note,
		})
		if err != nil {
			return superAgentToolOutcome{}, err
		}
		if code != http.StatusOK && code != http.StatusCreated {
			return superAgentToolOutcome{}, extractAPIError(code, body)
		}
		var saved struct {
			V string `json:"v"`
		}
		_ = json.Unmarshal(body, &saved)
		return superAgentToolOutcome{
			Payload:      map[string]any{"ok": true, "projectId": projectID, "kind": "BRD", "version": saved.V},
			EvidenceKind: "artifact",
			EvidenceName: "brd",
			Digest:       digest,
			Summary:      fmt.Sprintf("已保存项目 %s 的 BRD 草稿 %s", projectID, saved.V),
			NotifyUnit:   unitsLog,
			NavTarget: &store.SessionNavTarget{
				View: "brd", ProjectID: projectID, Artifact: "brd", Label: "查看 BRD " + saved.V,
			},
		}, nil
	}

	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost, "/api/artifacts?pbc="+url.QueryEscape(u.ID), map[string]any{
		"artifact": kind, "text": args.Content, "note": note,
	})
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusCreated && code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var saved struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(body, &saved)
	navView := "plan"
	if kind == string(domain.Proto) {
		navView = "proto"
	}
	return superAgentToolOutcome{
		Payload:      map[string]any{"ok": true, "unitId": u.ID, "projectId": u.Proj, "kind": strings.ToUpper(kind), "version": saved.Version},
		EvidenceKind: "artifact",
		EvidenceName: kind,
		Digest:       digest,
		Summary:      fmt.Sprintf("已保存单元 %s 的 %s 草稿 %s", u.ID, strings.ToUpper(kind), saved.Version),
		NotifyUnit:   u.ID,
		NavTarget: &store.SessionNavTarget{
			View: navView, ProjectID: u.Proj, UnitID: u.ID, Artifact: kind,
			Label: fmt.Sprintf("在工作台查看 %s %s", strings.ToUpper(kind), saved.Version),
		},
	}, nil
}

func (s *Server) toolAddItemNote(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		ItemID string `json:"itemId"`
		Text   string `json:"text"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	args.Text = strings.TrimSpace(args.Text)
	if args.UnitID == "" || args.ItemID == "" || args.Text == "" {
		return superAgentToolOutcome{}, errors.New("unitId、itemId、text 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	facts, err := s.Log.Load(ctx, u.ID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	v, err := store.Project(u.ID, facts)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if v.Items[args.ItemID] == nil {
		return superAgentToolOutcome{}, fmt.Errorf("工作项 %s 不存在", args.ItemID)
	}
	if err := s.appendItemNote(ctx, u.ID, role.String(), store.ItemNote{
		ID: args.ItemID, Kind: "ai", Action: "note", Text: args.Text, By: agentexec.SuperAgentID,
	}); err != nil {
		return superAgentToolOutcome{}, err
	}
	return superAgentToolOutcome{
		Payload:    map[string]any{"ok": true, "unitId": u.ID, "projectId": u.Proj, "itemId": args.ItemID},
		Summary:    fmt.Sprintf("已向工作项 %s 追加协作批注", args.ItemID),
		NotifyUnit: u.ID,
		NavTarget: &store.SessionNavTarget{
			View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID, Label: "查看工作项 " + args.ItemID,
		},
	}, nil
}

func (s *Server) toolTriggerItemAIStep(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		ItemID string `json:"itemId"`
		Step   string `json:"step"`
		Text   string `json:"text"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	step := strings.ToLower(strings.TrimSpace(args.Step))
	var action string
	switch step {
	case "specify", "ai_specify":
		action = "ai_specify"
	case "clarify", "clarify_answer":
		action = "clarify_answer"
	case "plan", "ai_plan":
		action = "ai_plan"
	case "review", "ai_review":
		action = "ai_review"
	default:
		return superAgentToolOutcome{}, fmt.Errorf("不支持的 AI 阶段 %q（可选 specify/clarify/plan/review）", args.Step)
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	payload := map[string]any{"action": action, "text": strings.TrimSpace(args.Text)}
	if action == "clarify_answer" && payload["text"] == "" {
		payload["text"] = "由 Super Agent 确认继续推进方案阶段"
		payload["autoPlan"] = true
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/items/"+url.PathEscape(args.ItemID)+"/assist?pbc="+url.QueryEscape(u.ID), payload)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK && code != http.StatusAccepted {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	return superAgentToolOutcome{
		Payload:    map[string]any{"ok": true, "unitId": u.ID, "projectId": u.Proj, "itemId": args.ItemID, "step": step, "action": action},
		Summary:    fmt.Sprintf("已为工作项 %s 执行 AI %s 阶段辅助", args.ItemID, step),
		NotifyUnit: u.ID,
		NavTarget: &store.SessionNavTarget{
			View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID, Label: "查看 AI 产出 · " + args.ItemID,
		},
	}, nil
}

func (s *Server) toolNavigateWorkbench(ctx context.Context, raw string) (superAgentToolOutcome, error) {
	var args struct {
		View      string `json:"view"`
		ProjectID string `json:"projectId"`
		UnitID    string `json:"unitId"`
		ItemID    string `json:"itemId"`
		Artifact  string `json:"artifact"`
		Label     string `json:"label"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.View = strings.TrimSpace(args.View)
	args.ProjectID = strings.TrimSpace(args.ProjectID)
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	args.Artifact = strings.TrimSpace(args.Artifact)
	args.Label = strings.TrimSpace(args.Label)
	// 当导航目标携带 itemId 且视图为空或泛指单元/构建/Backlog 时，归一化到工作项详情页（#IL275V）。
	if args.ItemID != "" {
		switch strings.ToLower(args.View) {
		case "", "build", "unit", "backlog", "item":
			args.View = "item"
		}
	}
	if args.View == "" {
		return superAgentToolOutcome{}, errors.New("view 不能为空")
	}
	if args.ProjectID == "" && args.UnitID != "" {
		if u, found, err := s.lookupUnitProject(ctx, args.UnitID); err == nil && found {
			args.ProjectID = u.Proj
		}
	}
	if args.Label == "" {
		if args.ItemID != "" {
			args.Label = "前往工作项 " + args.ItemID
		} else if args.UnitID != "" {
			args.Label = "前往单元 " + args.UnitID
		} else {
			args.Label = "在工作台打开 " + args.View
		}
	}
	nav := &store.SessionNavTarget{
		View: args.View, ProjectID: args.ProjectID, UnitID: args.UnitID,
		ItemID: args.ItemID, Artifact: args.Artifact, Label: args.Label,
	}
	return superAgentToolOutcome{
		Payload:      map[string]any{"ok": true, "navTarget": nav},
		EvidenceKind: "navigation",
		EvidenceName: "navigate_workbench",
		Summary:      args.Label,
		NavTarget:    nav,
	}, nil
}

// proposeSessionL2Decision 是「挂一张 L2 卡」的唯一出口：工具自己不写任何业务事实。
//
// options 是这张卡摆给人选的可选项（Gitee #IL41ZX）：为空时卡片仍是原来的
// 「批准 / 驳回」两个按钮，行为与之前逐字节一致；非空时人必须选中一项才算批准。
func (s *Server) proposeSessionL2Decision(ctx context.Context, req domain.ProjectSessionRun, actionKind string, question string, evKind, evID string, options []domain.DecisionOption, actionPayload any, meta map[string]any, nav *store.SessionNavTarget) (superAgentToolOutcome, error) {
	rawPayload, err := json.Marshal(actionPayload)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	// 每张卡一个新标识：同一次提案重试会在调用方拿到错误后重发，那一次重发本来就该是新卡；
	// 若标识按内容派生，「同一个人上个月批过、今天再提同一件事」会静默复用那张已拍板的卡。
	decisionID := "DEC-" + strings.ToUpper(rand.Text()[:10])
	evidenceDigest := artifacts.DigestOf(append([]byte(actionKind+":"), rawPayload...))
	dReq := domain.DecisionRequest{
		ID:       decisionID,
		Level:    domain.DecisionLevelApprove,
		Question: question,
		Evidence: []domain.DecisionEvidence{
			{Kind: evKind, ID: evID, Digest: evidenceDigest},
		},
		Options:       options,
		ActionKind:    actionKind,
		ActionPayload: rawPayload,
		Meta:          meta,
	}
	if _, err := s.Log.RequestDecision(ctx, req.SessionID, agentexec.SuperAgentID, dReq); err != nil {
		return superAgentToolOutcome{}, err
	}
	s.notifyNativeSession(req.SessionID, req.ProjectID, store.FactDecisionRequested, map[string]any{
		"decisionId": decisionID, "level": domain.DecisionLevelApprove, "actionKind": actionKind,
	})
	payload := map[string]any{
		"ok": true, "decisionId": decisionID, "level": "L2", "state": "waiting",
		"actionKind": actionKind, "question": question,
	}
	if len(options) > 0 {
		// 回执里带上可选项：模型据此知道「人还没选，别声称已经定了哪个环境」。
		payload["options"] = options
	}
	return superAgentToolOutcome{
		Payload:   payload,
		Summary:   fmt.Sprintf("已发起 L2 拍板确认卡 %s（%s），等待人工批准", decisionID, actionKind),
		NavTarget: nav,
	}, nil
}

func (s *Server) toolProposeStartItemRun(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID string `json:"unitId"`
		ItemID string `json:"itemId"`
		Reason string `json:"reason"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	args.Reason = strings.TrimSpace(args.Reason)
	if args.UnitID == "" || args.ItemID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 itemId 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	facts, err := s.Log.Load(ctx, u.ID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	v, err := store.Project(u.ID, facts)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	it := v.Items[args.ItemID]
	if it == nil {
		return superAgentToolOutcome{}, fmt.Errorf("工作项 %s 不存在", args.ItemID)
	}
	question := fmt.Sprintf("是否批准启动工作项 %s（%s）的交付流水线？", args.ItemID, it.Title)
	if args.Reason != "" {
		question += " 理由：" + args.Reason
	}
	return s.proposeSessionL2Decision(ctx, req, "start_item_run", question, "run", args.ItemID, nil,
		map[string]string{"unitId": u.ID, "itemId": args.ItemID},
		map[string]any{"projectId": u.Proj, "unitId": u.ID, "itemId": args.ItemID, "reason": args.Reason},
		&store.SessionNavTarget{View: "item", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID, Label: "查看工作项 " + args.ItemID},
	)
}

func (s *Server) toolProposeDecideCheck(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID  string `json:"unitId"`
		ItemID  string `json:"itemId"`
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.ItemID = strings.TrimSpace(args.ItemID)
	args.Note = strings.TrimSpace(args.Note)
	verdict, ok := normalizeCheckVerdict(args.Verdict)
	if !ok {
		return superAgentToolOutcome{}, fmt.Errorf("verdict 必须为 pass 或 fail，收到 %q", args.Verdict)
	}
	if args.UnitID == "" || args.ItemID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 和 itemId 均为必填")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	verdictLabel := "通过"
	if verdict == domain.CheckFail {
		verdictLabel = "打回"
	}
	question := fmt.Sprintf("是否批准对单元 %s 的 %s 记录验收结论「%s」？", u.ID, args.ItemID, verdictLabel)
	if args.Note != "" {
		question += " 说明：" + args.Note
	}
	return s.proposeSessionL2Decision(ctx, req, "decide_check", question, "check", args.ItemID, nil,
		map[string]string{"unitId": u.ID, "itemId": args.ItemID, "verdict": verdict, "note": args.Note},
		map[string]any{"projectId": u.Proj, "unitId": u.ID, "itemId": args.ItemID, "verdict": verdict, "note": args.Note},
		&store.SessionNavTarget{View: "verify", ProjectID: u.Proj, UnitID: u.ID, ItemID: args.ItemID, Label: "前往验证页"},
	)
}

func normalizeCheckVerdict(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pass", "passed", "approve", "approved", "通过":
		return domain.CheckPass, true
	case "fail", "failed", "reject", "rejected", "打回", "不通过":
		return domain.CheckFail, true
	default:
		return "", false
	}
}

func (s *Server) toolProposeTagUnit(ctx context.Context, req domain.ProjectSessionRun, raw string) (superAgentToolOutcome, error) {
	var args struct {
		UnitID  string `json:"unitId"`
		Version string `json:"version"`
		Note    string `json:"note"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	args.UnitID = strings.TrimSpace(args.UnitID)
	args.Version = strings.TrimSpace(args.Version)
	args.Note = strings.TrimSpace(args.Note)
	if args.UnitID == "" {
		return superAgentToolOutcome{}, errors.New("unitId 不能为空")
	}
	u, found, err := s.lookupUnitProject(ctx, args.UnitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", args.UnitID)
	}
	question := fmt.Sprintf("是否批准为交付单元 %s（%s）打 Tag（%s）并进入发布编排池？", u.Name, u.ID, args.Version)
	if args.Note != "" {
		question += " 说明：" + args.Note
	}
	return s.proposeSessionL2Decision(ctx, req, "tag_unit", question, "artifact", u.ID, nil,
		map[string]string{"unitId": u.ID, "version": args.Version, "note": args.Note},
		map[string]any{"projectId": u.Proj, "unitId": u.ID, "version": args.Version, "note": args.Note},
		&store.SessionNavTarget{View: "orch", ProjectID: u.Proj, UnitID: u.ID, Label: "查看发布编排"},
	)
}

func (s *Server) toolAnalyzeStoryDependencies(ctx context.Context, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		Unit     string   `json:"unit"`
		UnitID   string   `json:"unitId"`
		StoryIDs []string `json:"storyIds"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	unitID := strings.TrimSpace(args.Unit)
	if unitID == "" {
		unitID = strings.TrimSpace(args.UnitID)
	}
	if unitID == "" {
		return superAgentToolOutcome{}, errors.New("缺少 unit")
	}
	u, found, err := s.lookupUnitProject(ctx, unitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", unitID)
	}
	reqBody := map[string]any{}
	if len(args.StoryIDs) > 0 {
		reqBody["storyIds"] = args.StoryIDs
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/units/"+url.PathEscape(u.ID)+"/story-dag/analyze", reqBody)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var resp struct {
		Unit      string              `json:"unit"`
		MergeMode string              `json:"mergeMode"`
		Plan      domain.StoryDAGPlan `json:"plan"`
		ReadyIDs  []string            `json:"readyIds"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return superAgentToolOutcome{}, err
	}
	if resp.ReadyIDs == nil {
		resp.ReadyIDs = []string{}
	}
	waves := resp.Plan.Waves
	if waves == nil {
		waves = [][]string{}
	}
	softConflicts := resp.Plan.SoftConflicts
	if softConflicts == nil {
		softConflicts = []domain.StoryDAGEdge{}
	}
	cyclePath := resp.Plan.CyclePath
	if cyclePath == nil {
		cyclePath = []string{}
	}
	summary := fmt.Sprintf("已分析单元 %s 的 Story 依赖图：共 %d 个节点、%d 个并行波次、%d 项隐式资源冲突，当前可并行启动 %d 项（mergeMode=%s）",
		u.ID, len(resp.Plan.Nodes), len(waves), len(softConflicts), len(resp.ReadyIDs), resp.MergeMode)
	if resp.Plan.HasCycle {
		summary = fmt.Sprintf("检测到单元 %s 的 Story 依赖存在环路：%s", u.ID, strings.Join(cyclePath, " -> "))
	}
	return superAgentToolOutcome{
		Payload: map[string]any{
			"unit":          u.ID,
			"unitId":        u.ID,
			"projectId":     u.Proj,
			"mergeMode":     resp.MergeMode,
			"waves":         waves,
			"hasCycle":      resp.Plan.HasCycle,
			"cyclePath":     cyclePath,
			"missingDeps":   resp.Plan.MissingDeps,
			"softConflicts": softConflicts,
			"readyIds":      resp.ReadyIDs,
			"plan":          resp.Plan,
		},
		Summary: summary,
		NavTarget: &store.SessionNavTarget{
			View: "build", ProjectID: u.Proj, UnitID: u.ID, Label: "查看 Story DAG 依赖图",
		},
	}, nil
}

func (s *Server) toolProposeStartStoryBatch(ctx context.Context, req domain.ProjectSessionRun, role Role, raw string) (superAgentToolOutcome, error) {
	var args struct {
		Unit        string   `json:"unit"`
		UnitID      string   `json:"unitId"`
		StoryIDs    []string `json:"storyIds"`
		MaxParallel int      `json:"maxParallel"`
		MergeMode   string   `json:"mergeMode"`
		Reason      string   `json:"reason"`
	}
	if err := decodeToolArgs(raw, &args); err != nil {
		return superAgentToolOutcome{}, err
	}
	unitID := strings.TrimSpace(args.Unit)
	if unitID == "" {
		unitID = strings.TrimSpace(args.UnitID)
	}
	if unitID == "" {
		return superAgentToolOutcome{}, errors.New("unit 不能为空")
	}
	u, found, err := s.lookupUnitProject(ctx, unitID)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if !found {
		return superAgentToolOutcome{}, fmt.Errorf("交付单元 %s 不存在", unitID)
	}
	mode := strings.TrimSpace(args.MergeMode)
	if mode != "" {
		norm, ok := normalizeMergeMode(mode)
		if !ok {
			return superAgentToolOutcome{}, fmt.Errorf("mergeMode 仅支持 auto 或 manual，收到 %q", args.MergeMode)
		}
		mode = norm
	}
	maxParallel := args.MaxParallel
	if maxParallel <= 0 {
		maxParallel = defaultStoryDAGMaxParallel
	}

	// 提案前先执行只读依赖分析：存在环依赖或缺失前置依赖时直接拒绝建卡，避免挂出注定失败的 L2 提案。
	analyzeBody := map[string]any{"maxParallel": maxParallel}
	if len(args.StoryIDs) > 0 {
		analyzeBody["storyIds"] = args.StoryIDs
	}
	code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
		"/api/units/"+url.PathEscape(u.ID)+"/story-dag/analyze", analyzeBody)
	if err != nil {
		return superAgentToolOutcome{}, err
	}
	if code != http.StatusOK {
		return superAgentToolOutcome{}, extractAPIError(code, body)
	}
	var analyzed struct {
		MergeMode string              `json:"mergeMode"`
		Plan      domain.StoryDAGPlan `json:"plan"`
		ReadyIDs  []string            `json:"readyIds"`
	}
	if err := json.Unmarshal(body, &analyzed); err != nil {
		return superAgentToolOutcome{}, err
	}
	if len(analyzed.Plan.Nodes) == 0 {
		return superAgentToolOutcome{}, errors.New("当前单元没有可批量启动的未完成 Story")
	}
	if analyzed.Plan.HasCycle {
		return superAgentToolOutcome{}, fmt.Errorf("存在环依赖（%s），无法提请批量并行启动", strings.Join(analyzed.Plan.CyclePath, " -> "))
	}
	if len(analyzed.Plan.MissingDeps) > 0 {
		return superAgentToolOutcome{}, fmt.Errorf("存在缺失前置依赖（%v），请先补全依赖关系后再启动", analyzed.Plan.MissingDeps)
	}
	effectiveMode := mode
	if effectiveMode == "" {
		effectiveMode = analyzed.MergeMode
	}

	question := fmt.Sprintf("是否批准按 Story DAG 批量并行启动交付单元 %s（%s）的 %d 条 Story（首批可并行：%s，最大并行度 %d，合入模式：%s）？",
		u.Name, u.ID, len(analyzed.Plan.Nodes), strings.Join(analyzed.ReadyIDs, "、"), maxParallel, effectiveMode)
	if reason := strings.TrimSpace(args.Reason); reason != "" {
		question += " 理由：" + reason
	}
	actionPayload := map[string]any{
		"unit":        u.ID,
		"unitId":      u.ID,
		"storyIds":    args.StoryIDs,
		"maxParallel": maxParallel,
		"mergeMode":   effectiveMode,
		"reason":      strings.TrimSpace(args.Reason),
	}
	meta := map[string]any{
		"projectId":   u.Proj,
		"unit":        u.ID,
		"unitId":      u.ID,
		"storyIds":    args.StoryIDs,
		"readyIds":    analyzed.ReadyIDs,
		"waves":       analyzed.Plan.Waves,
		"maxParallel": maxParallel,
		"mergeMode":   effectiveMode,
		"reason":      strings.TrimSpace(args.Reason),
	}
	return s.proposeSessionL2Decision(ctx, req, "start_story_batch", question, "run", u.ID, nil,
		actionPayload, meta,
		&store.SessionNavTarget{View: "build", ProjectID: u.Proj, UnitID: u.ID, Label: "查看批量并行交付 · " + u.ID},
	)
}

// ---------- L2 拍板通过后的真实执行闭环 ----------

type decisionExecutionResult struct {
	OK        bool                    `json:"ok"`
	Summary   string                  `json:"summary"`
	Error     string                  `json:"error,omitempty"`
	Data      map[string]any          `json:"data,omitempty"`
	NavTarget *store.SessionNavTarget `json:"navTarget,omitempty"`
}

// executeApprovedDecisionAction 执行一条已批准决策携带的业务动作（#IL26GQ）。
//
// 选项（Gitee #IL41ZX）在这里是分派依据：有选项的卡按 record.OptionKey 走不同分支，
// 没有选项的老卡行为一字不差。optionKey 已在拍板时校验过一遍，这里再判一次是防
// 「账本被外部工具写过」——判不了的选项直接拒绝，不落任何业务事实。
func (s *Server) executeApprovedDecisionAction(ctx context.Context, role Role, view store.SessionView, record domain.DecisionRecord) decisionExecutionResult {
	var result decisionExecutionResult
	var notifyUnit string

	if record.HasOptions() && strings.TrimSpace(record.OptionKey) == "" {
		result = decisionExecutionResult{OK: false, Summary: "执行失败：这张卡有可选项，但没有记录选了哪一个", Error: "optionKey required"}
	} else if !record.HasOptions() && strings.TrimSpace(record.OptionKey) != "" {
		result = decisionExecutionResult{OK: false, Summary: "执行失败：这张卡没有可选项，却带了 optionKey", Error: "unexpected optionKey"}
	} else {
		result, notifyUnit = s.dispatchApprovedDecisionAction(ctx, role, record)
	}
	status, state := "ok", "completed"
	if !result.OK {
		status, state = "error", "failed"
	}
	_, _ = s.RecordSessionEvidence(ctx, view.Session.ID, agentexec.SuperAgentID, store.SessionEvidence{
		Kind:      "decision_result",
		ID:        "res-" + record.ID,
		Name:      record.ActionKind,
		ToolName:  record.ActionKind,
		Status:    status,
		State:     state,
		Summary:   result.Summary,
		NavTarget: result.NavTarget,
	})
	if notifyUnit != "" {
		s.NotifyChange(notifyUnit)
	}
	return result
}

// dispatchApprovedDecisionAction 是 actionKind 分派表：每个分支都调既有 HTTP 入口落账，
// 未知 kind 走 default 拒绝。它单独成一个函数，是因为「选项校验」与「动作分派」是两件事：
// 前者决定这次拍板能不能执行，后者决定执行哪一条。
func (s *Server) dispatchApprovedDecisionAction(ctx context.Context, role Role, record domain.DecisionRecord) (decisionExecutionResult, string) {
	var result decisionExecutionResult
	var notifyUnit string

	switch record.ActionKind {
	case "start_item_run":
		var payload struct {
			UnitID string `json:"unitId"`
			ItemID string `json:"itemId"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil || strings.TrimSpace(payload.UnitID) == "" || strings.TrimSpace(payload.ItemID) == "" {
			result = decisionExecutionResult{OK: false, Summary: "启动执行失败：决策参数缺少 unitId 或 itemId", Error: "invalid actionPayload"}
		} else {
			u, _, _ := s.lookupUnitProject(ctx, payload.UnitID)
			code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
				"/api/items/"+url.PathEscape(payload.ItemID)+"/run?pbc="+url.QueryEscape(payload.UnitID), nil)
			nav := &store.SessionNavTarget{
				View: "item", ProjectID: u.Proj, UnitID: payload.UnitID, ItemID: payload.ItemID, Label: "查看运行状态 · " + payload.ItemID,
			}
			if err != nil {
				result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("启动工作项 %s 失败：%v", payload.ItemID, err), Error: err.Error(), NavTarget: nav}
			} else if code != http.StatusAccepted && code != http.StatusOK {
				apiErr := extractAPIError(code, body)
				result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("启动工作项 %s 未通过：%v", payload.ItemID, apiErr), Error: apiErr.Error(), NavTarget: nav}
			} else {
				var data map[string]any
				_ = json.Unmarshal(body, &data)
				notifyUnit = payload.UnitID
				result = decisionExecutionResult{
					OK: true, Summary: fmt.Sprintf("已批准并启动工作项 %s 的交付流水线", payload.ItemID),
					Data: data, NavTarget: nav,
				}
			}
		}

	case "decide_check":
		var payload struct {
			UnitID  string `json:"unitId"`
			ItemID  string `json:"itemId"`
			CheckID string `json:"checkId"`
			Verdict string `json:"verdict"`
			Note    string `json:"note"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil || strings.TrimSpace(payload.UnitID) == "" || strings.TrimSpace(payload.ItemID) == "" {
			result = decisionExecutionResult{OK: false, Summary: "验收判定失败：决策参数缺少 unitId 或 itemId", Error: "invalid actionPayload"}
		} else {
			verdict, ok := normalizeCheckVerdict(payload.Verdict)
			if !ok {
				result = decisionExecutionResult{OK: false, Summary: "验收判定失败：verdict 无效", Error: "invalid verdict"}
			} else {
				result, notifyUnit = s.executeApprovedDecideCheck(ctx, role, payload.UnitID, payload.ItemID, payload.CheckID, verdict, payload.Note)
			}
		}

	case "tag_unit":
		var payload struct {
			UnitID  string `json:"unitId"`
			Version string `json:"version"`
			Note    string `json:"note"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil || strings.TrimSpace(payload.UnitID) == "" {
			result = decisionExecutionResult{OK: false, Summary: "打 Tag 失败：决策参数缺少 unitId", Error: "invalid actionPayload"}
		} else {
			u, _, _ := s.lookupUnitProject(ctx, payload.UnitID)
			code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
				"/api/units/"+url.PathEscape(payload.UnitID)+"/tag", nil)
			nav := &store.SessionNavTarget{
				View: "orch", ProjectID: u.Proj, UnitID: payload.UnitID, Label: "查看发布编排",
			}
			if err != nil {
				result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("单元 %s 打 Tag 失败：%v", payload.UnitID, err), Error: err.Error(), NavTarget: nav}
			} else if code != http.StatusOK && code != http.StatusCreated {
				apiErr := extractAPIError(code, body)
				result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("单元 %s 打 Tag 未通过：%v", payload.UnitID, apiErr), Error: apiErr.Error(), NavTarget: nav}
			} else {
				var data map[string]any
				_ = json.Unmarshal(body, &data)
				tagName, _ := data["tag"].(string)
				notifyUnit = payload.UnitID
				result = decisionExecutionResult{
					OK: true, Summary: fmt.Sprintf("已为单元 %s 打上 Tag %s 并进入发布池", payload.UnitID, tagName),
					Data: data, NavTarget: nav,
				}
			}
		}

	case "start_story_batch":
		var payload struct {
			Unit        string   `json:"unit"`
			UnitID      string   `json:"unitId"`
			StoryIDs    []string `json:"storyIds"`
			MaxParallel int      `json:"maxParallel"`
			MergeMode   string   `json:"mergeMode"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil {
			result = decisionExecutionResult{OK: false, Summary: "批量启动 Story 失败：决策参数解析失败", Error: "invalid actionPayload"}
		} else {
			unitID := strings.TrimSpace(payload.Unit)
			if unitID == "" {
				unitID = strings.TrimSpace(payload.UnitID)
			}
			if unitID == "" {
				result = decisionExecutionResult{OK: false, Summary: "批量启动 Story 失败：决策参数缺少 unit", Error: "invalid actionPayload"}
			} else {
				u, _, _ := s.lookupUnitProject(ctx, unitID)
				reqBody := map[string]any{}
				if len(payload.StoryIDs) > 0 {
					reqBody["storyIds"] = payload.StoryIDs
				}
				if payload.MaxParallel > 0 {
					reqBody["maxParallel"] = payload.MaxParallel
				}
				if strings.TrimSpace(payload.MergeMode) != "" {
					reqBody["mergeMode"] = strings.TrimSpace(payload.MergeMode)
				}
				code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
					"/api/units/"+url.PathEscape(unitID)+"/story-dag/batch", reqBody)
				nav := &store.SessionNavTarget{
					View: "build", ProjectID: u.Proj, UnitID: unitID, Label: "查看批量并行交付 · " + unitID,
				}
				if err != nil {
					result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("单元 %s 批量启动失败：%v", unitID, err), Error: err.Error(), NavTarget: nav}
				} else if code != http.StatusOK && code != http.StatusAccepted {
					apiErr := extractAPIError(code, body)
					result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("单元 %s 批量启动未通过：%v", unitID, apiErr), Error: apiErr.Error(), NavTarget: nav}
				} else {
					var batchResp struct {
						BatchID    string              `json:"batchId"`
						StartedIDs []string            `json:"startedIds"`
						QueuedIDs  []string            `json:"queuedIds"`
						MergeMode  string              `json:"mergeMode"`
						Plan       domain.StoryDAGPlan `json:"plan"`
					}
					_ = json.Unmarshal(body, &batchResp)
					if batchResp.StartedIDs == nil {
						batchResp.StartedIDs = []string{}
					}
					if batchResp.QueuedIDs == nil {
						batchResp.QueuedIDs = []string{}
					}
					notifyUnit = unitID
					result = decisionExecutionResult{
						OK: true,
						Summary: fmt.Sprintf("已批准并启动单元 %s 批量并行交付 batchId=%s，startedIds=[%s]，queuedIds=[%s]",
							unitID, batchResp.BatchID, strings.Join(batchResp.StartedIDs, ", "), strings.Join(batchResp.QueuedIDs, ", ")),
						Data: map[string]any{
							"unit":       unitID,
							"batchId":    batchResp.BatchID,
							"startedIds": batchResp.StartedIDs,
							"queuedIds":  batchResp.QueuedIDs,
							"mergeMode":  batchResp.MergeMode,
							"plan":       batchResp.Plan,
						},
						NavTarget: nav,
					}
				}
			}
		}

	// 四个「人的确认闸门」（Gitee #IL41ZO）：批准之后才落到既有 HTTP 入口。
	// 分支都显式枚举，未知 kind 仍然走下面的 default 拒绝。
	case "confirm_brd":
		var payload struct {
			Proj    string `json:"proj"`
			Version string `json:"version"`
			Reason  string `json:"reason"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil ||
			strings.TrimSpace(payload.Proj) == "" || strings.TrimSpace(payload.Version) == "" {
			result = decisionExecutionResult{OK: false, Summary: "确认 BRD 失败：决策参数缺少 proj 或 version", Error: "invalid actionPayload"}
		} else {
			result, notifyUnit = s.executeApprovedConfirmBRD(ctx, role, payload.Proj, payload.Version, payload.Reason)
		}

	case "accept_artifact":
		var payload struct {
			UnitID   string `json:"unitId"`
			Artifact string `json:"artifact"`
			Version  string `json:"version"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil {
			result = decisionExecutionResult{OK: false, Summary: "接受制品失败：决策参数解析失败", Error: "invalid actionPayload"}
			break
		}
		t := domain.Artifact(strings.TrimSpace(payload.Artifact))
		if strings.TrimSpace(payload.UnitID) == "" || strings.TrimSpace(payload.Version) == "" || !acceptArtifactKind(t) {
			result = decisionExecutionResult{OK: false, Summary: "接受制品失败：决策参数缺少 unitId / version 或制品类型不受支持", Error: "invalid actionPayload"}
		} else {
			result, notifyUnit = s.executeApprovedAcceptArtifact(ctx, role, payload.UnitID, t, payload.Version, payload.Reason)
		}

	case "lock_backlog_inputs":
		var payload struct {
			UnitID string `json:"unitId"`
			Proj   string `json:"projectId"`
			Token  string `json:"token"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil ||
			strings.TrimSpace(payload.UnitID) == "" || strings.TrimSpace(payload.Token) == "" {
			result = decisionExecutionResult{OK: false, Summary: "锁定 Backlog 输入失败：决策参数缺少 unitId 或 token", Error: "invalid actionPayload"}
		} else {
			result, notifyUnit = s.executeApprovedLockBacklogInputs(ctx, role, payload.UnitID, payload.Proj, payload.Token)
		}

	case "create_release":
		var payload struct {
			Proj   string       `json:"proj"`
			Env    string       `json:"env"`
			Units  []string     `json:"units"`
			Mode   string       `json:"mode"`
			Canary *canaryInput `json:"canary"`
			Note   string       `json:"note"`
		}
		if err := json.Unmarshal(record.ActionPayload, &payload); err != nil ||
			strings.TrimSpace(payload.Proj) == "" || len(payload.Units) == 0 {
			result = decisionExecutionResult{OK: false, Summary: "发起发布失败：决策参数缺少 proj / units", Error: "invalid actionPayload"}
		} else {
			// 环境以拍板时选中的选项为准（Gitee #IL41ZX）：actionPayload 里不再写 env，
			// 这样「发到哪个环境」只有一个出处，不会出现「卡上选了生产、载荷里写着 UAT」。
			env := releaseEnvOfOption(strings.TrimSpace(record.OptionKey))
			if record.OptionKey == "" {
				// 老卡兼容：这一轮之前挂出来的 create_release 卡把 env 写在载荷里，
				// 它们仍没有 Options，重放后 OptionKey 为空，按原口径读载荷。
				env = strings.TrimSpace(payload.Env)
			}
			if !slices.Contains(ReleaseEnvs, env) {
				result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("发起发布失败：选项 %q 不对应任何发布环境（%s）", record.OptionKey, strings.Join(ReleaseEnvs, " / ")), Error: "invalid env"}
			} else {
				result, notifyUnit = s.executeApprovedRelease(ctx, role, payload.Proj, env, payload.Mode, payload.Units, payload.Canary, payload.Note)
			}
		}

	default:
		result = decisionExecutionResult{OK: false, Summary: fmt.Sprintf("不支持的拍板执行动作：%s", record.ActionKind), Error: "unsupported actionKind"}
	}
	return result, notifyUnit
}

func (s *Server) executeApprovedDecideCheck(ctx context.Context, role Role, unitID, itemID, checkID, verdict, note string) (decisionExecutionResult, string) {
	u, _, _ := s.lookupUnitProject(ctx, unitID)
	nav := &store.SessionNavTarget{
		View: "verify", ProjectID: u.Proj, UnitID: unitID, ItemID: itemID, Label: "前往验证页",
	}
	facts, err := s.Log.Load(ctx, unitID)
	if err != nil {
		return decisionExecutionResult{OK: false, Summary: "读取单元账本失败：" + err.Error(), Error: err.Error(), NavTarget: nav}, ""
	}
	v, err := store.Project(unitID, facts)
	if err != nil {
		return decisionExecutionResult{OK: false, Summary: "投影单元状态失败：" + err.Error(), Error: err.Error(), NavTarget: nav}, ""
	}
	// 优先命中真实 Check（按 checkId 或 itemId 直接匹配，若单元只有 HEAD 验收项则尝试按关联匹配）。
	targetCheckID := strings.TrimSpace(checkID)
	if targetCheckID == "" {
		for _, ck := range v.Checks {
			if ck.ID == itemID {
				targetCheckID = ck.ID
				break
			}
		}
	}
	if targetCheckID != "" {
		commit := ""
		if len(v.Commits) > 0 {
			commit = v.Commits[0].No
		}
		reqBody := map[string]any{"st": verdict, "commit": commit}
		if verdict == domain.CheckFail {
			title := strings.TrimSpace(note)
			if title == "" {
				title = fmt.Sprintf("验收项 %s 不通过", targetCheckID)
			}
			reqBody["title"] = truncateRunes(title, 120)
			reqBody["sev"] = "一般"
			reqBody["steps"] = note
		}
		code, body, err := s.invokeAsRole(ctx, role, http.MethodPost,
			"/api/checks/"+url.PathEscape(targetCheckID)+"/decide?pbc="+url.QueryEscape(unitID), reqBody)
		if err != nil {
			return decisionExecutionResult{OK: false, Summary: "记录验收判定失败：" + err.Error(), Error: err.Error(), NavTarget: nav}, ""
		}
		if code != http.StatusOK && code != http.StatusCreated {
			apiErr := extractAPIError(code, body)
			return decisionExecutionResult{OK: false, Summary: "记录验收判定未通过：" + apiErr.Error(), Error: apiErr.Error(), NavTarget: nav}, ""
		}
		var data map[string]any
		_ = json.Unmarshal(body, &data)
		return decisionExecutionResult{
			OK: true, Summary: fmt.Sprintf("已对验收项 %s 记录验收结论：%s", targetCheckID, verdict),
			Data: data, NavTarget: nav,
		}, unitID
	}

	// 若尚未定义对应 Check 条目但 itemID 属于单元工作项，则在工作项账本留痕验收批注并诚实说明。
	if v.Items[itemID] != nil {
		label := "通过"
		if verdict == domain.CheckFail {
			label = "打回"
		}
		text := fmt.Sprintf("【L2 拍板验收结论：%s】%s", label, strings.TrimSpace(note))
		if err := s.appendItemNote(ctx, unitID, role.String(), store.ItemNote{
			ID: itemID, Kind: "user", Action: "verify_decision", Text: text, By: role.String(),
		}); err != nil {
			return decisionExecutionResult{OK: false, Summary: "写入验收批注失败：" + err.Error(), Error: err.Error(), NavTarget: nav}, ""
		}
		return decisionExecutionResult{
			OK:        true,
			Summary:   fmt.Sprintf("已为工作项 %s 记录验收结论「%s」批注（单元暂无匹配 checkId）", itemID, label),
			Data:      map[string]any{"unitId": unitID, "itemId": itemID, "verdict": verdict, "mode": "item_note"},
			NavTarget: &store.SessionNavTarget{View: "item", ProjectID: u.Proj, UnitID: unitID, ItemID: itemID, Label: "查看工作项 " + itemID},
		}, unitID
	}
	return decisionExecutionResult{
		OK: false, Summary: fmt.Sprintf("单元 %s 中未找到验收项或工作项 %s", unitID, itemID),
		Error: "check or item not found", NavTarget: nav,
	}, ""
}
