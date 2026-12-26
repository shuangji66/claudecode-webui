package gateway

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"ccweb/backend/internal/gitctl"
	"ccweb/backend/internal/settings"
)

// 自动分支占位名形如 ccweb/15b93e8a（或撞名后缀 ccweb/15b93e8a-a1b2）。
// 只有仍处于这个形态（且 WorktreeRecord.Auto 为真）的分支才会被自动标题语义化改名；
// 用户手填的分支、或事后手动改过的分支（名字不再匹配）一律不动。
var autoPlaceholderBranchRe = regexp.MustCompile(`^ccweb/[0-9a-f]{8}(-[0-9a-f]{4})?$`)

func isAutoPlaceholderBranch(branch string) bool {
	return autoPlaceholderBranchRe.MatchString(strings.TrimSpace(branch))
}

// maybeSemanticWorktreeBranch 在自动标题成功写入后调用：
// 把仍是自动占位名的工作树分支改名为 `ccweb/<英文语义 slug>`。
//
// 只改分支名、绝不搬目录（进程 cwd / Record.Cwd / 转录归档路径都绑定在原目录上）。
// 任何一步校验失败都安静放弃，不记异常日志刷屏、不影响对话本身。
func (s *Server) maybeSemanticWorktreeBranch(id, title, promptText string) {
	if s.d.Conversations == nil || id == "" {
		return
	}
	rec, ok := s.d.Conversations.Get(id)
	if !ok || rec.Deleted || rec.SupersededBy != "" || rec.Worktree == nil {
		return
	}
	wt := rec.Worktree
	if !wt.Auto || wt.Path == "" || !isAutoPlaceholderBranch(wt.Branch) {
		// 分支已被用户改成自定义名字（或手动改过名）：去掉 Auto 标记，以后不再自动碰。
		if wt.Auto && wt.Path != "" {
			_, _ = s.d.Conversations.SetWorktreeBranch(id, wt.Path, wt.Branch, wt.Branch, true)
		}
		return
	}
	// 会话当前目录必须还在这个工作树里：用户已 ExitWorktree 离开的不动。
	cwd := s.latestSessionCwd(id, rec.Cwd)
	if cwd == "" || filepath.Clean(cwd) != filepath.Clean(wt.Path) {
		return
	}

	// 同一对话同时只跑一个语义改名任务（every-prompt 下多条标题连续回来时不叠加请求）。
	s.worktreeMu.Lock()
	if s.wtRenaming == nil {
		s.wtRenaming = make(map[string]bool)
	}
	if s.wtRenaming[id] {
		s.worktreeMu.Unlock()
		return
	}
	s.wtRenaming[id] = true
	s.worktreeMu.Unlock()
	defer func() {
		s.worktreeMu.Lock()
		delete(s.wtRenaming, id)
		s.worktreeMu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	st := s.d.Settings.Get()
	providerID, model := rec.Provider, rec.Model
	if providerID == "" || model == "" {
		if p, m, ok := st.Active(); ok {
			providerID, model = p.ID, m
		}
	}
	slug := ""
	if p, ok := st.Provider(providerID); ok && model != "" {
		got, err := settings.GenerateBranchSlug(ctx, p, model, title, promptText)
		if err == nil {
			slug = got
		}
	}
	// 模型没给出可用 slug 时，从标题（或首条消息）里的英文词本地兜底；纯中文则保留原名（不硬转拼音），
	// Auto 保持为真，等下一次有可用 slug 时再试。
	if slug == "" {
		slug = settings.FallbackBranchSlug(strings.TrimSpace(title + " " + promptText))
	}
	if slug == "" {
		return
	}

	candidate := uniqueSlugBranch(ctx, wt.Path, "ccweb/"+slug, id)
	if candidate == "" || candidate == wt.Branch {
		return
	}
	if err := gitctl.ValidateBranchName(ctx, wt.Path, candidate); err != nil {
		return
	}

	// 执行前最后一道复核：请求飞行途中用户手动改过名 / 换了工作树 / 归档了对话则放弃。
	latest, ok := s.d.Conversations.Get(id)
	if !ok || latest.Deleted || latest.SupersededBy != "" || latest.Worktree == nil {
		return
	}
	if !latest.Worktree.Auto || latest.Worktree.Branch != wt.Branch ||
		filepath.Clean(latest.Worktree.Path) != filepath.Clean(wt.Path) {
		return
	}
	liveCwd := s.latestSessionCwd(id, latest.Cwd)
	if liveCwd == "" || filepath.Clean(liveCwd) != filepath.Clean(wt.Path) {
		return
	}

	// 同步元数据：一旦分支已改名成功而元数据写盘失败，下次进来 st.Branch 已不是 wt.Branch，
	// 旧逻辑会每次报「当前分支已变」直接放弃、永远停留在错的记录。因此：
	// 1) 每次写元数据最多重试 2 次（共 3 次，间隔 100ms）；
	// 2) RenameWorktreeBranch 失败时，读一次真实分支确认是否上次已成功改成了 candidate（自愈）。
	renameErr := gitctl.RenameWorktreeBranch(ctx, wt.Path, wt.Branch, candidate)
	if renameErr != nil {
		// 若真实分支已经是本次目标名（上次改名成功但元数据没写上），直接走下方元数据落盘；否则放弃。
		curSt, rerr := gitctl.ReadStatus(ctx, wt.Path)
		if rerr != nil || curSt.Branch != candidate {
			return
		}
	}
	for attempt := 0; attempt < 3; attempt++ {
		changed, werr := s.d.Conversations.SetWorktreeBranch(id, wt.Path, wt.Branch, candidate, true)
		if werr != nil {
			if attempt < 2 {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return
		}
		if changed {
			s.BroadcastConversationWorktree(id, candidate)
			return
		}
		if curRec, ok := s.d.Conversations.Get(id); ok && curRec.Worktree != nil && curRec.Worktree.Branch == candidate {
			s.BroadcastConversationWorktree(id, candidate)
		}
		return
	}
}

// uniqueSlugBranch 生成不冲突的目标分支名：原名被占时追加会话 UUID 的前 4 位短码。
func uniqueSlugBranch(ctx context.Context, repoDir, base, sessionID string) string {
	if exists, _ := gitctl.WorktreeBranchExists(ctx, repoDir, base); !exists {
		return base
	}
	short := strings.ReplaceAll(strings.ToLower(sessionID), "-", "")
	if len(short) > 4 {
		short = short[:4]
	}
	if short == "" {
		return ""
	}
	cand := base + "-" + short
	if len(cand) > 120 {
		cand = cand[:120]
	}
	if exists, _ := gitctl.WorktreeBranchExists(ctx, repoDir, cand); exists {
		return ""
	}
	return cand
}

// noteManualBranchRename 在用户通过 Git 面板手动重命名分支后，同步 conversations.json 里
// 引用该分支的 WorktreeRecord.Branch 并关掉 Auto（用户起的名字绝不再被自动标题覆盖）。
// 只同步与 repoCwd 属于同一个 Git 仓库的对话，避免不同仓库里同名分支被串改。
func (s *Server) noteManualBranchRename(repoCwd, oldName, newName string) {
	if s.d.Conversations == nil || oldName == "" || newName == "" || oldName == newName {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, commonDir, err := gitctl.RepoScope(ctx, repoCwd)
	if err != nil || commonDir == "" {
		return
	}
	for _, rec := range s.d.Conversations.List() {
		if rec.Worktree == nil || rec.Worktree.Branch != oldName {
			continue
		}
		wtCommonDir := ""
		if rec.Worktree.Path != "" {
			_, _, cd, scErr := gitctl.RepoScope(ctx, rec.Worktree.Path)
			wtCommonDir = cd
			if scErr != nil || cd == "" {
				continue
			}
		}
		if wtCommonDir != commonDir {
			continue
		}
		if changed, err := s.d.Conversations.SetWorktreeBranch(rec.ID, rec.Worktree.Path, oldName, newName, true); err == nil && changed {
			s.BroadcastConversationWorktree(rec.ID, newName)
		}
	}
}
