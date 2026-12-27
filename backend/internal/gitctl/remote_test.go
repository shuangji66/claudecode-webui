package gitctl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPushSyncFetchPruneAndTrackingRefDelete(t *testing.T) {
	root := setupWorktreeRepo(t)
	origin := setupBareRemote(t, root) // 已推 main 并设 refs/remotes/origin/main
	ctx := context.Background()
	// setupBareRemote 只 push 未 -u，设上游：
	gitRunT(t, root, "branch", "--set-upstream-to=origin/main", "main")

	// 1. 本地提交并推送
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunT(t, root, "add", "b.txt")
	gitRunT(t, root, "commit", "-q", "-m", "second")
	if err := Push(ctx, root, PushOptions{}, NetOpts{}); err != nil {
		t.Fatalf("push to upstream failed: %v", err)
	}
	// 2. 推新分支带 SetUpstream
	if err := CreateBranch(ctx, root, "feat/push", "main", true); err != nil {
		t.Fatal(err)
	}
	if err := Push(ctx, root, PushOptions{SetUpstream: true}, NetOpts{}); err != nil {
		t.Fatalf("push -u new branch failed: %v", err)
	}
	up, err := run(ctx, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil || strings.TrimSpace(up) != "origin/feat/push" {
		t.Fatalf("upstream after -u = %q err=%v", up, err)
	}

	// 3. 模拟远端 topic-a 被删 → 本地 origin/topic-a 残留 → FetchPrune 清掉。
	sha, err := RemoteBranchSha(ctx, root, "origin", "topic-a", NetOpts{})
	if err != nil || sha == "" {
		t.Fatalf("topic-a should exist remotely initially: %q %v", sha, err)
	}
	gitRunT(t, root, "--git-dir", origin, "update-ref", "-d", "refs/heads/topic-a")
	// fetch --prune 前本地缓存还在
	_ = Fetch(ctx, root)
	if w, _ := run(ctx, root, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/topic-a"); strings.TrimSpace(w) == "" {
		// Fetch 不应 prune；若已空说明 refspec 不同，直接手动确保存在
		t.Log("tracking ref was absent after fetch (expected if refspec didn't cover it)")
	}
	// 手动造一条本地跟踪引用用于测 DeleteRemoteTrackingRef 只删引用不删本地分支
	if err := CreateBranch(ctx, root, "keep-local-topic-a", "main", false); err != nil {
		t.Fatal(err)
	}
	gitRunT(t, root, "update-ref", "refs/remotes/origin/keep-local-topic-a", "main")
	if err := DeleteRemoteTrackingRef(ctx, root, "refs/remotes/origin/keep-local-topic-a"); err != nil {
		t.Fatalf("DeleteRemoteTrackingRef: %v", err)
	}
	if exists, _ := WorktreeBranchExists(ctx, root, "keep-local-topic-a"); !exists {
		t.Fatal("删除远程跟踪引用不应删除本地分支")
	}
	// 拒绝删 refs/heads 或 origin/HEAD
	if err := DeleteRemoteTrackingRef(ctx, root, "refs/remotes/origin/HEAD"); err == nil {
		t.Fatal("origin/HEAD 符号引用不应被删")
	}

	// 4. DeleteRemoteBranchGit 远端删分支
	if err := DeleteRemoteBranchGit(ctx, root, "origin", "topic-a", NetOpts{}); err != nil {
		t.Fatalf("DeleteRemoteBranchGit: %v", err)
	}
	if sha, err := RemoteBranchSha(ctx, root, "origin", "topic-a", NetOpts{}); err != nil || sha != "" {
		t.Fatalf("remote topic-a should be gone: %q %v", sha, err)
	}
	// FetchPrune 清理残留
	if err := FetchPrune(ctx, root, "origin", NetOpts{}); err != nil {
		t.Fatalf("FetchPrune: %v", err)
	}
	if w, _ := run(ctx, root, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/topic-a"); strings.TrimSpace(w) != "" {
		t.Fatalf("fetch --prune 后本地 origin/topic-a 仍存在: %q", w)
	}

	// 5. 非快进 push 应被拒绝（不裸 force）
	other := t.TempDir()
	gitRunT(t, root, "clone", "-q", "-b", "feat/push", origin, other)
	gitRunT(t, other, "config", "user.email", "t@t")
	gitRunT(t, other, "config", "user.name", "t")
	gitRunT(t, other, "config", "commit.gpgsign", "false")
	_ = os.WriteFile(filepath.Join(other, "c.txt"), []byte("c\n"), 0o644)
	gitRunT(t, other, "add", "c.txt")
	gitRunT(t, other, "commit", "-q", "-m", "other")
	gitRunT(t, other, "push", "-q", "origin", "HEAD:refs/heads/feat/push")
	if err := Push(ctx, root, PushOptions{Branch: "feat/push"}, NetOpts{}); err == nil {
		t.Fatal("非快进推送应失败")
	}
	// 本地 tracking ref 过旧：--force-with-lease 必须拒绝（stale info），保护远端刚推的新提交。
	if err := Push(ctx, root, PushOptions{Branch: "feat/push", ForceWithLease: true}, NetOpts{}); err == nil {
		t.Fatal("tracking ref 过旧时 force-with-lease 应拒绝")
	}
	_ = Fetch(ctx, root)
	if err := Push(ctx, root, PushOptions{Branch: "feat/push", ForceWithLease: true}, NetOpts{}); err != nil {
		t.Fatalf("fetch 后 force-with-lease 应成功: %v", err)
	}
}

func TestRemoteGetURLEmptyRemoteAndUpstreamBranchNameMapping(t *testing.T) {
	root := setupWorktreeRepo(t)
	origin := setupBareRemote(t, root)
	ctx := context.Background()
	gitRunT(t, root, "push", "-q", "origin", "main:refs/heads/different-upstream")
	gitRunT(t, root, "fetch", "-q", "origin", "main:refs/remotes/origin/different-upstream")
	gitRunT(t, root, "branch", "--set-upstream-to=origin/different-upstream", "main")

	// 空 remote 必须回退到上游 remote（此前 remoteNameValid 先拒绝空串导致默认推送 400）。
	u, err := RemoteGetURL(ctx, root, "")
	if err != nil || u != origin {
		t.Fatalf("RemoteGetURL(\"\") = %q, %v want %q", u, err, origin)
	}

	// 本地 main 跟踪 origin/different-upstream：默认 push 必须推到 different-upstream 而非 origin/main。
	if err := os.WriteFile(filepath.Join(root, "local.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunT(t, root, "add", "local.txt")
	gitRunT(t, root, "commit", "-q", "-m", "local ahead")
	if err := Push(ctx, root, PushOptions{}, NetOpts{}); err != nil {
		t.Fatalf("Push default with renamed upstream failed: %v", err)
	}
	shaUp, err := RemoteBranchSha(ctx, root, "origin", "different-upstream", NetOpts{})
	if err != nil {
		t.Fatal(err)
	}
	headLocal := strings.TrimSpace(mustRunT(t, root, "rev-parse", "HEAD"))
	if shaUp != headLocal {
		t.Fatalf("upstream branch not updated: remote=%s local=%s", shaUp, headLocal)
	}
	// 原 origin/main 不应被误推。
	shaMain, _ := RemoteBranchSha(ctx, root, "origin", "main", NetOpts{})
	if shaMain == headLocal {
		t.Fatal("origin/main 被误推（应推到上游目标分支 different-upstream）")
	}
}

func mustRunT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

func TestNonRemoteRefSplitPruneAndCheckout(t *testing.T) {
	root := setupWorktreeRepo(t)
	setupBareRemote(t, root)
	ctx := context.Background()

	// 模拟手动 fetch PR：refs/remotes/pr1/head 首段不是 git remote。
	gitRunT(t, root, "update-ref", "refs/remotes/pr1/head", "main")
	gitRunT(t, root, "update-ref", "refs/remotes/origin/keep-me", "main")

	rem, br, isRemote, err := SplitRemoteTrackingRef(ctx, root, "refs/remotes/pr1/head")
	if err != nil || isRemote || rem != "" || br != "pr1/head" {
		t.Fatalf("SplitRemoteTrackingRef(pr1/head) = (%q, %q, %v, %v)", rem, br, isRemote, err)
	}
	rem, br, isRemote, err = SplitRemoteTrackingRef(ctx, root, "refs/remotes/origin/keep-me")
	if err != nil || !isRemote || rem != "origin" || br != "keep-me" {
		t.Fatalf("SplitRemoteTrackingRef(origin/keep-me) = (%q, %q, %v, %v)", rem, br, isRemote, err)
	}

	removed, err := PruneNonRemoteRefs(ctx, root)
	if err != nil || len(removed) != 1 || removed[0] != "refs/remotes/pr1/head" {
		t.Fatalf("PruneNonRemoteRefs = %v, %v", removed, err)
	}
	if w, _ := run(ctx, root, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/keep-me"); strings.TrimSpace(w) == "" {
		t.Fatal("PruneNonRemoteRefs 不应删除真实远程 origin 的引用")
	}

	// 非远程前缀引用检出：不 --track，生成本地分支 pr1-head。
	gitRunT(t, root, "update-ref", "refs/remotes/pr1/head", "main")
	name, err := CheckoutRemoteBranch(ctx, root, "refs/remotes/pr1/head")
	if err != nil || name != "pr1-head" {
		t.Fatalf("CheckoutRemoteBranch(pr1/head) = %q, %v", name, err)
	}
	if err := DeleteRemoteTrackingRef(ctx, root, "refs/remotes/pr1/head"); err != nil {
		t.Fatalf("DeleteRemoteTrackingRef: %v", err)
	}
}
