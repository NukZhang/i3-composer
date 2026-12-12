package bff

import (
	"errors"
	"net/http"
	"strings"
)

// errModelNotAllowed 单独成一个哨兵错误：调用方据此回 422 与稳定错误码 MODEL_NOT_ALLOWED，
// 与「请求不合法」的 400 区分开——「模型不在白名单」是可以由页面纠正的选择错误。
var errModelNotAllowed = errors.New("模型不在白名单内")

// 对话模型白名单（Gitee #IL2D3K）。
//
// 模型是「每轮参数」而不是「会话身份」：会话的 DraftVersion 由草稿协议、提示词与部署默认
// 模型算出来，模型选择只影响当前轮请求，不参与版本摘要——否则换一次模型就会让已有会话
// 变成 409 SESSION_DRAFT_CHANGED。白名单由部署方通过 I3_AGENT_MODELS 声明，默认模型
// 始终在名单内；未配置时名单只有默认模型，页面上的选择器自然退化为不可切换。

// ConfigureModelCatalog 装载允许切换的模型名。空串忽略；默认模型始终补进名单第一位，
// 这样页面永远能选回默认，执行器也不会因为名单漏配把默认模型判成「不在白名单」。
func (s *Server) ConfigureModelCatalog(models []string) {
	s.ConfigureModelCatalogFrom(models, "env")
}

// ConfigureModelCatalogFrom 与 ConfigureModelCatalog 相同，只是显式声明名单来源：
// 未配置环境变量时调用方传 "default"，页面据此判断「只有默认模型、不可切换」。
func (s *Server) ConfigureModelCatalogFrom(models []string, source string) {
	seen := map[string]bool{}
	list := make([]string, 0, len(models)+1)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] || len(name) > 128 || strings.ContainsFunc(name, func(r rune) bool {
			return r <= ' ' || r == '"' || r == '\\' || r == 0x7f
		}) {
			return
		}
		seen[name] = true
		list = append(list, name)
	}
	add(s.DefaultModelName())
	for _, name := range models {
		add(name)
	}
	s.modelCatalog = list
	s.modelCatalogSource = source
}

// DefaultModelName 是部署方的默认模型；未配置模型客户端时返回空串。
func (s *Server) DefaultModelName() string {
	if s == nil || s.WorkerModel == nil {
		return ""
	}
	return s.WorkerModel.Name()
}

// ModelCatalog 返回当前可切换的模型列表与默认模型。未配置白名单时只有默认模型，
// source 说明名单是来自部署环境还是默认。
func (s *Server) ModelCatalog() (string, []string, string) {
	def := s.DefaultModelName()
	if len(s.modelCatalog) == 0 {
		if def == "" {
			return "", []string{}, "default"
		}
		return def, []string{def}, "default"
	}
	source := s.modelCatalogSource
	if source == "" {
		source = "env"
	}
	return def, append([]string(nil), s.modelCatalog...), source
}

// ModelCatalogAllows 判定模型名是否可被本轮使用。默认模型始终允许（名单可能尚未装载，
// 例如测试夹具直接装配执行器）；其余必须精确出现在名单里。
func (s *Server) ModelCatalogAllows(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if name == s.DefaultModelName() {
		return true
	}
	for _, allowed := range s.modelCatalog {
		if allowed == name {
			return true
		}
	}
	return false
}

// sessionExecutorModel 把账本里记的请求模型转成执行器参数：空串与默认模型都返回空串
// （执行器沿用部署默认），只有白名单内的覆盖值才真的透传给执行器。
func (s *Server) sessionExecutorModel(requested string) string {
	name := strings.TrimSpace(requested)
	if name == "" || name == s.DefaultModelName() || !s.ModelCatalogAllows(name) {
		return ""
	}
	return name
}

func (s *Server) registerModelCatalogRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/models", s.wrap(s.listSessionModels))
}

// listSessionModels 是页面模型选择器的唯一来源。未签名会话只回默认模型与空列表，
// 不回任何内部地址或上游标识——这份响应会被未登录的页面请求打到。
func (s *Server) listSessionModels(w http.ResponseWriter, _ *http.Request, c reqCtx) error {
	def, models, source := s.ModelCatalog()
	// 未签名会话只拿得到默认模型：页面在签发 Cookie 之前也会请求一次，这份响应不能泄露名单。
	if c.requireSigned() != nil {
		models, source = []string{}, "default"
		if def != "" {
			models = []string{def}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"default": def, "models": models, "source": source})
	return nil
}
