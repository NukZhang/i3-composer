package store

import (
	"testing"

	"github.com/zhangkun/i3-composer/internal/domain"
)

// 缺陷写回的投影（Gitee #IL2RJ4）：
//   - defect.issue 只并回引用，不改缺陷本身的标题 / 严重级 / 修复项；
//   - 已落账的 defect.created 事实一条不改，重放结果与有没有引用无关的部分完全一致；
//   - item.source 更新关闭状态时不动 Run / Version / Tag。

func defectIssueLedger() []Fact {
	return []Fact{
		factAt(1, "01-01 00:00", FactItemCreated, Item{
			ID: "US-07", Title: "修复：金额不对", Kind: "Story", PBC: "fee",
			Run: "published", St: "done", Tag: "1.0.2", Version: "1.0.2", Owner: "DA",
		}),
		factAt(2, "01-01 00:01", FactDefect, domain.Defect{
			ID: "BUG-118", PBC: "fee", AC: "AT-01", T: "金额不对", Sev: "严重",
			RepairItem: "US-07", At: "01-01 00:01", By: "BA",
		}),
	}
}

func TestDefectIssueReferenceIsAdditive(t *testing.T) {
	base := defectIssueLedger()
	v, err := Project("fee", base)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Defects) != 1 || v.Defects[0].Issue != nil {
		t.Fatalf("没有写回事实时不应凭空有引用：%+v", v.Defects)
	}

	withIssue := append(append([]Fact(nil), base...), factAt(3, "01-01 00:02", FactDefectIssue, map[string]any{
		"defect": "BUG-118",
		"issue": domain.DefectIssue{
			Provider: "gitlab", Repo: "group/demo", Number: "42",
			URL: "https://gitlab.example/group/demo/-/issues/42", State: "open", Key: "i3/fee/BUG-118",
		},
	}))
	v, err = Project("fee", withIssue)
	if err != nil {
		t.Fatal(err)
	}
	d := v.Defects[0]
	if d.Issue == nil || d.Issue.Number != "42" || d.Issue.Provider != "gitlab" || d.Issue.State != "open" {
		t.Fatalf("引用应并回缺陷：%+v", d.Issue)
	}
	// 缺陷本身的字段一条不改。
	if d.T != "金额不对" || d.Sev != "严重" || d.RepairItem != "US-07" || d.AC != "AT-01" {
		t.Fatalf("引用不得改写缺陷本身的字段：%+v", d)
	}
	// 工作项交付历史不变。
	it := v.Items["US-07"]
	if it.Run != "published" || it.Tag != "1.0.2" {
		t.Fatalf("写回引用不得改变交付历史：%+v", it)
	}
}

// 状态同步只改来源状态：Run / Version / Tag 与交付历史一条不动。
func TestItemSourceCloseKeepsDeliveryHistory(t *testing.T) {
	facts := append(defectIssueLedger(),
		factAt(3, "01-01 00:02", FactTagCreated, map[string]any{"tag": "1.0.2", "commit": "1.0.2"}),
		factAt(4, "01-01 00:03", FactItemSource, map[string]any{
			"id": "US-07",
			"source": ItemSource{Kind: "issue", Provider: "gitlab", Repo: "group/demo", Number: "42",
				URL: "https://gitlab.example/group/demo/-/issues/42", State: "open"},
		}),
		factAt(5, "01-01 00:04", FactItemSource, map[string]any{
			"id": "US-07",
			"source": ItemSource{State: "closed", Revision: "r2"},
		}),
	)
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	it := v.Items["US-07"]
	if it.Source == nil || it.Source.State != "closed" || it.Source.Number != "42" {
		t.Fatalf("关闭只改来源状态，编号与链接沿用：%+v", it.Source)
	}
	if it.Run != "published" || it.Tag != "1.0.2" || it.Version != "1.0.2" || it.St != "done" {
		t.Fatalf("来源关闭不得撤交付历史：%+v", it)
	}
	if len(v.Tags) != 1 || v.Tags[0] != "1.0.2" {
		t.Fatalf("tag 事实不受来源关闭影响：%+v", v.Tags)
	}
}

// 写失败只留错误事实，不产生「已同步」：CommentError 有值、CommentedAt 为空。
func TestDefectIssueFailureDoesNotClaimSuccess(t *testing.T) {
	facts := append(defectIssueLedger(), factAt(3, "01-01 00:02", FactDefectIssue, map[string]any{
		"defect": "BUG-118",
		"issue":  domain.DefectIssue{Provider: "gitlab", Repo: "group/demo", Number: "42", State: "open"},
	}))
	withFailure := append(append([]Fact(nil), facts...), factAt(4, "01-01 00:03", FactDefectIssueFailed, map[string]any{
		"defect": "BUG-118", "error": "写 Issue 评论：HTTP 403 denied",
	}))
	v, err := Project("fee", withFailure)
	if err != nil {
		t.Fatal(err)
	}
	d := v.Defects[0]
	if d.Issue == nil || d.Issue.CommentError == "" {
		t.Fatalf("失败要如实记下原因：%+v", d.Issue)
	}
	if d.Issue.CommentedAt != "" {
		t.Fatalf("失败不得伪装成已回写：%+v", d.Issue)
	}
}

// 成功回写会清掉上一次的失败原因并记下时间。
func TestDefectIssueSyncClearsPriorFailure(t *testing.T) {
	facts := append(defectIssueLedger(), factAt(3, "01-01 00:02", FactDefectIssue, map[string]any{
		"defect": "BUG-118",
		"issue":  domain.DefectIssue{Provider: "gitlab", Repo: "group/demo", Number: "42", State: "open"},
	}))
	facts = append(facts, factAt(4, "01-01 00:03", FactDefectIssueFailed, map[string]any{
		"defect": "BUG-118", "error": "HTTP 403",
	}))
	facts = append(facts, factAt(5, "01-01 00:04", FactDefectIssueSynced, map[string]any{
		"defect": "BUG-118", "state": "open", "url": "https://gitlab.example/group/demo/-/issues/42",
	}))
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	d := v.Defects[0]
	if d.Issue.CommentError != "" || d.Issue.CommentedAt != "01-01 00:04" {
		t.Fatalf("成功回写应清掉旧失败并记时间：%+v", d.Issue)
	}
}

// 重复的引用事实不能把第一次的链接换掉。
func TestDefectIssueReferenceIsStable(t *testing.T) {
	facts := append(defectIssueLedger(), factAt(3, "01-01 00:02", FactDefectIssue, map[string]any{
		"defect": "BUG-118",
		"issue":  domain.DefectIssue{Provider: "gitlab", Repo: "group/demo", Number: "42", URL: "https://a"},
	}))
	// 同一编号再落一次（状态更新）不得改 URL。
	facts = append(facts, factAt(4, "01-01 00:03", FactDefectIssue, map[string]any{
		"defect": "BUG-118",
		"issue":  domain.DefectIssue{Provider: "gitlab", Repo: "group/demo", Number: "42", State: "closed"},
	}))
	v, err := Project("fee", facts)
	if err != nil {
		t.Fatal(err)
	}
	if v.Defects[0].Issue.URL != "https://a" || v.Defects[0].Issue.State != "closed" {
		t.Fatalf("同编号的后续引用只更新状态，不换链接：%+v", v.Defects[0].Issue)
	}
}