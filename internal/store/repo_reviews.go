package store

import "encoding/json"

// 交付评审的投影（005）：把 project.review.opened → failed → read 叠加成当前结论。
//
// 为什么单独一个文件、单独一次提交：评审与现状（repo_flow.go）回答的是两个问题，
// 共用同一个事实名而不是同一段重放逻辑，分成两处改动便于单独回滚。
//
// 仍然遵守同一组规则：纯函数、只读账本、时间取事实自己的 At。

// ReviewRef 是单元账本里一次交付评审的当前结论。
type ReviewRef struct {
	Unit     string `json:"unit"`
	Tag      string `json:"tag,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Provider string `json:"provider,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Number   string `json:"number,omitempty"`
	URL      string `json:"url,omitempty"`
	Head     string `json:"head,omitempty"`
	Base     string `json:"base,omitempty"`
	// State 的取值：open | merged | closed。没读过时是 opened 时的 open；
	// 读了之后按平台给的结论覆盖。closed 且未合并不得改判为已交付（FR-014）。
	State    string `json:"state,omitempty"`
	Merged   bool   `json:"merged"`
	ReadAt   string `json:"readAt,omitempty"`
	OpenedAt string `json:"openedAt,omitempty"`
	// Failed 是最近一次「想开但没开成」的原因（带平台原文）。
	// 与 State 分开：开都没开成时没法谈 open/closed。
	Failed   string `json:"failed,omitempty"`
	FailedAt string `json:"failedAt,omitempty"`
}

// ReviewsView 是单元账本上的评审结论集。
type ReviewsView struct {
	Seq  int         `json:"seq"`
	Refs []ReviewRef `json:"refs"`
}

// ProjectReviews 重放单元账本，把 opened → failed → read 叠加成当前结论。
//
// 叠加按账本顺序：后到的 read 覆盖 state，后到的 opened 覆盖编号与链接。
// failed 不清除已有 opened——「上次开成了、这次想重开失败」和「从来没开成」是两件事。
func ProjectReviews(unit string, facts []Fact) (*ReviewsView, error) {
	v := &ReviewsView{Seq: len(facts)}
	byNumber := map[string]*ReviewRef{}
	order := make([]string, 0, 1)
	get := func(number string) *ReviewRef {
		if r, ok := byNumber[number]; ok {
			return r
		}
		r := &ReviewRef{Unit: unit, Number: number}
		byNumber[number] = r
		order = append(order, number)
		return r
	}
	for _, f := range facts {
		switch f.Type {
		case FactReviewOpened:
			var p struct {
				Unit     string `json:"unit"`
				Tag      string `json:"tag"`
				Commit   string `json:"commit"`
				Provider string `json:"provider"`
				Repo     string `json:"repo"`
				Number   string `json:"number"`
				URL      string `json:"url"`
				Head     string `json:"head"`
				Base     string `json:"base"`
				At       string `json:"at"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, err
			}
			if p.Number == "" {
				continue
			}
			r := get(p.Number)
			r.Tag, r.Commit, r.Provider, r.Repo = p.Tag, p.Commit, p.Provider, p.Repo
			r.URL, r.Head, r.Base, r.OpenedAt = p.URL, p.Head, p.Base, p.At
			if r.State == "" {
				r.State = "open"
			}
			r.Failed, r.FailedAt = "", ""
		case FactReviewFailed:
			var p struct {
				Unit   string `json:"unit"`
				Tag    string `json:"tag"`
				Commit string `json:"commit"`
				Error  string `json:"error"`
				At     string `json:"at"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, err
			}
			r := get("")
			// 没有编号的失败按「单元级结论」记：它属于还没开成的那次尝试。
			if r.Tag == "" {
				r.Tag, r.Commit = p.Tag, p.Commit
			}
			r.Failed, r.FailedAt = p.Error, p.At
		case FactReviewRead:
			var p struct {
				Unit   string `json:"unit"`
				Number string `json:"number"`
				State  string `json:"state"`
				Merged bool   `json:"merged"`
				At     string `json:"at"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return nil, err
			}
			if p.Number == "" {
				continue
			}
			r := get(p.Number)
			r.State, r.Merged, r.ReadAt = p.State, p.Merged, p.At
			r.Failed, r.FailedAt = "", ""
		}
	}
	for _, n := range order {
		v.Refs = append(v.Refs, *byNumber[n])
	}
	return v, nil
}

// CurrentReview 返回最该被页面展示的那条评审结论。
//
// 有编号且没失败的 opened 优先于只有失败的尝试：页面要回答「这次交付的评审在哪」，
// 而不是「上次想开没开成」。但如果已有编号、而之后又重开失败，
// 失败原因一并带出——只看编号会让人以为重开成功，只看失败又丢了已有链接。
func (v *ReviewsView) CurrentReview() *ReviewRef {
	var opened, failed *ReviewRef
	for i := range v.Refs {
		r := &v.Refs[i]
		if r.Number != "" && r.Failed == "" {
			opened = r
		} else if r.Number == "" && r.Failed != "" {
			failed = r
		}
	}
	if opened == nil {
		return failed
	}
	out := *opened
	if failed != nil && failed.FailedAt >= out.OpenedAt {
		out.Failed, out.FailedAt = failed.Failed, failed.FailedAt
	}
	return &out
}
