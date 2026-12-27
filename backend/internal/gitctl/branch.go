package gitctl

import (
	"context"
	"errors"
	"strings"
)

// LocalBranchInfo 是分支管理列表里的本地分支。
type LocalBranchInfo struct {
	Name         string `json:"name"`
	Head         string `json:"head,omitempty"`
	Upstream     string `json:"upstream,omitempty"`
	CheckedOutAt string `json:"checked_out_at,omitempty"` // 非空表示已被某个工作树占用
	Merged       bool   `json:"merged"`                   // 是否已合并进当前 HEAD（影响 -d 能否删）
	Current      bool   `json:"current"`                  // 是否当前仓库 cwd 检出的分支
}

// ListLocalBranches 列出全部本地分支及其 worktree 占用情况。
func ListLocalBranches(ctx context.Context, cwd string) ([]LocalBranchInfo, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return nil, err
	}
	current := ""
	if raw, err := run(ctx, root, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		current = strings.TrimSpace(raw)
	}
	raw, err := run(ctx, root,
		"for-each-ref", "--format=%(refname)%1f%(objectname:short)%1f%(upstream:short)%1f%(worktreepath)",
		"refs/heads")
	if err != nil {
		return nil, err
	}
	merged := map[string]bool{}
	if mOut, merr := run(ctx, root, "for-each-ref", "--merged", "HEAD", "--format=%(refname)", "refs/heads"); merr == nil {
		for _, line := range strings.Split(mOut, "\n") {
			if s := strings.TrimSpace(line); s != "" {
				merged[s] = true
			}
		}
	}
	out := []LocalBranchInfo{}
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 4 {
			continue
		}
		full := parts[0]
		name := strings.TrimPrefix(full, "refs/heads/")
		out = append(out, LocalBranchInfo{
			Name:         name,
			Head:         parts[1],
			Upstream:     parts[2],
			CheckedOutAt: parts[3],
			Merged:       merged[full],
			Current:      name == current,
		})
	}
	return out, nil
}

// localBranchExists 判断本地分支是否存在。
func localBranchExists(ctx context.Context, root, name string) (bool, error) {
	err := runQuietCheck(ctx, root, "show-ref", "--verify", "--quiet", "--end-of-options", "refs/heads/"+name)
	return err == nil, nil
}

// runQuietCheck 只关心退出码的 git 调用。
func runQuietCheck(ctx context.Context, root string, args ...string) error {
	_, err := run(ctx, root, args...)
	return err
}

// resolveBranchStartPoint 校验分支起点：空 = HEAD，非空必须是已存在的本地或远程分支 ref。
func resolveBranchStartPoint(ctx context.Context, root, from string) (string, error) {
	from = strings.TrimSpace(from)
	if from == "" || from == "HEAD" {
		return "HEAD", nil
	}
	if strings.HasPrefix(from, "refs/") {
		return knownBranchRef(ctx, root, from)
	}
	// 允许传本地分支短名（如 main），但必须确实存在于 refs/heads（不给任意 rev 混入）。
	if err := ValidateBranchName(ctx, root, from); err != nil {
		return "", err
	}
	if exists, _ := WorktreeBranchExists(ctx, root, from); exists {
		return "refs/heads/" + from, nil
	}
	return "", errors.New("git: 未知的起点分支: " + from)
}

// CreateBranch 新建本地分支；checkoutBranch 为真时同时把 cwd 所在工作树切过去。
// fromRef 为空时从当前 HEAD 建；远程 ref 起点在 checkout 时自动建立跟踪。
func CreateBranch(ctx context.Context, cwd, name, fromRef string, checkoutBranch bool) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if err := ValidateBranchName(ctx, root, name); err != nil {
		return err
	}
	if exists, _ := WorktreeBranchExists(ctx, root, name); exists {
		return errors.New("git: 分支已存在: " + name)
	}
	start, err := resolveBranchStartPoint(ctx, root, fromRef)
	if err != nil {
		return err
	}
	if checkoutBranch {
		args := []string{"checkout"}
		if strings.HasPrefix(start, "refs/remotes/") {
			args = append(args, "--track")
		}
		args = append(args, "-b", name, "--end-of-options", start)
		_, err = run(ctx, root, args...)
		return err
	}
	_, err = run(ctx, root, "branch", "--end-of-options", name, start)
	return err
}

// CheckoutRemoteBranch 把远程跟踪分支检出为本地分支（不存在时 --track 创建）。
// 返回本地分支短名。已在工作区或其它工作树检出时由 git 拒绝并给出明确原因。
func CheckoutRemoteBranch(ctx context.Context, cwd, remoteRef string) (string, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return "", err
	}
	remoteRef = strings.TrimSpace(remoteRef)
	verified, err := knownBranchRef(ctx, root, remoteRef)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(verified, "refs/remotes/") || strings.HasSuffix(verified, "/HEAD") {
		return "", errors.New("git: 不是有效的远程分支")
	}
	rest := strings.TrimPrefix(verified, "refs/remotes/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", errors.New("git: 无法解析远程分支名: " + verified)
	}
	remoteName := rest[:slash]
	name := rest[slash+1:]
	track := false
	if _, rerr := remoteNameValid(ctx, root, remoteName); rerr != nil {
		// 非已配置远程的前缀（如 refs/remotes/pr1/head）：不能 --track，生成本地分支名。
		name = strings.ReplaceAll(rest, "/", "-")
	} else {
		track = true
	}
	if err := ValidateBranchName(ctx, root, name); err != nil {
		return "", err
	}
	if exists, _ := WorktreeBranchExists(ctx, root, name); exists {
		for _, w := range wtsMustList(ctx, root) {
			if w.Branch == name && w.Path != root {
				return "", errors.New("git: 本地分支「" + name + "」已在工作树中检出: " + w.Path + "，可直接「查看」或在该工作树操作")
			}
		}
		if err := Checkout(ctx, root, name); err != nil {
			return "", err
		}
		return name, nil
	}
	args := []string{"checkout"}
	if track {
		args = append(args, "--track")
	}
	args = append(args, "-b", name, "--end-of-options", verified)
	if _, err := run(ctx, root, args...); err != nil {
		return "", err
	}
	return name, nil
}

// DeleteBranch 删除本地分支：force=false 用 -d（未合并或已推送检查由 git 把关），force=true 用 -D。
func DeleteBranch(ctx context.Context, cwd, name string, force bool) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if err := ValidateBranchName(ctx, root, name); err != nil {
		return err
	}
	if exists, _ := WorktreeBranchExists(ctx, root, name); !exists {
		return errors.New("git: 本地分支不存在: " + name)
	}
	// 预检其它工作树占用，给出比 git stderr 更清楚的中文原因。
	if wts, werr := ListWorktreesAt(ctx, root); werr == nil {
		for _, w := range wts {
			if w.Branch == name {
				return errors.New("git: 分支「" + name + "」正在工作树中检出（" + w.Path + "），请先移除该工作树")
			}
		}
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err = run(ctx, root, "branch", flag, "--end-of-options", name)
	return err
}

// RenameBranch 重命名本地分支（不覆盖已有分支）。
func RenameBranch(ctx context.Context, cwd, oldName, newName string) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if err := ValidateBranchName(ctx, root, newName); err != nil {
		return err
	}
	if exists, _ := WorktreeBranchExists(ctx, root, oldName); !exists {
		return errors.New("git: 本地分支不存在: " + oldName)
	}
	if newName != oldName {
		if exists, _ := WorktreeBranchExists(ctx, root, newName); exists {
			return errors.New("git: 分支已存在: " + newName)
		}
	}
	_, err = run(ctx, root, "branch", "-m", "--end-of-options", oldName, newName)
	return err
}

// PruneWorktrees 清理已不存在目录的工作树登记（`git worktree prune`）。
func PruneWorktrees(ctx context.Context, cwd string) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	_, err = run(ctx, root, "worktree", "prune")
	return err
}
