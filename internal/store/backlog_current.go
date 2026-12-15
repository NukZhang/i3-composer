package store

import (
	"encoding/json"
	"errors"
)

// 「当前版本」是显式的交付口径（Gitee #IL2RJ9）。
//
// 在此之前「哪一版是当前」只存在于代码里的隐含规则（最新一次生成记录），
// 页面上的版本下拉又把「最新」当「当前」写死。多版本场景下这两种说法都不够：
// 人需要能指着某一版说「交付按这一版」，而且要留下是谁、在什么时候切的。
//
// 所以它是一条独立事实，而不是改写已有事实：账本只追加，
// 切换前后的版本线一条不动，重放时按事实顺序取最后一条选中记录。
const FactBacklogCurrentSelected = "backlog.current.selected"

// 切换指向的生成记录不合法时，用这两个错误分开说原因：
// 前者是请求写错了（id 不存在），后者是时机不对（还没生成出草稿）。
var (
	ErrBacklogGenerationNotFound = errors.New("store: 没有该 Backlog 生成任务")
	ErrBacklogGenerationNoDraft  = errors.New("store: 该生成记录还没有草稿")
)

// BacklogCurrentSelection 是一次「设为当前版本」的落账内容。
//
// Edition 是那一版在生成记录里的序号（从最早一版算起，1 起编），
// 与工作项状态里的「Backlog 第 N 版」同一口径；只记生成记录 ID 也能判，
// 记下序号是为了让人在账本里直接读出「这是第几版」。
// Previous 记切换前那一版：它不参与判定，只用于回答「从哪一版切过来」。
type BacklogCurrentSelection struct {
	GenerationID string `json:"generationId"`
	Edition      int    `json:"edition,omitempty"`
	Previous     string `json:"previous,omitempty"`
	By           string `json:"by,omitempty"`
	At           string `json:"at,omitempty"`
	// Seq 是这条事实在账本上的序号，由重放补上（payload 里没有）。
	Seq int `json:"-"`
}

// ProjectBacklogCurrent 从单元事实里取出最后一次「设为当前版本」。
//
// 它刻意不判「这个 ID 现在还存不存在」：存在性要拿生成记录投影一起看，
// 那是 CurrentBacklogGeneration 的事。这里只回答「账本上最后一次说的是哪一版」，
// 避免两处各写一套存在性口径。
func ProjectBacklogCurrent(facts []Fact) *BacklogCurrentSelection {
	var out *BacklogCurrentSelection
	for _, f := range facts {
		if f.Type != FactBacklogCurrentSelected {
			continue
		}
		var sel BacklogCurrentSelection
		if err := json.Unmarshal(f.Payload, &sel); err != nil || sel.GenerationID == "" {
			// 坏事实不参与判定：它既不能证明选了哪一版，也不能把当前版本清空。
			continue
		}
		if sel.By == "" {
			sel.By = f.Actor
		}
		if sel.At == "" {
			sel.At = f.At
		}
		sel.Seq = f.Seq
		out = &sel
	}
	return out
}

// CurrentBacklogGeneration 给出「当前口径」在 jobs 里的下标。
//
// jobs 必须是最新在前（ProjectBacklogGenerations 的输出）。
// 判据只有这一处，页面、执行拦截与工作项状态都从这里取：
//   - 账本里明确选过某一版，且它还有草稿 → 就是它（explicit=true）；
//   - 没选过、或选中的那一版在账本里已经没有草稿 → 退到「最新一版有草稿的记录」，
//     explicit=false。这就是切换能力引入之前的隐含口径，保留它，
//     旧账本重放结果才不变；
//   - 一版草稿都没有 → -1（不存在当前版本，不是「判不了」）。
//
// 为什么退回的是「最新一版有草稿」而不是「最新一版」：新一轮生成刚预约、
// 还没跑出草稿时，账本上并没有新口径可用；把当前版本指过去，
// 等于让所有执行突然失去依据（#161 已确认过的那一版仍应可执行）。
func CurrentBacklogGeneration(jobs []BacklogGeneration, sel *BacklogCurrentSelection) (index int, explicit bool) {
	if sel != nil {
		for i := range jobs {
			if jobs[i].ID == sel.GenerationID && jobs[i].Draft != nil {
				return i, true
			}
		}
	}
	for i := range jobs {
		if jobs[i].Draft != nil {
			return i, false
		}
	}
	return -1, false
}

// EditionOf 把下标换成「第几版」（最新在前 → 最早一版是 1）。
func EditionOf(jobs []BacklogGeneration, index int) int {
	if index < 0 || index >= len(jobs) {
		return 0
	}
	return len(jobs) - index
}

// BacklogCurrentView 是「当前版本」在页面上的样子：既说选了哪一版，
// 也说这个结论是显式选出来的还是按旧口径推出来的。
type BacklogCurrentView struct {
	GenerationID string `json:"generationId"`
	Edition      int    `json:"edition,omitempty"`
	Explicit     bool   `json:"explicit"`
	By           string `json:"by,omitempty"`
	At           string `json:"at,omitempty"`
}

// BacklogCurrentViewOf 组装页面用的当前版本结论；没有可用草稿时返回 nil。
func BacklogCurrentViewOf(jobs []BacklogGeneration, sel *BacklogCurrentSelection) *BacklogCurrentView {
	index, explicit := CurrentBacklogGeneration(jobs, sel)
	if index < 0 {
		return nil
	}
	view := &BacklogCurrentView{GenerationID: jobs[index].ID, Edition: EditionOf(jobs, index), Explicit: explicit}
	if explicit && sel != nil {
		view.By, view.At = sel.By, sel.At
	}
	return view
}

// ValidateBacklogCurrent 校验一次切换指向的生成记录可以成为当前版本。
//
// 只认「已经生成出草稿」的记录：还没跑完的那一版没有可执行口径，
// 指过去等于把执行拦在「这一版没有草稿」上，人却以为已经切好了。
func ValidateBacklogCurrent(jobs []BacklogGeneration, id string) (index int, err error) {
	for i := range jobs {
		if jobs[i].ID != id {
			continue
		}
		if jobs[i].Draft == nil {
			return -1, ErrBacklogGenerationNoDraft
		}
		return i, nil
	}
	return -1, ErrBacklogGenerationNotFound
}
