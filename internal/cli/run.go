package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// 本文件是 `i3 run …` 的三个子命令 + 拍板。
//
// 每个子命令都只对应既有接口（页面用的就是这些），参数名沿用服务端的 JSON 字段，
// 免得命令行自己发明一套词：
//
//	start  → POST /api/projects/{id}/units/{unit}/backlog-generations/{gen}/run-plan（取确认版本）
//	         POST …/runs                                                （发起执行）
//	watch  → GET  /api/live?project=                                    （在跑投影，ISS-07）
//	facts  → GET  /api/facts?pbc=&limit=                                （账本事实投影）
//	decide → GET  /api/dispatches/{id}/decisions                        （待拍板项，ISS-10）
//	         POST /api/dispatches/{id}/decisions/{decisionID}/resolve   （落人工结论）
//
// 为什么不新开「CLI 专用」接口：页面与命令行看到的是同一份投影、同一条鉴权链，
// 多一条接口就多一处分叉，而分叉迟早会给出两个答案（宪法 II）。
//
// 参数分三步：结构体持有字段 → bind 挂到 FlagSet → 解析后从结构体读。
// 不在 execute 里用 fs.String(...) 定义参数：解析发生在 execute 之前，那时参数还不存在。

const (
	environmentDev  = "dev"
	environmentTest = "test"
)

// Run 是 `i3 run <sub>` 的入口。args 不含 "run" 本身。
func Run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	ctx := context.Background()
	switch args[0] {
	case "start":
		return runCommand(ctx, args[1:], getenv, stdout, stderr, &startCmd{})
	case "watch":
		return runCommand(ctx, args[1:], getenv, stdout, stderr, &watchCmd{})
	case "facts":
		return runCommand(ctx, args[1:], getenv, stdout, stderr, &factsCmd{})
	case "decide":
		return runCommand(ctx, args[1:], getenv, stdout, stderr, &decideCmd{})
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "未知子命令 %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

// runnable 是一个子命令：自己定义参数、自己跑。参数必须在 Parse 之前定义，
// 所以 bind 先于 execute 执行。
type runnable interface {
	bind(*flag.FlagSet)
	execute(context.Context, *client, io.Writer) error
}

// runCommand 是子命令的公共骨架。退出码与常规 Unix 工具一致：
// 2 参数写错，1 服务端拒绝或连接失败，0 成功。
func runCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer,
	cmd runnable) int {
	fs := flag.NewFlagSet("i3 run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var auth authFlags
	auth.bind(fs)
	cmd.bind(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	base, cookie, role := auth.resolve(getenv)
	cl := newClient(base, cookie, role)
	if err := cmd.execute(ctx, cl, stdout); err != nil {
		var usageErr usageError
		if errors.As(err, &usageErr) {
			fmt.Fprintln(stderr, err)
			return 2
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// --- i3 run start -----------------------------------------------------------

type startCmd struct {
	project      string
	unit         string
	generation   string
	environment  string
	excludes     stringsFlag
	confirmation int
	requestID    string
	planOnly     bool
	asJSON       bool
}

func (c *startCmd) bind(fs *flag.FlagSet) {
	fs.StringVar(&c.project, "project", "", "项目 id（必填）")
	fs.StringVar(&c.unit, "unit", "", "PBC 单元 id（必填）")
	fs.StringVar(&c.generation, "generation", "", "Backlog 生成记录 id（必填）")
	fs.StringVar(&c.environment, "environment", environmentTest, "目标环境：dev 或 test")
	fs.Var(&c.excludes, "exclude", "排除的 Story id，可重复")
	fs.IntVar(&c.confirmation, "confirmation-seq", 0, "确认版本号；不给就用 run-plan 读到的")
	fs.StringVar(&c.requestID, "request-id", "", "幂等请求号；默认随机生成")
	fs.BoolVar(&c.planOnly, "plan", false, "只预览执行范围，不发起")
	fs.BoolVar(&c.asJSON, "json", false, "打印服务端原始 JSON")
}

func (c *startCmd) execute(ctx context.Context, cl *client, out io.Writer) error {
	if c.project == "" || c.unit == "" || c.generation == "" {
		return usagef("run start 需要 --project、--unit 和 --generation")
	}
	if c.environment != environmentDev && c.environment != environmentTest {
		// 与 run-plan / runs 同一条判据：本流程不支持部署到生产环境。
		return usagef("--environment 只能是 %s 或 %s", environmentDev, environmentTest)
	}
	base := backlogGenerationPath(c.project, c.unit, c.generation)
	selection := map[string]any{"environment": c.environment, "excludedStoryIds": c.excludes}
	var plan backlogRunPlan
	if err := cl.do(ctx, "POST", base+"/run-plan", nil, selection, &plan); err != nil {
		return err
	}
	if c.planOnly {
		return printJSONOrPlan(out, c.asJSON, plan)
	}
	if c.confirmation <= 0 {
		// 确认版本以服务端 run-plan 读到的为准：命令行不自带一套版本判断。
		c.confirmation = plan.ConfirmationSeq
	}
	if c.confirmation <= 0 {
		return usagef("run-plan 没有给出确认版本，请先确认这版 Backlog")
	}
	if c.requestID == "" {
		c.requestID = newRequestID()
	}
	body := map[string]any{
		"environment": c.environment, "excludedStoryIds": c.excludes,
		"confirmationSeq": c.confirmation, "requestId": c.requestID,
	}
	var run backlogRun
	if err := cl.do(ctx, "POST", base+"/runs", nil, body, &run); err != nil {
		return err
	}
	if c.asJSON {
		return writeJSON(out, run)
	}
	fmt.Fprintf(out, "run=%s status=%s generation=%s confirmation=%d request=%s\n",
		cmpOr(run.ID, "-"), cmpOr(run.Status, "-"), cmpOr(run.GenerationID, "-"), run.ConfirmationSeq, c.requestID)
	if run.Status == "clarification" {
		// 澄清阶段不是失败：服务端在等补交执行契约，命令行如实说清楚下一步。
		fmt.Fprintln(out, "等待补交执行契约：查看运行详情并提交 contract 后才会进入排队")
	}
	return nil
}

// --- i3 run watch -----------------------------------------------------------

type watchCmd struct {
	project  string
	asJSON   bool
	interval time.Duration
}

func (c *watchCmd) bind(fs *flag.FlagSet) {
	fs.StringVar(&c.project, "project", "", "只看某个项目（同参数会让投影带上协调会话派发）")
	fs.BoolVar(&c.asJSON, "json", false, "打印服务端原始 JSON")
	fs.DurationVar(&c.interval, "follow", 0, "按此间隔持续刷新（0 表示只读一次）")
}

func (c *watchCmd) execute(ctx context.Context, cl *client, out io.Writer) error {
	if c.interval < 0 {
		return usagef("--follow 必须是非负时长")
	}
	for {
		query := url.Values{}
		if c.project != "" {
			query.Set("project", c.project)
		}
		var view liveView
		if err := cl.do(ctx, "GET", "/api/live", query, nil, &view); err != nil {
			return err
		}
		if c.asJSON {
			if err := writeJSON(out, view); err != nil {
				return err
			}
		} else {
			writeLive(out, view)
		}
		if c.interval <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.interval):
		}
	}
}

func writeLive(out io.Writer, view liveView) {
	fmt.Fprintf(out, "at=%s jobs=%d\n", cmpOr(view.At, "-"), len(view.Jobs))
	if len(view.Jobs) == 0 {
		fmt.Fprintln(out, "没有在跑的作业")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tPROJECT\tUNIT\tID\tSTATUS\tSTAGE\tEXECUTOR\tELAPSED\tWAITING")
	for _, job := range view.Jobs {
		// 执行者未知时如实写「判不了」，不拿发起角色冒充执行者（宪法 II）。
		executor := "判不了"
		if job.ExecutorKnown {
			executor = cmpOr(job.Executor, "-")
		}
		waiting := "-"
		if job.Waiting != nil {
			waiting = cmpOr(job.Waiting.Label, job.Waiting.Code)
			if job.Waiting.Human {
				waiting += "(人)"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", job.Kind,
			cmpOr(job.ProjectID, "-"), cmpOr(job.UnitID, "-"), job.ID, job.Status,
			cmpOr(job.StageLabel, cmpOr(job.Stage, "-")), executor, elapsed(job.ElapsedMS), waiting)
	}
	_ = tw.Flush()
}

// elapsed 把毫秒写成便于人读的时长；缺证据时不猜，写「判不了」。
func elapsed(ms *int64) string {
	if ms == nil {
		return "判不了"
	}
	d := time.Duration(*ms) * time.Millisecond
	if d < time.Minute {
		return strconv.Itoa(int(d.Seconds())) + "s"
	}
	return d.Round(time.Second).String()
}

// --- i3 run facts -----------------------------------------------------------

type factsCmd struct {
	unit   string
	pbc    string
	limit  int
	asJSON bool
}

func (c *factsCmd) bind(fs *flag.FlagSet) {
	fs.StringVar(&c.unit, "unit", "", "单元 id（账本名默认取它）")
	fs.StringVar(&c.pbc, "pbc", "", "账本名；给了就覆盖 --unit")
	fs.IntVar(&c.limit, "limit", 0, "只取最近 N 条（0 表示全部）")
	fs.BoolVar(&c.asJSON, "json", false, "打印服务端原始 JSON")
}

func (c *factsCmd) execute(ctx context.Context, cl *client, out io.Writer) error {
	if c.pbc == "" && c.unit == "" {
		return usagef("run facts 需要 --unit 或 --pbc")
	}
	ledger := c.pbc
	if ledger == "" {
		ledger = c.unit
	}
	query := url.Values{"pbc": {ledger}}
	if c.limit > 0 {
		query.Set("limit", strconv.Itoa(c.limit))
	}
	var view factsView
	if err := cl.do(ctx, "GET", "/api/facts", query, nil, &view); err != nil {
		return err
	}
	if c.asJSON {
		return writeJSON(out, view)
	}
	fmt.Fprintf(out, "pbc=%s facts=%d\n", view.PBC, len(view.Facts))
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SEQ\tAT\tTYPE\tACTOR")
	// 服务端已经把新的排在前面；照原样打印，和运行详情里的顺序一致。
	for _, fact := range view.Facts {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", fact.Seq, cmpOr(fact.At, "-"), fact.Type, cmpOr(fact.Actor, "-"))
	}
	_ = tw.Flush()
	return nil
}

// --- i3 run decide ----------------------------------------------------------

type decideCmd struct {
	dispatch   string
	decisionID string
	resolution string
	reason     string
	// optionKey 是这次拍板选中的选项（Gitee #IL41ZX）：有选项的卡必须给，没有选项的卡不能给。
	optionKey string
	asJSON    bool
}

func (c *decideCmd) bind(fs *flag.FlagSet) {
	fs.StringVar(&c.dispatch, "dispatch", "", "协调会话派发号（super-<会话 id>）")
	fs.StringVar(&c.decisionID, "decision", "", "要拍板的决策 id；不给就只列待拍板项")
	fs.StringVar(&c.resolution, "resolution", "", "结论：approved 或 rejected")
	fs.StringVar(&c.reason, "reason", "", "拍板理由（服务端要求必填）")
	fs.StringVar(&c.optionKey, "option", "", "选中的选项 key；卡片列表的 OPTIONS 列给出可选值，有选项时批准必填")
	fs.BoolVar(&c.asJSON, "json", false, "打印服务端原始 JSON")
}

func (c *decideCmd) execute(ctx context.Context, cl *client, out io.Writer) error {
	if c.dispatch == "" {
		return usagef("run decide 需要 --dispatch super-<会话 id>")
	}
	path := "/api/dispatches/" + url.PathEscape(c.dispatch) + "/decisions"
	if c.decisionID == "" {
		var list decisionsView
		if err := cl.do(ctx, "GET", path, nil, nil, &list); err != nil {
			return err
		}
		if c.asJSON {
			return writeJSON(out, list)
		}
		writeDecisions(out, list)
		return nil
	}
	if c.resolution != "approved" && c.resolution != "rejected" {
		// 与服务端 AcceptResolve 同一组取值；命令行先挡一次，免得白打一趟。
		return usagef("--resolution 只能是 approved 或 rejected")
	}
	if strings.TrimSpace(c.reason) == "" {
		return usagef("拍板必须带 --reason：结论要能复核")
	}
	// 请求体只有结论、理由与选中项：拍板人由服务端会话决定（带 by 会被服务端按身份冒认拒掉）。
	body := map[string]string{"resolution": c.resolution, "reason": c.reason}
	// 只有真的选了某一项才带 optionKey：空串会让服务端按「老卡带 optionKey」拒绝。
	if key := strings.TrimSpace(c.optionKey); key != "" {
		body["optionKey"] = key
	}
	var result decisionResolveView
	if err := cl.do(ctx, "POST", path+"/"+url.PathEscape(c.decisionID)+"/resolve", nil, body, &result); err != nil {
		return err
	}
	if c.asJSON {
		return writeJSON(out, result)
	}
	d := result.Decision
	fmt.Fprintf(out, "decision=%s state=%s resolution=%s by=%s\n",
		d.ID, d.State, cmpOr(d.Resolution, "-"), cmpOr(d.By, "-"))
	return nil
}

func writeDecisions(out io.Writer, list decisionsView) {
	fmt.Fprintf(out, "dispatch=%s decisions=%d\n", cmpOr(list.DispatchID, "-"), len(list.Decisions))
	if len(list.Decisions) == 0 {
		fmt.Fprintln(out, "没有待拍板项")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLEVEL\tSTATE\tBLOCKING\tINFORMING\tOPTIONS\tQUESTION")
	for _, d := range list.Decisions {
		// 分级与是否阻塞只看服务端给的 blocking / informing，命令行不按动作名再推一遍。
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Level, d.State, yesNo(d.Blocking), yesNo(d.Informing),
			cmpOr(d.optionKeys(), "-"), d.Question)
	}
	_ = tw.Flush()
}

// --- 参数与输出的小工具 -------------------------------------------------------

// stringsFlag 是可重复的字符串参数（`--exclude A --exclude B`）。
type stringsFlag []string

func (s *stringsFlag) String() string { return strings.Join(*s, ",") }

func (s *stringsFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("排除的 Story id 不能为空")
	}
	*s = append(*s, v)
	return nil
}

func backlogGenerationPath(project, unit, generation string) string {
	return "/api/projects/" + url.PathEscape(project) + "/units/" + url.PathEscape(unit) +
		"/backlog-generations/" + url.PathEscape(generation)
}

// newRequestID 生成 RFC 4122 v4：服务端 backlogRunKey 只认这个格式。
func newRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func cmpOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func writeJSON(out io.Writer, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(raw))
	return err
}

func printJSONOrPlan(out io.Writer, asJSON bool, plan backlogRunPlan) error {
	if asJSON {
		return writeJSON(out, plan)
	}
	fmt.Fprintf(out, "plan generation=%s confirmation=%d snapshot=%d environment=%s\n",
		plan.GenerationID, plan.ConfirmationSeq, plan.SnapshotSeq, plan.Environment)
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "STORY\tINCLUDED")
	for _, story := range plan.Stories {
		fmt.Fprintf(tw, "%s\t%s\n", story.ID, yesNo(story.Included))
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "tests auto=%d manual=%d\n", len(plan.AutomaticTestIDs), len(plan.ManualTestIDs))
	return nil
}

// 以下是与服务端 JSON 一一对应的读模型。只读命令行要显示的字段：
// 多读的字段会在服务端加字段时悄悄漂移，所以宁可窄一点、按需再加。
type backlogRunPlan struct {
	GenerationID     string      `json:"generationId"`
	ConfirmationSeq  int         `json:"confirmationSeq"`
	SnapshotSeq      int         `json:"snapshotSeq"`
	Environment      string      `json:"environment"`
	Stories          []planStory `json:"stories"`
	AutomaticTestIDs []string    `json:"automaticTestIds"`
	ManualTestIDs    []string    `json:"manualTestIds"`
}

type planStory struct {
	ID       string `json:"id"`
	Included bool   `json:"included"`
}

type backlogRun struct {
	ID              string `json:"id"`
	Status          string `json:"status"`
	GenerationID    string `json:"generationId"`
	ProjectID       string `json:"projectId"`
	UnitID          string `json:"unitId"`
	Environment     string `json:"environment"`
	ConfirmationSeq int    `json:"confirmationSeq"`
}

type liveView struct {
	At   string    `json:"at"`
	Jobs []liveJob `json:"jobs"`
}

type liveJob struct {
	Kind          string    `json:"kind"`
	ProjectID     string    `json:"projectId"`
	UnitID        string    `json:"unitId"`
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	Stage         string    `json:"stage"`
	StageLabel    string    `json:"stageLabel"`
	Executor      string    `json:"executor"`
	ExecutorKnown bool      `json:"executorKnown"`
	ElapsedMS     *int64    `json:"elapsedMs"`
	Waiting       *liveWait `json:"waiting"`
}

type liveWait struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	Human bool   `json:"human"`
}

type factsView struct {
	PBC   string      `json:"pbc"`
	Facts []factEntry `json:"facts"`
}

type factEntry struct {
	Seq   int    `json:"seq"`
	At    string `json:"at"`
	Type  string `json:"type"`
	Actor string `json:"actor"`
}

type decisionsView struct {
	DispatchID string         `json:"dispatchId"`
	Decisions  []decisionView `json:"decisions"`
}

type decisionResolveView struct {
	DispatchID string       `json:"dispatchId"`
	Decision   decisionView `json:"decision"`
}

type decisionView struct {
	ID         string `json:"id"`
	Level      string `json:"level"`
	State      string `json:"state"`
	Question   string `json:"question"`
	Resolution string `json:"resolution"`
	By         string `json:"by"`
	Blocking   bool   `json:"blocking"`
	Informing  bool   `json:"informing"`
	// OptionKey 是已选中的选项（Gitee #IL41ZX）；老卡没有这一项。
	OptionKey string `json:"optionKey"`
	// Options 是这张卡的可选项；列表里把 key 列出来，人才能在命令行上选。
	Options []struct {
		Key   string `json:"key"`
		Label string `json:"label"`
	} `json:"options"`
}

// optionKeys 把可选项拼成一行给人看：`sit（SIT）/ prod（生产）`。
// 没有选项时返回空串，列表里那一列也就空着——与老账本的呈现一致。
func (d decisionView) optionKeys() string {
	if len(d.Options) == 0 {
		return ""
	}
	parts := make([]string, 0, len(d.Options))
	for _, o := range d.Options {
		if o.Label != "" && o.Label != o.Key {
			parts = append(parts, o.Key+"（"+o.Label+"）")
			continue
		}
		parts = append(parts, o.Key)
	}
	return strings.Join(parts, " / ")
}
