package bff

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
)

// 分批放量（Gitee #IL2RJ2）。
//
// 以前 mode=gray 只是存进批次、行为与全量一模一样：选了灰度的人以为自己在控制风险，
// 结果什么都没变（#23）。所以那道门以前是「直接拒绝」。现在真的分批了，才把入口放开：
//   - 每一批独立起进程、各自过 /healthz 健康门禁，过了才追加进度事实、才进入下一批；
//   - 失败策略 stop 停在已放量比例（已放出去的整批仍可回滚），continue 继续后批但整批最终 failed；
//   - 只有本机进程部署能分批。远端目标（GitLab SIT / SSH）每批只支持一个可执行 PBC，
//     没有按比例切流量的能力，mode=gray 明确拒绝并说明原因——不允许静默降级成全量。
//
// 分批参数与批次落在同一条事实里（store.CanaryPlan），回放按它把单元归到第几批：
// 不读今天的配置、不读时钟，老账本重放结果不变。

// canaryBatchInput 是请求体里的一批。units 与 percent 二选一：
//   - units：直接点名这一批放哪些单元；
//   - percent：累计占比（这一批要把已放量比例推到百分之多少），按勾选顺序切片。
//
// 两种写法最终都落成明确的单元集合：账本里记的是「放了哪些」，不是「打算放百分之几」，
// 重放时才不会因为后来改了参数或换了单元而算出另一个故事。
type canaryBatchInput struct {
	Units   []string `json:"units"`
	Percent int      `json:"percent"`
}

type canaryInput struct {
	Batches         []canaryBatchInput `json:"batches"`
	IntervalSeconds int                `json:"intervalSeconds"`
	OnFailure       string             `json:"onFailure"`
}

// canaryMaxInterval 是批间间隔的上限。它是一条同步 HTTP 请求里的等待：
// 让人填 3600 秒，等于让对方浏览器挂一个小时还没响应，页面只会显示「请求超时」，
// 比拒绝这条参数更糟。真要长间隔，应该做成后台批次，不在这一单里装。
const canaryMaxInterval = 300

// parseCanary 把请求体里的分批参数解析成可落账的计划，并返回重排后的单元顺序。
//
// units 是勾选的单元（已按蓝图顺序排过），返回的 order 是按批次展开后的顺序：
// 批次事实里的 Units 就按它排，编排页与回放读起来才和实际放量顺序一致。
func parseCanary(in canaryInput, units []string) (*store.CanaryPlan, []string, error) {
	if len(in.Batches) < 2 {
		return nil, nil, fmt.Errorf("%w：灰度分批至少要两批——只有一批的灰度与全量没有区别", errBadRequest)
	}
	interval := in.IntervalSeconds
	if interval < 0 || interval > canaryMaxInterval {
		return nil, nil, fmt.Errorf("%w：批间间隔只能在 0–%d 秒之间（收到 %d）", errBadRequest, canaryMaxInterval, interval)
	}
	switch in.OnFailure {
	case "":
		in.OnFailure = store.CanaryStop
	case store.CanaryStop, store.CanaryContinue:
	default:
		return nil, nil, fmt.Errorf("%w：失败策略只能是 stop（停在已放量比例）或 continue（继续后批）", errBadRequest)
	}

	remaining := append([]string{}, units...)
	placed := map[string]bool{}
	plan := &store.CanaryPlan{IntervalSeconds: interval, OnFailure: in.OnFailure}
	var order []string
	for i, raw := range in.Batches {
		group := store.CanaryBatch{}
		switch {
		case len(raw.Units) > 0 && raw.Percent > 0:
			return nil, nil, fmt.Errorf("%w：第 %d 批不能同时给单元集合和占比，二选一", errBadRequest, i+1)
		case len(raw.Units) > 0:
			for _, id := range raw.Units {
				if placed[id] {
					return nil, nil, fmt.Errorf("%w：单元 %s 在第 %d 批里出现了两次", errBadRequest, id, i+1)
				}
				if !canaryContains(units, id) {
					return nil, nil, fmt.Errorf("%w：单元 %s 不在这一批勾选里", errBadRequest, id)
				}
				placed[id] = true
				group.Units = append(group.Units, id)
			}
		case raw.Percent > 0:
			if raw.Percent > 100 {
				return nil, nil, fmt.Errorf("%w：第 %d 批的占比不能超过 100%%（收到 %d）", errBadRequest, i+1, raw.Percent)
			}
			// 累计占比换成「到这一批为止总共要放多少个」：向上取整，保证前几批至少有一个单元，
			// 否则小项目勾 2 个单元、配 10% 会切出一个空批——空批不是放量，是账本里的一行废话。
			want := (raw.Percent*len(units) + 99) / 100
			if want <= len(order) {
				return nil, nil, fmt.Errorf("%w：第 %d 批的占比 %d%% 没有比上一批多放出单元（累计占比必须递增）", errBadRequest, i+1, raw.Percent)
			}
			if want > len(units) {
				want = len(units)
			}
			for _, id := range remaining {
				if len(order) >= want {
					break
				}
				if placed[id] {
					continue
				}
				placed[id] = true
				group.Units = append(group.Units, id)
				order = append(order, id)
			}
		default:
			return nil, nil, fmt.Errorf("%w：第 %d 批既没给单元集合也没给占比", errBadRequest, i+1)
		}
		if len(raw.Units) > 0 {
			order = append(order, group.Units...)
		}
		if len(group.Units) == 0 {
			return nil, nil, fmt.Errorf("%w：第 %d 批是空的", errBadRequest, i+1)
		}
		plan.Batches = append(plan.Batches, group)
	}
	// 没放完的单元不能悄悄并进最后一批：那等于替人多放了一批，账本上的批次划分就成了假话。
	var missing []string
	for _, id := range units {
		if !placed[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("%w：分批没有覆盖全部单元，还差 %s", errBadRequest, strings.Join(missing, "、"))
	}
	return plan, order, nil
}

// canaryOrderLocked 按分批顺序重排锁定清单：批次事实里的 Units 与 plan.Batches 顺序一致，
// 回放和编排页读到的「第几批放了谁」就是执行时的顺序。
func canaryOrderLocked(locked []store.ReleaseUnit, order []string) []store.ReleaseUnit {
	byID := make(map[string]store.ReleaseUnit, len(locked))
	for _, u := range locked {
		byID[u.ID] = u
	}
	out := make([]store.ReleaseUnit, 0, len(locked))
	for _, id := range order {
		if u, ok := byID[id]; ok {
			out = append(out, u)
		}
	}
	return out
}

// canaryRejectReason 说明「这个目标为什么不能分批」。
//
// 远端链路的约束是真的：GitLab SIT 一条流水线、SSH 接收器一个容器，都是「一次换整份」，
// 没有按比例切流量的能力。这里不能装作能分批——那正是 #23 的老毛病。
func canaryRejectReason(env, target string) error {
	return fmt.Errorf("%w：%s 走的是%s目标，每批只支持一个可执行 PBC，没有按比例切流量的能力，灰度分批在它上面还不支持；请改用全量（mode=full）",
		errBadRequest, env, target)
}

// canaryWait 是批间等待。生产用真实等待，单测注入 canarySleep 观测「上一批过完门禁才等」。
func (s *Server) canaryWait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if s.canarySleep != nil {
		return s.canarySleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// canaryGroups 把锁定清单按分批计划切成若干组（下标指向 locked），第一个是第 0 批。
//
// 全量（canary == nil）只有一组，包含全部单元——与以前逐字节一致。
func canaryGroups(locked []store.ReleaseUnit, canary *store.CanaryPlan) [][]int {
	if canary == nil || len(canary.Batches) == 0 {
		all := make([]int, len(locked))
		for i := range locked {
			all[i] = i
		}
		return [][]int{all}
	}
	index := make(map[string]int, len(locked))
	for i, u := range locked {
		index[u.ID] = i
	}
	out := make([][]int, 0, len(canary.Batches))
	for _, g := range canary.Batches {
		row := make([]int, 0, len(g.Units))
		for _, id := range g.Units {
			if i, ok := index[id]; ok {
				row = append(row, i)
			}
		}
		out = append(out, row)
	}
	return out
}

// canaryBatchNames 取一组的单元名，用于失败原因里点名「哪一批」。
func canaryBatchNames(locked []store.ReleaseUnit, group []int) string {
	names := make([]string, 0, len(group))
	for _, i := range group {
		names = append(names, locked[i].Name)
	}
	return strings.Join(names, "、")
}

// canaryContains 是分批参数校验用的成员判断。不复用测试里的 containsString：
// 生产代码不能依赖 _test.go 里的函数。
func canaryContains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
