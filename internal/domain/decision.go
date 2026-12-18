package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 本文件是 ISS-10 的拍板（Decision）实体：分级、状态与「这一次结论算不算数」的判据。
//
// 为什么单独一个实体、而不是复用会话消息或待确认项：拍板要回答两个问题——
// 「这一步该不该停下等人」与「谁决定、依据是什么」。前者按分级判定，后者必须落到
// 一条可审计的事实上（落链的 by 只能来自服务端会话，Agent 不能代填）。
// 取消拍板会让 Unknown 被当成通过或失败，两者都是撒谎；没有分级又会变成每步都要人批。
//
// 分级依据（不对应流程图，对应「错了能不能撤回」与「有没有客观判据」）：
//   - L0 自动：有客观判据（编译、测试、digest、引用闭合）。不问人，结果直接入账，
//     所以它出生即「已决」，从不产生待办，也不等人。
//   - L1 告知：可逆且影响面小（生成草稿、影子 run、建 worktree）。先做，事后进通知；
//     等的人不挡住任何动作。到期按 policy 自动继续，结论如实记成「继续」，不记成「通过」。
//   - L2 拍板：不可逆或判不了（打 tag、上生产、口径取舍、视觉差异、提权）。停下等人，
//     默认拒绝，超时不自动同意。
//
// 本实体只负责如实记账与重放；某个动作属于哪一级由发起方在事实里写明，审计可回看。
// 不在投影时按动作名二次猜测级别：猜测会让旧账本在新规则下改判（宪法 II）。

// 拍板级别。字符串取值与既有会话证据的 level 字段一致（L0/L1/L2），便于同屏归并。
const (
	DecisionLevelAuto    = "L0" // 自动：有客观判据，不问人
	DecisionLevelInform  = "L1" // 告知：可逆，先做，事后通知
	DecisionLevelApprove = "L2" // 拍板：不可逆 / 判不了 / 越权
)

// 决策状态。
const (
	DecisionWaiting  = "waiting"  // 等人拍板；L1 是「等人知会」，不阻塞
	DecisionResolved = "resolved" // 已有结论（L0 的结论在请求时就写下）
	DecisionExpired  = "expired"  // 仅 L1：到期自动继续，结论是「继续」而不是「通过」
)

// 结论取值。
const (
	// DecisionResolutionAuto 只用于 L0：由客观判据得出的自动结论，没有人参与。
	DecisionResolutionAuto = "auto"
	// DecisionResolutionContinued 只用于 L1 到期：动作继续，但它不是一次拍板。
	DecisionResolutionContinued = "continued"
	DecisionApproved            = "approved"
	DecisionRejected            = "rejected"
)

// DecisionExpiryPolicyAutoContinue 是 L1 到期唯一允许的处置：继续。
// 为什么只有这一种：到期「自动拒绝」再改判，等于把一次没人负责的决定伪装成有人负责；
// 到期「自动同意」如果用在 L2，那就是替人拍板。两者都不在账本里被接受。
const DecisionExpiryPolicyAutoContinue = "auto_continue"

// 证据种类。与交付链既有的事实来源对齐：制品、diff、运行、检查、评审、工具调用。
var decisionEvidenceKinds = map[string]bool{
	"artifact": true, "diff": true, "run": true, "check": true, "review": true, "tool": true,
}

var decisionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
var decisionEvidenceKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
var decisionOptionKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`)

// 选项文案上限：标签是按钮上的一行字，描述是一句补充。超过就不是选项，是段落。
const (
	maxDecisionOptionLabel       = 60
	maxDecisionOptionDescription = 500
)

// maxDecisionQuestion / maxDecisionEvidence 防止一次提问把账本撑大：证据是引用，不是正文。
const (
	maxDecisionQuestion      = 2000
	maxDecisionEvidence      = 16
	maxDecisionTimeoutMinute = 1440
	// maxDecisionOptions 限制一张卡能摆几个选项：选项是「从几个可行方案里挑一个」，
	// 超过十几个说明这件事还没归纳清楚，该拆成多张卡或先写进问题正文。
	maxDecisionOptions = 12
)

// ErrDecisionOption 是「这次拍板带的选项与卡上可选项对不上」。
// 单独一个哨兵而不是并进 ErrDecisionResolveForbidden：选错键是参数问题（400），
// 越权/非法结论才是权限问题（403），BFF 要给两种状态码，不能混成一个。
var ErrDecisionOption = errors.New("决策选项不合法")

// DecisionEvidence 是一条证据引用。只存种类、标识与内容摘要：
// 正文留在产物仓库或 Git 那边，账本不重复存一份，避免两处真相。
type DecisionEvidence struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

// Valid 的判据比「有没有填」更严：标识要能被查回，摘要要是合法 sha256。
// 为什么必须带 digest：没有内容摘要的「证据」只是一句引用，事后无法核对是不是同一次执行。
func (e DecisionEvidence) Valid() bool {
	if !decisionEvidenceKinds[e.Kind] || !decisionEvidenceKey.MatchString(e.ID) {
		return false
	}
	hexPart, ok := strings.CutPrefix(e.Digest, "sha256:")
	if !ok || len(hexPart) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(hexPart)
	return err == nil && hexPart == strings.ToLower(hexPart)
}

// DecisionOption 是拍板卡上的一个可选项（Gitee #IL41ZX）。
//
// 为什么要有它：有些决策天然是多选一（发布到哪个环境、给哪一版打 tag），
// 只给「批准 / 驳回」两个按钮时，模型只能把选择塞进问题正文里让人打字回答，
// 等于绕过了卡片——人打的字既没有稳定标识，也没法被重放复核。
//
// Key 是稳定标识：落账本、走执行分支都用它，不随 Label 改名而变；
// Label 给人看，Description 可选，补一句「选它意味着什么」。
type DecisionOption struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Valid 判一个选项能不能上卡：键要稳定可读、标签不能空。
func (o DecisionOption) Valid() bool {
	return decisionOptionKey.MatchString(o.Key) && strings.TrimSpace(o.Label) != "" &&
		len([]rune(o.Label)) <= maxDecisionOptionLabel &&
		len([]rune(o.Description)) <= maxDecisionOptionDescription
}

// validateOptions 判一组选项能不能上卡：数量、逐项合法、键在同一张卡里唯一。
//
// 重复键一律报错而不是静默去重：静默去重会让「执行分支按 key 分派」悄悄少掉一个
// 调用方以为存在的选择，人看到四个按钮却只有三个能走到，比直接拒绝难查得多。
func validateOptions(options []DecisionOption) error {
	if len(options) == 0 {
		return nil
	}
	if len(options) > maxDecisionOptions {
		return fmt.Errorf("一张卡最多 %d 个可选项，收到 %d 个", maxDecisionOptions, len(options))
	}
	seen := make(map[string]bool, len(options))
	for i, o := range options {
		if strings.TrimSpace(o.Key) == "" {
			return fmt.Errorf("第 %d 个可选项缺少 key", i+1)
		}
		if !o.Valid() {
			return fmt.Errorf("可选项 %q 不合法：key 需为 1–64 字节的字母数字标识，label 需为 1–%d 字，description 不超过 %d 字",
				o.Key, maxDecisionOptionLabel, maxDecisionOptionDescription)
		}
		if seen[o.Key] {
			return fmt.Errorf("可选项 key %q 在同一张卡里重复", o.Key)
		}
		seen[o.Key] = true
	}
	return nil
}

// HasOptions 表示这张卡要在人面前摆出多个选项。
func (d DecisionRecord) HasOptions() bool { return len(d.Options) > 0 }

// FindOption 按 key 找卡上的选项。找不到返回 nil，调用方据此拒绝而不是猜。
func (d DecisionRecord) FindOption(key string) *DecisionOption {
	for i := range d.Options {
		if d.Options[i].Key == key {
			return &d.Options[i]
		}
	}
	return nil
}

// OptionLabel 给已选中的选项一个人话名字；只用于拼接给人看与给模型读的正文。
func (d DecisionRecord) OptionLabel() string {
	if opt := d.FindOption(d.OptionKey); opt != nil {
		return opt.Label
	}
	return d.OptionKey
}

// DecisionRequest 是一次拍板请求（写入账本前先过这里）。
//
// DispatchID 不在这里：它由会话绑定派生，调用方不能自带一个别的 dispatch 号来「借道」拍板。
// By 也不在这里：结论的执行者只能是服务端会话，请求方写不出这一项。
type DecisionRequest struct {
	ID             string             `json:"id"`
	Level          string             `json:"level"`
	Question       string             `json:"question"`
	Evidence       []DecisionEvidence `json:"evidence,omitempty"`
	TimeoutMinutes int                `json:"timeoutMinutes,omitempty"`
	// Options 是这张卡的可选项（Gitee #IL41ZX）。omitempty 是硬要求：
	// 老账本里的请求没有这一项，重放后再序列化不能凭空多出 "options":null。
	Options []DecisionOption `json:"options,omitempty"`
	// ActionKind / ActionPayload / Meta 为 P0-2 拍板通过后的自动动作执行预留结构化契约，缺省省略以兼容旧账本。
	ActionKind    string          `json:"actionKind,omitempty"`
	ActionPayload json.RawMessage `json:"actionPayload,omitempty"`
	Meta          map[string]any  `json:"meta,omitempty"`
}

// ValidLevel 判级别是否在三级之内。
func ValidLevel(level string) bool {
	return level == DecisionLevelAuto || level == DecisionLevelInform || level == DecisionLevelApprove
}

// RequiresEvidence 只有 L2 强制带证据。
//
// 为什么 L0 不强制：L0 的判据本身就是客观事实（编译、测试结果），再要求一份「证据引用」
// 只是仪式。为什么 L1 不强制：它可逆、事后通知里给链接即可。
// 为什么 L2 强制：防止 Agent 把判断成本转嫁给人——没有差异、影响面与可选项，
// 人只能凭感觉批，批完也无法复核（宪法 II：缺证据就是判不了，不能靠猜）。
func RequiresEvidence(level string) bool { return level == DecisionLevelApprove }

// AutoContinues 只有 L1 允许「到期自动继续」。
// L2 是默认拒绝：没人批就不动，超时不得自动同意，也不得先自动拒绝再改判。
func AutoContinues(level string) bool { return level == DecisionLevelInform }

// BlocksWork 表示这一级在等待时是否必须挡住后续动作（只有 L2 挡）。
func BlocksWork(level string) bool { return level == DecisionLevelApprove }

// HumanDecisionActor 判一个账本 actor 是不是真人角色。
//
// 角色字符串沿用账本既有的 actor 口径（BA/PA/DA/SA）。Agent 的 actor 是 superagent、
// i3-pipeline 这类，不在名单里：Agent 写下的 decision.resolved 一律不得被读成已决。
// 这里不引用 bff.Role：domain 被防腐层消费，不能反向依赖它。
func HumanDecisionActor(actor string) bool {
	switch actor {
	case "BA", "PA", "DA", "SA":
		return true
	}
	return false
}

// Validate 是「请求发不出去」的唯一判据来源，服务端写账前必过这里。
//
// 拒绝一律发生在追加事实之前：越权与缺证据都不落事实（宪法 II：拒绝要说得清，且不留痕迹）。
func (r DecisionRequest) Validate() error {
	if !decisionIDPattern.MatchString(r.ID) {
		return errors.New("决策标识需为 1 到 128 字节的字母数字标识")
	}
	if !ValidLevel(r.Level) {
		return fmt.Errorf("决策级别只能是 L0 / L1 / L2，收到 %q", r.Level)
	}
	question := strings.TrimSpace(r.Question)
	if question == "" {
		return errors.New("拍板请求必须写清要定的事")
	}
	if len([]rune(question)) > maxDecisionQuestion {
		return fmt.Errorf("拍板问题超过 %d 字，请先归纳", maxDecisionQuestion)
	}
	if len(r.Evidence) > maxDecisionEvidence {
		return fmt.Errorf("证据条目超过 %d 条，请先归纳", maxDecisionEvidence)
	}
	for _, e := range r.Evidence {
		if !e.Valid() {
			return fmt.Errorf("证据 %q 缺少可核对的种类、标识或内容摘要", e.ID)
		}
	}
	if RequiresEvidence(r.Level) && len(r.Evidence) == 0 {
		return errors.New("L2 拍板必须带证据：没有差异、影响面或可选项的提问不允许发出")
	}
	if r.TimeoutMinutes < 0 || r.TimeoutMinutes > maxDecisionTimeoutMinute {
		return fmt.Errorf("时限需在 0 到 %d 分钟之间", maxDecisionTimeoutMinute)
	}
	// 选项在写账之前就判：空的 key、重复的 key 都不会被静默接受，
	// 否则执行分支按 key 分派时会碰上一张「有两个同名按钮」的卡。
	if err := validateOptions(r.Options); err != nil {
		return err
	}
	return nil
}

// DecisionRecord 是账本重放出来的一条决策。字段全部来自事实：
//   - By 取事实的 actor（服务端会话写入），请求体里没有这一项，客户端无法代填；
//   - 时间取事实自己的 at，不用进程时钟，重放结果与读取时刻无关。
type DecisionRecord struct {
	Seq            int                `json:"seq"`
	ID             string             `json:"id"`
	DispatchID     string             `json:"dispatchId"`
	Level          string             `json:"level"`
	Question       string             `json:"question"`
	Evidence       []DecisionEvidence `json:"evidence,omitempty"`
	State          string             `json:"state"`
	RequestedAt    string             `json:"requestedAt"`
	RequestedBy    string             `json:"requestedBy"`
	TimeoutMinutes int                `json:"timeoutMinutes,omitempty"`
	// Options 是这张卡摆给人选的可选项（Gitee #IL41ZX）。omitempty 是硬要求：
	// 老账本里的决策没有这一项，重放后再序列化不能凭空多出 "options":null，
	// 否则老账本的字节表示会变（宪法 II：旧事实按原样重放）。
	Options       []DecisionOption `json:"options,omitempty"`
	Resolution    string           `json:"resolution,omitempty"`
	Reason        string           `json:"reason,omitempty"`
	By            string           `json:"by,omitempty"`
	ResolvedAt    string           `json:"resolvedAt,omitempty"`
	ExpiredPolicy string           `json:"expiredPolicy,omitempty"`
	// OptionKey 是「选中的是哪一个选项」，只在有 Options 的卡被批准时非空。
	// 它同样落进事实：事后要能回答「当时选的是哪一项」，而不是从理由正文去猜。
	OptionKey string `json:"optionKey,omitempty"`
	// Auto 为真表示这条结论不是人下的（L0 的自动结论或 L1 的到期继续）。
	Auto          bool            `json:"auto,omitempty"`
	ActionKind    string          `json:"actionKind,omitempty"`
	ActionPayload json.RawMessage `json:"actionPayload,omitempty"`
	Meta          map[string]any  `json:"meta,omitempty"`
	// AutoContinue 表示这条决策是在「决策结论自动续跑」的那一轮里提出的（Gitee #IL41ZH）。
	// 它不是事实字段，而是投影按账本推出来的：提出时正在执行的排队消息本身由决策结论派生。
	//
	// 用途只有一个，且判据在 #IL46CL 被收窄：它只在 *自动结论* 上关闭进一步的续跑
	// （见 AutoContinueClosed）。人在这样的轮次里提出的卡被拍板时照常续跑——人点一下
	// 就是新的输入，不构成自己喂自己。
	AutoContinue bool `json:"autoContinue,omitempty"`
}

// AutoContinueClosed 判「这条结论再播报一次就变成模型自己喂自己」（Gitee #IL46CL）。
//
// 这条判据回答的是「这次续跑会不会让模型读到自己上一轮的产物」，而不是「这张卡是在哪一轮
// 提出来的」——后者会把多步决策链（PRD → AD → AT、AC-001 → AC-002 → 打 tag）断在第一跳之后，
// 人得再打一句才继续（#IL46CL 的实地断点 B2）。两条规则：
//
//   - 人工结论（Auto=false）永远可以续：拍板要人点，本身就是一份新输入，链路天然有界；
//   - 自动结论（L0 出生即已决、L1 到期继续，Auto=true）只有在它自己也出自系统派生轮
//     （AutoContinue=true）时才关：那一轮的输入本来就是一条系统消息，再续一圈，
//     模型收到的两份输入都是自己产出的，没有新输入进入链路。
//
// 两个字段都来自投影，不看正文：改文案不会改变判定。
func (d DecisionRecord) AutoContinueClosed() bool { return d.Auto && d.AutoContinue }

// Blocking 表示这条决策正在挡住后续动作，应该出现在「等你拍板」里。
func (d DecisionRecord) Blocking() bool {
	return d.Level == DecisionLevelApprove && d.State == DecisionWaiting
}

// Informing 表示这条决策属于「知会你」：不挡动作，等的人只是需要看到。
func (d DecisionRecord) Informing() bool {
	return d.Level == DecisionLevelInform && d.State == DecisionWaiting
}

// AcceptResolve 判一条人工结论能不能落到这条决策上。
//
// 三条硬规则在这里一处收口，BFF 与投影共用，避免「接口放过、重放才炸」的两套真相：
//   - 只有 L2 能被人拍板；L0 出生即已决，L1 只能到期继续，都不接受人工结论；
//   - 人只能是四种工作台角色，SuperAgent / i3-pipeline 这类 Agent actor 一律拒绝；
//   - 结论只能是 approved / rejected，且必须写明理由（谁决定、为什么，事后要能复核）。
//
// optionKey 是本次拍板选中的选项（Gitee #IL41ZX），规则只有一条、不两头都行：
// 有 Options 的卡，批准时必须带一个卡上真实存在的 optionKey；驳回时不带；
// 无 Options 的老卡，optionKey 必须为空——带了就拒绝，防止前端新代码打老账本时行为漂移。
func (d DecisionRecord) AcceptResolve(resolution, actor, reason, optionKey string) error {
	if d.Level != DecisionLevelApprove {
		return fmt.Errorf("%s 决策不接受人工拍板：L0 出生即已决，L1 只允许到期继续", d.Level)
	}
	if !HumanDecisionActor(actor) {
		return fmt.Errorf("拍板只能由服务端会话里的真人角色落账，%q 不是工作台角色", actor)
	}
	if resolution != DecisionApproved && resolution != DecisionRejected {
		return fmt.Errorf("结论只能是 approved / rejected，收到 %q", resolution)
	}
	if d.State != DecisionWaiting {
		return errors.New("只有等待中的 L2 才能被拍板")
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("拍板必须写明理由")
	}
	return d.AcceptOption(resolution, optionKey)
}

// AcceptOption 判这一次拍板带的选项能不能落到这条决策上。
//
// 单独拆出来是为了让「选错键」能给出自己的哨兵（domain.ErrDecisionOption）：
// BFF 要把它映射成 400，而不是把越权那一条 403 一起套上去。
// 规则两侧都不留模糊：有选项的卡不许「批准但不选」，没选项的卡不许「凭空选一个」。
func (d DecisionRecord) AcceptOption(resolution, optionKey string) error {
	key := strings.TrimSpace(optionKey)
	if !d.HasOptions() {
		if key != "" {
			return fmt.Errorf("%w：这张卡没有可选项，不接受 optionKey %q", ErrDecisionOption, key)
		}
		return nil
	}
	// 驳回就是「哪一项都不选」：带 key 会让账本同时记下「拒绝」和「选了某一项」。
	if resolution == DecisionRejected {
		if key != "" {
			return fmt.Errorf("%w：驳回不选任何选项，不接受 optionKey %q", ErrDecisionOption, key)
		}
		return nil
	}
	if key == "" {
		return fmt.Errorf("%w：这张卡有 %d 个可选项，批准时必须写明选了哪一个", ErrDecisionOption, len(d.Options))
	}
	if d.FindOption(key) == nil {
		return fmt.Errorf("%w：卡上没有选项 %q", ErrDecisionOption, key)
	}
	return nil
}

// AcceptExpire 判一条到期处置能不能落到这条决策上。
//
// 只接受 L1 + auto_continue，且落账的必须不是人（时钟驱动的平台动作）。
// L2 到期在这里直接被拒：超时保持等待，是本轮最关键的语义。
func (d DecisionRecord) AcceptExpire(policy, actor string) error {
	if d.Level != DecisionLevelInform {
		return fmt.Errorf("%s 决策不能到期自动继续：L2 超时必须保持等待", d.Level)
	}
	if policy != DecisionExpiryPolicyAutoContinue {
		return fmt.Errorf("到期处置只能是 %s，收到 %q", DecisionExpiryPolicyAutoContinue, policy)
	}
	if HumanDecisionActor(actor) {
		return errors.New("到期继续不是人的拍板，不能以工作台角色落账")
	}
	if d.State != DecisionWaiting {
		return errors.New("只有等待中的 L1 才能到期继续")
	}
	return nil
}

// Due 判这条决策是否已经到期、且按分级允许自动继续。
//
// 关键语义：L2 永远返回 false——即使请求方给了时限，时限对 L2 只作提醒，
// 不产生任何自动结论。超时后它仍是 waiting，直到有人拍板；「先自动拒绝再改判」也不允许。
func (d DecisionRecord) Due(now time.Time) bool {
	if d.State != DecisionWaiting || !AutoContinues(d.Level) || d.TimeoutMinutes <= 0 {
		return false
	}
	at, err := time.Parse(time.RFC3339, d.RequestedAt)
	if err != nil {
		return false
	}
	return !now.Before(at.Add(time.Duration(d.TimeoutMinutes) * time.Minute))
}
