package gateway

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"ccweb/backend/internal/gitctl"
)

// 工作树路由全部走 decodeGitReq / gitExecCwd 的 cwd + 仓库根围栏；
// 新建的工作树目录另外用 ensureCwdAuthorizedReal 确认落在已授权工作区内，
// 保证随后拿它当 cwd 起会话（约定 11）与跑 Git 面板命令（约定 13）都合法。

func (s *Server) handleGitWorktrees(w http.ResponseWriter, r *http.Request) {
	cwd, ok := s.gitExecCwd(w, r)
	if !ok {
		return
	}
	wts, err := gitctl.ListWorktrees(r.Context(), cwd)
	if err != nil {
		writeGitError(w, err)
		return
	}
	bases, current, berr := gitctl.ListWorktreeBases(r.Context(), cwd)
	if berr != nil {
		bases = nil
	}
	root := ""
	if st, err := gitctl.ReadStatus(r.Context(), cwd); err == nil {
		root = st.Root
	}
	writeJSON(w, map[string]any{
		"worktrees": wts, "bases": bases, "current": current,
		"root": root, "worktree_dir": gitctl.WorktreeDirRel,
	})
}

type createWorktreeReq struct {
	Cwd    string `json:"cwd"`
	Branch string `json:"branch"`
	From   string `json:"from"`
	Fetch  bool   `json:"fetch"`
}

func (s *Server) handleGitWorktreeCreate(w http.ResponseWriter, r *http.Request) {
	var req createWorktreeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if !s.gitRootAuthorized(w, r, cwd) {
		return
	}
	res, err := gitctl.AddWorktree(r.Context(), cwd, gitctl.CreateWorktreeOptions{
		Name: req.Branch, From: req.From, Fetch: req.Fetch,
	})
	if err != nil {
		writeGitError(w, err)
		return
	}
	if err := s.ensureCwdAuthorizedReal(res.Path); err != nil {
		// 目录不在授权工作区（比如只授权了仓库下的子目录，而 .claude 在仓库根）：
		// 回滚刚建的目录，避免留下一个用户无法在面板里操作的半成品。
		_, _ = gitctl.RemoveWorktree(r.Context(), cwd, res.Path, true, true)
		writeErr(w, "工作树目录在授权工作区之外，已回滚：请把仓库根添加为工作区（"+filepath.Dir(filepath.Dir(res.Path))+"）", http.StatusForbidden)
		return
	}
	writeJSON(w, res)
}

type removeWorktreeReq struct {
	Cwd          string `json:"cwd"`
	Path         string `json:"path"`
	Force        bool   `json:"force"`
	DeleteBranch bool   `json:"delete_branch"`
}

func (s *Server) handleGitWorktreeRemove(w http.ResponseWriter, r *http.Request) {
	var req removeWorktreeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if !s.gitRootAuthorized(w, r, cwd) {
		return
	}
	// 移除前检查有没有存活的会话把该工作树当 cwd：有则拒绝（避免把运行中的模型脚下目录抽走）。
	if s.isWorktreePathInUse(req.Path) {
		writeErr(w, "仍有对话正在该工作树中运行，请先关闭或归档相关对话再移除", http.StatusConflict)
		return
	}
	deletedBranch, err := gitctl.RemoveWorktree(r.Context(), cwd, req.Path, req.Force, req.DeleteBranch)
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "branch_deleted": deletedBranch})
}

func (s *Server) isWorktreePathInUse(wtPath string) bool {
	clean := filepath.Clean(wtPath)
	for _, info := range s.d.Manager.List() {
		ic := filepath.Clean(info.Cwd)
		if ic == clean || strings.HasPrefix(ic, clean+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (s *Server) handleGitLocalDiff(w http.ResponseWriter, r *http.Request) {
	cwd, ok := s.gitExecCwd(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	res, err := gitctl.LocalDiffScope(r.Context(), cwd, q.Get("scope"), q.Get("base"), q.Get("head"))
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, res)
}
