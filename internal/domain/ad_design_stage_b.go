package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Stage B（宏观战略层）确定性覆盖锚点与规范化后处理（Gitee #IL6J17）。
//
// 目标：把「从 BRD 提取业务域、核心概念候选、角色/需求/场景」与「规范化 Stage B 产出顺序与去重」
// 全部沉淀为纯确定性函数，减少轻量/Flash 模型自由发挥导致的跨次/跨模型结构漂移。

// StageBDomainAnchor 描述 BRD 中声明的一个业务域/PBC 锚点。
type StageBDomainAnchor struct {
	ID              string
	Name            string
	Responsibility  string
	Boundary        string
	SubCapabilities []string
	Locked          bool
}

// StageBCoverageAnchors 是注入 Stage B Prompt 的确定性覆盖锚点清单。
type StageBCoverageAnchors struct {
	BusinessDomains []StageBDomainAnchor
	CoreEntities    []string
	Actors          []string
	Requirements    []string
	Scenarios       []string
}

var (
	stageBHeadingNumRe  = regexp.MustCompile(`^(?:#{1,4}\s*)?(?:\d+(?:\.\d+)*|[一二三四五六七八九十]+[、.．]|§\s*\d+)\s*`)
	stageBBoldTermRe    = regexp.MustCompile(`\*\*([^*\n]{2,18})\*\*`)
	stageBQuotedTermRe  = regexp.MustCompile(`[「《]([^」》\n]{2,16})[」》]`)
	stageBDomainNameRe  = regexp.MustCompile(`^([^：:（(—\-]{2,18})(?:[：:（(—\-]|$)`)
	stageBSubCapSplitRe = regexp.MustCompile(`[、，,；;与及和/]+`)
	stageBEntityHintRe  = regexp.MustCompile(`[\p{Han}A-Za-z0-9]{1,8}(?:台账|工单|告警|巡检计划|巡检|合同|账单|凭证|计量表|计量|抄表|能耗|碳核算|设备|空间|备件|特种设备|作业许可|隐患|事故|承包商|租户|物模型|质量码|规则|报表|策略|分摊|能效|档案|资产|目录|清单|记录|协议|指标|阈值|回访|服务级别|SLA|组织|角色|权限|审计|行业包|事件)`)
)

// ExtractStageBCoverageAnchors 从 BRD 原文与 Stage A 业务事实中确定性抽取 Stage B 覆盖锚点。
//
// 纯函数：不读时钟、不遍历无序 map、同一输入逐字节恒等。
func ExtractStageBCoverageAnchors(brdText string, base ADContract) StageBCoverageAnchors {
	out := StageBCoverageAnchors{}

	// 1) 业务域清单：优先采用 Stage A 已解析的 BRD 锁定 PBC 边界（顺序与 ID 完全固定），
	//    否则从 BRD 正文中的业务域/能力域章节按出现顺序确定性提取。
	if len(base.PBCs) > 0 {
		for i, p := range base.PBCs {
			id := strings.TrimSpace(p.ID)
			if id == "" {
				id = ADStableID(ADPrefixPBC, i+1)
			}
			name := strings.TrimSpace(p.Name)
			resp := strings.TrimSpace(p.Responsibility)
			out.BusinessDomains = append(out.BusinessDomains, StageBDomainAnchor{
				ID:              id,
				Name:            name,
				Responsibility:  resp,
				Boundary:        strings.TrimSpace(p.Boundary),
				SubCapabilities: splitStageBSubCapabilities(resp),
				Locked:          adIsLockedBRDPBC(p),
			})
		}
	} else if strings.TrimSpace(brdText) != "" {
		out.BusinessDomains = extractBRDBusinessDomains(brdText)
	}

	// 2) 核心业务对象/概念候选（按首次出现顺序去重，避免轻量模型漏掉半数核心概念）。
	out.CoreEntities = extractStageBCoreEntities(brdText, base, out.BusinessDomains)

	// 3) Stage A 已归一的参与方、需求、场景（按序编号）。
	for _, a := range base.Actors {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			continue
		}
		entry := strings.TrimSpace(a.ID) + " " + name
		if k := strings.TrimSpace(a.Kind); k != "" {
			entry += "（" + k + "）"
		}
		out.Actors = append(out.Actors, strings.TrimSpace(entry))
	}
	for _, r := range base.Requirements {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = stageBShortPhrase(r.Text, 24)
		}
		if title == "" {
			continue
		}
		out.Requirements = append(out.Requirements, strings.TrimSpace(strings.TrimSpace(r.ID)+" "+title))
	}
	for _, s := range base.Scenarios {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			name = stageBShortPhrase(s.Goal, 24)
		}
		if name == "" {
			continue
		}
		out.Scenarios = append(out.Scenarios, strings.TrimSpace(strings.TrimSpace(s.ID)+" "+name))
	}
	return out
}

func splitStageBSubCapabilities(resp string) []string {
	s := strings.TrimSpace(resp)
	for _, prefix := range []string{"负责", "承载", "提供", "管理", "涵盖", "覆盖", "支持"} {
		s = strings.TrimPrefix(s, prefix)
	}
	parts := stageBSubCapSplitRe.Split(s, -1)
	seen := map[string]bool{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(strings.Trim(p, "。；;，,：:"))
		n := utf8.RuneCountInString(p)
		if n < 2 || n > 18 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func extractBRDBusinessDomains(brdText string) []StageBDomainAnchor {
	lines := strings.Split(strings.ReplaceAll(brdText, "\r\n", "\n"), "\n")
	inDomainSec := false
	seen := map[string]bool{}
	var out []StageBDomainAnchor
	addDomain := func(name, resp string) {
		name = strings.TrimSpace(strings.Trim(name, "*`# "))
		n := utf8.RuneCountInString(name)
		if n < 2 || n > 20 || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, StageBDomainAnchor{
			ID:              ADStableID(ADPrefixPBC, len(out)+1),
			Name:            name,
			Responsibility:  strings.TrimSpace(resp),
			SubCapabilities: splitStageBSubCapabilities(resp),
		})
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			title := strings.TrimSpace(strings.TrimLeft(line, "#"))
			if strings.Contains(title, "业务域") || strings.Contains(title, "能力域") ||
				strings.Contains(title, "PBC") || strings.Contains(title, "核心域") ||
				strings.Contains(title, "领域划分") {
				inDomainSec = true
			} else if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ") {
				inDomainSec = false
			}
			continue
		}
		if !inDomainSec {
			continue
		}
		// 表格行：| 编号/域名 | 职责 | ...
		if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
			if strings.Contains(line, "---") {
				continue
			}
			cells := strings.Split(strings.Trim(line, "|"), "|")
			clean := make([]string, 0, len(cells))
			for _, c := range cells {
				clean = append(clean, strings.TrimSpace(c))
			}
			if len(clean) >= 2 {
				h0 := clean[0]
				if strings.Contains(h0, "编号") || strings.Contains(h0, "名称") || strings.Contains(h0, "业务域") {
					continue
				}
				if strings.HasPrefix(strings.ToUpper(h0), "PBC-") && len(clean) >= 3 {
					addDomain(clean[1], clean[2])
				} else {
					addDomain(clean[0], clean[1])
				}
			}
			continue
		}
		// 列表项：- 设备与运行域：负责...
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			item := strings.TrimSpace(line[2:])
			item = stageBHeadingNumRe.ReplaceAllString(item, "")
			if idx := strings.IndexAny(item, "：:"); idx > 0 {
				addDomain(item[:idx], item[idx+1:])
			} else if m := stageBDomainNameRe.FindStringSubmatch(item); len(m) > 1 && strings.HasSuffix(strings.TrimSpace(m[1]), "域") {
				addDomain(m[1], item)
			}
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func extractStageBCoreEntities(brdText string, base ADContract, domains []StageBDomainAnchor) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 48)
	stop := map[string]bool{
		"业务域": true, "核心职责": true, "业务需求": true, "业务规则": true, "业务场景": true,
		"系统": true, "平台": true, "能力域": true, "产品能力域": true, "待确认": true,
		"范围外": true, "非范围": true, "术语表": true, "全部": true, "默认": true,
	}
	add := func(term string) {
		term = strings.TrimSpace(strings.Trim(term, "*`「」《》()（）·•，,。；;：:- "))
		// 去掉常见动词前缀，收敛成核心业务名词。
		for _, pfx := range []string{"负责", "支持", "提供", "维护", "管理", "查看", "查询", "创建", "提交", "审核", "审批", "记录", "生成", "计算", "配置", "接入"} {
			if strings.HasPrefix(term, pfx) && utf8.RuneCountInString(term) > utf8.RuneCountInString(pfx)+1 {
				term = strings.TrimPrefix(term, pfx)
				break
			}
		}
		n := utf8.RuneCountInString(term)
		if n < 2 || n > 14 || stop[term] || seen[term] {
			return
		}
		seen[term] = true
		out = append(out, term)
	}

	// 1) BRD 术语表条目（最高确定性业务名词来源）。
	if strings.TrimSpace(brdText) != "" {
		lines := strings.Split(strings.ReplaceAll(brdText, "\r\n", "\n"), "\n")
		inGlossary := false
		for _, raw := range lines {
			line := strings.TrimSpace(raw)
			if strings.HasPrefix(line, "#") {
				title := strings.TrimSpace(strings.TrimLeft(line, "#"))
				inGlossary = strings.Contains(title, "术语") || strings.Contains(title, "名词") || strings.Contains(title, "概念")
				continue
			}
			if inGlossary && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")) {
				item := strings.TrimSpace(line[2:])
				if idx := strings.IndexAny(item, "：:"); idx > 0 {
					add(item[:idx])
				}
			}
		}
	}

	// 2) PBC 子能力短语。
	for _, d := range domains {
		for _, capName := range d.SubCapabilities {
			add(capName)
		}
	}

	// 3) 需求、场景、业务规则及 BRD 中的高频核心业务实体词。
	scanText := func(s string) {
		for _, m := range stageBBoldTermRe.FindAllStringSubmatch(s, -1) {
			if len(m) > 1 && utf8.RuneCountInString(strings.TrimSpace(m[1])) <= 10 {
				add(m[1])
			}
		}
		for _, m := range stageBQuotedTermRe.FindAllStringSubmatch(s, -1) {
			if len(m) > 1 && utf8.RuneCountInString(strings.TrimSpace(m[1])) <= 10 {
				add(m[1])
			}
		}
		for _, hit := range stageBEntityHintRe.FindAllString(s, -1) {
			add(hit)
		}
	}
	for _, r := range base.Requirements {
		scanText(r.Title + " " + r.Text)
	}
	for _, sc := range base.Scenarios {
		scanText(sc.Name + " " + sc.Goal)
	}
	for _, br := range base.BusinessRules {
		scanText(br.Statement)
	}
	if strings.TrimSpace(brdText) != "" {
		scanText(brdText)
	}

	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

func stageBShortPhrase(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(rs[:maxRunes])) + "…"
}

// RenderStageBCoverageAnchors 将确定性覆盖锚点渲染成按序编号清单，注入 Stage B Prompt。
func RenderStageBCoverageAnchors(anchors StageBCoverageAnchors) string {
	if len(anchors.BusinessDomains) == 0 && len(anchors.CoreEntities) == 0 &&
		len(anchors.Actors) == 0 && len(anchors.Requirements) == 0 && len(anchors.Scenarios) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n【Stage B 确定性覆盖锚点清单（按 BRD 与阶段 A 顺序固定编号，必须逐项覆盖）】\n")
	if len(anchors.BusinessDomains) > 0 {
		b.WriteString("1. 既定业务域 / PBC 锚点（严格按此顺序一一映射 PBC-001..PBC-00N，并为每个 PBC 按子能力拆分 1–2 个限界上下文）：\n")
		for i, d := range anchors.BusinessDomains {
			lockTag := ""
			if d.Locked {
				lockTag = " [BRD已锁定]"
			}
			fmt.Fprintf(&b, "   %d) %s 《%s》%s", i+1, d.ID, d.Name, lockTag)
			if d.Responsibility != "" {
				fmt.Fprintf(&b, " — 职责：%s", d.Responsibility)
			}
			if len(d.SubCapabilities) > 0 {
				fmt.Fprintf(&b, "（子能力：%s）", strings.Join(d.SubCapabilities, " / "))
			}
			b.WriteString("\n")
		}
	}
	if len(anchors.CoreEntities) > 0 {
		b.WriteString("2. 核心业务对象与概念候选（请尽量完整沉淀到 concepts 并建立 conceptRelations，不得随意省略）：\n   ")
		numbered := make([]string, 0, len(anchors.CoreEntities))
		for i, e := range anchors.CoreEntities {
			numbered = append(numbered, fmt.Sprintf("%d.%s", i+1, e))
		}
		b.WriteString(strings.Join(numbered, "、"))
		b.WriteString("\n")
	}
	if len(anchors.Actors) > 0 {
		b.WriteString("3. 阶段 A 参与方与外部系统清单（")
		fmt.Fprintf(&b, "%d 项）：\n   ", len(anchors.Actors))
		b.WriteString(strings.Join(anchors.Actors, "、"))
		b.WriteString("\n")
	}
	if len(anchors.Requirements) > 0 {
		b.WriteString("4. 阶段 A 需求清单（")
		fmt.Fprintf(&b, "%d 项，须被子域与概念覆盖）：\n   ", len(anchors.Requirements))
		b.WriteString(strings.Join(anchors.Requirements, "；"))
		b.WriteString("\n")
	}
	if len(anchors.Scenarios) > 0 {
		b.WriteString("5. 阶段 A 业务场景清单（")
		fmt.Fprintf(&b, "%d 项，须体现跨上下文协作映射）：\n   ", len(anchors.Scenarios))
		b.WriteString(strings.Join(anchors.Scenarios, "；"))
		b.WriteString("\n")
	}
	b.WriteString("【覆盖锚点清单结束】\n")
	return b.String()
}

// NormalizeStageBContract 对 Stage B 战略产出执行确定性规范化后处理：
//   - 按 BRD 业务域/锁定 PBC 顺序稳定排列 PBC，去重并排序 dependsOnPbcIds；
//   - 对领域/子域/限界上下文按稳定数字序号排序并去除重复 ID；
//   - 规范化上下文映射 kind、剔除自环与重复映射、按 (fromContextId, toContextId, kind) 稳定排序；
//   - 合并同上下文内同名重复概念（同步回写 conceptRelations 引用）、按确定性顺序排列概念与关系。
func NormalizeStageBContract(base, merged ADContract) ADContract {
	out := merged

	// 1) PBC：若有 BRD 锁定顺序则严格保序，否则按 ID 稳定数字序；去重排序 dependsOnPbcIds。
	lockedOrder := map[string]int{}
	for i, bp := range base.PBCs {
		if id := strings.TrimSpace(bp.ID); id != "" {
			lockedOrder[id] = i
		}
	}
	if len(out.PBCs) > 0 {
		seenPBC := map[string]bool{}
		cleanPBCs := make([]ADPBC, 0, len(out.PBCs))
		for _, p := range out.PBCs {
			p.ID = strings.TrimSpace(p.ID)
			p.Name = strings.TrimSpace(p.Name)
			p.ContextID = strings.TrimSpace(p.ContextID)
			if p.ID != "" && seenPBC[p.ID] {
				continue
			}
			if p.ID != "" {
				seenPBC[p.ID] = true
			}
			if len(p.DependsOnPBCIDs) > 0 {
				depSeen := map[string]bool{}
				deps := make([]string, 0, len(p.DependsOnPBCIDs))
				for _, d := range p.DependsOnPBCIDs {
					d = strings.TrimSpace(d)
					if d == "" || d == p.ID || depSeen[d] {
						continue
					}
					depSeen[d] = true
					deps = append(deps, d)
				}
				sort.Slice(deps, func(i, j int) bool { return compareStableID(deps[i], deps[j]) < 0 })
				p.DependsOnPBCIDs = deps
			}
			cleanPBCs = append(cleanPBCs, p)
		}
		sort.SliceStable(cleanPBCs, func(i, j int) bool {
			li, okI := lockedOrder[cleanPBCs[i].ID]
			lj, okJ := lockedOrder[cleanPBCs[j].ID]
			if okI && okJ && li != lj {
				return li < lj
			}
			if okI != okJ {
				return okI
			}
			return compareStableID(cleanPBCs[i].ID, cleanPBCs[j].ID) < 0
		})
		out.PBCs = cleanPBCs
	}

	// 2) Domains / Subdomains / BoundedContexts：去重 ID 并按稳定数字序号排序。
	if len(out.Domains) > 0 {
		seen := map[string]bool{}
		clean := make([]ADDomain, 0, len(out.Domains))
		for _, d := range out.Domains {
			d.ID = strings.TrimSpace(d.ID)
			d.Name = strings.TrimSpace(d.Name)
			if d.ID != "" && seen[d.ID] {
				continue
			}
			if d.ID != "" {
				seen[d.ID] = true
			}
			clean = append(clean, d)
		}
		sort.SliceStable(clean, func(i, j int) bool { return compareStableID(clean[i].ID, clean[j].ID) < 0 })
		out.Domains = clean
	}
	if len(out.Subdomains) > 0 {
		seen := map[string]bool{}
		clean := make([]ADSubdomain, 0, len(out.Subdomains))
		for _, s := range out.Subdomains {
			s.ID = strings.TrimSpace(s.ID)
			s.Name = strings.TrimSpace(s.Name)
			s.DomainID = strings.TrimSpace(s.DomainID)
			s.Kind = strings.ToLower(strings.TrimSpace(s.Kind))
			if s.ID != "" && seen[s.ID] {
				continue
			}
			if s.ID != "" {
				seen[s.ID] = true
			}
			clean = append(clean, s)
		}
		sort.SliceStable(clean, func(i, j int) bool { return compareStableID(clean[i].ID, clean[j].ID) < 0 })
		out.Subdomains = clean
	}
	if len(out.BoundedContexts) > 0 {
		seen := map[string]bool{}
		clean := make([]ADBoundedContext, 0, len(out.BoundedContexts))
		for _, bc := range out.BoundedContexts {
			bc.ID = strings.TrimSpace(bc.ID)
			bc.Name = strings.TrimSpace(bc.Name)
			bc.SubdomainID = strings.TrimSpace(bc.SubdomainID)
			if bc.ID != "" && seen[bc.ID] {
				continue
			}
			if bc.ID != "" {
				seen[bc.ID] = true
			}
			clean = append(clean, bc)
		}
		sort.SliceStable(clean, func(i, j int) bool { return compareStableID(clean[i].ID, clean[j].ID) < 0 })
		out.BoundedContexts = clean
	}

	// 3) ContextMappings：规范化 kind、剔除自环与重复项、确定性排序。
	if len(out.ContextMappings) > 0 {
		seen := map[string]bool{}
		clean := make([]ADContextMapping, 0, len(out.ContextMappings))
		for _, m := range out.ContextMappings {
			m.ID = strings.TrimSpace(m.ID)
			m.FromContextID = strings.TrimSpace(m.FromContextID)
			m.ToContextID = strings.TrimSpace(m.ToContextID)
			m.Kind = normalizeContextMappingKind(m.Kind)
			if m.FromContextID == "" || m.ToContextID == "" || m.FromContextID == m.ToContextID {
				continue
			}
			k := m.FromContextID + "\x00" + m.ToContextID + "\x00" + m.Kind
			if seen[k] {
				continue
			}
			seen[k] = true
			clean = append(clean, m)
		}
		sort.SliceStable(clean, func(i, j int) bool {
			if c := compareStableID(clean[i].FromContextID, clean[j].FromContextID); c != 0 {
				return c < 0
			}
			if c := compareStableID(clean[i].ToContextID, clean[j].ToContextID); c != 0 {
				return c < 0
			}
			if clean[i].Kind != clean[j].Kind {
				return clean[i].Kind < clean[j].Kind
			}
			return compareStableID(clean[i].ID, clean[j].ID) < 0
		})
		out.ContextMappings = clean
	}

	// 4) Concepts：去重同上下文同名重复概念并保留完整引用映射，再按 (contextId, id) 稳定排序。
	aliasConceptID := map[string]string{}
	if len(out.Concepts) > 0 {
		byID := map[string]bool{}
		byNameCtx := map[string]int{}
		clean := make([]ADConcept, 0, len(out.Concepts))
		for _, c := range out.Concepts {
			c.ID = strings.TrimSpace(c.ID)
			c.Name = strings.TrimSpace(c.Name)
			c.Definition = strings.TrimSpace(c.Definition)
			c.Color = strings.ToLower(strings.TrimSpace(c.Color))
			c.DomainID = strings.TrimSpace(c.DomainID)
			c.ContextID = strings.TrimSpace(c.ContextID)
			if c.ID != "" && byID[c.ID] {
				continue
			}
			nameKey := strings.ToLower(c.Name) + "\x00" + c.ContextID
			if c.Name != "" {
				if idx, dup := byNameCtx[nameKey]; dup {
					if c.ID != "" && clean[idx].ID != "" {
						aliasConceptID[c.ID] = clean[idx].ID
					}
					if clean[idx].Definition == "" && c.Definition != "" {
						clean[idx].Definition = c.Definition
					}
					if clean[idx].Color == "" && c.Color != "" {
						clean[idx].Color = c.Color
					}
					continue
				}
				byNameCtx[nameKey] = len(clean)
			}
			if c.ID != "" {
				byID[c.ID] = true
			}
			clean = append(clean, c)
		}
		sort.SliceStable(clean, func(i, j int) bool {
			if c := compareStableID(clean[i].ContextID, clean[j].ContextID); c != 0 {
				return c < 0
			}
			if c := compareStableID(clean[i].ID, clean[j].ID); c != 0 {
				return c < 0
			}
			return clean[i].Name < clean[j].Name
		})
		out.Concepts = clean
	}

	// 5) ConceptRelations：回写合并概念 ID、剔除自环与重复关系、确定性排序。
	if len(out.ConceptRelations) > 0 {
		seen := map[string]bool{}
		clean := make([]ADConceptRelation, 0, len(out.ConceptRelations))
		for _, r := range out.ConceptRelations {
			r.ID = strings.TrimSpace(r.ID)
			r.FromConceptID = strings.TrimSpace(r.FromConceptID)
			r.ToConceptID = strings.TrimSpace(r.ToConceptID)
			r.Kind = strings.TrimSpace(r.Kind)
			r.CnLabel = strings.TrimSpace(r.CnLabel)
			if mapped, ok := aliasConceptID[r.FromConceptID]; ok {
				r.FromConceptID = mapped
			}
			if mapped, ok := aliasConceptID[r.ToConceptID]; ok {
				r.ToConceptID = mapped
			}
			if r.FromConceptID == "" || r.ToConceptID == "" || r.FromConceptID == r.ToConceptID {
				continue
			}
			k := r.FromConceptID + "\x00" + r.ToConceptID + "\x00" + strings.ToLower(r.Kind) + "\x00" + r.CnLabel
			if seen[k] {
				continue
			}
			seen[k] = true
			clean = append(clean, r)
		}
		sort.SliceStable(clean, func(i, j int) bool {
			if c := compareStableID(clean[i].FromConceptID, clean[j].FromConceptID); c != 0 {
				return c < 0
			}
			if c := compareStableID(clean[i].ToConceptID, clean[j].ToConceptID); c != 0 {
				return c < 0
			}
			if clean[i].Kind != clean[j].Kind {
				return clean[i].Kind < clean[j].Kind
			}
			return compareStableID(clean[i].ID, clean[j].ID) < 0
		})
		out.ConceptRelations = clean
	}

	return out
}

func normalizeContextMappingKind(kind string) string {
	raw := strings.TrimSpace(kind)
	if raw == "" {
		return ""
	}
	norm := strings.ToLower(strings.NewReplacer("-", "_", " ", "_").Replace(raw))
	switch norm {
	case "customer_supplier", "customer/supplier", "cs", "客户/供应方", "客户供应方":
		return "customer_supplier"
	case "conformist", "cf", "遵奉者":
		return "conformist"
	case "acl", "anti_corruption_layer", "anticorruptionlayer", "防腐层":
		return "acl"
	case "open_host", "open_host_service", "ohs", "开放主机":
		return "open_host"
	case "published_language", "pl", "发布语言":
		return "published_language"
	case "shared_kernel", "sk", "共享内核":
		return "shared_kernel"
	case "partnership", "合作关系":
		return "partnership"
	case "separate_ways", "各行其道":
		return "separate_ways"
	default:
		return raw
	}
}

// compareStableID 按「前缀字典序 + 数值序号」比较稳定 ID（PBC-002 < PBC-010）。
func compareStableID(a, b string) int {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return 0
	}
	pa, na, okA := splitStableID(a)
	pb, nb, okB := splitStableID(b)
	if okA && okB && pa == pb {
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
	}
	if a < b {
		return -1
	}
	return 1
}

func splitStableID(id string) (prefix string, num int, ok bool) {
	idx := strings.LastIndex(id, "-")
	if idx <= 0 || idx+1 >= len(id) {
		return "", 0, false
	}
	n, err := strconv.Atoi(id[idx+1:])
	if err != nil {
		return "", 0, false
	}
	return id[:idx], n, true
}

var modelDatedSuffixRe = regexp.MustCompile(`-(?:20\d{2}(?:-?\d{2}){2}|v\d+(?:\.\d+)*|latest)$`)

// IsModelFallbackMismatch 判断实际执行的模型名是否偏离了配置的期望模型（例如从 deepseek-v4.1-flash 降级为 deepseek-flash）。
// 忽略大小写、首尾空白以及网关常见的日期快照后缀（如 gpt-4o -> gpt-4o-2024-08-06），避免误报。
func IsModelFallbackMismatch(configured, actual string) bool {
	c := strings.ToLower(strings.TrimSpace(configured))
	a := strings.ToLower(strings.TrimSpace(actual))
	if c == "" || a == "" || c == a {
		return false
	}
	if strings.HasPrefix(a, c+"-") && modelDatedSuffixRe.MatchString(a[len(c):]) {
		return false
	}
	if strings.HasPrefix(c, a+"-") && modelDatedSuffixRe.MatchString(c[len(a):]) {
		return false
	}
	return true
}
