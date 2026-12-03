package bff

import (
	"net/http"

	"github.com/zhangkun/i3-composer/internal/store"
)

func writeBacklogTaskErrors(w http.ResponseWriter, issues []store.BacklogTaskFieldError) error {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": "任务契约未通过校验", "fields": issues,
	})
	return nil
}
