package bff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/gitcred"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

type specSyncRequest struct {
	Direction string `json:"direction"`
	Branch    string `json:"branch"`
	Resolve   string `json:"resolve"`
}

func (s *Server) getItemSpecSync(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActView); err != nil {
		return err
	}
	return s.runSpecSync(w, r, c, specSyncRequest{Direction: "diff", Branch: r.URL.Query().Get("branch")})
}

func (s *Server) syncItemSpec(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.requireSigned(); err != nil {
		return err
	}
	if err := c.require(ActBacklog); err != nil {
		return err
	}
	var in specSyncRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		return errBadRequest
	}
	if in.Resolve == "" {
		in.Resolve = "abort"
	}
	if !slices.Contains([]string{"push", "pull", "diff"}, in.Direction) || !(in.Resolve == "abort" || in.Direction == "push" && in.Resolve == "platform" || in.Direction == "pull" && in.Resolve == "repo") {
		return fmt.Errorf("%w：裁决方向应与同步方向一致", errBadRequest)
	}
	return s.runSpecSync(w, r, c, in)
}

type specSnapshot struct {
	branch, base, commit, prefix, dir string
	feature                           map[string]json.RawMessage
	manifest                          domain.SpecSyncManifest
	docs                              map[string]string
}

func specHead(ctx context.Context, ref scm.Ref, branch, base string) (string, error) {
	_, head, err := scm.RepositoryBranchHead(ctx, scmHTTPClient, ref, branch)
	// 仅新建特性分支时从基线分支读取；权限和网络错误不能当作空仓。
	if err != nil && base != "" && branch != base && strings.Contains(err.Error(), "HTTP 404") {
		_, head, err = scm.RepositoryBranchHead(ctx, scmHTTPClient, ref, base)
	}
	if err != nil {
		return "", fmt.Errorf("无法读取规格分支 %s", branch)
	}
	if head.Empty {
		return "", fmt.Errorf("%w：请先初始化仓库", errBadRequest)
	}
	return head.Commit, nil
}

func readSpecSnapshot(ctx context.Context, ref scm.Ref, b *effectiveUnitRepo, id string, in specSyncRequest) (*specSnapshot, error) {
	snap := &specSnapshot{branch: strings.TrimSpace(in.Branch), base: b.Branch, docs: map[string]string{}, feature: map[string]json.RawMessage{}}
	if b.Subdir != "" {
		snap.prefix = strings.Trim(b.Subdir, "/") + "/"
	}
	push := in.Direction == "push"
	if snap.base == "" || push && !b.managed {
		def, err := scm.DefaultBranch(ctx, scmHTTPClient, ref)
		if err != nil || def == "" {
			return nil, fmt.Errorf("无法核对仓库默认分支")
		}
		if snap.base == "" {
			snap.base = def
		}
		if push && !b.managed {
			if snap.branch == "" {
				snap.branch = "i3/spec/" + domain.SafeSpecID(id)
			}
			for _, protected := range []string{"main", "master", def, snap.base} {
				if strings.EqualFold(protected, snap.branch) {
					return nil, fmt.Errorf("%w：外部仓必须使用独立特性分支", errBadRequest)
				}
			}
		}
	}
	if snap.branch == "" {
		snap.branch = snap.base
	}
	if strings.ContainsAny(snap.branch, " ~^:?*[\\") || strings.Contains(snap.branch, "..") || strings.Contains(snap.branch, "@{") || strings.IndexFunc(snap.branch, unicode.IsControl) >= 0 {
		return nil, errBadRequest
	}
	for _, part := range strings.Split(snap.branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return nil, errBadRequest
		}
	}
	if !push || snap.base == snap.branch {
		snap.base = ""
	}
	var err error
	snap.commit, err = specHead(ctx, ref, snap.branch, snap.base)
	if err != nil {
		return nil, err
	}
	tree, err := scm.Tree(ctx, scmHTTPClient, ref, snap.commit)
	if err != nil || tree.Truncated {
		return nil, fmt.Errorf("无法取得完整规格文件树")
	}
	read := func(path string) (string, error) {
		path = snap.prefix + path
		if !slices.Contains(tree.Paths, path) {
			return "", nil
		}
		data, err := scm.File(ctx, scmHTTPClient, ref, snap.commit, path)
		if ref.Token != "" && strings.Contains(string(data), ref.Token) {
			return "", fmt.Errorf("%w：规格文件包含访问凭据", errBadRequest)
		}
		if err != nil || len(data) > scm.FileSizeLimit || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || strings.TrimSpace(string(data)) == "" {
			return "", fmt.Errorf("%w：%s 读取失败，要求非空 UTF-8 且不超过 1 MiB", errBadRequest, path)
		}
		return string(data), nil
	}
	for _, file := range []struct {
		path string
		out  any
	}{{domain.SpecFeaturePath, &snap.feature}, {domain.SpecManifestPath, &snap.manifest}} {
		data, err := read(file.path)
		if err != nil {
			return nil, err
		}
		if data != "" && json.Unmarshal([]byte(data), file.out) != nil {
			return nil, fmt.Errorf("%w：%s 格式错误", errBadRequest, file.path)
		}
	}
	if snap.feature == nil {
		return nil, errBadRequest
	}
	if snap.manifest.Items == nil {
		snap.manifest.Items = map[string]domain.SpecFeature{}
	}
	var active string
	if raw, ok := snap.feature["feature_directory"]; ok && json.Unmarshal(raw, &active) != nil {
		return nil, errBadRequest
	}
	alternate := ".specify/specs/" + domain.SafeSpecID(id)
	if active == "" {
		for _, name := range domain.SpecNames() {
			if slices.Contains(tree.Paths, snap.prefix+alternate+"/"+name) {
				active = alternate
				break
			}
		}
	}
	snap.dir, err = snap.manifest.Directory(id, active)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	for _, name := range domain.SpecNames() {
		raw, err := read(snap.dir + "/" + name)
		if err != nil {
			return nil, err
		}
		if raw != "" {
			body := domain.StripSpecSyncHeader(raw)
			if strings.TrimSpace(body) == "" {
				return nil, fmt.Errorf("%w：%s 正文为空", errBadRequest, name)
			}
			snap.docs[name] = body
		}
	}
	return snap, nil
}

func specHashes(docs map[string]string) map[string]string {
	out := map[string]string{}
	for n, doc := range docs {
		out[n] = domain.SpecSHA(doc)
	}
	return out
}

func (s *Server) runSpecSync(w http.ResponseWriter, r *http.Request, c reqCtx, in specSyncRequest) error {
	ctx := r.Context()
	unit, id := r.PathValue("id"), r.PathValue("itemID")
	b, err := s.resolveEffectiveUnitRepo(ctx, unit)
	if err != nil {
		return err
	}
	if b == nil {
		return fmt.Errorf("%w：单元尚未绑定仓库", errBadRequest)
	}
	if b.Provider == gitcred.GiteeProvider && in.Direction == "push" {
		return fmt.Errorf("%w：%w", errBadRequest, gitcred.ErrGiteeReadOnly)
	}
	ref, err := s.unitRepoRef(ctx, b)
	if err != nil {
		return err
	}
	facts, err := s.Log.Load(ctx, unit)
	if err != nil {
		return err
	}
	v, err := store.Project(unit, facts)
	if err != nil {
		return err
	}
	it := v.Items[id]
	if it == nil {
		return errNotFound
	}
	snap, err := readSpecSnapshot(ctx, ref, b, id, in)
	if err != nil {
		return err
	}
	target := domain.SpecSHA(strings.Join([]string{ref.Provider, ref.BaseURL, ref.Repo, snap.prefix}, "\n"))
	feature := snap.manifest.Items[id]
	feature.FeatureDir = snap.dir
	// 拉取不写仓库，因此本分支账本基线优先于仓库中的旧清单。
	if prev := it.SpecBase(target, snap.branch, snap.dir); prev != nil {
		feature = prev.SpecFeature
	}
	base := map[string]string{}
	files := map[string]domain.SpecFileBase{}
	for _, name := range domain.SpecNames() {
		if f, ok := feature.Files[name]; ok {
			base[name] = f.BaseSHA256
			files[name] = f
		}
	}
	feature.Files = files
	docs := store.SpecDocuments(v, it)
	// 新账本首次导入带清单的仓库时，缺少笔记不是平台主动删除。
	for name := range snap.docs {
		if _, exists := docs[name]; !exists {
			delete(base, name)
		}
	}
	diff := domain.EvaluateSpecSync(base, specHashes(docs), specHashes(snap.docs))
	respond := func(code int, status string) error {
		writeJSON(w, code, map[string]any{"unitId": unit, "itemId": id, "direction": in.Direction, "branch": snap.branch, "repoCommit": snap.commit, "featureDir": snap.dir, "status": status, "files": diff.Files})
		return nil
	}
	if in.Direction == "diff" {
		if diff.Conflict {
			return respond(200, "conflict")
		}
		return respond(200, "noop")
	}
	if diff.Conflict && in.Resolve == "abort" {
		return respond(409, "conflict")
	}
	cond := store.AppendCondition{AfterSeq: len(facts)}
	writes := map[string]string{}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var changed []string
	for i := range diff.Files {
		f := &diff.Files[i]
		name := f.Name
		path := snap.prefix + snap.dir + "/" + name
		note, _ := store.SpecNote(it, name)
		if name == "tasks.md" && note.Seq == 0 {
			note, _ = store.SpecNote(it, "plan.md")
		}
		sha := f.PlatformSHA
		switch {
		case f.State == "unchanged":
			if sha == "" || sha == f.BaseSHA {
				continue
			}
		case in.Direction == "push" && (f.State == "push_ready" || f.State == "conflict"):
			if sha == "" {
				return fmt.Errorf("%w：缺少 %s 平台正文，禁止删除", errBadRequest, name)
			}
			writes[path] = domain.SpecMarkdown(docs[name], id, note.Seq)
			f.State = "pushed"
		case in.Direction == "pull" && (f.State == "pull_ready" || f.State == "conflict"):
			if f.RepoSHA == "" {
				return fmt.Errorf("%w：仓库缺少 %s，禁止清空笔记", errBadRequest, name)
			}
			action := domain.SpecAction(name)
			stage := "plan"
			if name == "spec.md" {
				stage = "specify"
			}
			note = store.ItemNote{ID: id, Kind: "user", Action: action, Stage: stage, Text: snap.docs[name], Source: "repo-pull", SourceCommit: snap.commit, SourcePath: path}
			cond.Before = append(cond.Before, store.PendingFact{Type: store.FactItemNote, Payload: note})
			note.Seq = len(facts) + len(cond.Before)
			sha = f.RepoSHA
			f.State = "pulled"
		default:
			continue
		}
		changed = append(changed, name)
		files[name] = domain.SpecFileBase{BaseSHA256: sha, PlatformNoteSeq: note.Seq, RepoCommitSHA: snap.commit, SyncedAt: now}
	}
	if len(changed) == 0 {
		return respond(200, "noop")
	}
	if len(writes) > 0 {
		if err := snap.push(ctx, ref, id, feature, writes); err != nil {
			return err
		}
		for _, n := range changed {
			f := files[n]
			f.RepoCommitSHA = snap.commit
			files[n] = f
		}
	}
	state := store.ItemSpecSyncState{ID: id, Target: target, Branch: snap.branch, RepoCommit: snap.commit, Direction: in.Direction, Resolve: in.Resolve, SpecFeature: feature}
	_, err = s.Log.Append(ctx, unit, store.FactSpecRepoSynced, string(c.Role), state, cond)
	if err != nil {
		return err
	}
	return respond(200, "synced")
}

func (snap *specSnapshot) push(ctx context.Context, ref scm.Ref, id string, feature domain.SpecFeature, writes map[string]string) error {
	snap.manifest.Items[id] = feature
	snap.feature["feature_directory"], _ = json.Marshal(snap.dir)
	for path, obj := range map[string]any{domain.SpecFeaturePath: snap.feature, domain.SpecManifestPath: snap.manifest} {
		data, err := json.MarshalIndent(obj, "", "  ")
		if err != nil {
			return err
		}
		writes[snap.prefix+path] = string(data)
	}
	for path, text := range writes {
		if ref.Token != "" && strings.Contains(text, ref.Token) {
			return fmt.Errorf("%w：规格文件包含访问凭据", errBadRequest)
		}
		if len(text) > scm.FileSizeLimit {
			return fmt.Errorf("%w：%s 超过 1 MiB", errTooLarge, path)
		}
	}
	// 提交本身不能包含自身 SHA。清单记录读取时的父提交，账本记录实际提交。
	head, err := specHead(ctx, ref, snap.branch, snap.base)
	if err != nil {
		return err
	}
	if head != snap.commit {
		return store.ErrSnapshotChanged
	}
	snap.commit, err = scm.Commit(ctx, scmHTTPClient, scm.CommitRequest{Ref: ref, Branch: snap.branch, ForkFrom: snap.base, Files: writes, Message: "同步工作项规格 " + id})
	if err != nil || snap.commit == "" {
		return fmt.Errorf("规格提交失败")
	}
	return nil
}
