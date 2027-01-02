package forge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestViewerIssuesAndDiscussionsViaFakeCLI(t *testing.T) {
	dir := t.TempDir()
	mGH := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	mGlab := clitool.New(clitool.ToolGlab, filepath.Join(dir, "glab"))
	ghLog := writeForgeScript(t, mGH, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "search issues")
    printf '[{"number":11,"title":"gh issue","url":"https://github.com/o/r/issues/11","state":"open","updatedAt":"2026-01-01T00:00:00Z","author":{"login":"alice"},"labels":[{"name":"bug"}]}]' ;;
  api*)
    case "$*" in
      *"api graphql"*) printf '{"data":{"search":{"nodes":[{"number":5,"title":"disc","url":"https://github.com/o/r/discussions/5","closed":false,"updatedAt":"2026-01-02T00:00:00Z","category":{"name":"Q&A"},"author":{"login":"bob"},"answerChosenAt":null}]}}}' ;;
      *) echo "unexpected gh api: $*" >&2; exit 2 ;;
    esac ;;
  *) echo "unexpected gh args: $*" >&2; exit 2 ;;
esac
`)
	glLog := writeForgeScript(t, mGlab, `
printf '%s\n' "$*" >> "$LOG"
case "$*" in
  *"issues?state=opened&scope=assigned_to_me"*) printf '[{"iid":3,"title":"gl issue","state":"opened","web_url":"https://gitlab.com/g/p/-/issues/3","updated_at":"2026-01-03T00:00:00Z","author":{"username":"carol"},"labels":["foo"]}]' ;;
  *"issues?state=opened&scope=created_by_me"*) printf '[{"iid":4,"title":"gl mine","state":"opened","web_url":"https://gitlab.com/g/p/-/issues/4","updated_at":"2026-01-03T00:00:00Z","author":{"username":"carol"},"labels":[]}]' ;;
  *) echo "unexpected glab args: $*" >&2; exit 2 ;;
esac
`)
	svc := NewService(mGH, mGlab)
	ctx := context.Background()

	// GitHub 议题：三个筛选都映射到 gh search issues 参数
	ghIssueItems, err := svc.ListIssuesForViewer(ctx, "github", "github.com", FilterReviewRequested, false)
	if err != nil || len(ghIssueItems) != 1 || ghIssueItems[0].Ref.Number != 11 || ghIssueItems[0].State != "OPEN" ||
		ghIssueItems[0].Author != "alice" || len(ghIssueItems[0].Labels) != 1 || ghIssueItems[0].Labels[0] != "bug" {
		t.Fatalf("gh viewer issues = %+v err=%v", ghIssueItems, err)
	}
	if _, err := svc.ListIssuesForViewer(ctx, "github", "github.com", FilterAuthored, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListIssuesForViewer(ctx, "github", "github.com", FilterInvolved, false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ghLog)
	log := string(b)
	for _, want := range []string{"search issues", "--assignee @me", "--author @me", "--involves @me"} {
		if !strings.Contains(log, want) {
			t.Fatalf("gh args missing %q: %q", want, log)
		}
	}

	// GitLab 议题：assigned_to_me / created_by_me；involved 由上层拒绝
	glItems, err := svc.ListIssuesForViewer(ctx, "gitlab", "gitlab.com", FilterReviewRequested, false)
	if err != nil || len(glItems) != 1 || glItems[0].Ref.Number != 3 || glItems[0].Author != "carol" ||
		len(glItems[0].Labels) != 1 || glItems[0].Labels[0] != "foo" {
		t.Fatalf("gl viewer issues = %+v err=%v", glItems, err)
	}
	if _, err := svc.ListIssuesForViewer(ctx, "gitlab", "gitlab.com", FilterAuthored, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListIssuesForViewer(ctx, "gitlab", "gitlab.com", FilterInvolved, false); err == nil {
		t.Fatal("GitLab 议题 involved 应返回错误")
	}
	b, _ = os.ReadFile(glLog)
	if !strings.Contains(string(b), "scope=assigned_to_me") || !strings.Contains(string(b), "scope=created_by_me") {
		t.Fatalf("glab args = %q", string(b))
	}

	// GitHub 讨论：三个筛选映射到 GraphQL search qualifier
	discItems, err := svc.ListDiscussionsForViewer(ctx, "github", "github.com", FilterReviewRequested, false)
	if err != nil || len(discItems) != 1 || discItems[0].Ref.Number != 5 || discItems[0].Category != "Q&A" ||
		discItems[0].Author != "bob" || discItems[0].State != "OPEN" || discItems[0].Answered {
		t.Fatalf("viewer discussions = %+v err=%v", discItems, err)
	}
	if _, err := svc.ListDiscussionsForViewer(ctx, "github", "github.com", FilterAuthored, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListDiscussionsForViewer(ctx, "github", "github.com", FilterInvolved, false); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(ghLog)
	log = string(b)
	for _, want := range []string{"api graphql", "q=involves:@me is:open", "q=author:@me is:open", "q=commenter:@me is:open"} {
		if !strings.Contains(log, want) {
			t.Fatalf("discussion search args missing %q: %q", want, log)
		}
	}
	if _, err := svc.ListDiscussionsForViewer(ctx, "gitlab", "gitlab.com", FilterReviewRequested, false); err == nil {
		t.Fatal("Discussions 只支持 GitHub")
	}
}

func TestViewerCachesHitAndForce(t *testing.T) {
	dir := t.TempDir()
	m := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	logPath := writeForgeScript(t, m, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "search issues") printf '[]' ;;
  api*) printf '{"data":{"search":{"nodes":[]}}}' ;;
  *) exit 2 ;;
esac
`)
	svc := NewService(m, nil)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := svc.ListIssuesForViewer(ctx, "github", "github.com", FilterReviewRequested, false); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ListDiscussionsForViewer(ctx, "github", "github.com", FilterAuthored, false); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 2 {
		t.Fatalf("cached calls should spawn 2 times, got %d: %s", n, string(b))
	}
	if _, err := svc.ListIssuesForViewer(ctx, "github", "github.com", FilterReviewRequested, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListDiscussionsForViewer(ctx, "github", "github.com", FilterAuthored, true); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 4 {
		t.Fatalf("force refresh should spawn 4 times, got %d: %s", n, string(b))
	}
	// 认证状态变化后缓存清空
	svc.invalidateAuthStatus(clitool.ToolGH)
	if _, err := svc.ListIssuesForViewer(ctx, "github", "github.com", FilterReviewRequested, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListDiscussionsForViewer(ctx, "github", "github.com", FilterAuthored, false); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 6 {
		t.Fatalf("invalidateAuthStatus should clear viewer caches, got %d: %s", n, string(b))
	}
}
