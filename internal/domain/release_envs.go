package domain

import "sort"

// 跨环境发布汇总与差异（Gitee #IL2RJ0）。
//
// 本文件只做判断，不读账本、不读时钟、不访问网络：给同一组「每个环境在跑什么」
// 与同一份 tag 先后顺序，必然得到同一份差异清单（宪法 II：投影必须确定性）。
//
// 口径：
//   - 只比「同一个单元在不同环境里 tag 或 digest 不一致」的情况；两边完全一致的不进差异清单。
//   - 「落后几个 tag」按 tag 在单元提交历史里的先后算：history 必须是新的在前
//     （domain.Commit 的列表顺序就是新的在前）。落后量 = 本环境 tag 的位次 - 参与对比的
//     环境里最新 tag 的位次；同 tag 并列就是 0。
//   - 位次算不出来（tag 不在历史里、历史为空）时落后量写 nil 并给出原因——不编一个数字。

// ReleaseEnvTag 是「某个环境里某个单元正在跑的版本」。
type ReleaseEnvTag struct {
	Env    string `json:"env"`
	Unit   string `json:"unit"`
	Tag    string `json:"tag"`
	Digest string `json:"digest,omitempty"`
}

// ReleaseEnvDiffSide 是差异里的一边：某个环境在跑这个单元的哪个 tag。
type ReleaseEnvDiffSide struct {
	Env    string `json:"env"`
	Tag    string `json:"tag"`
	Digest string `json:"digest,omitempty"`
	// Behind 是这一边落后本次对比里最新 tag 几个 tag；nil = 算不出来（看 Reason）。
	Behind *int `json:"behind"`
	// Reason 说明这一格的 Behind 为什么算不出来；算得出来时为空。
	Reason string `json:"reason,omitempty"`
}

// ReleaseEnvDiff 是一个单元的环境差异。
type ReleaseEnvDiff struct {
	Unit  string               `json:"unit"`
	Sides []ReleaseEnvDiffSide `json:"sides"`
	// DigestDiffers 是「tag 一样但 digest 不一样」：同样的 tag 名义上是同一版，
	// 字节不同就必须显式说出来，不能因为 tag 相等就当成一致。
	DigestDiffers bool `json:"digestDiffers,omitempty"`
	// CatchUp 是「先去哪个环境补齐」：按 envOrder 的顺序，第一个明确落后的环境。
	// 一致或都算不出来时为空——不指一条没有依据的路。
	CatchUp string `json:"catchUp,omitempty"`
}

// DiffReleaseEnvs 比较各环境正在跑的版本，列出不一致的单元。
//
// 输出是确定的：环境按 envOrder 排序（不在其中的环境按名字排在后面），单元按 ID 排序。
// history 是「单元 ID → tag 列表（新的在前）」，由调用方从账本投影里取，本函数不碰账本。
func DiffReleaseEnvs(envs []ReleaseEnvTag, history map[string][]string, envOrder []string) []ReleaseEnvDiff {
	rank := make(map[string]int, len(envOrder))
	for i, e := range envOrder {
		rank[e] = i
	}
	byUnit := map[string][]ReleaseEnvTag{}
	for _, e := range envs {
		if e.Unit == "" || e.Tag == "" {
			// 没有 tag 的记录（例如只有定义制品、或账本没记版本）不参与比较：
			// 拿空值去比会把「没证据」说成「落后」。
			continue
		}
		byUnit[e.Unit] = append(byUnit[e.Unit], e)
	}
	ids := make([]string, 0, len(byUnit))
	for id := range byUnit {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]ReleaseEnvDiff, 0, len(ids))
	for _, id := range ids {
		sides := byUnit[id]
		if len(sides) < 2 || !releaseEnvSidesDiffer(sides) {
			continue
		}
		sort.SliceStable(sides, func(i, j int) bool {
			return releaseEnvLess(sides[i].Env, sides[j].Env, rank)
		})

		pos := make(map[string]int, len(history[id]))
		for i, t := range history[id] {
			if _, seen := pos[t]; !seen {
				pos[t] = i
			}
		}
		newest := -1
		for _, s := range sides {
			if p, ok := pos[s.Tag]; ok && (newest < 0 || p < newest) {
				newest = p
			}
		}

		diff := ReleaseEnvDiff{Unit: id, Sides: make([]ReleaseEnvDiffSide, 0, len(sides))}
		for _, s := range sides {
			side := ReleaseEnvDiffSide{Env: s.Env, Tag: s.Tag, Digest: s.Digest}
			switch p, ok := pos[s.Tag]; {
			case len(history[id]) == 0:
				side.Reason = "账本里没有这个单元的 tag 先后（没有提交记录），算不出落后几个"
			case !ok:
				side.Reason = "tag " + s.Tag + " 不在账本记录的 tag 先后里，算不出落后几个"
			default:
				behind := p - newest
				side.Behind = &behind
			}
			diff.Sides = append(diff.Sides, side)
		}
		// DigestDiffers 只在「tag 全都一样」时才置位：tag 不同时字节不同是应该的，
		// 再标一句「字节也不一样」只是噪音，反而盖住真正的「同名不同物」。
		diff.DigestDiffers = releaseEnvTagsEqual(sides) && releaseEnvDigestsDiffer(sides)
		for _, side := range diff.Sides {
			if side.Behind != nil && *side.Behind > 0 {
				diff.CatchUp = side.Env
				break
			}
		}
		out = append(out, diff)
	}
	return out
}

// releaseEnvLess 按 envOrder 的位次排序；不在 envOrder 里的环境按名字排在后面。
func releaseEnvLess(a, b string, rank map[string]int) bool {
	ra, aok := rank[a]
	rb, bok := rank[b]
	switch {
	case aok && bok:
		return ra < rb
	case aok != bok:
		return aok
	default:
		return a < b
	}
}

func releaseEnvSidesDiffer(sides []ReleaseEnvTag) bool {
	return !releaseEnvTagsEqual(sides) || releaseEnvDigestsDiffer(sides)
}

func releaseEnvTagsEqual(sides []ReleaseEnvTag) bool {
	for i := 1; i < len(sides); i++ {
		if sides[i].Tag != sides[0].Tag {
			return false
		}
	}
	return true
}

func releaseEnvDigestsDiffer(sides []ReleaseEnvTag) bool {
	for i := 1; i < len(sides); i++ {
		if sides[i].Digest != sides[0].Digest {
			return true
		}
	}
	return false
}
