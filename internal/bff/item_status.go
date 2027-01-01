package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 工作项执行状态（US-019，issue #161）。
//
// 需求池的每一行与详情页的头一条都用这里判出来的同一份结论：
// 阶段、当前执行节点、负责方、最近更新时间、可执行的处理动作。
// 判据本身在 domain.ItemStatusOf，这里只负责从账本投影里把输入凑齐——
// 尤其是「最近更新时间」，必须从事实流里取，不能用进程里的时钟代替。

// itemStatusLedger 是一次读出来的单元投影与事实流，供一批工作项共用。
type itemStatusLedger struct {
	noGenerationProof bool
	view              *store.View
	facts             []store.Fact
	registry          []store.Fact     // 单元登记账本：Backlog 生成的跨账本写入凭据要拿它重算
	ledger            string           // 登记实际读到的那本账名：凭据与它逐字比对，名字不一致就查不到生成记录
	units             *store.UnitsView // 登记投影：从单元 id 反查项目
	// registrySeq 是「哪个项目下哪一版登记」，取自同一本登记账本：单元 id 在根账本上
	// 可以重名（每轮验收都叫 status-<tag>），只按 id 认项目会把这一项挂到别的项目的
	// 生成记录上，乃至把别人的预约当成自己的（#161 验收）。
	registrySeq map[string]int
	updated     map[string]string
	// 生成记录按「项目 + 单元」缓存，同一页里的每一项共用一份。
	generations map[string][]store.BacklogGeneration
}

// jobs 取这个单元的生成记录。读一次账、判一次凭据就够：一页需求池里同一单元的
// 每一项都要这份结论，逐项重投影会把整本登记账重放几十遍。
//
// 判不出来时给空表，等于「这一项不挂在生成记录上」——不确定就说不确定，
// 不冒充「未确认」。
func (ledger *itemStatusLedger) jobs(project, unit string) []store.BacklogGeneration {
	key := project + "\x00" + unit
	if cached, ok := ledger.generations[key]; ok {
		return cached
	}
	// 凭据名取登记账本的固定名字（与生成、修订、确认三处一致）：RegistryFacts 返回的名字
	// 按「登记读到的那本账」带不带前缀而变，凭据写下的却始终是 unitsLog，
	// 拿返回值去比在服务主账本上会把全部生成记录筛掉（#161 验收）。
	jobs, err := store.ProjectBacklogGenerations(project, unit, unitsLog, ledger.registry, ledger.facts)
	if err != nil {
		jobs = nil
	}
	ledger.generations[key] = jobs
	return jobs
}

// 单元登记落在服务主账本上（s.sharedLog()，隔离实例里也不带前缀）：
// seed、项目、单元都是经它写进 units 的，backlog 预约、锁定、完成的跨账本凭据也按它的名字落。
// 读登记因此一律走 registryFacts，读到的账与凭据名同出 store.RegistryFacts 一处；
// 拿隔离账本的 s.Log 去读只能读到本账里的种子与 BRD，本实例刚登记的单元一律查不到。

// registryFacts 读单元登记那本账，返回值与凭据上的账本名同出 store.RegistryFacts 一处。
func (s *Server) registryFacts(ctx context.Context, registryLog string) ([]store.Fact, string, error) {
	return s.sharedLog().RegistryFacts(ctx, registryLog)
}

// loadItemStatusLedger 读一次单元账本，并算出每个工作项的最近状态更新时间。
func (s *Server) loadItemStatusLedger(r *http.Request, pbc string) (*itemStatusLedger, error) {
	ctx := r.Context()
	view, err := s.load(r, pbc)
	if err != nil {
		return nil, err
	}
	facts, err := s.Log.Load(ctx, pbc)
	if err != nil {
		return nil, err
	}
	return s.itemStatusFromFacts(ctx, view, facts)
}

func (s *Server) itemStatusFromFacts(ctx context.Context, view *store.View, facts []store.Fact) (*itemStatusLedger, error) {
	registry, ledger, err := s.registryFacts(ctx, unitsLog)
	if err != nil {
		return nil, err
	}
	units, err := store.ProjectUnits(registry)
	if err != nil {
		return nil, err
	}
	seqs := map[string]int{}
	for _, u := range units.Units {
		if u.ID != "" {
			seqs[u.ID+"\x00"+u.Proj] = u.RegistrySeq
		}
	}
	return &itemStatusLedger{
		view: view, facts: facts, registry: registry, ledger: ledger, units: units,
		registrySeq: seqs, updated: itemUpdatedAt(facts), generations: map[string][]store.BacklogGeneration{},
	}, nil
}

// itemUpdatedAt 把事实流折成「每个工作项最近一次状态变化的时间」。
func itemUpdatedAt(facts []store.Fact) map[string]string {
	updated := map[string]string{}
	for _, f := range facts {
		if !itemStateFact(f.Type) {
			continue
		}
		if id := factItemID(f.Payload); id != "" {
			updated[id] = f.At
		}
	}
	return updated
}

// itemStateFact 只认改执行状态的那些事实；备注、输入补充之类不算「最近更新」。
//
// item.verified 不在里面：只有脚手架检查时，投影按 #161 的约定不把它当交付证据，
// 这一项仍是「执行中」（见 store 的 FactItemVerified 分支）。跟着它推高「最近更新」，
// 需求池上就会显示一个比实际节点更晚的时间，读的人以为又动过。
func itemStateFact(typ string) bool {
	switch typ {
	case store.FactItemCreated, store.FactItemRunStarted, store.FactItemStepDone,
		store.FactItemWaiting, store.FactItemRunFailed,
		store.FactItemBlocked, store.FactItemPublished, store.FactItemAdmitted,
		store.FactItemAdmitRejected:
		return true
	}
	return false
}

// factItemID 从事实 payload 里取工作项编号，取不到返回空串。
func factItemID(payload []byte) string {
	var p struct {
		ID     string `json:"id"`
		ItemID string `json:"itemId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return ""
	}
	if p.ID != "" {
		return p.ID
	}
	return p.ItemID
}

// backlogStatusFor 给出这一项依据的 Backlog 版本。
//
// 口径与 #160 一致：当前版本是这一项的执行依据，更早的记录只读。
// 「当前版本」的判定只有一处来源（store.CurrentBacklogGeneration，Gitee #IL2RJ9）：
// 账本上显式选过就用选中的那一版；没选过就退回旧口径「最新一版有草稿的记录」。
// 这里不再自己判「最新就是当前」——那正是多版本场景下对不上号的地方。
//
// 这一项不在任何生成记录的草稿里（历史账本、非 Story 项）时返回零值，
// 由 domain 那边说出来「不挂在 Backlog 生成记录上」，不冒充「未确认」。
//
// 生成记录按「项目 + 单元」认，项目取单元登记上的项目：单元 id 在各项目里唯一，
// 登记里查不到项目就当空项目重投影一次——与生成、修订、确认三处的读取口径一致。
func backlogStatusFor(ledger *itemStatusLedger, unit, itemID string, registryFacts []store.Fact) (revision int, confirmed bool, historical bool) {
	var poolIDs []string
	if view := ledger.view; view != nil {
		// view 就是这一项所在单元的投影：Items 是 map，排一下序好让偏移计算稳定。
		for _, id := range slices.Sorted(maps.Keys(view.Items)) {
			poolIDs = append(poolIDs, id)
		}
	}
	project := unit
	if found := slices.IndexFunc(ledger.units.Units, func(u store.Unit) bool { return u.ID == unit }); found >= 0 && ledger.units.Units[found].Proj != "" {
		project = ledger.units.Units[found].Proj
	}
	jobs := ledger.jobs(project, unit)

	// 认「当前版本」，不是认「最新一版」（Gitee #IL2RJ9）。
	//
	// 不能按「从新往旧找第一个派生出这一项的版本」认：同一单元改完 PRD 再生成时，
	// 新旧两版草稿的 Story 编号与内容可以一模一样（都是 US-001、US-002），
	// 按序位的派生判据对两版都成立。旧版本先命中的话，这一项会被判成
	// 「历史 Backlog 第 1 版 · 只读、未确认」，而它实际挂的是已确认的新版本（#161 验收）。
	var candidates []store.BacklogGeneration
	for _, job := range jobs {
		if job.Draft == nil {
			continue
		}
		if seq, ok := ledger.registrySeq[unit+"\x00"+project]; ok && job.RegistrySeq != seq {
			continue
		}
		candidates = append(candidates, job)
	}
	if len(candidates) == 0 {
		return 0, false, false
	}
	// 当前版本取投影结论；选中的那一版被重新登记筛掉时退回旧口径（最新一版有草稿）。
	adopted := candidates[0]
	explicit := false
	if index, isExplicit := store.CurrentBacklogGeneration(jobs, store.ProjectBacklogCurrent(ledger.facts)); index >= 0 && isExplicit {
		for _, job := range candidates {
			if job.ID == jobs[index].ID {
				adopted, explicit = job, true
				break
			}
		}
	}
	if draftHasItem(adopted.Current, itemID, poolIDs) {
		// 显式选定的当前版本就是执行依据：它没确认就是「未确认」，
		// 不拿另一版已确认的旧版本来替它放行——人已经指定了按哪一版走。
		if explicit || domain.ConfirmedEdition(adopted.Revision, adopted.Confirmed) {
			return adopted.Revision + 1, domain.ConfirmedEdition(adopted.Revision, adopted.Confirmed), false
		}
		// 旧口径下的兼容分支：当前版本（最新一版）还没确认时，执行仍按已确认的旧版本放行，
		// 那一版不算历史；两版都没确认也没有「被取代」。
		for _, job := range candidates[1:] {
			if draftHasItem(job.Current, itemID, poolIDs) && domain.ConfirmedEdition(job.Revision, job.Confirmed) {
				return job.Revision + 1, true, false
			}
		}
		return adopted.Revision + 1, false, false
	}
	// 不在当前版本里、却落在别的版本草稿里的项，挂在被当前版本取代的 Backlog 上：
	// 只读，执行状态不回填。
	for _, job := range candidates {
		if job.ID == adopted.ID || !draftHasItem(job.Current, itemID, poolIDs) {
			continue
		}
		if explicit {
			return job.Revision + 1, domain.ConfirmedEdition(job.Revision, job.Confirmed), true
		}
		// 被取代的是没确认过的那一版时，执行仍按当前这一版的口径走（草稿里没有它，
		// 就不会派生出它），旧版没定稿也就谈不上「历史」：照实说这一项不挂在生成记录上。
		if !domain.ConfirmedEdition(adopted.Revision, adopted.Confirmed) {
			return 0, false, false
		}
		return job.Revision + 1, domain.ConfirmedEdition(job.Revision, job.Confirmed), true
	}

	return 0, false, false
}

// draftHasItem 判「这一版草稿是否派生出这个工作项」。
//
// 编号要按同一编号体系比：需求池建单用的是 US-01、US-02（两位），草稿里 Story 是
// US-001（三位），Task 是 US-001-T1。逐字比会把 US-01 判成「不挂在 Backlog 上」——
// 只有 US-01 建的那一项找不到，US-100 这类三位编号又恰好逐字命中，于是 #161 验收
// 第一屏就显示「这一项不挂在 Backlog 生成记录上」。所以两边都解析成数字再比。
//
// 需求池编号是账本级连号的：同一本账上先有种子 US-01..US-03，这一轮从 US-04 起编。
// 按序位比（第 n 个 Story ↔ US-0n）就把 US-04 判成挂了 4 个 Story 的草稿，而草稿只有 2 个。
// 所以把这一单元在账上的编号排开、取链尾那一段——段长等于这一单元的工作项数，
// 两段各自数出偏移：种子段 0、这一轮 3，这一轮的第 1 个 Story 对应 US-04。
// 草稿 Story 编号也要按 1、2…… 连着排才能按序位认，内容是摘要编号（US-<digest>）时不按序位认。
func draftHasItem(draft domain.BacklogDraft, itemID string, poolIDs []string) bool {
	// 先按序位找：序位是「这一项在需求池里排第几个」推出来的，比逐字命中更贴近派生关系。
	// 反过来先认逐字的话，草稿自己的编号（US-001）和需求池接着账本编到的号
	// （这一轮的 US-001 是 Task 序位号之外的另一体系）会互相顶掉，历史判据跟着错位。
	story, task := parseItemNumber(itemID)
	if story == 0 || !sequentialStoryIDs(draft.Stories) {
		// 草稿编号不是序位号（内容摘要编号 US-<digest>）时只能逐字认。
		return slices.Contains(storyIDs(draft.Stories), itemID) || slices.Contains(taskIDs(draft.Tasks), itemID)
	}
	// 偏移：这一项所在连号段起点之前最大的号。这一项不在连号段里就不是这一版派生的。
	offset := poolOffset(poolIDs, story)
	if offset < 0 {
		return false
	}
	// 序位：第 offset+1 个号是草稿的第 1 个 Story，往后的号依次往后排；
	// 超出这一版草稿的 Story 数就不是它派生的。
	pos := story - offset
	if pos < 1 || pos > len(draft.Stories) {
		return false
	}
	if task > 0 {
		return task <= taskCountFor(draft, pos)
	}
	return true
}

// maxPoolNumber 取这一单元账上最大的编号。
func maxPoolNumber(poolIDs []string) int {
	top := 0
	for _, id := range poolIDs {
		if n, task := parseItemNumber(id); n > 0 && task == 0 && n > top {
			top = n
		}
	}
	return top
}

// poolOffset 找出这一项所在的编号段：返回这一段起点之前最大的号，
// 这一项不在任何编号段里时返回 -1。
//
// 需求池编号是账本级连号的，前一段用完后接着往下编而不归零：种子是 US-01..US-03，
// 这一轮从 US-04 起编 04、05。两段前后相邻、并成一条长链，不能靠「断号」认段，
// 只能按「段长」：段长取这一单元的工作项数（一版草稿一个 Story 派生一个工作项，草稿也从 1 起编），
// 于是这一轮的两个工作项就是链尾的 04、05：起点之前最大是 03，偏移 3，第 1 个 Story 对应 US-04。
func poolOffset(poolIDs []string, story int) int {
	nums := make([]int, 0, len(poolIDs))
	for _, id := range poolIDs {
		if n, task := parseItemNumber(id); n > 0 && task == 0 {
			nums = append(nums, n)
		}
	}
	slices.Sort(nums)
	if !slices.Contains(nums, story) {
		return -1
	}
	// 连号段从链尾往前数：起点是这个单元里最大的号减去「工作项数 - 1」。
	// 这一项落在起点之前就不是这一段里的，不按序位认。
	begin := nums[len(nums)-1] - len(nums) + 1
	if begin < 1 || story < begin {
		return -1
	}
	// 偏移就是这一段起点之前那个号：前一段的最后一个正好是 begin-1；
	// 这一段从 1 起编时前面没有号，begin-1 是 0，也对得上。
	return begin - 1
}

// sequentialStoryIDs 判草稿 Story 的编号是不是 US-01、US-001…… 这样从 1 连着排的序位号
// （前导零位数不限：草稿按 PRD 原文给号）。内容摘要编号（US-<digest>）不满足。
func sequentialStoryIDs(stories []domain.BacklogStory) bool {
	for i, story := range stories {
		if story.ID != fmt.Sprintf("US-%0*d", len(story.ID)-3, i+1) || len(story.ID) <= 3 {
			return false
		}
	}
	return len(stories) > 0
}

// taskCountFor 数第 n 个 Story 在草稿里挂了几条 Task。
func taskCountFor(draft domain.BacklogDraft, story int) int {
	if story < 1 || story > len(draft.Stories) {
		return 0
	}
	id := draft.Stories[story-1].ID
	n := 0
	for _, task := range draft.Tasks {
		if task.StoryID == id {
			n++
		}
	}
	return n
}

// parseItemNumber 把 US-01 / US-001 拆成数字；不是这种写得回的编号返回 0。
func parseItemNumber(itemID string) (story, task int) {
	rest, ok := strings.CutPrefix(itemID, "US-")
	if !ok {
		return 0, 0
	}
	if head, tail, found := strings.Cut(rest, "-T"); found {
		if n, err := strconv.Atoi(head); err == nil {
			task, _ = strconv.Atoi(tail)
			return n, task
		}
		return 0, 0
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0, 0
	}
	return n, 0
}

func storyIDs(stories []domain.BacklogStory) []string {
	out := make([]string, 0, len(stories))
	for _, story := range stories {
		out = append(out, story.ID)
	}
	return out
}

func taskIDs(tasks []domain.BacklogTask) []string {
	out := make([]string, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, task.ID)
	}
	return out
}

// stepTitles 取每一步的短标题。投影里的 Steps 来自 StepPlan，标题为空时用固定七步兜底。
func stepTitles(steps []store.Step) []string {
	out := make([]string, 0, len(steps))
	for _, step := range steps {
		out = append(out, step.N)
	}
	return out
}

// stepKeys 给每格内部键：领域层据此把机器链路的格子归到五步（Gitee #IL2RJC）。
func stepKeys(steps []store.Step) []string {
	out := make([]string, 0, len(steps))
	for _, step := range steps {
		out = append(out, step.K)
	}
	return out
}

func stepStates(steps []store.Step) []string {
	out := make([]string, 0, len(steps))
	for _, step := range steps {
		out = append(out, step.St)
	}
	return out
}

func stepAts(steps []store.Step) []string {
	out := make([]string, 0, len(steps))
	for _, step := range steps {
		out = append(out, step.At)
	}
	return out
}

// effectiveTaskItem 将未独立启动的子 Task 视图状态与其所属父 Story 同步：
// 交付工作流按 Story 发起并推进，父 Story 进入执行中、待打 tag、已打 tag、受阻或失败后，
// 挂在其下的子 Task 不应继续停留在「待领」；底层账本投影保持原样以兼容重放与 Backlog 增量导入。
func effectiveTaskItem(v *store.View, it *store.Item) *store.Item {
	if v == nil || it == nil || it.Kind == "Story" || it.Parent == "" {
		return it
	}
	if it.St != "todo" || (it.Run != "" && it.Run != "idea") {
		return it
	}
	parent := v.Items[it.Parent]
	if parent == nil {
		return it
	}
	cp := *it
	switch parent.Run {
	case "running", "paused":
		cp.Run = parent.Run
		cp.St = "doing"
		cp.Step = parent.Step
		cp.Steps = parent.Steps
		return &cp
	case "waiting", "verified":
		// 打 tag 属于父 Story；父 Story 机器步骤已跑完进入待打 tag 时，子 Task 同步为已完成（verified）。
		cp.Run = "verified"
		cp.St = "done"
		cp.Version = parent.Version
		cp.Step = parent.Step
		cp.Steps = parent.Steps
		return &cp
	case "tagged", "published":
		cp.Run = parent.Run
		cp.St = "done"
		cp.Tag = parent.Tag
		cp.Version = parent.Version
		cp.URL = parent.URL
		cp.Step = parent.Step
		cp.Steps = parent.Steps
		return &cp
	case "blocked", "failed":
		cp.Run = parent.Run
		cp.St = parent.St
		cp.Blocked = parent.Blocked
		cp.BlockedBy = parent.BlockedBy
		cp.Failed = parent.Failed
		cp.FailedStatus = parent.FailedStatus
		cp.Step = parent.Step
		cp.Steps = parent.Steps
		return &cp
	default:
		return it
	}
}

// itemStatus 拼出一个工作项的输入并判成结论。
func itemStatus(ledger *itemStatusLedger, it *store.Item, c reqCtx) domain.ItemStatus {
	eff := effectiveTaskItem(ledger.view, it)
	pbc := eff.PBC
	if pbc == "" {
		pbc = c.PBC
	}
	updatedAt := ledger.updated[eff.ID]
	if eff != it {
		if parentAt := ledger.updated[eff.Parent]; parentAt != "" {
			updatedAt = parentAt
		}
	}
	revision, confirmed, historical := backlogStatusFor(ledger, pbc, eff.ID, ledger.registry)
	return domain.ItemStatusOf(domain.ItemStatusInput{
		ID: eff.ID, Kind: eff.Kind, Run: eff.Run, St: eff.St, Step: eff.Step,
		Steps: stepTitles(eff.Steps), StepKeys: stepKeys(eff.Steps),
		StepStates: stepStates(eff.Steps), StepAts: stepAts(eff.Steps),
		Owner: eff.Owner, At: eff.At,
		UpdatedAt: updatedAt,
		Blocked:   eff.Blocked, BlockedBy: eff.BlockedBy, Failed: eff.Failed,
		Tag: eff.Tag, Version: eff.Version, URL: eff.URL,
		BacklogRevision: revision, BacklogConfirmed: confirmed, Historical: historical,
	}, domain.ItemStatusOptions{
		CanBuild:   c.can(ActBuild),
		CanTag:     c.can(ActTag),
		CanBacklog: c.can(ActAnswerBacklogConflict),
	})
}
