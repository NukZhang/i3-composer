// Package bff 是 L4 的防腐层：只做三件事——协议翻译（HTTP ↔ Dapr）、
// 会话与权限判定、把事实投影成前端要的形状。
//
// 它不持有任何业务状态：任务在不在、能不能发布、四闸过没过，全部从
// 事实日志重放出来。BFF 重启不丢任何东西，因为没有东西只存在它身上。
//
// 一条硬规则：权限永远来自服务端会话，绝不来自请求体。
// 前端传什么 role / canApprove 一律不采信。
package bff

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// Role 是四个真人角色。
type Role string

const (
	RoleBA Role = "BA"
	RolePA Role = "PA"
	RoleDA Role = "DA"
	RoleSA Role = "SA"
)

// Act 是工作台 API 和页面共用的操作名。
type Act string

const (
	ActBrd             Act = "brd"
	ActPrd             Act = "prd"
	ActBacklog         Act = "backlog"
	ActBacklogLock     Act = "lockBacklogInputs"
	ActBacklogGenerate Act = "generateBacklog"
	ActBacklogRun      Act = "runBacklog"
	// ActAnswerBacklogConflict 单独给「集中答复待确认项」：它是口径裁决，不是建单（#159）。
	ActAnswerBacklogConflict Act = "answerBacklogConflict"
	ActAcceptAT              Act = "acceptAT"
	ActPbc                   Act = "pbc"
	ActStore                 Act = "store"
	ActAcceptProto           Act = "acceptProto"
	ActBuild                 Act = "build"
	ActTest                  Act = "test"
	ActDeploy                Act = "deploy"
	ActConfig                Act = "config"
	ActTag                   Act = "tag"
	ActView                  Act = "view"
	ActSessionRead           Act = "readAgentSession"
	ActSessionSend           Act = "sendAgentSession"
	// ActDecide 是「拍板 L2」的独立动作（ISS-10）。它不放进 guestActs：
	// 未签会话拿不到它，SuperAgent 也没有签名 Cookie，因此没有 resolve 的入口。
	ActDecide Act = "decideDecision"
	// ActRulePropose 是「提出规则候选」（ISS-16）。Agent 与人都能提，但它只写 rule.proposed，
	// 不是生效；访客也能提，因为提案本身不改任何 Agent 的行为。
	ActRulePropose Act = "proposeRule"
	// ActRuleActivate / ActRuleRollback 是「人审后生效」与「回滚」（ISS-16）。
	// 它们只出现在 workbenchActs：未签会话拿不到，Agent 的接入凭据也不参与这两个动作的鉴权，
	// 所以「Agent 无法写入生效规则」不是靠接口层的 if，而是权限表里根本没有这一项。
	ActRuleActivate Act = "activateRule"
	ActRuleRollback Act = "rollbackRule"
	// ActProdRelease 是高风险「生产环境发布」动作（Gitee #IL2RJ6）。
	// 它刻意不放进 workbenchActs 与 guestActs：必须由 SA 通过独立授权入口授予并落账，
	// 未授权时接口直接 403 且不产生任何账本事实。
	ActProdRelease Act = "prodRelease"
)

// allRoles 是工作台固定四个角色，顺序与前端顶栏保持一致。
var allRoles = []Role{RoleBA, RolePA, RoleDA, RoleSA}

// ActMeta 是权限矩阵与前端展示共用的动作目录条目（单一数据源，前端不另写硬编码表）。
type ActMeta struct {
	Act            Act    `json:"act"`
	Label          string `json:"label"`
	Group          string `json:"group"`
	HighRisk       bool   `json:"highRisk"`
	ProtectedForSA bool   `json:"protectedForSA"`
}

var actCatalog = []ActMeta{
	{Act: ActView, Label: "查看投影与只读视图", Group: "基础访问", ProtectedForSA: true},
	{Act: ActBrd, Label: "BRD 编辑与确认", Group: "需求与方案"},
	{Act: ActPrd, Label: "PRD 方案编辑", Group: "需求与方案"},
	{Act: ActPbc, Label: "项目、单元与蓝图管理", Group: "需求与方案"},
	{Act: ActStore, Label: "架构设计与模型保存", Group: "需求与方案"},
	{Act: ActBacklog, Label: "需求池建单与编辑", Group: "需求与方案"},
	{Act: ActBacklogLock, Label: "锁定 Backlog 输入", Group: "需求与方案"},
	{Act: ActBacklogGenerate, Label: "生成 Backlog 草稿", Group: "需求与方案"},
	{Act: ActBacklogRun, Label: "发起 Backlog 批次执行", Group: "需求与方案"},
	{Act: ActAnswerBacklogConflict, Label: "答复口径待确认项", Group: "需求与方案"},
	{Act: ActAcceptProto, Label: "原型与 AD 验收确认", Group: "构建与验收"},
	{Act: ActAcceptAT, Label: "真人验收与缺陷判定", Group: "构建与验收"},
	{Act: ActBuild, Label: "发起构建与代码执行", Group: "构建与验收"},
	{Act: ActTest, Label: "执行测试与预审", Group: "构建与验收"},
	{Act: ActTag, Label: "打 tag 与非生产发布编排", Group: "交付与发布"},
	{Act: ActDeploy, Label: "运行部署与 Agent 放量", Group: "交付与发布"},
	{Act: ActConfig, Label: "平台配置与权限管理", Group: "平台与治理", ProtectedForSA: true},
	{Act: ActSessionRead, Label: "读取协作会话", Group: "平台与治理"},
	{Act: ActSessionSend, Label: "发送协作消息", Group: "平台与治理"},
	{Act: ActDecide, Label: "L2 关键拍板决策", Group: "平台与治理"},
	{Act: ActRulePropose, Label: "提出经验规则候选", Group: "平台与治理"},
	{Act: ActRuleActivate, Label: "审核生效经验规则", Group: "平台与治理"},
	{Act: ActRuleRollback, Label: "回滚经验规则", Group: "平台与治理"},
	{Act: ActProdRelease, Label: "生产环境发布（需单独授权）", Group: "高风险动作", HighRisk: true},
}

func defaultRoleActsMap() map[string][]string {
	base := make([]string, len(workbenchActs))
	for i, a := range workbenchActs {
		base[i] = string(a)
	}
	out := make(map[string][]string, len(allRoles))
	for _, r := range allRoles {
		out[string(r)] = slices.Clone(base)
	}
	return out
}

func isStandardAct(a Act) bool {
	return slices.Contains(workbenchActs, a)
}

func isProtectedForSA(a Act) bool {
	return a == ActConfig || a == ActView
}

func stringsToActs(list []string) []Act {
	seen := make(map[Act]struct{}, len(list))
	for _, raw := range list {
		a := Act(strings.TrimSpace(raw))
		if isStandardAct(a) {
			seen[a] = struct{}{}
		}
	}
	out := make([]Act, 0, len(seen))
	for _, a := range workbenchActs {
		if _, ok := seen[a]; ok {
			out = append(out, a)
		}
	}
	return out
}

// 签发会话后统一开放工作台操作，角色仍用于待办视角和账本归因。
var workbenchActs = []Act{
	ActBrd, ActPrd, ActBacklog, ActBacklogLock, ActBacklogGenerate, ActBacklogRun,
	ActAnswerBacklogConflict, ActAcceptAT, ActPbc, ActStore, ActAcceptProto,
	ActBuild, ActTest, ActDeploy, ActConfig, ActTag, ActView, ActSessionRead, ActSessionSend,
	ActDecide, ActRulePropose, ActRuleActivate, ActRuleRollback,
}

// 访客沿用原默认视角的动作范围，防止缺失或失效的签名取得新的访问权。
// ActRulePropose 在名单里（提案不是生效），ActRuleActivate / ActRuleRollback 刻意不在。
var guestActs = []Act{
	ActBrd, ActBacklog, ActAcceptAT, ActView, ActAnswerBacklogConflict, ActBacklogRun, ActSessionRead, ActSessionSend,
	ActRulePropose,
}

var roleNames = map[Role]string{
	RoleBA: "BA 业务", RolePA: "PA 产品", RoleDA: "DA 交付", RoleSA: "SA 系统",
}

func (r Role) Valid() bool { _, ok := roleNames[r]; return ok }

// Sessions 签发带有角色的工作台会话，独立于业务应用和会话入口的服务凭据。
type Sessions struct {
	key []byte
}

func NewSessions(key []byte) *Sessions {
	if len(key) == 0 {
		// 没配密钥就用进程内随机密钥：重启后会话失效，但绝不退化成无签名 cookie。
		key = make([]byte, 32)
		_, _ = rand.Read(key)
	}
	return &Sessions{key: key}
}

const sessionCookie = "i3_sess"

// Issue 写入会话 cookie。
func (s *Sessions) Issue(w http.ResponseWriter, r Role) {
	v := base64.RawURLEncoding.EncodeToString([]byte(r))
	sig := s.sign(v)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    v + "." + sig,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
}

// read 保留访客的 BA 显示视角，同时返回签名是否有效。
func (s *Sessions) read(req *http.Request) (Role, bool) {
	c, err := req.Cookie(sessionCookie)
	if err != nil {
		return RoleBA, false
	}
	parts := strings.SplitN(c.Value, ".", 2)
	if len(parts) != 2 || !hmac.Equal([]byte(s.sign(parts[0])), []byte(parts[1])) {
		return RoleBA, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || !Role(raw).Valid() {
		return RoleBA, false
	}
	return Role(raw), true
}

func (s *Sessions) sign(v string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(v))
	return hex.EncodeToString(m.Sum(nil))
}

// ErrForbidden 由 handler 统一映射为 403。
var ErrForbidden = errors.New("权限不足")

func (c reqCtx) acts() []Act {
	if !c.Signed {
		return guestActs
	}
	// AllowedActs 由 Server.wrap 按账本权限矩阵投影注入；
	// 直接构造 reqCtx 的轻量单测若未注入（nil），回落到默认工作台动作集。
	if c.AllowedActs != nil {
		return c.AllowedActs
	}
	return workbenchActs
}

func (c reqCtx) can(act Act) bool { return slices.Contains(c.acts(), act) }

func (c reqCtx) require(act Act) error {
	if !c.can(act) {
		return ErrForbidden
	}
	return nil
}

func (c reqCtx) requireSigned() error {
	if !c.Signed {
		return ErrForbidden
	}
	return nil
}
