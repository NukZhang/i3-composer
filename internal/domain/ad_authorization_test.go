package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

// AD 授权账本（Gitee #IL48ZS T6）。
//
// 这一组盯六件事：
//   - 授权是独立事实：确认了不等于已授权，未授权不得作为构建输入；
//   - 摘要校验：授权记的是内容摘要，内容改了就不能还判「已授权」；
//   - 迁移口径：没有任何授权事实的旧单元按「已确认即视为已授权（legacy）」；
//   - 编辑即清授权、回退不继承授权，且都不改历史；
//   - 回退也要过今天的闸；
//   - 每个授权 code 都有负向用例（自守卫 TestEveryIssueCodeHasNegativeCase）。

// authTestVersion 造一版「已确认、结构干净」的 AD。
func authTestVersion(v string, c ADContract) Version {
	c.Confirmed = true
	c.ConfirmedBy, c.ConfirmedAt = "PO", "12-18 10:00"
	c.ExtractedFrom = v
	return Version{T: AD, V: v, MD: "# AD " + v, Structured: &c}
}

// authStateIssues 把授权读取结论翻译成一条诊断，路径按 code 落到对应字段。
//
// 为什么要这一步：读取结论本身不是 DesignIssue（它回答「授没授权」而不是「哪里写错了」），
// 但每个 code 都要有能断言 code + path 的负向用例。这里保留同一套 code 与稳定路径，
// 不另造一套。
func authStateIssues(st ADAuthorizationState) []DesignIssue {
	if st.Code == "" {
		return nil
	}
	path := "authorization"
	switch st.Code {
	case CodeADAuthorizationContentChanged:
		path = "digest"
	case CodeADAuthorizationVersionMissing:
		path = "adVersion"
	case CodeADAuthorizationGateBlocked:
		path = "authorization.gate"
	}
	return []DesignIssue{{Code: st.Code, Path: path, Severity: ADSeverityBlock, Text: st.Reason}}
}

func grantOf(v Version, id string) ADAuthorization {
	g, _ := NewADAuthorization("fee", v, nil, "PO", "12-18 10:05", "gpt-x", ADDesignSpecVersion, 0)
	g.GrantID = id
	return g
}

// TestADAuthorizationIsSeparateFromConfirmation：确认过的结构没有被授权时，
// 不能当构建输入（权威回退 Markdown），并给出稳定 code。
func TestADAuthorizationIsSeparateFromConfirmation(t *testing.T) {
	v := authTestVersion("1.0.1", cleanDesign())
	// 有一条撤销事实（哪怕没有对应的授权）就进入严格口径：这个单元出现过授权事实。
	state := ADAuthorizationOf("fee", []Version{v}, nil,
		[]ADAuthorizationRevocation{{Unit: "fee", GrantID: "ADG-fee-0", By: "PO", At: "12-18 10:04",
			Reason: ADRevokeReasonManual}})
	if state.Authorized || state.Code != CodeADAuthorizationRequired {
		t.Fatalf("没有有效授权时必须判未授权：%+v", state)
	}
	res := WithADAuthorization(ResolveADStructure("fee", v), state)
	if res.Structure != nil {
		t.Fatalf("未授权的结构不能继续当权威：%+v", res.Structure)
	}
	if res.Authority != ADAuthorityMarkdown || !strings.Contains(res.Reason, CodeADAuthorizationRequired) {
		t.Fatalf("回退原因要写清是未授权：%+v", res)
	}
	if res.Draft == nil {
		t.Fatal("未授权的结构应作为草稿可见，不能凭空消失")
	}
	// 有授权时结论回到结构。
	grant := grantOf(v, "ADG-fee-1")
	ok := ADAuthorizationOf("fee", []Version{v}, []ADAuthorization{grant}, nil)
	if !ok.Authorized || ok.ADVersion != "1.0.1" || ok.Digest == "" {
		t.Fatalf("有有效授权时应判已授权并给出摘要：%+v", ok)
	}
	res = WithADAuthorization(ResolveADStructure("fee", v), ok)
	if res.Structure == nil || res.Authority != ADAuthorityStructure {
		t.Fatalf("已授权的结构应作为构建输入：%+v", res)
	}
}

// TestADAuthorizationDigestGuardsContent：只比版本号不够——同一版本号下的内容改过，
// 授权必须失效（这是四条反证里的第二条）。
func TestADAuthorizationDigestGuardsContent(t *testing.T) {
	base := cleanDesign()
	v := authTestVersion("1.0.3", base)
	grant := grantOf(v, "ADG-fee-1")

	// 内容改了一处（PBC 职责），版本号保持不变。
	changed := cleanDesign()
	changed.PBCs[0].Responsibility = "负责验收与退费"
	edited := authTestVersion("1.0.3", changed)
	if ADStructureDigest(NormalizeADContract(base)) == ADStructureDigest(NormalizeADContract(changed)) {
		t.Fatal("内容改了摘要必须变：否则摘要校验形同虚设")
	}

	state := ADAuthorizationOf("fee", []Version{edited}, []ADAuthorization{grant}, nil)
	if state.Authorized {
		t.Fatalf("内容已变更却仍判已授权：%+v", state)
	}
	if state.Code != CodeADAuthorizationContentChanged {
		t.Fatalf("应判 AD_AUTHORIZATION_CONTENT_CHANGED，实际 %+v", state)
	}
	if !strings.Contains(state.Reason, "授权内容已变更") {
		t.Fatalf("原因要写清「授权内容已变更」：%q", state.Reason)
	}
	// 原内容没动时仍判已授权：摘要只认内容，不认时间。
	same := authTestVersion("1.0.3", base)
	if got := ADAuthorizationOf("fee", []Version{same}, []ADAuthorization{grant}, nil); !got.Authorized {
		t.Fatalf("内容一致时应判已授权：%+v", got)
	}
}

// TestADAuthorizationLegacyMigration：没有任何授权事实的旧单元按已确认即已授权处理，
// 且带 legacy 标记；一旦出现任何授权/撤销事实就严格按新口径。
func TestADAuthorizationLegacyMigration(t *testing.T) {
	v := authTestVersion("1.0.1", cleanDesign())
	st := ADAuthorizationOf("fee", []Version{v}, nil, nil)
	if !st.Authorized || !st.Legacy || st.Source != ADAuthorizationSourceLegacy {
		t.Fatalf("旧单元应走迁移口径：%+v", st)
	}
	// 未确认的旧单元不享受迁移：以前也不能生成。
	unconfirmed := Version{T: AD, V: "1.0.1", Structured: &ADContract{}}
	if st := ADAuthorizationOf("fee", []Version{unconfirmed}, nil, nil); st.Authorized ||
		st.Code != CodeADAuthorizationRequired {
		t.Fatalf("未确认的旧单元不该被当成已授权：%+v", st)
	}
	// 出现过一条撤销事实（即使指向不存在的授权）就进入严格口径。
	grant := grantOf(v, "ADG-fee-1")
	revoked := NewADAuthorizationRevocation("fee", grant, "PO", "12-18 11:00", ADRevokeReasonManual, false)
	st = ADAuthorizationOf("fee", []Version{v}, []ADAuthorization{grant}, []ADAuthorizationRevocation{revoked})
	if st.Authorized || st.Legacy {
		t.Fatalf("撤销之后按严格口径判未授权：%+v", st)
	}
	// 撤销之后再授权是新的 GrantID，恢复已授权。
	second := grantOf(v, "ADG-fee-2")
	st = ADAuthorizationOf("fee", []Version{v},
		[]ADAuthorization{grant, second}, []ADAuthorizationRevocation{revoked})
	if !st.Authorized || st.Auth == nil || st.Auth.GrantID != "ADG-fee-2" || st.Legacy {
		t.Fatalf("撤销后再授权应取新的 GrantID：%+v", st)
	}
}

// TestADAuthorizationLastGrantOnly 是 PR !233 复核缺陷一的用例：只有最近一条授权算数。
//
// 同一版可以连续授权多次（接口不拦）。撤销当前那条之后，**不能**回头把更早的授权
// 当成仍然有效——否则最常见的路径（授权、发现不对再授一次、然后撤销）里撤销失效。
func TestADAuthorizationLastGrantOnly(t *testing.T) {
	v := authTestVersion("1.0.1", cleanDesign())
	g1, g2 := grantOf(v, "ADG-fee-1"), grantOf(v, "ADG-fee-2")
	rev2 := NewADAuthorizationRevocation("fee", g2, "PO", "12-18 12:00", ADRevokeReasonManual, false)

	// 两次授权后，当前有效的是后一条。
	if got, ok := EffectiveADAuthorization([]ADAuthorization{g1, g2}, nil); !ok || got.GrantID != "ADG-fee-2" {
		t.Fatalf("后一次授权应取代前一次：%+v", got)
	}
	// 撤销后一条：不再有效，且不回头找更早的。
	got, ok := EffectiveADAuthorization([]ADAuthorization{g1, g2}, []ADAuthorizationRevocation{rev2})
	if ok {
		t.Fatalf("撤销最近一条授权之后不该回落到更早那条：%+v", got)
	}
	state := ADAuthorizationOf("fee", []Version{v}, []ADAuthorization{g1, g2},
		[]ADAuthorizationRevocation{rev2})
	if state.Authorized || state.Code != CodeADAuthorizationRequired {
		t.Fatalf("撤销之后应判未授权：%+v", state)
	}

	// 审计视图里两条都在：ADG-…-1 是 superseded（被 ADG-…-2 取代），ADG-…-2 是 revoked。
	hist := ADAuthorizationHistory([]ADAuthorization{g1, g2}, []ADAuthorizationRevocation{rev2})
	if len(hist) != 2 {
		t.Fatalf("授权历史应保留两条：%+v", hist)
	}
	if !hist[0].Superseded || hist[0].SupersededBy != "ADG-fee-2" || hist[0].Revoked {
		t.Fatalf("更早的授权应标 superseded 并记被谁取代：%+v", hist[0])
	}
	if hist[1].Superseded || !hist[1].Revoked || hist[1].Revocation.Reason != ADRevokeReasonManual {
		t.Fatalf("最近那条应标 revoked 并带原因：%+v", hist[1])
	}
	// 顺序按账本序号，不按字典序：ADG-…-10 排在 ADG-…-9 之后。
	ten := grantOf(v, "ADG-fee-10")
	nine := grantOf(v, "ADG-fee-9")
	ordered := ADAuthorizationHistory([]ADAuthorization{ten, nine}, nil)
	if ordered[0].GrantID != "ADG-fee-9" || ordered[1].GrantID != "ADG-fee-10" {
		t.Fatalf("审计顺序应按账本序号：%+v", ordered)
	}
}

// TestADAuthorizationCodesHaveNegativeCases：每个授权 code 都有一条负向用例，
// 断言 code 与对象路径（不是文案）。
func TestADAuthorizationCodesHaveNegativeCases(t *testing.T) {
	clean := authTestVersion("1.0.1", cleanDesign())
	blockedQ := cleanDesign()
	blockedQ.OpenQuestions = []ADOpenQuestion{{ID: "OQ-001", Question: "退费由谁审批？", BlocksAuthorization: true}}
	blockedC := StampADSchemaVersion(blockedQ)
	blockedC.Confirmed, blockedC.ConfirmedBy, blockedC.ConfirmedAt = true, "PO", "12-18 10:00"
	blockedV := Version{T: AD, V: "1.0.2", Structured: &blockedC}

	assertNegativeCases(t, []negCase{
		{
			name: "严格口径下没有有效授权", code: CodeADAuthorizationRequired, path: "authorization",
			issues: func() []DesignIssue {
				st := ADAuthorizationOf("fee", []Version{clean}, nil,
					[]ADAuthorizationRevocation{{Unit: "fee", GrantID: "ADG-fee-9", By: "PO", At: "12-18", Reason: "manual"}})
				return authStateIssues(st)
			}(),
		},
		{
			name: "授权内容已变更", code: CodeADAuthorizationContentChanged, path: "digest",
			issues: func() []DesignIssue {
				v := authTestVersion("1.0.1", cleanDesign())
				g := grantOf(v, "ADG-fee-1")
				changed := cleanDesign()
				changed.PBCs[0].Responsibility = "改过"
				st := ADAuthorizationOf("fee", []Version{authTestVersion("1.0.1", changed)}, []ADAuthorization{g}, nil)
				return authStateIssues(st)
			}(),
		},
		{
			name: "授权指向的版本不存在", code: CodeADAuthorizationVersionMissing, path: "adVersion",
			issues: func() []DesignIssue {
				v := authTestVersion("1.0.1", cleanDesign())
				g := grantOf(v, "ADG-fee-1")
				g.ADVersion = "9.9.9"
				other := authTestVersion("1.0.2", cleanDesign())
				st := ADAuthorizationOf("fee", []Version{other}, []ADAuthorization{g}, nil)
				return authStateIssues(st)
			}(),
		},
		{
			name: "被授权结构过不了授权闸", code: CodeADAuthorizationGateBlocked, path: "authorization.gate",
			issues: func() []DesignIssue {
				g := ADAuthorization{Unit: "fee", ADVersion: "1.0.2", GrantID: "ADG-fee-1",
					Digest: ADStructureDigest(NormalizeADContract(blockedC)), By: "PO", At: "12-18 10:05"}
				st := ADAuthorizationOf("fee", []Version{blockedV}, []ADAuthorization{g}, nil)
				if st.Code != CodeADAuthorizationGateBlocked {
					t.Fatalf("应判 AD_AUTHORIZATION_GATE_BLOCKED，实际 %+v", st)
				}
				return authStateIssues(st)
			}(),
		},
		{
			name: "未确认的结构不能授权", code: CodeADAuthorizationNotConfirmed, path: "ad.1.0.9.confirmed",
			issues: ValidateADAuthorizationTarget("fee", Version{T: AD, V: "1.0.9", Structured: &ADContract{}}),
		},
		{
			name: "没有结构的版本不能授权", code: CodeADAuthorizationVersionMissing, path: "ad.1.0.9",
			issues: ValidateADAuthorizationTarget("fee", Version{T: AD, V: "1.0.9"}),
		},
		{
			name: "授权缺少必要项", code: CodeADAuthorizationIncomplete, path: "by",
			issues: func() []DesignIssue {
				_, issues := NewADAuthorization("fee", clean, nil, "", "", "", "", 0)
				return issues
			}(),
		},
		{
			name: "撤销指向不存在的授权", code: CodeADAuthorizationGrantUnknown, path: "revocations.ADG-fee-404",
			issues: ADInvalidRevocations(nil,
				[]ADAuthorizationRevocation{{Unit: "fee", GrantID: "ADG-fee-404", By: "PO", At: "12-18", Reason: "manual"}}),
		},
		{
			name: "授权范围写法不合法", code: CodeADAuthorizationScopeInvalid, path: "scope",
			issues: func() []DesignIssue {
				v := authTestVersion("1.0.1", cleanDesign())
				_, issues := NewADAuthorization("fee", v, []string{"fee", "pbc:"}, "PO", "12-18 10:00", "", "", 0)
				return issues
			}(),
		},
	})
}

// TestADRollbackCopiesWithoutInheritingAuthorization：回退复制成新版本、不改历史、
// 不继承授权，并且按今天的规则重判（四条反证里的第四条）。
func TestADRollbackCopiesWithoutInheritingAuthorization(t *testing.T) {
	old := authTestVersion("1.0.1", cleanDesign())
	latest := authTestVersion("1.0.4", cleanDesign())
	latest.Structured.PBCs[0].Name = "验收（改过）"
	versions := []Version{old, latest}

	next, issues, ok := ADRollbackDraft("fee", versions, "1.0.1")
	if !ok || len(ADAuthorizationBlocking(issues)) != 0 {
		t.Fatalf("干净的历史版本应能回退：%+v", issues)
	}
	if next.PBCs[0].Name != "验收" {
		t.Fatalf("回退出来的内容应是被回退那一版的：%+v", next.PBCs[0])
	}
	// 历史版本一条不动。
	if versions[0].Structured.PBCs[0].Name != "验收" || versions[1].Structured.PBCs[0].Name != "验收（改过）" {
		t.Fatal("回退不能改历史版本")
	}
	// 回退出来的结构没有归属版本，也就没有任何授权对它成立：
	// 用一个已授权的旧版本来读，回退出来的这一版仍是未授权。
	v5 := Version{T: AD, V: "1.0.5", Structured: &next}
	grant := grantOf(old, "ADG-fee-1")
	st := ADAuthorizationFor("fee", v5, []Version{old, latest, v5}, []ADAuthorization{grant}, nil)
	if st.Authorized {
		t.Fatalf("回退出来的新版本不能继承授权：%+v", st)
	}

	// 历史版本当年确认过、但现在过不了授权闸：回退必须如实拒绝。
	bad := authTestVersion("1.0.2", cleanDesign())
	bad.Structured.OpenQuestions = []ADOpenQuestion{{ID: "OQ-001", Question: "退费由谁审批？", BlocksAuthorization: true}}
	_, issues, ok = ADRollbackDraft("fee", []Version{bad, latest}, "1.0.2")
	if !ok {
		t.Fatal("目标版本存在时应能给出诊断")
	}
	blocking := ADAuthorizationBlocking(issues)
	if len(blocking) == 0 {
		t.Fatal("按今天的规则过不了授权闸的历史版本不能被回退")
	}
	found := false
	for _, i := range blocking {
		if i.Code == CodeOpenQuestionBlocks {
			found = true
		}
	}
	if !found {
		t.Fatalf("诊断要点名是那条待确认问题：%+v", blocking)
	}
	// 目标版本不存在：给版本缺失的诊断，不臆造。
	if _, issues, ok := ADRollbackDraft("fee", versions, "9.9.9"); ok || len(issues) == 0 ||
		issues[0].Code != CodeADAuthorizationVersionMissing {
		t.Fatalf("不存在的目标版本应判 AD_AUTHORIZATION_VERSION_MISSING：%+v", issues)
	}
}

// TestADRevocationForContentChange：只有「当前有有效授权且内容变了」才自动撤销；
// 没有授权事实的旧单元不撤（迁移口径自己会重判）。
func TestADRevocationForContentChange(t *testing.T) {
	v := authTestVersion("1.0.1", cleanDesign())
	grant := grantOf(v, "ADG-fee-1")
	st := ADAuthorizationOf("fee", []Version{v}, []ADAuthorization{grant}, nil)
	same := st.Digest
	if rev := ADRevocationForContentChange(&st, same, "PO", "12-18 11:00", ADRevokeReasonContentChanged, true); rev != nil {
		t.Fatalf("内容没变不该自动撤销：%+v", rev)
	}
	rev := ADRevocationForContentChange(&st, "sha256:changed", "PA", "12-18 11:00", ADRevokeReasonContentChanged, true)
	if rev == nil || rev.GrantID != "ADG-fee-1" || rev.Reason != ADRevokeReasonContentChanged ||
		rev.By != "PA" || !rev.Auto {
		t.Fatalf("内容变了应自动撤销并记录 who/when/reason：%+v", rev)
	}
	// 回退：内容即便与授权摘要相同也要撤——回退不继承授权。
	rollback := ADRevocationForContentChange(&st, same, "PO", "12-18 11:00", ADRevokeReasonRollback, true)
	if rollback == nil || rollback.Reason != ADRevokeReasonRollback {
		t.Fatalf("回退必须撤销当前授权：%+v", rollback)
	}
	// 迁移口径（旧单元、没有授权事实）一旦内容被改也要撤：撤销指向合成的
	// ADG-<unit>-legacy，这个单元从此进入严格口径，必须重新授权。
	legacy := ADAuthorizationOf("fee", []Version{v}, nil, nil)
	rev = ADRevocationForContentChange(&legacy, "sha256:x", "PO", "12-18", ADRevokeReasonContentChanged, true)
	if rev == nil || rev.GrantID != ADLegacyGrantID("fee") {
		t.Fatalf("迁移口径内容变了要撤掉旧口径：%+v", rev)
	}
	// 内容没变时不撤：重新抽取同一份正文不该把旧单元的生成能力掐掉。
	if rev := ADRevocationForContentChange(&legacy, legacy.Digest, "PO", "12-18",
		ADRevokeReasonContentChanged, true); rev != nil {
		t.Fatalf("内容没变不该撤销：%+v", rev)
	}
}

// TestContractRefCarriesAuthorization：构建锁定的是授权快照——
// 引用上记 GrantID、摘要与范围，且版本固定为授权那一版。
func TestContractRefCarriesAuthorization(t *testing.T) {
	v := authTestVersion("1.0.3", cleanDesign())
	grant := grantOf(v, "ADG-fee-1")
	grant.Scope = []string{"pbc:fee"}
	c, _ := ConfirmedADContract("fee", v)
	st := ADAuthorizationOf("fee", []Version{v}, []ADAuthorization{grant}, nil)
	ref := ContractRefWithAuthorization("fee", c, v.V, &st)
	if ref == nil || ref.GrantID != "ADG-fee-1" || ref.Digest != st.Digest || len(ref.Scope) != 1 {
		t.Fatalf("引用要带授权信息：%+v", ref)
	}
	if !strings.Contains(ref.Chain(), "ADG-fee-1") {
		t.Fatalf("追溯链要能读出授权：%s", ref.Chain())
	}
	// 没有授权结论时字段全空：老账本字节不变。
	plain := ContractRefWithAuthorization("fee", c, v.V, nil)
	raw, _ := json.Marshal(plain)
	for _, key := range []string{"grantId", "digest", "scope", "legacy"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("没有授权时不该写出 %s：%s", key, raw)
		}
	}
	// 迁移口径：授权结论是 legacy，引用上注明来源而不是编一个 GrantID。
	legacyState := ADAuthorizationOf("fee", []Version{v}, nil, nil)
	legacyRef := ContractRefWithAuthorization("fee", c, v.V, &legacyState)
	if legacyRef.GrantID != "" || !legacyRef.Legacy {
		t.Fatalf("迁移口径应标记 legacy 而不是给 GrantID：%+v", legacyRef)
	}
	if !strings.Contains(legacyRef.Chain(), "迁移口径") {
		t.Fatalf("追溯链要说清迁移口径：%s", legacyRef.Chain())
	}
}

// TestADAuthorizationForOnlyBacksTheAuthorizedVersion：页面按版本问「这一版授权了吗」，
// 有授权在别的版本上时，这一版仍判未授权——构建按版本取，页面按版本说。
func TestADAuthorizationForOnlyBacksTheAuthorizedVersion(t *testing.T) {
	authorized := authTestVersion("1.0.1", cleanDesign())
	newer := authTestVersion("1.0.2", cleanDesign())
	newer.Structured.PBCs[0].Name = "验收（新）"
	grant := grantOf(authorized, "ADG-fee-1")
	// 严格口径：授权在 1.0.1，看 1.0.2 时应判未授权并点名授权在别的版本。
	st := ADAuthorizationFor("fee", newer, []Version{authorized, newer}, []ADAuthorization{grant}, nil)
	if st.Authorized || st.Code != CodeADAuthorizationRequired ||
		!strings.Contains(st.Reason, "1.0.1") {
		t.Fatalf("未被授权的版本不能借别的版本的授权：%+v", st)
	}
	if got := ADAuthorizationFor("fee", authorized, []Version{authorized, newer}, []ADAuthorization{grant}, nil); !got.Authorized {
		t.Fatalf("被授权的那一版应判已授权：%+v", got)
	}
}

// TestADAuthorizationNormalizesAndValidates：构造授权时摘要由服务端算，
// 范围去重排序，必要项缺失时如实拒绝。
func TestADAuthorizationNormalizesAndValidates(t *testing.T) {
	v := authTestVersion("1.0.1", cleanDesign())
	g, issues := NewADAuthorization("fee", v, []string{" pbc:fee ", "pbc:fee"}, "PO", "12-18 10:00", "m", "s", 3)
	if len(issues) != 0 {
		t.Fatalf("干净的授权不该有诊断：%+v", issues)
	}
	if g.GrantID != "ADG-fee-4" || len(g.Scope) != 1 || g.Scope[0] != "pbc:fee" {
		t.Fatalf("GrantID 按已有条数递增、范围去重：%+v", g)
	}
	if g.Digest != ADStructureDigest(NormalizeADContract(*v.Structured)) {
		t.Fatalf("摘要必须由服务端按结构算：%+v", g)
	}
	// 未确认的版本不能构造出授权。
	if _, issues := NewADAuthorization("fee", Version{T: AD, V: "1.0.2", Structured: &ADContract{}},
		nil, "PO", "12-18 10:00", "", "", 0); len(issues) == 0 {
		t.Fatal("未确认的版本不能授权")
	}
	// 撤销指向的 GrantID 必须来自授权事实本身。
	rev := NewADAuthorizationRevocation("fee", g, "PA", "12-18 11:00", ADRevokeReasonManual, false)
	if rev.GrantID != g.GrantID || rev.ADVersion != "1.0.1" || rev.Auto {
		t.Fatalf("撤销应复制被撤授权的位置信息：%+v", rev)
	}
}
