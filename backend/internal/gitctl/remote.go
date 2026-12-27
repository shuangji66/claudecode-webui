package gitctl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// NetOpts 是 git 网络操作（push/pull/fetch/ls-remote）的托管 CLI 凭据注入配置。
// 凭据通过 `-c credential.<proto>://<host>.helper=...` 临时传给 git，由 git 自己调用
// 托管 gh/glab 的 `auth git-credential` 子命令获取——后端不读取、不传递任何 token。
type NetOpts struct {
	// GitConfig 是 key=value 形式的临时 git config（转成 -c 参数，放在子命令前）。
	GitConfig []string
	// Env 是给 git 子进程附加的环境（如 GH_CONFIG_DIR，供 git 调起的 gh 子进程定位配置）。
	Env []string
}

func (n NetOpts) args() []string {
	out := make([]string, 0, len(n.GitConfig)*2)
	for _, kv := range n.GitConfig {
		out = append(out, "-c", kv)
	}
	return out
}

// runNet 是带网络超时与托管凭据 helper 的 git 调用。
func runNet(ctx context.Context, cwd string, n NetOpts, args ...string) (string, error) {
	nctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	full := append(n.args(), args...)
	return runWithEnv(nctx, cwd, n.Env, full...)
}

func remoteNameValid(ctx context.Context, root, remote string) (string, error) {
	remote = strings.TrimSpace(remote)
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, " \t\r\n:/") {
		return "", errors.New("git: 非法的远程名")
	}
	raw, err := run(ctx, root, "remote")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == remote {
			return remote, nil
		}
	}
	return "", errors.New("git: 远程不存在: " + remote)
}

// RemoteGetURL 返回指定 remote 的 fetch/push URL（remote 必须在 `git remote` 白名单里）。
func RemoteGetURL(ctx context.Context, cwd, remote string) (string, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return "", err
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = UpstreamRemote(ctx, root)
	}
	remote, err = remoteNameValid(ctx, root, remote)
	if err != nil {
		return "", err
	}
	out, err := run(ctx, root, "remote", "get-url", "--end-of-options", remote)
	return strings.TrimSpace(out), err
}

// UpstreamRemote 返回当前分支上游配置的 remote 名（没有上游时返回 origin 或第一个 remote）。
func UpstreamRemote(ctx context.Context, cwd string) string {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return "origin"
	}
	if out, err := run(ctx, root, "config", "--get", "branch."+currentBranchSafe(ctx, root)+".remote"); err == nil {
		if r := strings.TrimSpace(out); r != "" {
			return r
		}
	}
	if raw, err := run(ctx, root, "remote"); err == nil {
		lines := strings.Split(strings.TrimSpace(raw), "\n")
		for _, l := range lines {
			if strings.TrimSpace(l) == "origin" {
				return "origin"
			}
		}
		if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
			return strings.TrimSpace(lines[0])
		}
	}
	return "origin"
}

func currentBranchSafe(ctx context.Context, root string) string {
	out, _ := run(ctx, root, "symbolic-ref", "--short", "-q", "HEAD")
	return strings.TrimSpace(out)
}

// PushOptions 描述一次 git push。
type PushOptions struct {
	// Remote 为空时推上游（未设上游且分支非空时默认 origin）；非空必须在 `git remote` 列表内。
	Remote string
	// Branch 为空时：有上游且无 Force 走默认 `git push`，否则推当前分支到 Remote。
	Branch string
	// SetUpstream 为真时带 `-u` 建立跟踪。
	SetUpstream bool
	// ForceWithLease 为真时带 `--force-with-lease`（绝不使用裸 `--force`）。
	ForceWithLease bool
}

// Push 执行 git push（普通非快进会被远端拒绝，由用户先 pull 或显式确认 force-with-lease）。
func Push(ctx context.Context, cwd string, opts PushOptions, n NetOpts) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	remote := strings.TrimSpace(opts.Remote)
	if remote != "" {
		if _, err := remoteNameValid(ctx, root, remote); err != nil {
			return err
		}
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch != "" {
		if err := ValidateBranchName(ctx, root, branch); err != nil {
			return err
		}
	}

	args := []string{"push"}
	if opts.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	// 未显式指定远端与 -u 时：若当前分支有上游，解析上游配置的精确目标分支 ref
	//（branch.<name>.remote + branch.<name>.merge），既避免默认 push.default=simple 在
	// 上游分支名不同时拒绝，也不会把本地 foo 误推到 origin/main。
	curBranch := currentBranchSafe(ctx, root)
	if branch == "" {
		branch = curBranch
	}
	if remote == "" && !opts.SetUpstream && branch != "" && branch == curBranch {
		mergeRef := mustGitConfigGet(ctx, root, "branch."+branch+".merge")
		upRemote := mustGitConfigGet(ctx, root, "branch."+branch+".remote")
		if strings.HasPrefix(mergeRef, "refs/heads/") && len(mergeRef) > len("refs/heads/") && upRemote != "" {
			if targetBranch := strings.TrimPrefix(mergeRef, "refs/heads/"); ValidateBranchName(ctx, root, targetBranch) == nil {
				args = append(args, "--end-of-options", upRemote, "refs/heads/"+branch+":"+mergeRef)
				_, err := runNet(ctx, root, n, args...)
				return err
			}
		}
	}
	if remote == "" {
		remote = UpstreamRemote(ctx, root)
	}
	if opts.SetUpstream {
		args = append(args, "-u")
	}
	args = append(args, "--end-of-options", remote, "refs/heads/"+branch+":refs/heads/"+branch)
	_, err = runNet(ctx, root, n, args...)
	return err
}

// Sync 参考 DSH 的同步：先 `pull --ff-only` 再 `push`，任一步失败给出明确阶段说明。
func Sync(ctx context.Context, cwd string, n NetOpts) error {
	if err := PullWithEnv(ctx, cwd, n); err != nil {
		return fmt.Errorf("git 同步（拉取阶段）失败: %w", err)
	}
	if err := Push(ctx, cwd, PushOptions{}, n); err != nil {
		return fmt.Errorf("git 同步（推送阶段）失败: %w", err)
	}
	return nil
}

// FetchPrune 拉取指定 remote 并清理远端已删除分支的本地跟踪引用（`git fetch --prune`）。
func FetchPrune(ctx context.Context, cwd, remote string, n NetOpts) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	remote, err = remoteNameValid(ctx, root, remote)
	if err != nil {
		return err
	}
	_, err = runNet(ctx, root, n, "fetch", "--no-tags", "--prune", "--end-of-options", remote)
	return err
}

// RemoteBranchSha 用 `git ls-remote` 查询远端分支当前提交；返回 "" 表示远端已不存在该分支。
func RemoteBranchSha(ctx context.Context, cwd, remote, branch string, n NetOpts) (string, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return "", err
	}
	remote, err = remoteNameValid(ctx, root, remote)
	if err != nil {
		return "", err
	}
	if err := ValidateBranchName(ctx, root, branch); err != nil {
		return "", err
	}
	out, err := runNet(ctx, root, n, "ls-remote", "--heads", "--end-of-options", remote, "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "refs/heads/"+branch {
			return fields[0], nil
		}
	}
	return "", nil
}

// DeleteRemoteBranchGit 用 `git push <remote> --delete` 删除远端分支（fallback 路径）。
func DeleteRemoteBranchGit(ctx context.Context, cwd, remote, branch string, n NetOpts) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	remote, err = remoteNameValid(ctx, root, remote)
	if err != nil {
		return err
	}
	if err := ValidateBranchName(ctx, root, branch); err != nil {
		return err
	}
	_, err = runNet(ctx, root, n, "push", "--delete", "--end-of-options", remote, "refs/heads/"+branch)
	return err
}

// DeleteRemoteTrackingRef 删除本地缓存的远程跟踪引用（refs/remotes/<remote>/<branch>），
// 只动本地引用，绝不触碰远端仓库。仅允许删除真实存在且非符号引用的 refs/remotes/ 条目。
func DeleteRemoteTrackingRef(ctx context.Context, cwd, remoteRef string) error {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return err
	}
	remoteRef = strings.TrimSpace(remoteRef)
	if !strings.HasPrefix(remoteRef, "refs/remotes/") || strings.HasSuffix(remoteRef, "/HEAD") ||
		strings.ContainsAny(remoteRef, " \t\r\n") || strings.Contains(remoteRef, "..") {
		return errors.New("git: 非法的远程跟踪引用")
	}
	verified, err := knownBranchRef(ctx, root, remoteRef)
	if err != nil {
		return err
	}
	_, err = run(ctx, root, "update-ref", "-d", "--end-of-options", verified)
	return err
}

// ConfiguredRemotes 返回 `git remote` 配置的全部远程名集合。
func ConfiguredRemotes(ctx context.Context, cwd string) (map[string]bool, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return nil, err
	}
	raw, err := run(ctx, root, "remote")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out[s] = true
		}
	}
	return out, nil
}

// PruneNonRemoteRefs 清理 `refs/remotes/` 下首段不属于任何已配置 remote 的非符号引用
// （如 `git fetch origin pull/1/head:pr1/head` 留下的 `refs/remotes/pr1/head`）。
// `git fetch --prune` 只按已配置 remote 的 refspec 清理，永远碰不到这类引用。返回删除的完整 ref 列表。
func PruneNonRemoteRefs(ctx context.Context, cwd string) ([]string, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return nil, err
	}
	remotes, err := ConfiguredRemotes(ctx, root)
	if err != nil {
		return nil, err
	}
	raw, err := run(ctx, root, "for-each-ref", "--format=%(refname)%1f%(symref)", "refs/remotes")
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		parts := strings.SplitN(line, "\x1f", 2)
		if len(parts) != 2 || parts[1] != "" {
			continue
		}
		ref := parts[0]
		rest := strings.TrimPrefix(ref, "refs/remotes/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 || strings.HasSuffix(ref, "/HEAD") {
			continue
		}
		if remotes[rest[:slash]] {
			continue
		}
		if err := DeleteRemoteTrackingRef(ctx, root, ref); err == nil {
			removed = append(removed, ref)
		}
	}
	return removed, nil
}

// SplitRemoteTrackingRef 把 `refs/remotes/origin/feature/x` 拆成 (`origin`, `feature/x`, true)。
// 若第一段不是已配置的 git remote（例如 `git fetch origin pull/1/head:pr1/head` 留下的
// `refs/remotes/pr1/head`），返回 ("", "pr1/head", false)：它只是 `refs/remotes/` 命名空间下的
// 本地引用，调用方只能按本地引用清理或检出，不能去远端删分支。
func SplitRemoteTrackingRef(ctx context.Context, cwd, remoteRef string) (remote, branch string, isRemote bool, err error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return "", "", false, err
	}
	remoteRef = strings.TrimSpace(remoteRef)
	if !strings.HasPrefix(remoteRef, "refs/remotes/") {
		return "", "", false, errors.New("git: 不是远程跟踪引用")
	}
	rest := strings.TrimPrefix(remoteRef, "refs/remotes/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return "", "", false, errors.New("git: 无法解析远程引用: " + remoteRef)
	}
	candidate, tail := rest[:slash], rest[slash+1:]
	if err := ValidateBranchName(ctx, root, tail); err != nil {
		return "", "", false, err
	}
	if _, err := remoteNameValid(ctx, root, candidate); err != nil {
		if err := ValidateBranchName(ctx, root, rest); err != nil {
			return "", "", false, err
		}
		return "", rest, false, nil
	}
	return candidate, tail, true, nil
}

func mustGitConfigGet(ctx context.Context, root, key string) string {
	out, err := run(ctx, root, "config", "--get", "--end-of-options", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
