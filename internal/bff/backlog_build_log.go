package bff

import (
	"fmt"
	"net/http"
)

func (s *Server) downloadBacklogBuildLog(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := s.requireSignedRole(r, c.Role, ActView); err != nil {
		return err
	}
	_, run, err := s.loadBacklogRun(r)
	if err != nil {
		return err
	}
	if run.BuildEvidence == nil {
		return fmt.Errorf("%w：本轮没有可核对的镜像构建日志", errNotFound)
	}
	data, err := s.Pipe.ReadBacklogBuildLog(run.BuildEvidence.Artifact.LogDigest)
	if err != nil {
		return fmt.Errorf("%w：镜像构建日志无法回读", errNotFound)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=backlog-image-build.log")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 构建器保存前已脱敏，回读保留字节以便核对账本摘要。
	_, err = w.Write(data)
	return err
}
