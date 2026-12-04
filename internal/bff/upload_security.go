package bff

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/zhangkun/i3-composer/internal/store"
)

const uploadSecurityLedger = "@security-uploads"

type uploadRejection struct {
	ProjectID       string `json:"projectId"`
	UnitID          string `json:"unitId,omitempty"`
	RegistrationSeq int    `json:"registrationSeq,omitempty"`
	Target          string `json:"target"`
	MediaType       string `json:"mediaType,omitempty"`
	Rule            string `json:"rule"`
}

func unitUploadRejection(unit store.Unit, target string) uploadRejection {
	return uploadRejection{ProjectID: unit.Proj, UnitID: unit.ID, RegistrationSeq: unit.RegistrySeq, Target: target}
}

func (s *Server) rejectUpload(r *http.Request, actor Role, event uploadRejection, rule string, data []byte, rejection error) error {
	switch {
	case errors.Is(rejection, errTooLarge):
		event.Rule = "size-limit"
	case errors.Is(rejection, errBadRequest):
		event.Rule = rule
	default:
		return rejection
	}
	if len(data) > 0 {
		event.MediaType = http.DetectContentType(data)
	}
	// 拒绝请求的审计独立于制品版本线，避免无效上传影响当前草稿。
	// 只登记已确认的归属和规则，不把文件名、正文或解析错误写入事件。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	if _, err := s.Log.Append(ctx, uploadSecurityLedger, store.FactUploadRejected, actor.String(), event); err != nil {
		// 账本不可用时保留原拒绝状态和安全摘要，运维日志省略底层错误内容。
		slog.ErrorContext(ctx, "上传拒绝审计落账失败",
			"projectId", event.ProjectID, "unitId", event.UnitID, "registrationSeq", event.RegistrationSeq,
			"role", actor.String(), "target", event.Target, "rule", event.Rule, "mediaType", event.MediaType)
	}
	return rejection
}
