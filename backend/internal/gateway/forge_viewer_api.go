package gateway

import (
	"net/http"
	"strings"

	"ccweb/backend/internal/forge"
)

// handleForgeViewerIssues 返回登录用户跨仓库的开放议题列表（GitHub / GitLab）。
func (s *Server) handleForgeViewerIssues(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind := q.Get("forge")
	if kind != "github" && kind != "gitlab" {
		writeErr(w, "forge 参数必须是 github 或 gitlab", http.StatusBadRequest)
		return
	}
	host := strings.TrimSpace(q.Get("host"))
	if host == "" {
		host = map[string]string{"github": "github.com", "gitlab": "gitlab.com"}[kind]
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: kind, Host: host}) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	filter := forge.ViewerFilter(q.Get("filter"))
	switch filter {
	case forge.FilterReviewRequested, forge.FilterAuthored, forge.FilterInvolved:
	default:
		writeErr(w, "filter 必须是 review-requested / authored / involved", http.StatusBadRequest)
		return
	}
	if kind == "gitlab" && filter == forge.FilterInvolved {
		writeErr(w, "GitLab 议题列表暂不支持「我参与」筛选（GitLab API 限制）", http.StatusBadRequest)
		return
	}
	items, err := svc.ListIssuesForViewer(r.Context(), kind, host, filter, q.Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"issues": items})
}

// handleForgeViewerDiscussions 返回登录用户跨仓库的开放 GitHub Discussions 列表。
func (s *Server) handleForgeViewerDiscussions(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind := q.Get("forge")
	if kind == "" {
		kind = "github"
	}
	if kind != "github" {
		writeErr(w, "Discussions 只支持 GitHub", http.StatusBadRequest)
		return
	}
	host := strings.TrimSpace(q.Get("host"))
	if host == "" {
		host = "github.com"
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: kind, Host: host}) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	filter := forge.ViewerFilter(q.Get("filter"))
	switch filter {
	case forge.FilterReviewRequested, forge.FilterAuthored, forge.FilterInvolved:
	default:
		writeErr(w, "filter 必须是 review-requested / authored / involved", http.StatusBadRequest)
		return
	}
	items, err := svc.ListDiscussionsForViewer(r.Context(), kind, host, filter, q.Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"discussions": items})
}
