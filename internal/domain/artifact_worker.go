package domain

// 制品 → 负责的平台员工，是「谁生成这一份制品」的唯一口径。
//
// 为什么放在 domain 而不是各写一份：BFF 的 AI 生成入口（ai_draft.go）与
// Workflow 的交付活动（wf/activities.go、spec_delivery.go）都要回答同一个问题，
// 两份 switch 已经漂过一次风险——任何一边改了派单，另一边的账本 By 和运行
// 历史就会各说各话。派单是领域规则（哪种制品归哪个岗位），不是某个调用方的实现细节。
//
// 与员工注册顺序（PlatformWorkerIDs）和制品顺序（Order）一起读：PRD / Backlog 归业务分析，
// 原型归原型工程师，AD 归系统架构师，AT 归测试工程师，代码归全栈工程师。
// 历史账本里 by=x-fe 的 AD 版本不回填：By 记的是当时实际执行人，不是当前派单。
var artifactWorker = map[Artifact]string{
	PRD:     "x-ba",
	Backlog: "x-ba",
	Proto:   "x-ui",
	AD:      "x-architect",
	Code:    "x-fe",
	AT:      "x-qa",
}

// WorkerForArtifact 返回负责该制品的平台员工 ID。
//
// 未知制品回落到 x-fe：调用方传进来的 Artifact 一定来自 Order，正常不会走到这里；
// 真有新制品忘了登记时，宁可落到全栈（能接手实现）也不要空串——空串会让
// ensureWorkerEnabled 以「未知平台员工」拒绝，报错反而看不出是派单表漏了。
func WorkerForArtifact(t Artifact) string {
	if id, ok := artifactWorker[t]; ok {
		return id
	}
	return "x-fe"
}
