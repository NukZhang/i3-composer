package domain

import (
	"fmt"
	"regexp"
	"strconv"
)

// 本文件是原型 v2.5/v2.6 的「真人验收台」领域模型。
//
// 验证不是看报告，是人自己上手跑一遍：照着清单操作、判过不过，
// 不过就提 bug。机器自检（四闸 / 评测台 / 知识库准确度）属于构建期的
// 「质量报告」，不算验收。

// 验收清单的一条 AC。G/W/T 是 Given / When / Then。
//
// Commit 记这条 AC 出自哪个提交的 AT：清单跟提交走，不是跟单元走。
// 没有它，「验过了」就说不清验的是哪一版——改完代码再打 tag 也能蒙混过去。
type Check struct {
	ID         string `json:"id"`
	N          string `json:"n"`
	G          string `json:"g"`
	W          string `json:"w"`
	T          string `json:"t"`
	ST         string `json:"st"`                   // pass | fail | todo
	RetestItem string `json:"retestItem,omitempty"` // #77：这条 AC 的重验关联工作项
	Commit     string `json:"commit,omitempty"`     // #70：这条 AC 出自哪个提交
}

// 验收结论。只有两种；「不提过」必须带一条 bug，否则没有下文。
const (
	CheckPass = "pass"
	CheckFail = "fail"
	CheckTodo = "todo"

	// AI 协助预审三态结论（#IL1ZDQ）：
	// 缺少足够代码/测试/运行证据时必须输出 CheckAIVerdictUnknown（页面显示「判不了」），
	// 严禁无依据默认判通过；最终打 tag 仍归人把关。
	CheckAIVerdictPass    = "pass"
	CheckAIVerdictFail    = "fail"
	CheckAIVerdictUnknown = "unknown"
)

// CheckAIReview 是 AI 对单条 AT 验收项的协助预审建议及真实依据。
type CheckAIReview struct {
	ID       string `json:"id"`
	Verdict  string `json:"verdict"`            // pass | fail | unknown
	Reason   string `json:"reason"`             // 简明预审结论
	Evidence string `json:"evidence,omitempty"` // 命中的代码文件、接口、单测名或缺失点
	BugTitle string `json:"bugTitle,omitempty"` // fail 时自动预填的 Bug 标题
	BugSteps string `json:"bugSteps,omitempty"` // fail 时自动预填的复现/缺失说明
	Model    string `json:"model,omitempty"`
	At       string `json:"at,omitempty"`
}

// NormalizeCheckAIVerdict 把模型输出归一化到严格三态；任何无法识别的值统一回落 unknown（判不了）。
func NormalizeCheckAIVerdict(raw string) string {
	switch raw {
	case CheckAIVerdictPass, "PASS", "通过", "建议通过":
		return CheckAIVerdictPass
	case CheckAIVerdictFail, "FAIL", "不通过", "建议不通过":
		return CheckAIVerdictFail
	default:
		return CheckAIVerdictUnknown
	}
}

// CheckBlock 说明验收清单凭什么挡住打 tag。返回空串表示放行。
//
// 清单必须「有、是这一版的、全验过」三件齐了才算数：
//   - 没有清单：当前提交缺少有效验收项，机器测试过了也不代表人验过；
//   - 出自别的提交：清单跟着旧版本走，验的不是这一版；
//   - 还有 todo / fail：没验完或验不过。
//
// 不认识的结论（空串、拼错的状态）按「还没验」算——宁可挡住，也不把
// 一条看不懂的记录当成通过。
func CheckBlock(list []Check, head string) string {
	if len(list) == 0 {
		return "没有验收清单：当前提交没有可用的验收项"
	}
	var todo, fail int
	for _, c := range list {
		switch c.ST {
		case CheckPass:
		case CheckFail:
			fail++
		default:
			todo++
		}
	}
	// 「还没验」先报：它比「验的是旧版」更直接地说明该做什么。
	if todo+fail > 0 {
		return fmt.Sprintf("还差 %d 条验收未通过（%d/%d）", todo+fail, len(list)-(todo+fail), len(list))
	}
	// 全验过，但验的是旧提交：典型情况是打 tag 前又改了一版代码。
	for _, c := range list {
		if c.Commit != head {
			return fmt.Sprintf("验收清单出自提交 %s，不是 HEAD %s：改完代码要重出 AT 再验", c.Commit, head)
		}
	}
	return ""
}

// CheckValid 判定验收结论是否合法。
func CheckValid(st string) bool {
	return st == CheckPass || st == CheckFail || st == CheckTodo
}

// DecideCheck 返回判定后的新清单。纯函数：调用方负责把结论写进账本。
func DecideCheck(list []Check, id, st string) ([]Check, error) {
	if !CheckValid(st) {
		return nil, fmt.Errorf("验收结论只能是 pass / fail")
	}
	for i := range list {
		if list[i].ID == id {
			out := append([]Check(nil), list...)
			out[i].ST = st
			out[i].RetestItem = ""
			return out, nil
		}
	}
	return nil, fmt.Errorf("验收项 %s 不存在", id)
}

// Defect 是验收不通过时提出的 bug。它进 backlog，由 X 修；
// 修完这一条重验，其它条不受影响。
type Defect struct {
	ID         string `json:"id"`
	PBC        string `json:"pbc,omitempty"`
	AC         string `json:"ac"`
	T          string `json:"t"`
	Sev        string `json:"sev"`
	Steps      string `json:"steps,omitempty"`
	At         string `json:"at"`
	By         string `json:"by"`
	RepairItem string `json:"repairItem,omitempty"`

	// Issue 是本缺陷写回仓库后的引用（Gitee #IL2RJ4）。
	//
	// 它不是缺陷事实的一部分：写回发生在提缺陷之后，用独立的
	// defect.issue 事实记引用，重放时并进这里。已落账的缺陷事实一条不改。
	Issue *DefectIssue `json:"issue,omitempty"`
}

// DefectIssue 是一条缺陷在仓库里的出处。
//
// 它记录「写回过」这件事本身：编号与链接供页面点开，Key 是幂等标识，
// Synced / ClosePending 只表示回写动作的结果，不改变缺陷与交付历史。
type DefectIssue struct {
	Provider     string `json:"provider"`
	Repo         string `json:"repo"`
	Number       string `json:"number"`
	URL          string `json:"url"`
	Key          string `json:"key,omitempty"`
	State        string `json:"state,omitempty"` // open | closed
	At           string `json:"at,omitempty"`
	By           string `json:"by,omitempty"`
	CommentedAt  string `json:"commentedAt,omitempty"` // 交付完成后评论成功的时间
	CommentError string `json:"commentError,omitempty"`
}

// Sevs 是原型里的严重级选项。
var Sevs = []string{"阻塞", "严重", "一般", "建议"}

// SevValid 判定严重级是否合法。
func SevValid(s string) bool {
	for _, x := range Sevs {
		if s == x {
			return true
		}
	}
	return false
}

var defectRe = regexp.MustCompile(`^BUG-(\d+)$`)

// NextDefectID 从现有 bug 继续编号。从 BUG-118 起算，和原型种子一致。
func NextDefectID(defects []Defect) string {
	max := 117
	for _, d := range defects {
		if m := defectRe.FindStringSubmatch(d.ID); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > max {
				max = n
			}
		}
	}
	return fmt.Sprintf("BUG-%d", max+1)
}

// AcceptanceStats 是清单的进度：已验 / 通过 / 不过。
type AcceptanceStats struct {
	Done  int `json:"done"`
	Pass  int `json:"pass"`
	Fail  int `json:"fail"`
	Total int `json:"total"`
}

func Stats(list []Check) AcceptanceStats {
	s := AcceptanceStats{Total: len(list)}
	for _, c := range list {
		switch c.ST {
		case CheckPass:
			s.Done++
			s.Pass++
		case CheckFail:
			s.Done++
			s.Fail++
		}
	}
	return s
}
