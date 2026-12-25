package forge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestDeleteRemoteBranchViaGhAndGlabFakeCLI(t *testing.T) {
	dir := t.TempDir()
	mGH := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	mGlab := clitool.New(clitool.ToolGlab, filepath.Join(dir, "glab"))
	writeScript := func(m *clitool.Manager, body, logName string) {
		p := m.BinaryPath()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		rec := filepath.Join(dir, logName)
		script := strings.ReplaceAll("#!/bin/sh\n"+body, `"$RECORD_FILE"`, `"`+rec+`"`)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeScript(mGH, `
printf '%s\n' "$*" >> "$RECORD_FILE"
case "$*" in
  *"repos/o/r/git/refs/heads/dead"*) echo "gh: Branch not found (HTTP 404)" >&2; exit 1 ;;
  *"repos/o/r/git/refs/heads/live-branch"*|*"repos/o/r/git/refs/heads/feat%2Fsub"*) exit 0 ;;
  *) echo "unexpected args: $*" >&2; exit 2 ;;
esac
`, "gh-args.log")
	writeScript(mGlab, `
printf '%s\n' "$*" >> "$RECORD_FILE"
case "$*" in
  *"projects/g%2Fsub%2Fr/repository/branches/pr1"*) exit 0 ;;
  *) echo "unexpected args: $*" >&2; exit 2 ;;
esac
`, "glab-args.log")

	svc := NewService(
		clitool.New(clitool.ToolGH, filepath.Join(dir, clitool.ToolGH)),
		clitool.New(clitool.ToolGlab, filepath.Join(dir, clitool.ToolGlab)),
	)
	ctx := context.Background()

	// GitHub 已存在的分支：成功删除，参数走 DELETE repos/o/r/git/refs/heads/live-branch
	if err := svc.DeleteRemoteBranch(ctx, RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}, "live-branch"); err != nil {
		t.Fatalf("delete live-branch: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "gh-args.log"))
	if !strings.Contains(string(b), "--method DELETE repos/o/r/git/refs/heads/live-branch") {
		t.Fatalf("gh args = %q", string(b))
	}

	// GitHub 不存在的分支：返回 ErrBranchNotFound（调用方据此只清本地引用，不报失败）
	err := svc.DeleteRemoteBranch(ctx, RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}, "dead")
	if !errors.Is(err, ErrBranchNotFound) {
		t.Fatalf("dead branch err = %v, want ErrBranchNotFound", err)
	}

	// 带 `/` 的分支名要 URL 编码（feat/sub → feat%2Fsub）。
	if err := svc.DeleteRemoteBranch(ctx, RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}, "feat/sub"); err != nil {
		t.Fatalf("delete feat/sub: %v", err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "gh-args.log"))
	if !strings.Contains(string(b), "git/refs/heads/feat%2Fsub") {
		t.Fatalf("slash branch should be escaped in endpoint: %q", string(b))
	}

	// GitLab group/sub 项目路径编码为 g%2Fsub%2Fr。
	if err := svc.DeleteRemoteBranch(ctx, RepoRemote{Forge: "gitlab", Host: "gitlab.com", Owner: "g/sub", Name: "r"}, "pr1"); err != nil {
		t.Fatalf("gitlab delete: %v", err)
	}

	// 非法分支名（前导 - 或空白）拒绝，不 spawn CLI。
	if err := svc.DeleteRemoteBranch(ctx, RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}, "-rf"); err == nil {
		t.Fatal("非法分支名应拒绝")
	}
}
