package store

import "encoding/json"

// 仓库作为需求与交付来源的三个投影（005）。
//
// 两条规则贯穿全文件：
//   - 投影是纯函数：同样的账本重放两次必须得到同样的结果（宪法 I）。
//   - 只重放账本里记过的东西。仓库此刻的真实状态（默认分支 head、PR 此刻是否合并）
//     属于「现查」，由读取接口带上 checkedAt 返回，不塞进投影——
//     塞进来就等于投影依赖网络，下一秒的重放结果就和上一秒不同了。
//
// 所以本文件里没有任何 http 调用，也不读时钟；时间一律取事实自己记的 At。

// RepoBaseline 是一条「项目现状结论」，由 project.repo.baseline 落账。
type RepoBaseline struct {
	Unit     string         `json:"unit,omitempty"`
	Proj     string         `json:"id"`
	Provider string         `json:"provider"`
	Repo     string         `json:"repo"`
	Branch   string         `json:"branch"`
	Commit   string         `json:"commit,omitempty"`
	State    string         `json:"state"` // read | empty（空仓库只记绑定，不写内容）
	At       string         `json:"at"`
	By       string         `json:"by,omitempty"`
	Tree     *BaselineTree  `json:"tree,omitempty"`
	Stack    *BaselineStack `json:"stack,omitempty"`
	Test     *BaselineTest  `json:"test,omitempty"`
	Head     string         `json:"head,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Seq      int            `json:"seq"`
}

// BaselineTree 是现状里的目录与文件清单；Truncated 表示平台给了上限，不能声称读全。
type BaselineTree struct {
	Dirs      []string `json:"dirs"`
	Files     int      `json:"files"`
	Sample    []string `json:"sample"`
	Truncated bool     `json:"truncated"`
}

// BaselineStack 是识别出的技术栈。Language 为 unknown 时其余字段留空。
type BaselineStack struct {
	Language   string   `json:"language"`
	Frameworks []string `json:"frameworks,omitempty"`
	Modules    []string `json:"modules,omitempty"`
}

// BaselineTest 是测试方式与真实结果。
//
// Result 只有 pass / fail（真跑过）与 unknown（没接执行器或没跑成）三种。
// 不允许出现「没跑却写 pass」——这是宪法「判不了就说判不了」的直接落点。
type BaselineTest struct {
	Command string `json:"command,omitempty"`
	Result  string `json:"result"` // pass | fail | unknown
	Pass    int    `json:"pass,omitempty"`
	Total   int    `json:"total,omitempty"`
	Scope   string `json:"scope,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// RepoBaselines 重放 projects 账本，给每个项目保留最近一条现状结论。
//
// 历史结论不删除：这里只回答「当下是哪一条」。晚到的坏数据（缺项目 id）跳过而不是猜项目。
func RepoBaselines(facts []Fact) (map[string]*RepoBaseline, error) {
	out := map[string]*RepoBaseline{}
	if err := applyRepoBaselines(out, facts); err != nil {
		return nil, err
	}
	return out, nil
}

func applyRepoBaselines(out map[string]*RepoBaseline, facts []Fact) error {
	for _, f := range facts {
		switch f.Type {
		case FactRepoBaseline:
			var b RepoBaseline
			if err := json.Unmarshal(f.Payload, &b); err != nil {
				return err
			}
			if b.Proj == "" {
				continue
			}
			b.Seq = f.Seq
			out[b.Proj] = &b
		case FactProjectDeleted:
			var p struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return err
			}
			if p.ID != "" {
				delete(out, p.ID)
			}
		}
	}
	return nil
}

// UnitRepoBaselines 只读单元账本，同一单元以后写入的基线为准。
func UnitRepoBaselines(facts []Fact) (map[string]*RepoBaseline, error) {
	out := map[string]*RepoBaseline{}
	for _, f := range facts {
		if f.Type != FactUnitRepoBaseline {
			continue
		}
		var b RepoBaseline
		if err := json.Unmarshal(f.Payload, &b); err != nil {
			return nil, err
		}
		if b.Unit != "" {
			b.Seq = f.Seq
			out[b.Unit] = &b
		}
	}
	return out, nil
}

// SourceRepo 是 BFF 与 Activity 共用的源码目标选择规则。装配仓不参与回落。
func (u Unit) SourceRepo(legacy *RepoBinding) *RepoBinding {
	b := u.Repo
	if b == nil || b.Repo == "" {
		return legacy
	}
	return &RepoBinding{Provider: b.Provider, Repo: b.Repo, Branch: b.Branch, Subdir: b.Subdir, AutoPR: b.AutoPR, CredentialID: b.CredentialID}
}
