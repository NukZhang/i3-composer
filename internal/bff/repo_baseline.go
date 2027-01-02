package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 项目现状读取（005）：绑定仓库后先读一遍，回答「这个项目现在是什么样」。
//
// 这里只做三件事：读后端、做判断、落事实。判断里凡是「做不到」的都要明说——
// 非 Go 栈的测试结论固定 unknown 并带原因；树被截断就标 truncated；
// 不把「没跑」写成「跑过了」，也不把「只读到上限」说成「已全部读取」。

// repoBaselineResponse 是 GET/POST 的响应。
type repoBaselineResponse struct {
	ID           string              `json:"id"`
	Repo         *store.RepoBinding  `json:"repo"`
	Baseline     *store.RepoBaseline `json:"baseline"`
	Behind       *bool               `json:"behind"`
	CheckedAt    string              `json:"checkedAt,omitempty"`
	CheckedError string              `json:"checkedError,omitempty"`
}

var errRepoBaselineSource = errors.New("无法验证仓库与分支")

// projectRepoBinding 取项目当前绑定；项目不存在返回 errNotFound，未绑定返回 nil。
func (s *Server) projectRepoBinding(ctx context.Context, id string) (*store.RepoBinding, error) {
	pv, err := s.loadProjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range pv.Projects {
		if p.ID == id {
			return p.Repo, nil
		}
	}
	return nil, fmt.Errorf("%w：项目 %s 不存在", errNotFound, id)
}

func (s *Server) repoBaseline(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	var row *store.ProjectRow
	for i := range pv.Projects {
		if pv.Projects[i].ID == r.PathValue("id") {
			row = &pv.Projects[i]
		}
	}
	if row == nil {
		return fmt.Errorf("%w：项目 %s 不存在", errNotFound, r.PathValue("id"))
	}
	resp := repoBaselineResponse{ID: row.ID, Repo: row.Repo, Baseline: row.Baseline}
	// 「是否落后」只能现算：结论落账那一刻之后仓库可能又被推了新提交，
	// 落到事实里会立刻过期。读失败就留 null + 错误原文，不给假值。
	if row.Repo != nil && row.Baseline != nil &&
		(row.Baseline.State == "read" || row.Baseline.State == "empty") {
		resp.CheckedAt = nowStamp()
		behind, err := s.repoBehind(r.Context(), *row.Repo, *row.Baseline)
		if err != nil {
			resp.CheckedError = err.Error()
			// 旧版把分支 404 也落成空仓库。没有现查证据时，不展示旧的空仓库结论。
			if row.Baseline.State == "empty" {
				resp.Baseline = nil
			}
		} else {
			resp.Behind = &behind
		}
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// refreshProjectRepoBaseline 现读一次仓库并落一条结论（POST 分支）。
func (s *Server) refreshProjectRepoBaseline(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	binding, err := s.projectRepoBinding(r.Context(), id)
	if err != nil {
		return err
	}
	if binding == nil {
		return fmt.Errorf("%w：项目还没有绑定仓库", errBadRequest)
	}
	source, err := s.loadRepoBaselineSource(r.Context(), *binding)
	if err != nil {
		return err
	}
	baseline, err := s.readBaseline(r.Context(), id, source, c.Role.String())
	if err != nil {
		// 读失败不落事实：把「没读到」写成一条结论，下次读页面就会拿它当真相。
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return nil
	}
	if _, err := s.Log.Append(r.Context(), projectsLog, store.FactRepoBaseline, c.Role.String(), baseline); err != nil {
		return err
	}
	s.publish(projectsLog, store.FactRepoBaseline, map[string]any{"id": id})
	writeJSON(w, http.StatusOK, repoBaselineResponse{ID: id, Repo: binding, Baseline: &baseline})
	return nil
}

type repoBaselineSource struct {
	staticOnly bool
	ref        scm.Ref
	branch     string
	head       scm.BranchHead
}

// 先验证仓库与分支，再落绑定事实。用同一个 head 继续读取现状，避免二次解析分支。
func (s *Server) loadRepoBaselineSource(ctx context.Context, binding store.RepoBinding) (repoBaselineSource, error) {
	meta, baseURL, token, err := s.credentialFor(ctx, binding.CredentialID)
	if err != nil {
		return repoBaselineSource{}, fmt.Errorf("%w：%w", errRepoBaselineSource, err)
	}
	if (binding.Provider == gitcred.GiteeProvider || meta.Provider == gitcred.GiteeProvider) && meta.Provider != binding.Provider {
		return repoBaselineSource{}, fmt.Errorf("%w：凭据提供方与仓库绑定不一致", errRepoBaselineSource)
	}
	ref := scm.Ref{Provider: binding.Provider, BaseURL: baseURL, Repo: binding.Repo, Token: token}
	branch, head, err := scm.RepositoryBranchHead(ctx, scmHTTPClient, ref, binding.Branch)
	if err != nil {
		return repoBaselineSource{}, fmt.Errorf("%w：%w", errRepoBaselineSource, err)
	}
	return repoBaselineSource{ref: ref, branch: branch, head: head}, nil
}

// readBaseline 根据已验证的 head 构造一条现状结论（不落账）。
func (s *Server) readBaseline(ctx context.Context, proj string, source repoBaselineSource, by string) (store.RepoBaseline, error) {
	ref, head := source.ref, source.head
	base := store.RepoBaseline{
		Proj: proj, Provider: ref.Provider, Repo: ref.Repo,
		Branch: source.branch, At: nowStamp(), By: by, Head: head.Commit,
	}
	if head.Empty {
		base.State = "empty"
		base.Reason = "空仓库，首次交付时才写入"
		if ref.Provider == gitcred.GiteeProvider {
			base.Reason = "Gitee 公开空仓库"
		}
	} else {
		base.State = "read"
		base.Commit = head.Commit
		tree, err := scm.Tree(ctx, scmHTTPClient, ref, head.Commit)
		if err != nil {
			return base, err
		}
		base.Tree = &store.BaselineTree{Dirs: tree.Dirs, Files: tree.Files, Sample: tree.Sample, Truncated: tree.Truncated}
		base.Stack, base.Test, err = s.baselineStack(ctx, ref, head.Commit, tree, source.staticOnly)
		if err != nil {
			return base, err
		}
	}
	if ref.Provider == gitcred.GiteeProvider {
		// 认证读取期间仓库可能转私有，记录事实前用最新的公开身份复核。
		return base, scm.VerifyGiteePublicRepository(ctx, scmHTTPClient, ref)
	}
	return base, nil
}

// baselineStack 从树里识别技术栈与测试方式，并对能真跑的栈给出真实测试结论。
//
// 只读清单类文件，不把源码拉下来：判断「是什么栈、测试怎么跑」不需要源码，
// 需要的是 go.mod / package.json / Makefile 这类声明。
func (s *Server) baselineStack(ctx context.Context, ref scm.Ref, commit string, tree scm.TreeResult, staticOnly bool) (*store.BaselineStack, *store.BaselineTest, error) {
	gitee := ref.Provider == gitcred.GiteeProvider
	stack := &store.BaselineStack{Language: "unknown"}
	test := &store.BaselineTest{Result: "unknown"}
	fileAt := func(name string) string {
		var hits []string
		for _, p := range tree.Paths {
			if path.Base(p) == name && !strings.Contains(p, "/vendor/") && !strings.Contains(p, "/node_modules/") {
				hits = append(hits, p)
			}
		}
		if len(hits) == 0 {
			return ""
		}
		// 同名清单取最浅的一处：仓库里 vendor/ 下的 go.mod 不是主模块。
		sort.Slice(hits, func(i, j int) bool {
			return strings.Count(hits[i], "/") < strings.Count(hits[j], "/")
		})
		return hits[0]
	}
	// 模块划分：顶层目录下的直接子目录（最多 20 个），页面据此画「有哪些模块」。
	// 用 AllDirs 而不是 Dirs：Dirs 只留顶层，取不到二级包名。
	for _, d := range tree.AllDirs {
		if strings.Count(strings.Trim(d, "/"), "/") != 1 {
			continue
		}
		stack.Modules = append(stack.Modules, strings.Trim(d, "/"))
	}
	sort.Strings(stack.Modules)
	if len(stack.Modules) > 20 {
		stack.Modules = stack.Modules[:20]
	}

	// Java 工程（含前后端一体化的 backend/pom.xml + frontend/package.json）须优先于 package.json 判定，
	// 避免 Java+Vue 仓库被误识别为纯 Node 工程（#IL7NPK）。
	javaManifest := ""
	for _, candidate := range []string{"pom.xml", "build.gradle", "build.gradle.kts"} {
		if found := fileAt(candidate); found != "" {
			javaManifest = found
			break
		}
	}
	if javaManifest != "" {
		stack.Language = "Java"
		frameworks, err := javaFrameworksFromManifest(ctx, ref, commit, javaManifest, fileAt("package.json"))
		if err != nil && gitee {
			return nil, nil, err
		}
		stack.Frameworks = frameworks
		if strings.HasSuffix(javaManifest, "pom.xml") {
			test.Command = "mvn test"
		} else {
			test.Command = "./gradlew test"
		}
		if gitee {
			test.Reason = "Gitee 仓库只做静态读取，本轮无测试执行结论"
			return stack, test, nil
		}
		test.Reason = "本轮未在仓库现状刷新阶段执行 Maven/Gradle 测试"
		return stack, test, nil
	}

	goMod := fileAt("go.mod")
	if goMod != "" {
		stack.Language = "Go"
		frameworks, err := goFrameworksFromMod(ctx, ref, commit, goMod)
		if err != nil && gitee {
			return nil, nil, err
		}
		stack.Frameworks = frameworks
		test.Command = "go test ./..."
		if gitee {
			test.Reason = "Gitee 仓库只做静态读取，本轮无测试执行结论"
			return stack, test, nil
		}
		// 只有执行侧真的在（Pipe 非空）才跑；夹具里没有执行侧时如实标 unknown，
		// 不能因为没有沙箱就编一个 pass。
		if staticOnly {
			test.Reason = "Webhook 仅刷新仓库现状，未执行测试"
			return stack, test, nil
		}
		if s.Pipe != nil && goTestSourcePresent(tree.Paths, path.Dir(goMod)) {
			pass, total, err := s.runRepoGoTest(ctx, ref, commit, tree.Paths, path.Dir(goMod))
			if err != nil {
				test.Reason = friendlyTestError(err)
			} else {
				test.Result, test.Pass, test.Total, test.Scope = "pass", pass, total, "repository"
				if pass != total {
					test.Result = "fail"
				}
			}
		} else {
			test.Reason = "本轮未在该仓库接执行器或没有 *_test.go，未产出结论"
		}
		return stack, test, nil
	}
	if pkg := fileAt("package.json"); pkg != "" {
		stack.Language = "Node"
		frameworks, err := nodeFrameworks(ctx, ref, commit, pkg)
		if err != nil && gitee {
			return nil, nil, err
		}
		stack.Frameworks = frameworks
		script, err := nodeTestScript(ctx, ref, commit, pkg)
		if err != nil && gitee {
			return nil, nil, err
		}
		if script != "" {
			test.Command = "npm test"
		}
		test.Reason = "本轮未接该栈的执行器"
		return stack, test, nil
	}
	if mk := fileAt("Makefile"); mk != "" {
		if goTestSourcePresent(tree.Paths, path.Dir(mk)) {
			stack.Language = "Go"
			test.Command = "go test ./..."
			test.Reason = "本轮未在该仓库接执行器，未产出结论"
			return stack, test, nil
		}
		test.Command = "make test"
		test.Reason = "本轮未接该栈的执行器"
		return stack, test, nil
	}
	test.Reason = "未识别到可执行的测试命令"
	return stack, test, nil
}

func goTestSourcePresent(paths []string, dir string) bool {
	prefix := "."
	if dir != "" && dir != "." {
		prefix = dir
	}
	for _, p := range paths {
		if !strings.HasSuffix(p, "_test.go") {
			continue
		}
		if prefix == "." || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

// javaFrameworksFromManifest 从 pom.xml / build.gradle（及可选 frontend/package.json）提取关键框架标签。
func javaFrameworksFromManifest(ctx context.Context, ref scm.Ref, commit, manifestPath, frontendPkgPath string) ([]string, error) {
	raw, err := scm.File(ctx, scmHTTPClient, ref, commit, manifestPath)
	if err != nil {
		return nil, err
	}
	low := strings.ToLower(string(raw))
	var out []string
	add := func(label string) {
		for _, exist := range out {
			if exist == label {
				return
			}
		}
		out = append(out, label)
	}
	if strings.Contains(low, "spring-boot") {
		add("Spring Boot")
	}
	if strings.Contains(low, "mybatis-plus") {
		add("MyBatis-Plus")
	}
	if strings.Contains(low, "flyway") {
		add("Flyway")
	}
	if frontendPkgPath != "" {
		if fraw, ferr := scm.File(ctx, scmHTTPClient, ref, commit, frontendPkgPath); ferr == nil {
			if strings.Contains(strings.ToLower(string(fraw)), `"vue"`) {
				add("Vue 3")
			}
		}
	}
	if len(out) > 4 {
		out = out[:4]
	}
	return out, nil
}

// goFrameworksFromMod 从 go.mod 抽少量关键依赖作技术栈描述。
func goFrameworksFromMod(ctx context.Context, ref scm.Ref, commit, modPath string) ([]string, error) {
	raw, err := scm.File(ctx, scmHTTPClient, ref, commit, modPath)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 || fields[0] == "module" || fields[0] == "go" || fields[0] == "require" {
			continue
		}
		dep := fields[0]
		// 依赖路径带版本段（github.com/go-chi/chi/v5），所以按「路径段」判断，
		// 不能只比后缀——/v5 结尾时后缀判断永远不中。
		seg := "/" + dep
		switch {
		case strings.Contains(seg, "/chi/"), strings.HasSuffix(seg, "/chi"),
			strings.Contains(seg, "/gin-gonic/"), strings.Contains(seg, "/echo/"),
			strings.Contains(seg, "/fiber/"):
			out = append(out, dep)
		}
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out, nil
}

func nodeFrameworks(ctx context.Context, ref scm.Ref, commit, pkgPath string) ([]string, error) {
	raw, err := scm.File(ctx, scmHTTPClient, ref, commit, pkgPath)
	if err != nil {
		return nil, err
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return nil, errors.New("package.json 格式无法核对")
	}
	var out []string
	for name := range pkg.Dependencies {
		switch name {
		case "vue", "react", "express", "fastify", "next", "svelte", "vite":
			out = append(out, name)
		}
	}
	sort.Strings(out)
	if len(out) > 3 {
		out = out[:3]
	}
	return out, nil
}

func nodeTestScript(ctx context.Context, ref scm.Ref, commit, pkgPath string) (string, error) {
	raw, err := scm.File(ctx, scmHTTPClient, ref, commit, pkgPath)
	if err != nil {
		return "", err
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return "", errors.New("package.json 格式无法核对")
	}
	return pkg.Scripts["test"], nil
}

// runRepoGoTest 用现有 Go 沙箱真跑仓库的测试，返回真实条数。
//
// 与单元测试的区别在 runID 前缀：这里记 repo-baseline，避免和交付测试的沙箱认领混在一起。
func (s *Server) runRepoGoTest(ctx context.Context, ref scm.Ref, commit string, paths []string, dir string) (pass, total int, err error) {
	files := map[string]string{}
	// 只拉测试需要的源码：上限之外的文件不拉，如实告诉调用方「测试只覆盖了这些文件」。
	const pullLimit = 200
	pulled := 0
	for _, p := range paths {
		if strings.Contains(p, "/vendor/") || strings.Contains(p, "/node_modules/") {
			continue
		}
		if dir != "" && dir != "." && !strings.HasPrefix(p, dir+"/") {
			continue
		}
		if !strings.HasSuffix(p, ".go") && path.Base(p) != "go.mod" && path.Base(p) != "go.sum" {
			continue
		}
		if pulled >= pullLimit {
			return 0, 0, fmt.Errorf("仓库文件超过测试拉取上限 %d，未产出测试结论", pullLimit)
		}
		body, err := scm.File(ctx, scmHTTPClient, ref, commit, p)
		if err != nil {
			return 0, 0, err
		}
		rel := p
		if dir != "" && dir != "." {
			rel = strings.TrimPrefix(p, dir+"/")
		}
		files[rel] = string(body)
		pulled++
	}
	if _, ok := files["go.mod"]; !ok {
		return 0, 0, fmt.Errorf("仓库没有可用的 go.mod，未产出测试结论")
	}
	res, err := s.Pipe.Test(ctx, "repo-baseline/"+projOf(ref.Repo)+"/"+safeSeg(commit), commit, "pbc", files)
	if err != nil {
		return 0, 0, err
	}
	return res.Pass, res.Total, nil
}

func projOf(repo string) string {
	return strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(repo)
}

func safeSeg(s string) string {
	if len(s) > 20 {
		return s[:20]
	}
	return s
}

// friendlyTestError 把沙箱错误收成可读的一句话，不把内部路径漏给页面。
func friendlyTestError(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "未配置") || strings.Contains(msg, "沙箱") {
		return "测试沙箱未就绪，未产出结论"
	}
	if len(msg) > 200 {
		return "测试未通过：执行器返回了错误"
	}
	return "测试未通过：" + msg
}

// repoBehind 现查绑定分支 head，判断结论是否已落后。
func (s *Server) repoBehind(ctx context.Context, binding store.RepoBinding, baseline store.RepoBaseline) (bool, error) {
	if baseline.Repo != binding.Repo || baseline.Provider != binding.Provider ||
		(binding.Branch != "" && binding.Branch != baseline.Branch) {
		return false, fmt.Errorf("现状结论对应的仓库或分支已变更")
	}
	// 用现状结论里记下的分支，而不是绑定里那个可能为空的值：
	// 落后判断比的是「同一分支后来有没有新提交」。
	if baseline.Branch != "" {
		binding.Branch = baseline.Branch
	}
	source, err := s.loadRepoBaselineSource(ctx, binding)
	if err != nil {
		return false, err
	}
	if baseline.State == "read" && (source.head.Empty || baseline.Head == "") {
		return false, fmt.Errorf("缺少可比较的分支提交")
	}
	return source.head.Commit != baseline.Head, nil
}
