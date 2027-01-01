package bff

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/scm"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 绑定只持久化仓库路径和凭据引用。拒绝带认证信息的 URL 及越界子目录。
func (s *Server) verifiedBinding(w http.ResponseWriter, r *http.Request) (store.RepoBinding, scm.BranchHead, error) {
	var in repoInput
	var empty scm.BranchHead
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		return store.RepoBinding{}, empty, fmt.Errorf("%w：%v", errBadRequest, err)
	}
	in.Repo = strings.TrimSpace(in.Repo)
	in.Subdir = strings.TrimSpace(in.Subdir)
	if strings.ContainsAny(in.Repo, "@?#:\\") || strings.ContainsAny(in.Subdir, "\\") || strings.Contains("/"+in.Subdir+"/", "/../") || strings.Contains("/"+in.Repo+"/", "/../") {
		return store.RepoBinding{}, empty, fmt.Errorf("%w：请填写仓库相对路径", errBadRequest)
	}
	b, err := s.normalizeRepoBinding(r.Context(), in)
	if err != nil {
		return b, empty, err
	}
	source, err := s.loadRepoBaselineSource(r.Context(), b)
	if err != nil {
		return b, empty, err
	}
	b.Branch = source.branch
	return b, source.head, nil
}

func (s *Server) assemblyRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	if _, err := s.projectRepoBinding(r.Context(), id); err != nil {
		return err
	}
	typ := store.FactProjectAssemblyRepoUnbound
	var repo *store.RepoBinding
	if r.Method == http.MethodPut {
		b, _, err := s.verifiedBinding(w, r)
		if err != nil {
			return err
		}
		typ = store.FactProjectAssemblyRepoBound
		repo = &b
	}
	data := map[string]any{"id": id, "assemblyRepo": repo}
	if _, err := s.Log.Append(r.Context(), projectsLog, typ, c.Role.String(), data); err != nil {
		return err
	}
	s.publish(projectsLog, typ, map[string]any{"id": id})
	writeJSON(w, http.StatusOK, data)
	return nil
}

func (s *Server) bindUnitRepo(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	ctx, id := r.Context(), r.PathValue("id")
	uv, err := s.unitRegistry(r, &c)
	if err != nil {
		return err
	}
	var u store.Unit
	for _, row := range uv.Units {
		if row.ID == id {
			u = row
			break
		}
	}
	if u.ID == "" {
		return errNotFound
	}
	typ := store.FactUnitRepoUnbound
	var repo *store.UnitRepoBinding
	var baseline *store.RepoBaseline
	if r.Method == http.MethodPut {
		b, head, err := s.verifiedBinding(w, r)
		if err != nil {
			return err
		}
		role := "pbc"
		if domain.ParseKind(u.Kind) == domain.KindAgent {
			role = "agent"
		}
		repo = &store.UnitRepoBinding{Provider: b.Provider, Repo: b.Repo, Branch: b.Branch, Subdir: b.Subdir, AutoPR: b.AutoPR, CredentialID: b.CredentialID, Role: role}
		typ = store.FactUnitRepoBound
		baseline = &store.RepoBaseline{Proj: u.Proj, Unit: id, Provider: b.Provider, Repo: b.Repo, Branch: b.Branch, Commit: head.Commit, Head: head.Commit, State: "read", At: nowStamp(), By: c.Role.String()}
		if head.Empty {
			baseline.State = "empty"
		}
	}
	data := map[string]any{"id": id, "repo": repo}
	// 远端验证期间若有换绑或转移项目，要求重新授权、重新验证。
	if _, err = s.sharedLog().Append(ctx, unitsLog, typ, c.Role.String(), data, store.AppendCondition{AfterSeq: uv.Seq}); err != nil {
		return err
	}
	s.publish(id, typ, map[string]any{"id": id})
	if baseline != nil {
		if _, err = s.Log.Append(ctx, id, store.FactUnitRepoBaseline, c.Role.String(), baseline); err != nil {
			return err
		}
		s.publish(id, store.FactUnitRepoBaseline, map[string]any{"id": id})
		data["baseline"] = baseline
	}
	writeJSON(w, http.StatusOK, data)
	return nil
}

func (s *Server) projectRepos(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	id := r.PathValue("id")
	pv, err := s.loadProjects(r.Context())
	if err != nil {
		return err
	}
	p, ok := pv.ProjectByID(id)
	if !ok {
		return errNotFound
	}
	uv, err := s.unitRegistry(r, &c)
	if err != nil {
		return err
	}
	units := []map[string]any{}
	for _, u := range uv.Units {
		if u.Proj != id {
			continue
		}
		row := map[string]any{"unitId": u.ID, "name": u.Name, "kind": u.Kind, "effectiveSource": "none", "repo": nil}
		if b := u.Repo; b != nil {
			p.RepoMode = "multi-repo"
			row["effectiveSource"] = "unit"
			row["repo"] = struct {
				*store.UnitRepoBinding
				Managed bool `json:"managed"`
			}{b, b.Managed}
			facts, err := s.Log.Load(r.Context(), u.ID)
			if err != nil {
				return err
			}
			bases, err := store.UnitRepoBaselines(facts)
			if err != nil {
				return err
			}
			if base := bases[u.ID]; base != nil && base.Proj == id && base.Provider == b.Provider && base.Repo == b.Repo && base.Branch == b.Branch {
				row["baseline"] = base
			}
		} else if p.Repo != nil {
			row["effectiveSource"] = "project"
			row["repo"] = p.Repo
			row["baseline"] = p.Baseline
		}
		units = append(units, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"projectId": id, "repoMode": p.RepoMode, "assemblyRepo": p.AssemblyRepo, "legacyRepo": p.Repo, "units": units})
	return nil
}

func (s *Server) validateDelivery(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActPbc); err != nil {
		return err
	}
	ctx, id := r.Context(), r.PathValue("id")
	u, err := s.registeredUnit(ctx, id)
	if err != nil {
		return err
	}
	var in struct {
		Commit string `json:"commit"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil && err != io.EOF {
		return fmt.Errorf("%w：%v", errBadRequest, err)
	}
	var files []string
	if in.Commit == "" {
		bundle, err := s.loadUnitRepoBundle(ctx, id)
		if err != nil {
			return err
		}
		for p := range bundle.codePaths {
			files = append(files, p)
		}
	} else {
		if !fullGitSHA.MatchString(in.Commit) {
			return fmt.Errorf("%w：请指定完整提交 SHA", errBadRequest)
		}
		b, err := s.resolveEffectiveUnitRepo(ctx, id)
		if err != nil {
			return err
		}
		if b == nil {
			return fmt.Errorf("%w：未绑定仓库", errBadRequest)
		}
		ref, err := s.unitRepoRef(ctx, b)
		if err != nil {
			return err
		}
		tree, err := scm.Tree(ctx, scmHTTPClient, ref, in.Commit)
		if err != nil {
			return err
		}
		if tree.Truncated {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "仓库树被截断，判不了"})
			return nil
		}
		prefix := strings.Trim(path.Clean("/"+b.Subdir), "/")
		if prefix != "" {
			prefix += "/"
		}
		for _, p := range tree.Paths {
			if local, ok := strings.CutPrefix(p, prefix); ok {
				files = append(files, local)
			}
		}
	}
	writeJSON(w, http.StatusOK, domain.ValidateDeliverableRepo(domain.ParseKind(u.Kind), files))
	return nil
}
