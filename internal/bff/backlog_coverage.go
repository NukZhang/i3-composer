package bff

import "net/http"

// backlogDraftRef 已通过 BacklogGenerationSources 回读锁定快照，复用同一次投影避免重复读取账本。
func (s *Server) backlogCoverage(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	_, view, err := s.backlogDraftRef(w, r, c)
	if err != nil {
		return err
	}
	if view == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这次生成尚无可核对的草稿"})
		return nil
	}
	writeJSON(w, http.StatusOK, view.coverage)
	return nil
}
