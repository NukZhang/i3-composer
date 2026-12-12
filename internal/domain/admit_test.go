package domain

import "testing"

// 五项全过：硬项齐、软项也有证据 → pass，无 reason 无 waiver。
func TestAdmitAllPass(t *testing.T) {
	in := AdmitInput{
		ID: "US-01", Title: "业主查看并支付账单", Type: "feature", Kind: "Story",
		Accept:   []string{"当业主进入账单页，则应看到本期应缴金额"},
		Data:     []string{"fee.bill.amount"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		HasTaskBreakdown: true,
		HasBacklog:       true,
	}
	r := Admit(in)
	if !r.Pass {
		t.Fatalf("五项齐应放行，实际 reasons=%+v waivers=%v", r.Reasons, r.Waivers)
	}
	if len(r.Reasons) != 0 || len(r.Waivers) != 0 {
		t.Fatalf("全过不该有 reason/waiver：%+v %v", r.Reasons, r.Waivers)
	}
}

// 缺硬项：只有标题 → reject，reason 精确到三项硬项，且不把软项算进 reason。
func TestAdmitRejectsMissingHardItems(t *testing.T) {
	r := Admit(AdmitInput{ID: "US-01", Title: "优化一下", Type: "feature", Kind: "Story"})
	if r.Pass {
		t.Fatal("只有标题绝不该放行")
	}
	got := map[string]bool{}
	for _, c := range r.Reasons {
		got[c.Key] = true
		if !c.Hard {
			t.Fatalf("reason 里只该有硬项，混进了 %s", c.Key)
		}
		if c.Missing == "" || c.Ask == "" || c.Fix == "" {
			t.Fatalf("%s 没过时必须给「缺什么 / 找谁 / 补哪」，实际 %+v", c.Key, c)
		}
	}
	for _, want := range []string{"target", "data", "owner"} {
		if !got[want] {
			t.Fatalf("应点名缺 %s，实际 %v", want, got)
		}
	}
}

// 软项不过：硬项齐 → 放行，但 waiver 里有一条一条的「哪项没补」。
func TestAdmitWaivesSoftItems(t *testing.T) {
	r := Admit(AdmitInput{
		ID: "US-01", Title: "x", Type: "feature", Kind: "Story",
		Accept:   []string{"当提交订单，则返回幂等键"},
		Data:     []string{"fee.bill"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		// 没拆 task，也没 backlog → 两项软项都不过。
	})
	if !r.Pass {
		t.Fatalf("软项不过不该拦，实际 %+v", r.Reasons)
	}
	if len(r.Waivers) != 2 {
		t.Fatalf("应记两条 waiver（范围边界 / 上下文齐备），实际 %v", r.Waivers)
	}
}

// unknown 不算拦阻，也不进 waiver：它是「本系统判不了」，不是「人没补」。
func TestAdmitUnknownDoesNotBlock(t *testing.T) {
	r := Admit(AdmitInput{
		ID: "US-01", Title: "x", Type: "feature", Kind: "Story",
		Accept:   []string{"当提交订单，则返回幂等键"},
		Data:     []string{"fee.bill"}, // 声明了，但权限开没开判不了
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		HasTaskBreakdown: true, HasBacklog: true,
	})
	if !r.Pass {
		t.Fatal("unknown 不该拦")
	}
	if len(r.Waivers) != 0 {
		t.Fatalf("unknown 不进 waiver，实际 %v", r.Waivers)
	}
	var dataCheck *AdmitCheck
	for i := range r.Checks {
		if r.Checks[i].Key == "data" {
			dataCheck = &r.Checks[i]
		}
	}
	if dataCheck == nil || dataCheck.Verdict != AdmitUnknown {
		t.Fatalf("数据项应为 unknown（权限判不了），实际 %+v", dataCheck)
	}
}

// 生成的模板正文不算人的验收口径；只有手动编辑/上传的有效 AT/PRD 才顶用。
func TestAdmitAcceptsHumanWrittenAT(t *testing.T) {
	base := AdmitInput{
		ID: "US-01", Title: "x", Type: "feature", Kind: "Story",
		Data:     []string{"fee.bill"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		HasTaskBreakdown: true, HasBacklog: true,
	}
	// 只有一条不可断言的「口径」：拦，且区分于「未上传人工 AT」。
	bad := base
	bad.HumanAcceptText = "见 AT 制品：每条 Given/When/Then 都要能被真跑一遍。"
	bad.HumanAcceptFrom = "AT"
	if r := Admit(bad); r.Pass {
		t.Fatalf("不可断言的文本不该放行：%+v", r.Checks)
	} else if len(r.Reasons) == 0 || !containsLabel(r.Reasons[0].Missing, "单元已有人工维护的 AT/PRD") {
		t.Fatalf("已有人工 AT 但未识别出可断言条目时应给出明确区分文案，实际 %+v", r.Reasons)
	}
	// 人写的单行中文口径：过。
	ok := base
	ok.HumanAcceptText = "当业主提交缴费单，则应生成幂等键且重复提交不重复入账"
	ok.HumanAcceptFrom = "AT"
	if r := Admit(ok); !r.Pass {
		t.Fatalf("人写的单行 AT 应能过目标项，实际 %+v", r.Reasons)
	}
}

// 标准 Markdown 验收用例表格与多行 Given/When/Then 均应通过目标可断言检查（#IL29HM）。
func TestAdmitAcceptsTableAndMultiLineHumanAT(t *testing.T) {
	base := AdmitInput{
		ID: "US-10", Title: "项目视图与评审管理", Type: "feature", Kind: "Story",
		Data:     []string{"project_view", "review_record"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
		HasTaskBreakdown: true, HasBacklog: true,
	}

	t.Run("8-column TC markdown table passes via DeliveryChecksFromAT", func(t *testing.T) {
		in := base
		in.HumanAcceptFrom = "AT"
		in.HumanAcceptText = `# 04-AT-项目视图与评审管理

| 用例 ID | 标题 | 类型 | 优先级 | 覆盖 AC | 前置条件 | 步骤 | 预期结果 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| TC-P2-01-01 | 发起项目级交付评审 | 功能 | P0 | AC-01 | 项目已绑定仓库且存在已打 tag 单元 | 1. 进入评审页<br/>2. 点击发起评审 | 创建评审记录并保存链接 |
| TC-P2-02-01 | 评审通过后状态流转 | 功能 | P0 | AC-02 | 评审处于待审核 | 审核人点击通过 | 状态更新为已通过并落事实 |
`
		r := Admit(in)
		if !r.Pass {
			t.Fatalf("标准表格型手动 AT 应通过准入，实际 reasons=%+v", r.Reasons)
		}
		if r.Checks[0].Verdict != AdmitPass || !containsSubstr(r.Checks[0].Detail, "2 条可验证验收用例") {
			t.Fatalf("target 详情应标明识别出的验收用例条数，实际 %+v", r.Checks[0])
		}
	})

	t.Run("multi-line Given/When/Then paragraph passes", func(t *testing.T) {
		in := base
		in.HumanAcceptFrom = "AT"
		in.HumanAcceptText = "### AT-01 列表展示\n- Given PMO 登录\n- When 进入首页\n- Then 展示全部项目\n"
		if r := Admit(in); !r.Pass {
			t.Fatalf("多行 Given/When/Then 段落型 AT 应通过准入，实际 reasons=%+v", r.Reasons)
		}
	})

	t.Run("multi-line Chinese premise and expected outcome block passes", func(t *testing.T) {
		in := base
		in.HumanAcceptFrom = "PRD"
		in.HumanAcceptText = "## 验收说明\n- 前置条件：评审单处于待审核状态\n- 操作步骤：评审管理员点击确认通过\n- 预期结果：状态更新为已通过并写入事实账本\n"
		if r := Admit(in); !r.Pass {
			t.Fatalf("多行中文前置+预期结果块应通过增强版 hasGWT，实际 reasons=%+v", r.Reasons)
		}
	})

	t.Run("scaffold placeholder notice is rejected even with valid table", func(t *testing.T) {
		in := base
		in.HumanAcceptFrom = "AT"
		in.HumanAcceptText = "# 验收草案\n\n> " + ScaffoldNotice + "。业务实现和测试待补。\n\n" +
			"| 用例编号 | 场景 | 前置条件 | 操作步骤 | 预期结果 |\n| --- | --- | --- | --- | --- |\n| AT-01 | 列表 | 已登录 | 打开列表 | 展示项目 |\n"
		r := Admit(in)
		if r.Pass {
			t.Fatalf("保留模板占位标识的 AT 不应放行：%+v", r.Checks)
		}
		if len(r.Reasons) == 0 || !containsSubstr(r.Reasons[0].Missing, "未替换的模板占位") {
			t.Fatalf("命中模板占位时应明确提示替换占位，实际 %+v", r.Reasons)
		}
	})

	t.Run("empty table header and blank skeleton are rejected", func(t *testing.T) {
		for _, md := range []string{
			"| 用例编号 | 前置条件 | 操作步骤 | 预期结果 |\n| --- | --- | --- | --- |\n",
			"- 前置条件：\n- 操作步骤：\n- 预期结果：\n",
		} {
			in := base
			in.HumanAcceptFrom = "AT"
			in.HumanAcceptText = md
			if r := Admit(in); r.Pass {
				t.Fatalf("空表头或空白骨架不应通过准入：%q -> %+v", md, r.Checks)
			}
		}
	})

	t.Run("fallback to manual PRD when manual AT lacks assertable criteria", func(t *testing.T) {
		in := base
		in.HumanAcceptFrom = "AT"
		in.HumanAcceptText = "# AT 提纲\n待补充详细用例。"
		in.FallbackHumanAcceptFrom = "PRD"
		in.FallbackHumanAcceptText = "当评审管理员提交评审结论，则状态流转并落账。"
		r := Admit(in)
		if !r.Pass {
			t.Fatalf("主口径 AT 未命中时应回落手动 PRD 并放行，实际 reasons=%+v", r.Reasons)
		}
		if !containsSubstr(r.Checks[0].Detail, "PRD") {
			t.Fatalf("详情应标明采用 PRD 口径，实际 %+v", r.Checks[0])
		}
	})
}

func containsSubstr(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// 占位名字不算责任人：「—」「内部」不是人。
func TestAdmitPlaceholderOwnerIsNotAPerson(t *testing.T) {
	r := Admit(AdmitInput{
		ID: "US-01", Title: "x", Type: "feature", Kind: "Story",
		Accept:   []string{"当提交订单，则返回幂等键"},
		Data:     []string{"fee.bill"},
		AcceptBy: "—", ComplyBy: "内部",
		HasTaskBreakdown: true, HasBacklog: true,
	})
	if r.Pass {
		t.Fatal("占位名不算责任人，不该放行")
	}
	var owner *AdmitCheck
	for i := range r.Reasons {
		if r.Reasons[i].Key == "owner" {
			owner = &r.Reasons[i]
		}
	}
	if owner == nil {
		t.Fatalf("应点名责任人项，实际 %+v", r.Reasons)
	}
}

// doc / backlog 类型不涉及服务边界，范围项直接过。
func TestAdmitDocScopePasses(t *testing.T) {
	r := Admit(AdmitInput{
		ID: "T-1", Title: "补 BRD", Type: "doc", Kind: "Story",
		Accept:   []string{"当打开 BRD，则应看到 §4 范围与账期规则"},
		Data:     []string{"brd.doc"},
		AcceptBy: "BA 业务", ComplyBy: "SA 系统",
	})
	if !r.Pass {
		t.Fatalf("doc 类型应放行，实际 %+v", r.Reasons)
	}
	for _, w := range r.Waivers {
		if len(w) > 0 && containsLabel(w, "范围边界") {
			t.Fatalf("doc 类型的范围项应通过，不该有 waiver：%v", r.Waivers)
		}
	}
}

func containsLabel(s, label string) bool {
	return len(s) >= len(label) && (s[:len(label)] == label)
}
