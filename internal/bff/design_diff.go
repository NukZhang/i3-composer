package bff

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 设计差异预览（Gitee #IL48ZS T5）。
//
// 只读接口：给 P8 的修正预览和 P6 的版本比较用。判定全部在 domain（DiffADDesign
// 是纯函数），这里只负责「取哪两个快照」与「取不到时如实说哪一步取不到」：
//   - 阶段名不在 A–F：400，点名合法范围；
//   - 该阶段没有快照：404，点名是哪一阶段没有，不拿相邻阶段顶上；
//   - 点数对不上时：400，说清默认口径需要两个已完成阶段。
//
// 快照来自 stage.finished 事实（store.ADDesignStageSnapshots）。它刻意不进 runs
// 列表响应：一次运行最多六份全量 JSON，列表不该背着它们。

// designStageRef 是差异预览一端：阶段 + 快照落在账本的第几条。
type designStageRef struct {
	Stage string `json:"stage"`
	Seq   int    `json:"seq"`
	At    string `json:"at,omitempty"`
}

// designDiffView 是 GET /api/projects/{id}/design/runs/{runID}/diff 的响应。
type designDiffView struct {
	Proj    string              `json:"proj"`
	RunID   string              `json:"runId"`
	From    designStageRef      `json:"from"`
	To      designStageRef      `json:"to"`
	Diff    domain.ADDesignDiff `json:"diff"`
	Summary string              `json:"summary"`
}

// designRunDiff 读一次运行里两个阶段之间的差异。
func (s *Server) designRunDiff(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	proj, runID := r.PathValue("id"), r.PathValue("runID")
	if proj == "" || runID == "" {
		return fmt.Errorf("%w：缺少项目 ID 或运行 ID", errBadRequest)
	}
	// 与 runs 读取同一权限口径：签名会话可读。
	if err := c.requireSigned(); err != nil {
		return err
	}
	from := strings.TrimSpace(r.URL.Query().Get("from"))
	to := strings.TrimSpace(r.URL.Query().Get("to"))
	for _, stage := range []string{from, to} {
		if stage == "" {
			continue
		}
		if _, ok := domain.ADDesignStageSpecOf(stage); !ok {
			return fmt.Errorf("%w：阶段 %q 不在 A–F 之内（from / to 只认 A–F）", errBadRequest, stage)
		}
	}

	facts, err := s.sharedLog().Load(r.Context(), store.ADDesignLedger)
	if err != nil {
		return err
	}
	// 这次运行必须属于路径里的项目：与 runs 列表同一过滤口径（store 的 keep 按项目
	// 过滤）。不属于时回 404 而不是「读到了但与你无关」——别泄露「这个 runID 在别的
	// 项目里存在」。
	runs, err := store.ProjectADDesignRuns(facts, proj)
	if err != nil {
		return err
	}
	if runs.ADDesignRunOf(runID) == nil {
		return fmt.Errorf("%w：项目 %s 下没有设计运行 %s", errNotFound, proj, runID)
	}
	snaps, err := store.ADDesignStageSnapshots(facts, runID)
	if err != nil {
		return fmt.Errorf("%w：%v", errNotFound, err)
	}

	before, after, err := designDiffEndpoints(snaps, from, to)
	if err != nil {
		return err
	}
	// 阶段事实可能不带 design（外部写入方、或将来某个写入方漏写）：如实说判不了。
	// 不能拿空契约顶上——空契约 diff 出来是「全删」，比报错更误导。
	for _, s := range []store.ADDesignStageSnapshot{before, after} {
		if s.Design == nil {
			return fmt.Errorf("%w：阶段 %s 的快照没有设计体（stage.finished 事实缺 design 字段），差异判不了",
				errNotFound, s.Stage)
		}
	}
	diff := domain.DiffADDesign(*before.Design, *after.Design)
	writeJSON(w, http.StatusOK, designDiffView{
		Proj: proj, RunID: runID,
		From:    designStageRef{Stage: before.Stage, Seq: before.Seq, At: before.At},
		To:      designStageRef{Stage: after.Stage, Seq: after.Seq, At: after.At},
		Diff:    diff,
		Summary: diff.Summary(),
	})
	return nil
}

// designDiffEndpoints 决定比哪两个阶段。
//
// 默认「上一个完成阶段 → 最新完成阶段」：按 domain 的阶段顺序取（快照列表已按阶段
// 顺序给出），不按账本顺序——续跑会让账本顺序与阶段顺序不一致。
//
// 显式点名时一律按人说的取：点名的阶段没有快照就如实报哪一阶段没有，绝不拿相邻
// 阶段顶上——「A 到 C 的差异」被悄悄换成「B 到 C」会让修正预览对错对象。
func designDiffEndpoints(snaps *store.ADDesignSnapshotsView, from, to string) (store.ADDesignStageSnapshot, store.ADDesignStageSnapshot, error) {
	none := store.ADDesignStageSnapshot{}
	if from != "" && to != "" && from == to {
		return none, none, fmt.Errorf("%w：from 与 to 都是阶段 %s，没有可比较的差异", errBadRequest, from)
	}
	if from != "" && to != "" {
		if domain.ADDesignStageRank(from) > domain.ADDesignStageRank(to) {
			return none, none, fmt.Errorf("%w：from=%s 晚于 to=%s，差异只能从早阶段到后阶段", errBadRequest, from, to)
		}
	}
	before, err := designDiffStage(snaps, from)
	if err != nil {
		return none, none, err
	}
	after, err := designDiffStage(snaps, to)
	if err != nil {
		return none, none, err
	}
	if before.Stage == "" {
		if after.Stage == "" {
			// 两端都没点名：上一个 → 最新。
			if len(snaps.Stages) < 2 {
				return none, none, fmt.Errorf(
					"%w：这次运行只完成了 %d 个阶段，默认口径需要至少两个；请用 from / to 指定阶段",
					errBadRequest, len(snaps.Stages))
			}
			return snaps.Stages[len(snaps.Stages)-2], snaps.Stages[len(snaps.Stages)-1], nil
		}
		// 只点了 to：起点取它前面那个已完成阶段；前面没有就如实报错。
		idx := designStageIndex(snaps, after.Stage)
		if idx <= 0 {
			return none, none, fmt.Errorf("%w：阶段 %s 之前没有已完成的阶段可作为起点", errBadRequest, after.Stage)
		}
		return snaps.Stages[idx-1], after, nil
	}
	if after.Stage == "" {
		// 只点了 from：终点取最新完成阶段；from 就是最新时没有可比的后者。
		latest := snaps.Stages[len(snaps.Stages)-1]
		if latest.Stage == before.Stage {
			return none, none, fmt.Errorf("%w：阶段 %s 已是最新完成的阶段，之后没有可比较的快照", errBadRequest, before.Stage)
		}
		return before, latest, nil
	}
	return before, after, nil
}

// designDiffStage 取一个显式点名的阶段快照；空名返回零值（表示「没有点名」）。
//
// 点名但没快照时回 404 并点名阶段：这是「你要的那一份不存在」，不是「参数写错了」。
func designDiffStage(snaps *store.ADDesignSnapshotsView, stage string) (store.ADDesignStageSnapshot, error) {
	if stage == "" {
		return store.ADDesignStageSnapshot{}, nil
	}
	s, ok := snaps.StageSnapshot(stage)
	if !ok {
		return store.ADDesignStageSnapshot{}, fmt.Errorf(
			"%w：阶段 %s 没有完成快照（这次运行已完成的阶段：%s）", errNotFound, stage, designDoneStages(snaps))
	}
	if s.Design == nil {
		return store.ADDesignStageSnapshot{}, fmt.Errorf(
			"%w：阶段 %s 的完成事实里没有设计快照，差异判不了", errNotFound, stage)
	}
	return s, nil
}

// designStageIndex 取某阶段在已完成阶段序列里的下标；没有返回 -1。
func designStageIndex(snaps *store.ADDesignSnapshotsView, stage string) int {
	for i, s := range snaps.Stages {
		if s.Stage == stage {
			return i
		}
	}
	return -1
}

// designDoneStages 把已完成的阶段拼成一行，用于 404 说明。
func designDoneStages(snaps *store.ADDesignSnapshotsView) string {
	if len(snaps.Stages) == 0 {
		return "（无）"
	}
	out := make([]string, 0, len(snaps.Stages))
	for _, s := range snaps.Stages {
		out = append(out, s.Stage)
	}
	return strings.Join(out, "、")
}
