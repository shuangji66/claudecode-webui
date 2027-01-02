package forge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestParseIssueURL(t *testing.T) {
	cases := []struct {
		in    string
		forge string
		owner string
		repo  string
		num   int
		ok    bool
	}{
		{"https://github.com/o/r/issues/12", "github", "o", "r", 12, true},
		{"https://github.com/o/r/issues/12#issuecomment-99", "github", "o", "r", 12, true},
		{"https://github.example.com/o/r/issues/7?foo=1", "github", "o", "r", 7, true},
		{"https://gitlab.com/group/sub/app/-/issues/42", "gitlab", "group/sub", "app", 42, true},
		{"https://gitlab.example.com/g/p/-/issues/9/", "gitlab", "g", "p", 9, true},
		{"https://github.com/o/r/pull/12", "", "", "", 0, false},
		{"https://gitlab.com/g/p/-/merge_requests/7", "", "", "", 0, false},
		{"https://github.com/o/r/issues/0", "", "", "", 0, false},
		{"javascript:alert(1)", "", "", "", 0, false},
	}
	for _, c := range cases {
		ref, err := ParseIssueURL(c.in)
		if c.ok && err != nil {
			t.Fatalf("ParseIssueURL(%q) 意外失败: %v", c.in, err)
		}
		if !c.ok {
			if err == nil {
				t.Fatalf("ParseIssueURL(%q) 应失败", c.in)
			}
			continue
		}
		if ref.Forge != c.forge || ref.Owner != c.owner || ref.Repo != c.repo || ref.Number != c.num {
			t.Fatalf("ParseIssueURL(%q) = %+v", c.in, ref)
		}
	}
}

func writeForgeScript(t *testing.T, m *clitool.Manager, body string) string {
	t.Helper()
	p := m.BinaryPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(filepath.Dir(filepath.Dir(p)), "args.log")
	script := "#!/bin/sh\n" + strings.ReplaceAll(body, `"$LOG"`, `"`+logPath+`"`)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return logPath
}

func TestIssueListDetailCommentsViaFakeCLI(t *testing.T) {
	dir := t.TempDir()
	mGH := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	mGlab := clitool.New(clitool.ToolGlab, filepath.Join(dir, "glab"))
	ghLog := writeForgeScript(t, mGH, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "issue list")
    case "$*" in
      *"--state closed"*) printf '[{"number":3,"title":"closed issue","state":"CLOSED","author":{"login":"bob"},"labels":[{"name":"bug"}],"updatedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/issues/3"}]' ;;
      *) printf '[{"number":1,"title":"open issue","state":"OPEN","author":{"login":"alice"},"labels":[],"updatedAt":"2026-01-01T00:00:00Z","url":""}]' ;;
    esac ;;
  "issue view")
    printf '{"number":3,"title":"closed issue","body":"body **md**","state":"CLOSED","author":{"login":"bob"},"labels":[{"name":"bug"}],"assignees":[{"login":"alice"}],"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z","closedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/issues/3"}' ;;
  api*)
    case "$2" in
      repos/o/r/issues/3/comments*) printf '[{"body":"second","html_url":"https://github.com/o/r/issues/3#issuecomment-2","created_at":"2026-01-02T01:00:00Z","user":{"login":"bob"}},{"body":"first","html_url":"https://github.com/o/r/issues/3#issuecomment-1","created_at":"2026-01-01T01:00:00Z","user":{"login":"alice"}}]' ;;
      *) echo "unexpected gh api: $*" >&2; exit 2 ;;
    esac ;;
  *) echo "unexpected gh args: $*" >&2; exit 2 ;;
esac
`)
	glLog := writeForgeScript(t, mGlab, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "issue list")
    printf '[{"iid":5,"title":"gl issue","state":"opened","web_url":"https://gitlab.com/g/p/-/issues/5","labels":["enhancement"],"author":{"username":"carol"},"updated_at":"2026-01-01T00:00:00Z"}]' ;;
  "issue view")
    printf '{"iid":5,"title":"gl issue","description":"gl body","state":"closed","web_url":"https://gitlab.com/g/p/-/issues/5","labels":["enhancement"],"author":{"username":"carol"},"assignees":[{"username":"dave"}],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","closed_at":"2026-01-02T00:00:00Z"}' ;;
  api*)
    case "$*" in
      *"projects/g%2Fp/issues/5/notes?per_page=100&sort=asc"*) printf '[{"body":"sys","system":true,"created_at":"2026-01-01T00:00:00Z","author":{"username":"carol"}},{"body":"hi","system":false,"created_at":"2026-01-01T01:00:00Z","author":{"username":"dave"}}]' ;;
      *) echo "unexpected glab api: $*" >&2; exit 2 ;;
    esac ;;
  *) echo "unexpected glab args: $*" >&2; exit 2 ;;
esac
`)

	svc := NewService(mGH, mGlab)
	ctx := context.Background()
	ghRepo := RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}
	glRepo := RepoRemote{Forge: "gitlab", Host: "gitlab.com", Owner: "g", Name: "p"}

	// GitHub 列表（open 默认）
	items, err := svc.ListIssuesCached(ctx, ghRepo, "open", 30, false)
	if err != nil || len(items) != 1 || items[0].Title != "open issue" || items[0].Ref.URL != "https://github.com/o/r/issues/1" || items[0].Author != "alice" {
		t.Fatalf("gh open issues = %+v err=%v", items, err)
	}
	// closed 筛选 + labels
	items, err = svc.ListIssues(ctx, ghRepo, "closed", 30)
	if err != nil || len(items) != 1 || items[0].State != "CLOSED" || len(items[0].Labels) != 1 || items[0].Labels[0] != "bug" {
		t.Fatalf("gh closed issues = %+v err=%v", items, err)
	}

	// GitHub 详情
	ghRef := IssueRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 3, URL: "https://github.com/o/r/issues/3"}
	detail, err := svc.IssueCached(ctx, ghRef, false)
	if err != nil || detail.Title != "closed issue" || detail.Body != "body **md**" || detail.State != "CLOSED" || len(detail.Assignees) != 1 || detail.Assignees[0] != "alice" {
		t.Fatalf("gh issue detail = %+v err=%v", detail, err)
	}
	// GitHub 评论按时间正序
	cmts, err := svc.IssueCommentsCached(ctx, ghRef, false)
	if err != nil || len(cmts) != 2 || cmts[0].Body != "first" || cmts[1].Author != "bob" {
		t.Fatalf("gh issue comments = %+v err=%v", cmts, err)
	}

	// GitLab 列表（--all）与详情
	glItems, err := svc.ListIssuesCached(ctx, glRepo, "all", 30, false)
	if err != nil || len(glItems) != 1 || glItems[0].Ref.Number != 5 || glItems[0].State != "OPEN" || glItems[0].Author != "carol" {
		t.Fatalf("glab issues = %+v err=%v", glItems, err)
	}
	glRef := IssueRef{Forge: "gitlab", Host: "gitlab.com", Owner: "g", Repo: "p", Number: 5, URL: "https://gitlab.com/g/p/-/issues/5"}
	glDetail, err := svc.IssueCached(ctx, glRef, false)
	if err != nil || glDetail.Body != "gl body" || glDetail.State != "CLOSED" || len(glDetail.Assignees) != 1 || glDetail.Assignees[0] != "dave" {
		t.Fatalf("glab issue detail = %+v err=%v", glDetail, err)
	}
	// GitLab 系统备注被过滤
	glCmts, err := svc.IssueCommentsCached(ctx, glRef, false)
	if err != nil || len(glCmts) != 1 || glCmts[0].Body != "hi" || glCmts[0].Author != "dave" {
		t.Fatalf("glab issue comments = %+v err=%v", glCmts, err)
	}

	ghArgs, _ := os.ReadFile(ghLog)
	if !strings.Contains(string(ghArgs), "--state closed") || !strings.Contains(string(ghArgs), "issue view 3 --repo o/r") {
		t.Fatalf("gh args = %q", string(ghArgs))
	}
	glArgs, _ := os.ReadFile(glLog)
	if !strings.Contains(string(glArgs), "--all") || !strings.Contains(string(glArgs), "projects/g%2Fp/issues/5/notes") {
		t.Fatalf("glab args = %q", string(glArgs))
	}
}

func TestIssueCachesHitAndForce(t *testing.T) {
	dir := t.TempDir()
	m := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	logPath := writeForgeScript(t, m, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "issue list") printf '[{"number":1,"title":"t","state":"OPEN","url":"https://github.com/o/r/issues/1"}]' ;;
  "issue view") printf '{"number":1,"title":"t","body":"b","state":"OPEN","url":"https://github.com/o/r/issues/1"}' ;;
  api*) printf '[]' ;;
  *) exit 2 ;;
esac
`)
	svc := NewService(m, nil)
	ctx := context.Background()
	repo := RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}
	ref := IssueRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 1, URL: "https://github.com/o/r/issues/1"}

	for i := 0; i < 3; i++ {
		if _, err := svc.ListIssuesCached(ctx, repo, "open", 30, false); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.IssueCached(ctx, ref, false); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.IssueCommentsCached(ctx, ref, false); err != nil {
			t.Fatal(err)
		}
	}
	// 3 次调用只应各 spawn 一次（list / view / comments = 3 次）
	b, _ := os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 3 {
		t.Fatalf("expected 3 CLI spawns, got %d: %s", n, string(b))
	}
	// force=true 绕过缓存（列表、详情、评论各再 spawn 一次）
	if _, err := svc.ListIssuesCached(ctx, repo, "open", 30, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.IssueCached(ctx, ref, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.IssueCommentsCached(ctx, ref, true); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 6 {
		t.Fatalf("expected 6 CLI spawns after force refresh, got %d: %s", n, string(b))
	}
}
