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
