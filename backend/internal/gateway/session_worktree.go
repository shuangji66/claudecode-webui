package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ccweb/backend/internal/conversation"
	"ccweb/backend/internal/gitctl"
)

// noteSessionCwdChange 在会话工具结果里观察到 EnterWorktree / ExitWorktree 改换目录后调用：
// 同步内存中的 session.CurrentCwd 与 conversations.json 的 Record.Cwd（恢复 --resume 依赖它）。
func (s *Server) noteSessionCwdChange(sid, cwd string) {
	if sid == "" || cwd == "" {
		return
	}
	if err := s.ensureCwdAuthorizedReal(cwd); err != nil {
		// CLI 的 EnterWorktree 进了授权工作区外的目录（例如软链指向仓库外的 worktree）：
		// 不跟踪它，保持原目录，避免后续 --resume 与基线拍到未授权位置。
		return
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return
	}
	// 必须是真实存在的目录且确实位于某个 Git 仓库内（EnterWorktree/ExitWorktree 的源与目标都满足），
	// 防止非工作树工具的返回字段或脏数据把会话 cwd 指到无关目录。
	st, statErr := os.Stat(real)
	if statErr != nil || !st.IsDir() || gitctl.EnclosingRepo(real) == "" {
		return
	}
	if s.d.Manager != nil {
		if sess, ok := s.d.Manager.Get(sid); ok {
			sess.UpdateCwd(real)
		}
	}
	if s.d.Conversations != nil {
		_ = s.d.Conversations.SetCwd(sid, real)
	}
	// 若进入的是 .claude/worktrees/ 下的工作树，补记会话与工作树的关联（供归档清理与列表标记）。
	s.syncWorktreeMetadata(sid, real)
	if s.d.Conversations != nil {
		if rec, ok := s.d.Conversations.Get(sid); ok && rec.Worktree != nil && !strings.Contains(filepath.ToSlash(real), "/.claude/worktrees/") {
			// 离开了工作树回到其它目录（如 ExitWorktree 回到源目录）：不再标记「当前关联工作树」，
			// 避免用户退出后又在原目录继续工作时，归档把这个目录删掉。
			if filepath.Clean(real) == filepath.Clean(rec.Worktree.SourceCwd) {
				_ = s.d.Conversations.SetWorktree(sid, nil)
			}
		}
	}
}

// syncWorktreeMetadata 根据当前 cwd 是否落在某个仓库的 .claude/worktrees/ 下维护 rec.Worktree。
func (s *Server) syncWorktreeMetadata(sid, cwd string) {
	if s.d.Conversations == nil || !strings.Contains(filepath.ToSlash(cwd), "/.claude/worktrees/") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_, _, commonDir, err := gitctl.RepoScope(ctx, cwd)
	if err != nil || commonDir == "" {
		return
	}
	mainRoot := filepath.Dir(commonDir)
	rel, err := filepath.Rel(mainRoot, cwd)
	if err != nil || !strings.HasPrefix(rel, ".claude/worktrees/") {
		return
	}
	st, err := gitctl.ReadStatus(ctx, cwd)
	if err != nil || !st.IsRepo {
		return
	}
	rec, _ := s.d.Conversations.Get(sid)
	if rec.Worktree != nil && rec.Worktree.Path == cwd {
		return
	}
	_ = s.d.Conversations.SetWorktree(sid, &conversation.WorktreeRecord{
		Path: cwd, Branch: st.Branch, SourceCwd: mainRoot,
		Auto: isAutoPlaceholderBranch(st.Branch),
	})
}

// cleanupWorktreeOnArchive 在归档/删除对话时尝试回收它的托管工作树。
//
// 只回收**本应用/CLI 在 .claude/worktrees/ 下创建且当前没有未提交改动、未跟踪文件**的工作树；
// 移除工作树目录，但保留分支与提交（git worktree remove 本身就不删分支）。
// 归档时若用户开了「归档时不删除工作树」，直接跳过。
func (s *Server) cleanupWorktreeOnArchive(sessionID string, rec conversation.Record) {
	wt := rec.Worktree
	if wt == nil || wt.Path == "" || wt.SourceCwd == "" {
		return
	}
	if s.d.Settings != nil {
		if s.d.Settings.Get().WorktreeRetainOnArchive {
			return
		}
	}
	// 1) 若会话当前 cwd 仍在 worktree 内，先记录回源目录（Record.Cwd 回源目录，防止恢复时指向已删目录）。
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// 其它对话可能也被切到同一个工作树目录里：移除前必须确认没有别的存活会话在用，
	// 否则把另一条正在运行的对话脚下的目录删掉（会话本身刚 Close，不在 Manager.List 里）。
	if s.isWorktreePathInUse(wt.Path) {
		return
	}
	clean, err := gitctl.IsCleanWorktree(ctx, wt.Path)
	if err != nil || !clean {
		// 有未提交/未跟踪改动：保留目录，并保留会话 cwd（若目录还在），让用户自己决定。
		return
	}
	if _, err := gitctl.RemoveWorktree(ctx, wt.SourceCwd, wt.Path, false, false); err != nil {
		return
	}
	// 目录已移除：把 Record.Cwd 迁回源目录，清掉 Worktree 指针（分支仍在，仍可在 Git 面板看到）。
	_ = s.d.Conversations.SetCwd(sessionID, wt.SourceCwd)
	_ = s.d.Conversations.SetWorktree(sessionID, nil)
}

// handleConversationWorktreeRestore 把一条对话移回它的源工作目录，或恢复已删除的工作树目录。
func (s *Server) handleConversationWorktreeRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Mode string `json:"mode"` // "restore" 恢复原工作树目录 | "leave" 离开工作树回到源目录
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || req.ID == "" {
		writeErr(w, "参数无效", http.StatusBadRequest)
		return
	}
	if s.d.Conversations == nil {
		writeErr(w, "对话存储未启用", http.StatusServiceUnavailable)
		return
	}
	rec, ok := s.d.Conversations.Get(req.ID)
	if !ok || rec.Worktree == nil {
		writeErr(w, "该对话没有关联的工作树", http.StatusNotFound)
		return
	}
	wt := rec.Worktree
	switch req.Mode {
	case "leave":
		if err := s.ensureCwdAuthorizedReal(wt.SourceCwd); err != nil {
			writeErr(w, "源工作目录未授权", http.StatusForbidden)
			return
		}
		if sess, ok := s.d.Manager.Get(req.ID); ok {
			sess.UpdateCwd(wt.SourceCwd)
		}
		_ = s.d.Conversations.SetCwd(req.ID, wt.SourceCwd)
		_ = s.d.Conversations.SetWorktree(req.ID, nil)
		writeJSON(w, map[string]any{"ok": true, "cwd": wt.SourceCwd})
	case "restore":
		if err := gitctl.RestoreWorktreeAt(r.Context(), wt.SourceCwd, wt.Branch, wt.Path); err != nil {
			writeGitError(w, err)
			return
		}
		if err := s.ensureCwdAuthorizedReal(wt.Path); err != nil {
			writeErr(w, "工作树目录未授权", http.StatusForbidden)
			return
		}
		if sess, ok := s.d.Manager.Get(req.ID); ok {
			sess.UpdateCwd(wt.Path)
		}
		_ = s.d.Conversations.SetCwd(req.ID, wt.Path)
		writeJSON(w, map[string]any{"ok": true, "cwd": wt.Path})
	default:
		writeErr(w, "mode 只支持 restore 或 leave", http.StatusBadRequest)
	}
}

// dropPendingWorktreeOnClose 在会话关闭且尚未发出首条消息（未落 Record）时回收预建的干净工作树，
// 防止「点了发送但进程秒退 / 建完没发就关」留下磁盘孤儿目录与 pending map 条目。
func (s *Server) dropPendingWorktreeOnClose(sessionID string) {
	s.worktreeMu.Lock()
	wt := s.pendingWorktrees[sessionID]
	delete(s.pendingWorktrees, sessionID)
	s.worktreeMu.Unlock()
	if wt == nil {
		return
	}
	if s.d.Conversations != nil {
		if _, exists := s.d.Conversations.Get(sessionID); exists {
			// 已有元数据说明发过消息，交给归档/手动清理流程，不在普通进程重启时删工作树。
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	clean, err := gitctl.IsCleanWorktree(ctx, wt.Path)
	if err == nil && clean {
		_, _ = gitctl.RemoveWorktree(ctx, wt.SourceCwd, wt.Path, false, false)
	}
}

// latestSessionCwd 返回会话当前 cwd（若存活且可读），否则回退 fallback。
func (s *Server) latestSessionCwd(id, fallback string) string {
	if s.d.Manager != nil {
		for _, info := range s.d.Manager.List() {
			if info.ID == id && info.Cwd != "" {
				return info.Cwd
			}
		}
	}
	return fallback
}
