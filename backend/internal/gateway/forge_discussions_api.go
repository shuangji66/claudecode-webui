package gateway

import (
	"fmt"
	"net/http"
	"strings"

	"ccweb/backend/internal/forge"
)

// handleForgeDiscussions 返回当前工作目录远端仓库的 GitHub Discussions 列表（只读）。
// GitLab 没有对应的独立讨论区：返回空列表，由前端按 repo.forge 展示说明。
func (s *Server) handleForgeDiscussions(w http.ResponseWriter, r *http.Request) {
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
		writeJSON(w, map[string]any{"repo": nil, "discussions": []forge.DiscussionListItem{}, "disabled": false, "error": ""})
		return
	}
	if repo.Forge != "github" {
		writeJSON(w, map[string]any{"repo": repo, "discussions": []forge.DiscussionListItem{}, "disabled": false, "error": ""})
		return
	}
	if !s.forgeEnabledForRepo(repo) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	items, disabled, err := svc.ListDiscussionsCached(r.Context(), repo, state, 30, q.Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"repo": repo, "discussions": items, "disabled": disabled, "error": ""})
}

func forgeDiscussionRefFromQuery(w http.ResponseWriter, r *http.Request) (forge.DiscussionRef, bool) {
	q := r.URL.Query()
	if rawURL := strings.TrimSpace(q.Get("url")); rawURL != "" {
		ref, err := forge.ParseDiscussionURL(rawURL)
		if err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return forge.DiscussionRef{}, false
		}
		return ref, true
	}
	forgeKind := q.Get("forge")
	if forgeKind == "" {
		forgeKind = q.Get("platform")
	}
	if forgeKind == "" {
		forgeKind = "github"
	}
	if forgeKind != "github" {
		writeErr(w, "Discussions 只支持 GitHub", http.StatusBadRequest)
		return forge.DiscussionRef{}, false
	}
	ref := forge.DiscussionRef{
		Forge: forgeKind,
		Host:  q.Get("host"),
		Owner: q.Get("owner"),
		Repo:  q.Get("repo"),
	}
	num := 0
	_, _ = fmt.Sscan(q.Get("number"), &num)
	ref.Number = num
	if ref.Host == "" || ref.Owner == "" || ref.Repo == "" || ref.Number <= 0 {
		writeErr(w, "缺少讨论参数（传 url，或 host/owner/repo/number）", http.StatusBadRequest)
		return forge.DiscussionRef{}, false
	}
	ref.URL = fmt.Sprintf("https://%s/%s/%s/discussions/%d", ref.Host, ref.Owner, ref.Repo, ref.Number)
	return ref, true
}

func (s *Server) handleForgeDiscussion(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeDiscussionRefFromQuery(w, r)
	if !ok {
		return
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge, Host: ref.Host}) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	detail, err := svc.DiscussionCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, detail)
}

func (s *Server) handleForgeDiscussionComments(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeDiscussionRefFromQuery(w, r)
	if !ok {
		return
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge, Host: ref.Host}) {
		writeErr(w, "对应平台的代码托管功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	comments, total, err := svc.DiscussionCommentsCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"comments": comments, "total": total})
}
