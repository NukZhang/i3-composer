package bff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/pipeline"
	"github.com/zhangkun/i3-composer/internal/store"
)

// 仅使用提交树固定的版本，不能回退到最新草稿。
func migrationRequest(v *store.View) pipeline.MigrationRequest {
	var req pipeline.MigrationRequest
	if len(v.Commits) == 0 {
		return req
	}
	head := v.Commits[0]
	code, _ := domain.Find(v.Versions, domain.Code, head.Tree[domain.Code])
	req.Commit = head.No
	req.Files = code.Files
	for _, prev := range v.Commits[1:] {
		if prev.Tag != "" {
			req.BaselineCommit = prev.No
			req.BaselineTag = prev.Tag
			ver, _ := domain.Find(v.Versions, domain.Code, prev.Tree[domain.Code])
			req.Baseline = ver.Files
			break
		}
	}
	return req
}

func migrationGate(v *store.View) (domain.Gate, bool) {
	req := migrationRequest(v)
	if !pipeline.HasFlywayMigrations(req.Files) && !pipeline.HasFlywayMigrations(req.Baseline) {
		return domain.Gate{}, false
	}
	var evidence *domain.MigrationEvidence
	if result := v.MigrationVerifyByCommit[req.Commit]; result != nil {
		evidence = &domain.MigrationEvidence{Status: result.Status}
	}
	return domain.MigrationGate(evidence, true, os.Getenv("I3_GATE_MIGRATION_STRICT") == "1"), true
}

func (s *Server) startMigrationVerify(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := c.require(ActAcceptAT); err != nil {
		return err
	}
	id := r.PathValue("id")
	if _, err := s.registeredUnit(r.Context(), id); err != nil {
		return err
	}
	var in struct{ Commit, Dialect, BaselineTag string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w：验证参数有误", errBadRequest)
	}
	v, err := s.load(r, id)
	if err != nil {
		return err
	}
	req := migrationRequest(v)
	if req.Commit == "" || in.Commit != "" && in.Commit != req.Commit || in.BaselineTag != "" && in.BaselineTag != req.BaselineTag {
		return fmt.Errorf("%w：HEAD 或上一 tag 不匹配", errBadRequest)
	}
	if !pipeline.HasFlywayMigrations(req.Files) && !pipeline.HasFlywayMigrations(req.Baseline) {
		return fmt.Errorf("%w：缺少迁移脚本", errBadRequest)
	}
	req.By = c.Role.String()
	req.Dialect = pipeline.MigrationDialect(req.Files)
	if in.Dialect != "" && in.Dialect != "auto" {
		if in.Dialect != "postgres" && in.Dialect != "mysql" {
			return fmt.Errorf("%w：不支持的数据库方言", errBadRequest)
		}
		if configured := pipeline.DeclaredMigrationDialect(req.Files); configured != "" && configured != in.Dialect {
			return fmt.Errorf("%w：方言与工程声明不一致", errBadRequest)
		}
		req.Dialect = in.Dialect
	}
	if _, running := s.migrationRuns.LoadOrStore(id, req.Commit); running {
		return fmt.Errorf("%w：该单元正在验证", errBadRequest)
	}
	go func() {
		defer s.migrationRuns.Delete(id)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if pipeline.IsJavaVueFiles(req.Files) && s.Pipe != nil && s.Pipe.Store != nil {
			req.Jar, _ = s.Pipe.Store.Get(v.Commits[0].Digest)
		}
		result := pipeline.VerifyMigration(ctx, req)
		save, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if _, err := s.Log.Append(save, id, store.FactMigrationVerified, req.By, result); err != nil {
			slog.Error("迁移验证落账失败", "unit", id, "commit", req.Commit)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"unit": id, "commit": req.Commit, "dialect": req.Dialect, "started": true})
	return nil
}

func (s *Server) getMigrationVerify(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	id := r.PathValue("id")
	if _, err := s.registeredUnit(r.Context(), id); err != nil {
		return err
	}
	// 先取运行标记再读事实，避免异步落账后的同一次 GET 返回已结束却没有结果。
	active, _ := s.migrationRuns.Load(id)
	v, err := s.load(r, id)
	if err != nil {
		return err
	}
	commit := ""
	if len(v.Commits) > 0 {
		commit = v.Commits[0].No
	}
	running := active == commit
	writeJSON(w, 200, map[string]any{"unit": id, "commit": commit, "running": running, "result": v.MigrationVerifyByCommit[commit]})
	return nil
}
