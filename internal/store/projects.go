package store

import (
	"encoding/json"
	"fmt"
)

// 本文件是 v2.7 新增的一层：工作空间 → 项目。
//
// 上一版只有一个写死的项目，所有交付单元都挂在它下面。现在项目是
// 一等公民：可以新建、可以加入已有的、可以不归入任何工作空间。
// 和别的资产一样，它落在账本里（projects 日志），投影是纯函数。
//
// 一层关系：
//
//	工作空间（文件夹，只做归集）
//	  └─ 项目（一份 BRD + 多个交付单元）
//	       └─ 交付单元（PBC / Agent / 组合）
//
// 工作空间不产生制品；BRD 与交付单元永远挂在项目上。

// Workspace 是一个工作空间。
type Workspace struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Use    string `json:"use,omitempty"` // org（按客户/园区）| team（按团队）
	Shared bool   `json:"shared,omitempty"`
	// Private 标记私有工作空间：仅已登记的人类成员可访问其内项目；旧空间缺省 false，保持公开兼容（#IL2RJE）。
	Private bool `json:"private,omitempty"`
	// Members 记录该工作空间的团队成员（人与 Agent），由 workspace.member.* 事实重放得出（#IL2RJE）。
	Members []WorkspaceMember `json:"members,omitempty"`
	// MemberHistory 保存全量成员与可见性变更历史，列表响应不携带，由工作空间详情/成员接口按需返回。
	MemberHistory []WorkspaceMemberEvent `json:"-"`
	// 归档：账本只追加，归档是一条事实；默认列表与侧栏不显示，可恢复（#231）。
	Archived   bool   `json:"archived,omitempty"`
	ArchivedAt string `json:"archivedAt,omitempty"`
	ArchivedBy string `json:"archivedBy,omitempty"`
	// Seed 标记这条记录由演示种子写入（actor=seed），一键清理演示数据据此识别。
	Seed bool `json:"seed,omitempty"`
}

// ProjectBRDRef 是项目上挂的那份 BRD 的摘要（正文在 BRD 版本线里）。
type ProjectBRDRef struct {
	V    string `json:"v"`
	File string `json:"file"`
	Size string `json:"size,omitempty"`
	At   string `json:"at,omitempty"`
}

// RepoBinding 是项目绑定的 Git 仓库（#229）。
type RepoBinding struct {
	Provider     string `json:"provider"`         // github | gitlab
	Repo         string `json:"repo"`             // GitHub: owner/name；GitLab: path 或数字 ID
	Branch       string `json:"branch,omitempty"` // 默认分支，空则 main
	Subdir       string `json:"subdir,omitempty"` // 代码在仓库里的根路径
	AutoPR       bool   `json:"autoPr,omitempty"` // 交付后自动开 PR/MR
	CredentialID string `json:"credentialId,omitempty"`
}

// ProjectRow 是一个项目：承接容器。
//
// 名字不叫 Project：那个名字已经给了「重放某本账」的纯函数（project.go）。
type ProjectRow struct {
	RepoMode     string         `json:"repoMode,omitempty"`
	AssemblyRepo *RepoBinding   `json:"assemblyRepo,omitempty"`
	ID           string         `json:"id"`
	Ws           string         `json:"ws,omitempty"` // 空 = 未归入工作空间
	Name         string         `json:"name"`
	Owner        string         `json:"owner,omitempty"`
	Shared       bool           `json:"shared,omitempty"`  // 加入别人的项目：原处不动，只出现在你的侧栏
	Private      bool           `json:"private,omitempty"` // 私有项目：非工作空间成员访问返回 403 且不留事实（#IL2RJE）
	BRD          *ProjectBRDRef `json:"brd,omitempty"`
	Repo         *RepoBinding   `json:"repo,omitempty"`
	// Baseline 是这个项目最近一条「仓库现状结论」（005）。
	//
	// 挂在项目行上是为了让 /api/projects 一次带回，侧栏与项目页不用再各发一次请求；
	// 但它仍是只读汇总——写入只有 project.repo.baseline 一条事实，页面不做本地推断。
	Baseline *RepoBaseline `json:"baseline,omitempty"`
	// Reviews 是该项目的交付评审汇总（005）：按单元分组，供项目页一次带回。
	//
	// 评审事实落在单元账本上，这里只是把重放结果并进项目视图；真正的权威在单元账本里。
	Reviews []UnitReviewRefs `json:"reviews,omitempty"`
	// 归档：默认列表与侧栏不显示，可恢复；历史事实与制品一条不动（#231）。
	Archived   bool   `json:"archived,omitempty"`
	ArchivedAt string `json:"archivedAt,omitempty"`
	ArchivedBy string `json:"archivedBy,omitempty"`
	// Deleting 标记项目已进入两阶段彻底删除写栅栏，拒绝一切新业务写入直到清理完成（#IL7NK9）。
	Deleting bool `json:"deleting,omitempty"`
	// DeleteFailed 为读时派生字段（仅当 Deleting 且清理任务单为 failed 时由 BFF 填充），不参与纯重放。
	DeleteFailed bool `json:"deleteFailed,omitempty"`
	// Seed 标记演示种子写入的项目，一键清理演示数据据此识别。
	Seed bool `json:"seed,omitempty"`
}

// UnitReviewRefs 是一个单元的评审结论汇总（005）。
//
// 为什么按单元分组：一个单元可能交付多次、评审过多次，项目页要能按单元只看当前那条；
// 摊平成一个大列表后，页面还得自己分组，两处实现迟早不一致。
type UnitReviewRefs struct {
	Unit    string      `json:"unit"`
	Current *ReviewRef  `json:"current,omitempty"`
	All     []ReviewRef `json:"all,omitempty"`
}

// CatalogProject 是「加入已有」里可选的别人的项目。
type CatalogProject struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Ws      string `json:"ws"`
	Owner   string `json:"owner"`
	Members int    `json:"members"`
	Note    string `json:"note"`
}

// CatalogSpace 是「加入已有」里可选的工作空间。
type CatalogSpace struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Projects int    `json:"projects"`
	Note     string `json:"note"`
}

// Catalog 是「可加入」的候选集。
//
// 它和账本里的工作空间/项目不是一回事：候选是别人那边的东西，
// 加入之后才在你这本账上留下一条 project.joined。
type Catalog struct {
	Projects []CatalogProject `json:"projects"`
	Spaces   []CatalogSpace   `json:"spaces"`
}

// ProjectsView 是 projects 日志的投影。
type ProjectsView struct {
	Seq        int          `json:"seq"`
	Workspaces []Workspace  `json:"workspaces"`
	Projects   []ProjectRow `json:"projects"`
	Catalog    Catalog      `json:"catalog"`
}

// ProjectProjects 重放 projects 日志。
func ProjectProjects(facts []Fact) (*ProjectsView, error) {
	// 候选目录不再由投影内置演示数据：由调用方按配置（env / 文件）注入（#231）。
	v := &ProjectsView{Seq: len(facts), Catalog: Catalog{}}
	wsSeen := map[string]int{}
	pjSeen := map[string]int{}
	for _, f := range facts {
		if err := applyProjectsFact(v, f, wsSeen, pjSeen); err != nil {
			return nil, err
		}
	}
	// 现状结论也重放在同一本账上：/api/projects 要一次带回，页面就不必再发一轮请求。
	// 注意它只读 projects 账本；评审事实在单元账本上，由调用方按单元读完后并入。
	if baselines, err := RepoBaselines(facts); err != nil {
		return nil, err
	} else {
		for i := range v.Projects {
			if b := baselines[v.Projects[i].ID]; b != nil {
				v.Projects[i].Baseline = b
			}
		}
	}
	finalizeRepoModes(v)
	return v, nil
}

// 快照可能保留上一轮的模式。解绑最后一个仓库后应与空白起点重放一样清空它。
func finalizeRepoModes(v *ProjectsView) {
	for i := range v.Projects {
		p := &v.Projects[i]
		p.RepoMode = ""
		if p.AssemblyRepo != nil {
			p.RepoMode = "multi-repo"
		} else if p.Repo != nil {
			p.RepoMode = "monorepo"
		}
	}
}

func applyProjectsFact(v *ProjectsView, f Fact, wsSeen, pjSeen map[string]int) error {
	switch f.Type {
	case FactWorkspaceCreated, FactWorkspaceJoined, FactWorkspaceArchived, FactWorkspaceRestored:
		if f.Type == FactWorkspaceArchived || f.Type == FactWorkspaceRestored {
			var p struct {
				ID string `json:"id"`
				By string `json:"by"`
				At string `json:"at"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if i, ok := wsSeen[p.ID]; ok {
				if f.Type == FactWorkspaceArchived {
					v.Workspaces[i].Archived, v.Workspaces[i].ArchivedAt, v.Workspaces[i].ArchivedBy = true, p.At, p.By
				} else {
					v.Workspaces[i].Archived, v.Workspaces[i].ArchivedAt, v.Workspaces[i].ArchivedBy = false, "", ""
				}
			}
			return nil
		}
		var p struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Use     string `json:"use"`
			Shared  bool   `json:"shared"`
			Private bool   `json:"private"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.ID == "" || p.Name == "" {
			return nil
		}
		w := Workspace{ID: p.ID, Name: p.Name, Use: p.Use, Shared: p.Shared, Private: p.Private, Seed: f.Actor == "seed"}
		if i, ok := wsSeen[p.ID]; ok {
			// 后来的同名登记（加入已有等）不该把归档状态、可见性与成员记录冲掉。
			w.Archived, w.ArchivedAt, w.ArchivedBy = v.Workspaces[i].Archived, v.Workspaces[i].ArchivedAt, v.Workspaces[i].ArchivedBy
			w.Private = w.Private || v.Workspaces[i].Private
			w.Members = v.Workspaces[i].Members
			w.MemberHistory = v.Workspaces[i].MemberHistory
			w.Seed = w.Seed || v.Workspaces[i].Seed
			v.Workspaces[i] = w
		} else {
			wsSeen[p.ID] = len(v.Workspaces)
			v.Workspaces = append(v.Workspaces, w)
		}

	case FactWorkspaceMemberAdded, FactWorkspaceMemberRemoved, FactWorkspaceVisibilityUpdated:
		if err := applyWorkspaceMemberFact(v, wsSeen, f); err != nil {
			return err
		}

	case FactProjectAssemblyRepoBound, FactProjectAssemblyRepoUnbound:
		var p struct {
			ID           string
			Repo         *RepoBinding
			AssemblyRepo *RepoBinding
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return err
		}
		if i, ok := pjSeen[p.ID]; ok {
			if p.AssemblyRepo == nil {
				p.AssemblyRepo = p.Repo
			}
			if f.Type == FactProjectAssemblyRepoUnbound {
				p.AssemblyRepo = nil
			}
			v.Projects[i].AssemblyRepo = p.AssemblyRepo
		}
	case FactProjectCreated, FactProjectJoined, FactProjectArchived, FactProjectRestored, FactProjectRepoBound, FactProjectRepoUnbound:
		switch f.Type {
		case FactProjectArchived, FactProjectRestored:
			var p struct {
				ID string `json:"id"`
				By string `json:"by"`
				At string `json:"at"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if i, ok := pjSeen[p.ID]; ok {
				if f.Type == FactProjectArchived {
					v.Projects[i].Archived, v.Projects[i].ArchivedAt, v.Projects[i].ArchivedBy = true, p.At, p.By
				} else {
					v.Projects[i].Archived, v.Projects[i].ArchivedAt, v.Projects[i].ArchivedBy = false, "", ""
				}
			}
			return nil
		case FactProjectRepoBound, FactProjectRepoUnbound:
			var p struct {
				ID   string       `json:"id"`
				Repo *RepoBinding `json:"repo"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return fmt.Errorf("重放 %s 失败：%w", f, err)
			}
			if i, ok := pjSeen[p.ID]; ok {
				if f.Type == FactProjectRepoBound {
					v.Projects[i].Repo = p.Repo
				} else {
					v.Projects[i].Repo = nil
				}
			}
			return nil
		}
		var p struct {
			ID      string         `json:"id"`
			Ws      string         `json:"ws"`
			Name    string         `json:"name"`
			Owner   string         `json:"owner"`
			Shared  bool           `json:"shared"`
			Private bool           `json:"private"`
			BRD     *ProjectBRDRef `json:"brd"`
			Repo    *RepoBinding   `json:"repo"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if p.ID == "" || p.Name == "" {
			return nil
		}
		pj := ProjectRow{ID: p.ID, Ws: p.Ws, Name: p.Name, Owner: p.Owner, Shared: p.Shared, Private: p.Private, BRD: p.BRD, Repo: p.Repo, Seed: f.Actor == "seed"}
		if i, ok := pjSeen[p.ID]; ok {
			// 后到的 BRD 摘要合并进已有项目（先建项目、再写 BRD 是正常顺序）。
			if pj.BRD == nil {
				pj.BRD = v.Projects[i].BRD
			}
			if pj.Repo == nil {
				pj.Repo = v.Projects[i].Repo
			}
			// 归档状态、删除栅栏、私有标记与 seed 标记不因后续登记被冲掉。
			pj.AssemblyRepo = v.Projects[i].AssemblyRepo
			pj.Private = pj.Private || v.Projects[i].Private
			pj.Archived, pj.ArchivedAt, pj.ArchivedBy = v.Projects[i].Archived, v.Projects[i].ArchivedAt, v.Projects[i].ArchivedBy
			pj.Deleting = v.Projects[i].Deleting
			pj.Seed = pj.Seed || v.Projects[i].Seed
			v.Projects[i] = pj
		} else {
			pjSeen[p.ID] = len(v.Projects)
			v.Projects = append(v.Projects, pj)
		}

	case FactProjectDeleteStarted:
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if i, ok := pjSeen[p.ID]; ok {
			v.Projects[i].Deleting = true
		}

	case FactProjectDeleted:
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		if i, ok := pjSeen[p.ID]; ok {
			v.Projects = append(v.Projects[:i], v.Projects[i+1:]...)
			delete(pjSeen, p.ID)
			for k := i; k < len(v.Projects); k++ {
				pjSeen[v.Projects[k].ID] = k
			}
		}

	case FactBRDSaved:
		// BRD 属于项目：保存时把摘要挂到项目上，侧栏才能显示 v1.2 / 待建。
		var p struct {
			Proj string `json:"proj"`
			V    string `json:"v"`
			At   string `json:"at"`
			St   string `json:"st"`
		}
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return fmt.Errorf("重放 %s 失败：%w", f, err)
		}
		pid := p.Proj
		if pid == "" {
			pid = DefaultProject
		}
		if i, ok := pjSeen[pid]; ok {
			v.Projects[i].BRD = &ProjectBRDRef{V: p.V, File: v.Projects[i].Name + " · 需求说明书", At: p.At}
		}
	}
	return nil
}

// AttachReviews 把按单元重放出的评审结论挂到对应项目行上。
//
// 为什么不放在 ProjectProjects 里：评审事实在单元账本上，projects 账本里没有它们，
// 硬塞进同一个重放函数就要跨账本读——那会让投影依赖「从哪本账取数」，
// 不再是「同一本账 → 同一份结论」的纯函数。
func (v *ProjectsView) AttachReviews(byProject map[string][]UnitReviewRefs) {
	if len(byProject) == 0 {
		return
	}
	for i := range v.Projects {
		if rows := byProject[v.Projects[i].ID]; len(rows) > 0 {
			v.Projects[i].Reviews = rows
		}
	}
}

// DefaultProject 是种子项目的 id：老账本里没有 proj 字段的单元/BRD 都归它。
const DefaultProject = "p1"

// ParseCatalog 解析「加入已有」候选目录（JSON）。候选不再硬编码在代码里，
// 由服务端按配置注入；解析失败就当没有候选，不阻断主流程（#231）。
func ParseCatalog(raw []byte) (Catalog, error) {
	var c Catalog
	if len(raw) == 0 {
		return c, nil
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return Catalog{}, fmt.Errorf("候选目录不是合法 JSON：%w", err)
	}
	return c, nil
}
