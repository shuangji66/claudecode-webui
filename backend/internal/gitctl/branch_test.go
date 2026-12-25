package gitctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupBareRemote 给仓库挂一个带 topic-a / feature/x 远程分支的本地 bare origin。
func setupBareRemote(t *testing.T, root string) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	gitRunT(t, root, "init", "--bare", "-q", origin)
	gitRunT(t, root, "remote", "add", "origin", origin)
	gitRunT(t, root, "push", "-q", "origin", "main:refs/heads/topic-a", "main:refs/heads/feature/x", "main")
	gitRunT(t, root, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*")
	return origin
}

func TestCheckoutRemoteBranchCreatesAndSwitchesLocal(t *testing.T) {
	root := setupWorktreeRepo(t)
	setupBareRemote(t, root)
	ctx := context.Background()

	name, err := CheckoutRemoteBranch(ctx, root, "refs/remotes/origin/topic-a")
	if err != nil || name != "topic-a" {
		t.Fatalf("CheckoutRemoteBranch = %q, %v", name, err)
	}
	cur, _ := ListBranches(ctx, root)
	if cur.Current != "topic-a" {
		t.Fatalf("current = %q, want topic-a", cur.Current)
	}
	// 远程分支起点要带上游。
	up, err := run(ctx, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil || strings.TrimSpace(up) != "origin/topic-a" {
		t.Fatalf("upstream = %q err=%v", up, err)
	}
	// 再调一次：本地已存在，回到它而不是报错。
	gitRunT(t, root, "checkout", "-q", "main")
	name, err = CheckoutRemoteBranch(ctx, root, "refs/remotes/origin/topic-a")
	if err != nil || name != "topic-a" {
		t.Fatalf("existing local checkout = %q, %v", name, err)
	}
	// origin/HEAD 符号引用不能检出。
	if _, err := CheckoutRemoteBranch(ctx, root, "refs/remotes/origin/HEAD"); err == nil {
		t.Fatal("origin/HEAD 不应可检出")
	}
	// 未知 ref 拒绝。
	if _, err := CheckoutRemoteBranch(ctx, root, "refs/remotes/origin/nope"); err == nil {
		t.Fatal("不存在的远程分支应报错")
	}
}

func TestBranchCreateDeleteRenameAndMergedFlags(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()

	if err := CreateBranch(ctx, root, "feat-b", "refs/heads/main", false); err != nil {
		t.Fatal(err)
	}
	if err := CreateBranch(ctx, root, "feat-b", "", false); err == nil {
		t.Fatal("重名分支应拒绝")
	}
	if err := CreateBranch(ctx, root, "-bad", "", false); err == nil {
		t.Fatal("以 - 开头的分支名应拒绝")
	}
	if err := RenameBranch(ctx, root, "feat-b", "feat-c"); err != nil {
		t.Fatal(err)
	}
	list, err := ListLocalBranches(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]LocalBranchInfo{}
	for _, b := range list {
		byName[b.Name] = b
	}
	if _, ok := byName["feat-c"]; !ok || !byName["main"].Current {
		t.Fatalf("branch list = %+v", list)
	}
	// main 自己的 tip 一定算 merged 进 HEAD；切去 feat-c 后，feat-c 也是 merged。
	gitRunT(t, root, "checkout", "-q", "feat-c")
	if err := DeleteBranch(ctx, root, "main", false); err != nil {
		t.Fatalf("已合并的 main 用 -d 应能删: %v", err)
	}
	// feat-c 是当前分支，删不掉。
	if err := DeleteBranch(ctx, root, "feat-c", true); err == nil {
		t.Fatal("当前分支应删不掉")
	}
}

func TestAddWorktreeForExistingBranchAndCheckout(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()
	if err := CreateBranch(ctx, root, "topic-a", "", false); err != nil {
		t.Fatal(err)
	}

	res, err := AddWorktree(ctx, root, CreateWorktreeOptions{ExistingBranch: "topic-a"})
	if err != nil {
		t.Fatalf("existing branch worktree: %v", err)
	}
	if res.Branch != "topic-a" {
		t.Fatalf("branch = %q", res.Branch)
	}
	if _, err := os.Stat(filepath.Join(res.Path, "a.txt")); err != nil {
		t.Fatalf("工作树应有检出文件 a.txt: %v", err)
	}
	// 工作树里的分支不能在主仓 checkout（git 会拒绝）。
	if err := Checkout(ctx, root, "topic-a"); err == nil {
		t.Fatal("已被工作树占用的分支在主仓 checkout 应失败")
	}
	// 同一分支不能再建第二个工作树。
	if _, err := AddWorktree(ctx, root, CreateWorktreeOptions{ExistingBranch: "topic-a"}); err == nil {
		t.Fatal("同一分支重复建工作树应拒绝")
	}
	// 分支被工作树占用时删除分支给出明确原因。
	if err := DeleteBranch(ctx, root, "topic-a", true); err == nil || !strings.Contains(err.Error(), "工作树") {
		t.Fatalf("占用中分支删除应提示工作树占用，实际 %v", err)
	}
	// 移除工作树并删分支（force remove 时 branch -d 在 -D 未合并场景下：
	// topic-a 与 main 同一提交，已合并，-d 能删）。
	deleted, err := RemoveWorktree(ctx, root, res.Path, true, true)
	if err != nil || !deleted {
		t.Fatalf("remove + deleteBranch: deleted=%v err=%v", deleted, err)
	}
}

func TestAddWorktreeFromRemoteTracksBranch(t *testing.T) {
	root := setupWorktreeRepo(t)
	setupBareRemote(t, root)
	ctx := context.Background()
	res, err := AddWorktree(ctx, root, CreateWorktreeOptions{Name: "feat/from-remote", From: "refs/remotes/origin/feature/x"})
	if err != nil {
		t.Fatalf("AddWorktree remote: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res.Path, "a.txt")); err != nil {
		t.Fatalf("files missing: %v", err)
	}
	up, err := run(ctx, res.Path, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil || strings.TrimSpace(up) != "origin/feature/x" {
		t.Fatalf("upstream = %q err=%v", up, err)
	}
}
