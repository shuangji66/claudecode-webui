package gateway

import (
	"fmt"
	"net/http"
	"strings"

	"ccweb/backend/internal/forge"
)

// handleForgeIssues 返回当前工作目录远端仓库的议题列表（只读）。
func (s *Server) handleForgeIssues(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	cwd, err := s.authorizedCwd(r.URL.Query().Get("cwd"))
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if err := s.gitScopeAllowed(r.Context(), cwd); err != nil {
		s.writeCwdError(w, err)
		return
	}
	q := r.URL.Query()
	state := strings.ToLower(strings.TrimSpace(q.Get("state")))
	switch state {
	case "", "open":
		state = "open"
	case "closed", "all":
	default:
		writeErr(w, "state 必须是 open / closed / all", http.StatusBadRequest)
		return
	}
	repo := forgeRepoAt(r.Context(), cwd)
	if repo.Forge == "" {
		writeJSON(w, map[string]any{"repo": nil, "issues": []forge.IssueListItem{}, "disabled": false, "error": ""})
		return
	}
	// 当前仓库所在平台开关没开（例如只开了 GitHub 却在看 GitLab 仓库）：返回空列表 +
	// disabled，让面板展示启用提示，而不是一条红色 403（与 Discussions 的 disabled 口径一致）。
	if !s.forgeEnabledForRepo(repo) {
		writeJSON(w, map[string]any{"repo": repo, "issues": []forge.IssueListItem{}, "disabled": true, "error": ""})
		return
	}
	items, err := svc.ListIssuesCached(r.Context(), repo, state, 30, q.Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"repo": repo, "issues": items, "disabled": false, "error": ""})
}

func forgeIssueRefFromQuery(w http.ResponseWriter, r *http.Request) (forge.IssueRef, bool) {
	q := r.URL.Query()
	if rawURL := strings.TrimSpace(q.Get("url")); rawURL != "" {
		ref, err := forge.ParseIssueURL(rawURL)
		if err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return forge.IssueRef{}, false
		}
		return ref, true
	}
	forgeKind := q.Get("forge")
	if forgeKind == "" {
		forgeKind = q.Get("platform")
	}
	ref := forge.IssueRef{
		Forge: forgeKind,
		Host:  q.Get("host"),
		Owner: q.Get("owner"),
		Repo:  q.Get("repo"),
	}
	num := 0
	_, _ = fmt.Sscan(q.Get("number"), &num)
	ref.Number = num
	if ref.Forge == "" || ref.Host == "" || ref.Owner == "" || ref.Repo == "" || ref.Number <= 0 {
		writeErr(w, "缺少议题参数（传 url，或 forge/host/owner/repo/number）", http.StatusBadRequest)
		return forge.IssueRef{}, false
	}
	if ref.Forge == "gitlab" {
		ref.URL = fmt.Sprintf("https://%s/%s/%s/-/issues/%d", ref.Host, ref.Owner, ref.Repo, ref.Number)
	} else {
		ref.URL = fmt.Sprintf("https://%s/%s/%s/issues/%d", ref.Host, ref.Owner, ref.Repo, ref.Number)
	}
	return ref, true
}

func (s *Server) handleForgeIssue(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeIssueRefFromQuery(w, r)
	if !ok {
		return
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge, Host: ref.Host}) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	detail, err := svc.IssueCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, detail)
}

func (s *Server) handleForgeIssueComments(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeIssueRefFromQuery(w, r)
	if !ok {
		return
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge, Host: ref.Host}) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	comments, err := svc.IssueCommentsCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"comments": comments})
}
