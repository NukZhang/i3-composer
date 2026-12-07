package bff

import (
	"net/http"
	"strings"
)

// 005 的四组读取/写入接口：项目现状、issue 同步、单元评审。
//
// 本任务（T004）只把路由与请求形状定下来，handler 一律回 501「未实现」。
// 先落路由的理由：前端与 e2e 从第一天就能对着稳定的路径与响应形状写断言，
// 后面每条实现只替换这一层的行为，不用再改路由表。501 也让人一眼看出
// 「接口在、功能还没接」，而不是把 404 误当成路径写错。
//
// 权限仍然先判：未登录直接 404，登录了但角色不够直接 403——这与其它接口一致，
// 不能在「未实现」时把权限检查也省掉，否则真实实现上线时才发现越权路径。
func (s *Server) repoBaselineNotImplemented(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActPbc); err != nil {
		return err
	}
	writeNotImplemented(w, "项目仓库现状")
	return nil
}

func (s *Server) syncProjectIssuesNotImplemented(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	if err := Require(c.Role, ActBacklog); err != nil {
		return err
	}
	writeNotImplemented(w, "从仓库同步需求")
	return nil
}

func (s *Server) unitReviewNotImplemented(w http.ResponseWriter, r *http.Request, c reqCtx) error {
	// 读评审与发起评审都按「项目负责人」判：评审是交付动作，不是浏览动作。
	if err := Require(c.Role, ActPbc); err != nil {
		return err
	}
	writeNotImplemented(w, "单元交付评审")
	return nil
}

// writeNotImplemented 回 501，并给出可读的下一步。
//
// 用 501 而不是 404/500：404 会被当成「路径不存在」，500 会被当成「服务坏了」，
// 501 是「这个能力还没接上」，客户端与日志都能据此区分。
func writeNotImplemented(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"error": strings.TrimSpace(what) + "：接口已定，实现待接（005）",
	})
}
