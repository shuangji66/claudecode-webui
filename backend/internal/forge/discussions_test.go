package forge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestParseDiscussionURL(t *testing.T) {
	cases := []struct {
		in    string
		host  string
		owner string
		repo  string
		num   int
		ok    bool
	}{
		{"https://github.com/o/r/discussions/12", "github.com", "o", "r", 12, true},
		{"https://github.com/o/r/discussions/12#discussioncomment-99", "github.com", "o", "r", 12, true},
		{"https://github.example.com/o/r/discussions/7?foo=1", "github.example.com", "o", "r", 7, true},
		{"https://github.com/o/r/issues/12", "", "", "", 0, false},
		{"https://gitlab.com/g/p/-/discussions/7", "", "", "", 0, false},
		{"https://github.com/o/r/discussions/0", "", "", "", 0, false},
		{"javascript:alert(1)", "", "", "", 0, false},
	}
	for _, c := range cases {
		ref, err := ParseDiscussionURL(c.in)
		if c.ok && err != nil {
			t.Fatalf("ParseDiscussionURL(%q) 意外失败: %v", c.in, err)
		}
		if !c.ok {
			if err == nil {
				t.Fatalf("ParseDiscussionURL(%q) 应失败", c.in)
			}
			continue
		}
		if ref.Forge != "github" || ref.Host != c.host || ref.Owner != c.owner || ref.Repo != c.repo || ref.Number != c.num {
			t.Fatalf("ParseDiscussionURL(%q) = %+v", c.in, ref)
		}
	}
}

func TestDiscussionListDetailCommentsViaFakeCLI(t *testing.T) {
	dir := t.TempDir()
	mGH := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	logPath := writeForgeScript(t, mGH, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "discussion list")
    case "$*" in
      *"--state closed"*) printf '{"discussions":[{"number":9,"title":"已关闭讨论","closed":true,"updatedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/discussions/9","author":{"login":"bob"},"category":{"name":"General"},"labels":[],"answered":false}],"totalCount":1}' ;;
      *) printf '{"discussions":[{"number":9,"title":"问答讨论","closed":false,"updatedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/discussions/9","author":{"login":"alice"},"category":{"name":"Q&A"},"labels":[{"name":"question"},"faq"],"answered":true}],"next":"cursor","totalCount":1}' ;;
    esac ;;
  "discussion view")
    case "$*" in
      *"--json comments"*) printf '{"comments":{"nodes":[{"id":"DC_1","author":{"login":"bob"},"body":"顶级评论","url":"https://github.com/o/r/discussions/9#discussioncomment-1","createdAt":"2026-01-02T01:00:00Z","isAnswer":false,"replies":{"nodes":[{"id":"DC_2","author":{"login":"dave"},"body":"这是回答","url":"https://github.com/o/r/discussions/9#discussioncomment-2","createdAt":"2026-01-02T02:00:00Z","isAnswer":true}],"totalCount":1}},{"id":"DC_3","author":{"login":"carol"},"body":"   ","url":"","createdAt":"2026-01-02T03:00:00Z","isAnswer":false,"replies":{"nodes":[],"totalCount":0}}],"totalCount":3}}' ;;
      *) printf '{"number":9,"title":"问答讨论","body":"讨论 **正文**","state":"OPEN","closed":false,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/discussions/9","author":{"login":"alice"},"category":{"name":"Q&A"},"labels":[{"name":"question"}],"answered":true,"answerChosenAt":"2026-01-02T02:30:00Z","answerChosenBy":{"login":"dave"}}' ;;
    esac ;;
  *) echo "unexpected gh args: $*" >&2; exit 2 ;;
esac
`)
	svc := NewService(mGH, nil)
	ctx := context.Background()
	repo := RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}

	items, disabled, err := svc.ListDiscussionsCached(ctx, repo, "open", 30, false)
	if err != nil || disabled || len(items) != 1 {
		t.Fatalf("list = %+v disabled=%v err=%v", items, disabled, err)
	}
	it := items[0]
	if it.Title != "问答讨论" || it.State != "OPEN" || it.Category != "Q&A" || it.Author != "alice" || !it.Answered ||
		len(it.Labels) != 2 || it.Labels[0] != "question" || it.Labels[1] != "faq" {
		t.Fatalf("item = %+v", it)
	}
	closedItems, _, err := svc.ListDiscussionsCached(ctx, repo, "closed", 30, false)
	if err != nil || len(closedItems) != 1 || closedItems[0].State != "CLOSED" {
		t.Fatalf("closed items = %+v err=%v", closedItems, err)
	}

	ref := DiscussionRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 9, URL: "https://github.com/o/r/discussions/9"}
	detail, err := svc.DiscussionCached(ctx, ref, false)
	if err != nil || detail.Title != "问答讨论" || detail.Body != "讨论 **正文**" || detail.State != "OPEN" ||
		detail.Category != "Q&A" || detail.Author != "alice" || !detail.Answered ||
		detail.AnswerChosenAt != "2026-01-02T02:30:00Z" || detail.AnswerChosenBy != "dave" || len(detail.Labels) != 1 {
		t.Fatalf("detail = %+v err=%v", detail, err)
	}

	comments, total, err := svc.DiscussionCommentsCached(ctx, ref, false)
	if err != nil || total != 3 || len(comments) != 1 || comments[0].Body != "顶级评论" || len(comments[0].Replies) != 1 ||
		comments[0].RepliesTotalCount != 1 {
		t.Fatalf("comments = %+v total=%d err=%v", comments, total, err)
	}
	reply := comments[0].Replies[0]
	if reply.Author != "dave" || reply.Body != "这是回答" || !reply.IsAnswer {
		t.Fatalf("reply = %+v", reply)
	}

	b, _ := os.ReadFile(logPath)
	log := string(b)
	if !strings.Contains(log, "discussion list --repo o/r --state open") ||
		!strings.Contains(log, "discussion view 9 --repo o/r --json comments --limit 100 --order oldest") {
		t.Fatalf("gh args = %q", log)
	}
}

func TestDiscussionDisabledAndCacheForce(t *testing.T) {
	dir := t.TempDir()
	mGH := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	logPath := writeForgeScript(t, mGH, `
printf '%s\n' "$*" >> "$LOG"
echo "the 'o/r' repository has discussions disabled" >&2
exit 1
`)
	svc := NewService(mGH, nil)
	ctx := context.Background()
	repo := RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}

	for i := 0; i < 2; i++ {
		items, disabled, err := svc.ListDiscussionsCached(ctx, repo, "open", 30, false)
		if err != nil || !disabled || len(items) != 0 {
			t.Fatalf("call %d: items=%+v disabled=%v err=%v", i, items, disabled, err)
		}
	}
	b, _ := os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 1 {
		t.Fatalf("disabled 结果应缓存，只 spawn 1 次，实际 %d: %s", n, string(b))
	}
	_, disabled, err := svc.ListDiscussionsCached(ctx, repo, "open", 30, true)
	if err != nil || !disabled {
		t.Fatalf("force refresh disabled=%v err=%v", disabled, err)
	}
	b, _ = os.ReadFile(logPath)
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 2 {
		t.Fatalf("force 应重新 spawn，实际 %d: %s", n, string(b))
	}
}

func TestInvalidateAuthStatusClearsIssueAndDiscussionCaches(t *testing.T) {
	dir := t.TempDir()
	m := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	logPath := writeForgeScript(t, m, `
printf '%s\n' "$*" >> "$LOG"
case "$1 $2" in
  "issue list") printf '[]' ;;
  "issue view")
    case "$*" in
      *"--json comments"*) printf '[]' ;;
      *) printf '{"number":1,"title":"t","state":"OPEN","url":"https://github.com/o/r/issues/1"}' ;;
    esac ;;
  api*) printf '[]' ;;
  "discussion list") printf '{"discussions":[]}' ;;
  "discussion view")
    case "$*" in
      *"--json comments"*) printf '{"comments":{"nodes":[],"totalCount":0}}' ;;
      *) printf '{"number":1,"title":"d","state":"OPEN","url":"https://github.com/o/r/discussions/1"}' ;;
    esac ;;
  *) exit 2 ;;
esac
`)
	svc := NewService(m, nil)
	ctx := context.Background()
	repo := RepoRemote{Forge: "github", Host: "github.com", Owner: "o", Name: "r"}
	issueRef := IssueRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 1, URL: "https://github.com/o/r/issues/1"}
	discRef := DiscussionRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 1, URL: "https://github.com/o/r/discussions/1"}
	callAll := func() {
		if _, err := svc.ListIssuesCached(ctx, repo, "open", 30, false); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.IssueCached(ctx, issueRef, false); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.IssueCommentsCached(ctx, issueRef, false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.ListDiscussionsCached(ctx, repo, "open", 30, false); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.DiscussionCached(ctx, discRef, false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.DiscussionCommentsCached(ctx, discRef, false); err != nil {
			t.Fatal(err)
		}
	}
	countLines := func() int {
		b, _ := os.ReadFile(logPath)
		return len(strings.Split(strings.TrimSpace(string(b)), "\n"))
	}
	callAll()
	if n := countLines(); n != 6 {
		t.Fatalf("first pass spawns = %d, want 6", n)
	}
	callAll()
	if n := countLines(); n != 6 {
		t.Fatalf("cached pass spawns = %d, want 6", n)
	}
	svc.invalidateAuthStatus(clitool.ToolGH)
	callAll()
	if n := countLines(); n != 12 {
		t.Fatalf("after invalidateAuthStatus spawns = %d, want 12", n)
	}
}
