package domain

import "testing"

func TestChecksFromAT(t *testing.T) {
	md := "# 材料入库\n\n- AT-01 实际入库。Given 有计划，When 提交单据，Then 余量减少。\n\n" +
		"### AC-02 余量不足\n- Given: 余量为零\n- When: 提交单据\n- Then: 拒绝请求\n\n" +
		"```md\n- AT-03 示例 Given X When Y Then Z\n```"
	checks := ChecksFromAT(md)
	if len(checks) != 2 {
		t.Fatalf("应有两条真实验收项：%+v", checks)
	}
	if checks[0] != (Check{ID: "AT-01", N: "实际入库", G: "有计划", W: "提交单据", T: "余量减少", ST: CheckTodo}) {
		t.Errorf("行内清单解析错误：%+v", checks[0])
	}
	if checks[1] != (Check{ID: "AC-02", N: "余量不足", G: "余量为零", W: "提交单据", T: "拒绝请求", ST: CheckTodo}) {
		t.Errorf("分行清单解析错误：%+v", checks[1])
	}
	for _, invalid := range []string{
		"# 验收计划\n具体条目待补",
		md + "\n- AT-04 只有前提 Given 有计划",
		md + "\n- AT-01 重复编号 Given 有计划 When 执行 Then 校验",
	} {
		if got := ChecksFromAT(invalid); len(got) != 0 {
			t.Errorf("不完整清单不能用于验收：%+v", got)
		}
	}
}

func TestDeliveryChecksFromATRejectsScaffoldEvenWithCompleteCriteria(t *testing.T) {
	const valid = "### AT-01 余量不足\n- Given: 余量为零\n- When: 提交单据\n- Then: 拒绝请求\n"
	if len(DeliveryChecksFromAT(valid)) != 1 {
		t.Fatal("完整条目应该进入交付清单")
	}
	if len(DeliveryChecksFromAT("# 验收草案\n\n> "+ScaffoldNotice+"。业务实现和测试待补。\n\n"+valid)) != 0 {
		t.Fatal("保留标识的模板占位即使含完整条目也不能用于验收")
	}
}

func TestChecksFromATMarkdownTable(t *testing.T) {
	md := `# 智慧国资监管平台验收文档（AT）

## 4.1 认证与登录
| 用例编号 | 优先级 | 测试场景 | 前置条件 | 操作步骤 | 预期结果与验证断言 |
| --- | --- | --- | --- | --- | --- |
| **AT-AUTH-01** | P0 | Mock SSO 登录 | 未登录访问 /login | 1. 点击登录<br/>2. 选择账号 | 跳转对应门户 |
| **AT-INV-01** | P0 | 六张投资表填报 | 已登录填报端 | 切换 FG-01~FG-07 并提交 | 字段校验通过并落库 |

## 4.2 非功能基线
| 用例编号 | 优先级 | 测试场景 | 验证方法 | 预期结果与验证断言 |
| --- | --- | --- | --- | --- |
| **AT-NFR-01** | P0 | Excel 上传安全拦截 | 上传超大文件 | 返回 400 并拦截 |
`
	checks := ChecksFromAT(md)
	if len(checks) != 3 {
		t.Fatalf("应解析出 3 条表格验收用例，实际=%d: %+v", len(checks), checks)
	}
	if checks[0].ID != "AT-AUTH-01" || checks[0].N != "Mock SSO 登录" || checks[0].G != "未登录访问 /login" || checks[0].T != "跳转对应门户" {
		t.Errorf("6 列表格用例解析错误: %+v", checks[0])
	}
	if checks[2].ID != "AT-NFR-01" || checks[2].G == "" || checks[2].W != "上传超大文件" {
		t.Errorf("5 列非功能表格用例解析错误: %+v", checks[2])
	}
	// 表格出现重复编号时整份返回空，防止半份清单误过门禁
	dup := md + "| **AT-AUTH-01** | P0 | 重复 | 无 | 执行 | 拦截 |\n"
	if got := ChecksFromAT(dup); len(got) != 0 {
		t.Errorf("表格存在重复编号时应拒绝: %+v", got)
	}
}

func TestChecksFromATTCPrefixTable(t *testing.T) {
	md := `# pbc02-project-review 验收测试文档（AT）

## 1. 评审创建与流转
| 用例 ID | 标题 | 类型 | 优先级 | 覆盖 AC | 前置条件 | 步骤 | 预期结果 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| TC-P2-01-01 | 发起项目级交付评审 | 功能 | P0 | AC-01 | 项目已绑定仓库且存在已打 tag 单元 | 1. 进入评审页<br/>2. 点击发起评审 | 创建评审记录并返回 PR 链接 |
| **TC-P2-02-01** | 评审通过后状态流转 | 功能 | P0 | AC-02 | 评审处于待审核 | 审核人点击通过 | 状态更新为已通过并落事实 |
| TC-P2-03-01 | 评审驳回保留历史标签 | 异常 | P1 | AC-03 | 评审处于待审核 | 审核人填写意见并驳回 | 落 project.review.failed，原 tag 不撤销 |
| TC-P2-04-02 | 仓库凭据失效提示 | 异常 | P1 | AC-04 | 仓库访问令牌已过期 | 触发评审同步 | 返回明确鉴权错误而非静默成功 |
| ` + "`TC-P2-05-04`" + ` | 交付分支命名规范校验 | 边界 | P0 | AC-05 | 开启 AutoPR | 执行交付提交 | 生成 i3/<unit>/<commit> 分支 |

` + "```markdown" + `
| 用例 ID | 标题 | 类型 | 优先级 | 覆盖 AC | 前置条件 | 步骤 | 预期结果 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| TC-P2-99-99 | 代码围栏示例 | 示例 | P2 | AC-99 | 示例前提 | 示例步骤 | 示例结果 |
` + "```" + `
`
	checks := ChecksFromAT(md)
	if len(checks) != 5 {
		t.Fatalf("应解析出 5 条 TC 表格验收用例（忽略围栏示例），实际=%d: %+v", len(checks), checks)
	}
	wantIDs := []string{"TC-P2-01-01", "TC-P2-02-01", "TC-P2-03-01", "TC-P2-04-02", "TC-P2-05-04"}
	for i, wantID := range wantIDs {
		if checks[i].ID != wantID {
			t.Errorf("第 %d 条用例编号错误: got %q, want %q", i, checks[i].ID, wantID)
		}
		if checks[i].ST != CheckTodo {
			t.Errorf("第 %d 条用例初始状态应为 todo: %+v", i, checks[i])
		}
	}
	if checks[0] != (Check{
		ID: "TC-P2-01-01",
		N:  "发起项目级交付评审",
		G:  "项目已绑定仓库且存在已打 tag 单元",
		W:  "1. 进入评审页；2. 点击发起评审",
		T:  "创建评审记录并返回 PR 链接",
		ST: CheckTodo,
	}) {
		t.Errorf("TC-P2-01-01 字段解析错误: %+v", checks[0])
	}
	if checks[4].ID != "TC-P2-05-04" || checks[4].N != "交付分支命名规范校验" || checks[4].W != "执行交付提交" || checks[4].T != "生成 i3/<unit>/<commit> 分支" {
		t.Errorf("TC-P2-05-04 字段解析错误: %+v", checks[4])
	}

	// 重复 TC- 编号应整份拒绝
	dupTable := md + "\n| 用例 ID | 标题 | 步骤 | 预期结果 |\n| --- | --- | --- | --- |\n| TC-P2-01-01 | 重复用例 | 执行 | 结果 |\n"
	if got := ChecksFromAT(dupTable); len(got) != 0 {
		t.Errorf("表格存在重复 TC 编号时应拒绝: %+v", got)
	}

	// 表格中缺步骤或预期结果时应整份拒绝
	missingThenTable := "| 用例 ID | 标题 | 前置条件 | 步骤 | 预期结果 |\n| --- | --- | --- | --- | --- |\n| TC-P2-01-01 | 缺预期 | 已登录 | 点击提交 |  |\n"
	if got := ChecksFromAT(missingThenTable); len(got) != 0 {
		t.Errorf("表格用例缺少预期结果时应拒绝: %+v", got)
	}

	// 携带脚手架占位标识的 TC 表格仍应被 DeliveryChecksFromAT 拦截
	scaffolded := "# 验收草案\n\n> " + ScaffoldNotice + "。业务实现和测试待补。\n\n" + md
	if got := DeliveryChecksFromAT(scaffolded); len(got) != 0 {
		t.Errorf("保留脚手架占位的 TC 表格不能进入交付验收清单: %+v", got)
	}
	if got := DeliveryChecksFromAT(md); len(got) != 5 {
		t.Errorf("正式 TC 表格应通过 DeliveryChecksFromAT，实际=%d", len(got))
	}
}

func TestChecksFromATTCPrefixParagraph(t *testing.T) {
	md := "# 交付评审验收\n\n" +
		"- TC-01 发起评审。Given 单元已打 tag，When 提交评审请求，Then 生成评审单。\n\n" +
		"### TC-02 驳回处理\n- Given: 评审单处于待审核\n- When: 审核人提交驳回意见\n- Then: 记录失败事实且保留原 tag\n\n" +
		"```md\n- TC-03 围栏示例 Given X When Y Then Z\n```\n"

	checks := ChecksFromAT(md)
	if len(checks) != 2 {
		t.Fatalf("应解析出 2 条 TC 段落验收用例，实际=%d: %+v", len(checks), checks)
	}
	if checks[0] != (Check{ID: "TC-01", N: "发起评审", G: "单元已打 tag", W: "提交评审请求", T: "生成评审单", ST: CheckTodo}) {
		t.Errorf("行内 TC-01 解析错误: %+v", checks[0])
	}
	if checks[1] != (Check{ID: "TC-02", N: "驳回处理", G: "评审单处于待审核", W: "审核人提交驳回意见", T: "记录失败事实且保留原 tag", ST: CheckTodo}) {
		t.Errorf("分段 TC-02 解析错误: %+v", checks[1])
	}

	// 重复 TC-01 与缺 When/Then 均应整份拒绝
	for _, invalid := range []string{
		md + "\n- TC-01 重复编号 Given A When B Then C",
		md + "\n### TC-04 缺少断言\n- Given: 已有数据\n- When: 执行操作\n",
	} {
		if got := ChecksFromAT(invalid); len(got) != 0 {
			t.Errorf("无效 TC 段落清单应拒绝: %+v", got)
		}
	}

	// 脚手架占位标识同样拦截 TC 段落格式
	if got := DeliveryChecksFromAT("# 验收草案\n\n> " + ScaffoldNotice + "\n\n" + md); len(got) != 0 {
		t.Errorf("保留脚手架占位的 TC 段落应拒绝: %+v", got)
	}
}
