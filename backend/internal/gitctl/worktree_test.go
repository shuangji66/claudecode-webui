package gitctl

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRunT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func setupWorktreeRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	root := t.TempDir()
	gitRunT(t, root, "init", "-q", "-b", "main", ".")
	gitRunT(t, root, "config", "user.email", "t@t")
	gitRunT(t, root, "config", "user.name", "t")
	gitRunT(t, root, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRunT(t, root, "add", "a.txt")
	gitRunT(t, root, "commit", "-q", "-m", "init")
	return root
}

func TestAddAndRemoveWorktreeAndUntrackedIgnored(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()

	res, err := AddWorktree(ctx, root, CreateWorktreeOptions{Name: "feat/login", From: "refs/heads/main"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Path, filepath.Join(root, ".claude", "worktrees")) {
		t.Fatalf("worktree path = %q", res.Path)
	}
	// 主仓 status 不应把工作树里的文件当成未跟踪文件报出来（info/exclude 生效）。
	st, err := ReadStatus(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range st.Entries {
		if strings.Contains(e.Path, ".claude/worktrees") {
			t.Fatalf("主仓 status 泄漏了工作树文件: %+v", st.Entries)
		}
	}

	wts, err := ListWorktrees(ctx, root)
	if err != nil || len(wts) != 2 {
		t.Fatalf("wts=%v err=%v", wts, err)
	}

	// 在工作树里改一行未提交内容。
	wtFile := filepath.Join(res.Path, "a.txt")
	if err := os.WriteFile(wtFile, []byte("one\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 非强制删除被拒绝（脏工作树保护）。
	if _, err := RemoveWorktree(ctx, root, res.Path, false, false); err == nil {
		t.Fatal("脏工作树不加 force 应当拒绝删除")
	}
	// 强制删除成功并删分支。
	deleted, err := RemoveWorktree(ctx, root, res.Path, true, true)
	if err != nil || !deleted {
		t.Fatalf("force remove: branchDeleted=%v err=%v", deleted, err)
	}
}

func TestLocalDiffScopeBranchUsesForkPoint(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()

	res, err := AddWorktree(ctx, root, CreateWorktreeOptions{Name: "feat-a", From: "refs/heads/main"})
	if err != nil {
		t.Fatal(err)
	}
	// 工作树分支提交 b.txt，同时 main 也前进一次提交（分叉点必须仍是 fork point，不能把 main 的新提交算进 diff）。
	wtFile := filepath.Join(res.Path, "b.txt")
	_ = os.WriteFile(wtFile, []byte("hello\nworld\n"), 0o644)
	gitRunT(t, res.Path, "add", "b.txt")
	gitRunT(t, res.Path, "commit", "-q", "-m", "add b")
	_ = os.WriteFile(filepath.Join(root, "main-only.txt"), []byte("main\n"), 0o644)
	gitRunT(t, root, "add", "main-only.txt")
	gitRunT(t, root, "commit", "-q", "-m", "main advance")

	diff, err := LocalDiffScope(ctx, root, "branch", "refs/heads/main", "refs/heads/feat-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Files) != 1 || diff.Files[0].Path != "b.txt" {
		t.Fatalf("branch diff 应只含 b.txt，实际 %+v", diff.Files)
	}
	if diff.TotalAdded != 2 {
		t.Fatalf("TotalAdded = %d want 2", diff.TotalAdded)
	}

	// uncommitted 范围：工作树未提交改动（不含未跟踪开关）。
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\nmodified\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("u1\nu2\n"), 0o644)
	uc, err := LocalDiffScope(ctx, root, "uncommitted", "", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, f := range uc.Files {
		paths[f.Path] = true
	}
	if !paths["a.txt"] || !paths["untracked.txt"] {
		t.Fatalf("uncommitted 应含修改文件与未跟踪文件: %+v", paths)
	}
}

func TestLocalDiffDoesNotFollowUntrackedSymlink(t *testing.T) {
	root := setupWorktreeRepo(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	_ = os.WriteFile(secret, []byte("TOP-SECRET\n"), 0o644)
	// 仓库里放一个指向外部文件的软链：不能把它读成新增文本内容。
	if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	res, err := LocalDiffScope(context.Background(), root, "uncommitted", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Files {
		if f.Path == "link.txt" && strings.Contains(f.Diff, "TOP-SECRET") {
			t.Fatalf("不应读取指向仓库外的符号链接内容: %+v", f)
		}
	}
}

func TestAddWorktreeAutoNameSeedAndDirCollision(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()

	res, err := AddWorktree(ctx, root, CreateWorktreeOptions{AutoNameSeed: "15b93e8a"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "ccweb/15b93e8a" {
		t.Fatalf("auto branch = %q, want ccweb/15b93e8a", res.Branch)
	}
	if filepath.Base(res.Path) != "ccweb-15b93e8a" {
		t.Fatalf("worktree dir = %q, want ccweb-15b93e8a", filepath.Base(res.Path))
	}

	// 同名分支已存在：自动命名自动加短后缀，不报 branch_exists。
	res2, err := AddWorktree(ctx, root, CreateWorktreeOptions{AutoNameSeed: "15b93e8a"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res2.Branch, "ccweb/15b93e8a-") || res2.Branch == res.Branch {
		t.Fatalf("second auto branch = %q", res2.Branch)
	}

	// 手动指定已存在的分支名：返回带 branch_exists code 的命名错误。
	_, err = AddWorktree(ctx, root, CreateWorktreeOptions{Name: "ccweb/15b93e8a"})
	ne := WorktreeNameErrorOf(err)
	if ne == nil || ne.Code != WTCodeBranchExists {
		t.Fatalf("expected branch_exists, got %v", err)
	}

	// 非法分支名：invalid_branch。
	_, err = AddWorktree(ctx, root, CreateWorktreeOptions{Name: "bad name"})
	if ne := WorktreeNameErrorOf(err); ne == nil || ne.Code != WTCodeInvalidBranch {
		t.Fatalf("expected invalid_branch, got %v", err)
	}
}

func TestRenameWorktreeBranchKeepsDirectory(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()

	res, err := AddWorktree(ctx, root, CreateWorktreeOptions{AutoNameSeed: "abcd1234"})
	if err != nil {
		t.Fatal(err)
	}
	if err := RenameWorktreeBranch(ctx, res.Path, res.Branch, "ccweb/fix-login"); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(ctx, res.Path)
	if err != nil || st.Branch != "ccweb/fix-login" {
		t.Fatalf("branch after rename = %q err=%v", st.Branch, err)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("directory moved? %v", err)
	}
	// 原分支已被换掉，再按旧名改会失败。
	if err := RenameWorktreeBranch(ctx, res.Path, res.Branch, "ccweb/other"); err == nil {
		t.Fatal("expected branch mismatch error")
	}
}

func TestListWorktreeBasesMarksRemoteDefaultsAndOwners(t *testing.T) {
	root := setupWorktreeRepo(t)
	ctx := context.Background()
	head := gitRunT(t, root, "rev-parse", "HEAD")
	gitRunT(t, root, "branch", "release")
	// 两个远端：origin 与名字自身含 '/' 的 team/fork。
	gitRunT(t, root, "update-ref", "refs/remotes/origin/main", head)
	gitRunT(t, root, "update-ref", "refs/remotes/origin/feature", head)
	gitRunT(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	gitRunT(t, root, "update-ref", "refs/remotes/team/fork/idea", head)
	gitRunT(t, root, "symbolic-ref", "refs/remotes/team/fork/HEAD", "refs/remotes/team/fork/idea")
	gitRunT(t, root, "remote", "add", "origin", "https://example.com/acme/demo.git")
	gitRunT(t, root, "remote", "add", "team/fork", "https://example.com/team/demo.git")

	bases, current, err := ListWorktreeBases(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if current != "main" {
		t.Fatalf("current = %q, want main", current)
	}
	byRef := map[string]WorktreeBase{}
	for _, b := range bases {
		byRef[b.Ref] = b
	}
	if _, ok := byRef["refs/remotes/origin/HEAD"]; ok {
		t.Fatal("symbolic HEAD 不应作为基准分支列出")
	}
	if b := byRef["refs/heads/main"]; b.Remote || b.Default || b.RemoteName != "" {
		t.Fatalf("本地当前分支标记不对: %+v", b)
	}
	if b := byRef["refs/heads/release"]; b.Remote || b.Name != "release" {
		t.Fatalf("本地分支标记不对: %+v", b)
	}
	if b := byRef["refs/remotes/origin/main"]; !b.Default || !b.Remote || b.RemoteName != "origin" {
		t.Fatalf("origin/main 应为 origin 的默认远程分支: %+v", b)
	}
	if b := byRef["refs/remotes/origin/feature"]; b.Default || !b.Remote || b.RemoteName != "origin" {
		t.Fatalf("origin/feature 不应标为默认: %+v", b)
	}
	if b := byRef["refs/remotes/team/fork/idea"]; !b.Default || !b.Remote || b.RemoteName != "team/fork" {
		t.Fatalf("team/fork/idea 应归属含斜杠的 remote: %+v", b)
	}
}
