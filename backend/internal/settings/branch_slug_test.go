package settings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSanitizeBranchSlug(t *testing.T) {
	cases := []struct{ in, want string }{
		{`fix-login-crash`, "fix-login-crash"},
		{"`Fix Login Crash`\n", "fix-login-crash"},
		{`{"slug":"add-dark-mode"}`, "add-dark-mode"},
		{"```\nslug: Improve Worktree Naming!\n```", "improve-worktree-naming"},
		{"修复登录问题", ""},
		{"", ""},
		{"feat: refactor user authentication flow for session handling", "refactor-user-authentication-flow"},
	}
	for _, tc := range cases {
		if got := SanitizeBranchSlug(tc.in); got != tc.want {
			t.Errorf("SanitizeBranchSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFallbackBranchSlug(t *testing.T) {
	if got := FallbackBranchSlug("Fix login retry loop"); got != "fix-login-retry" {
		t.Fatalf("got %q", got)
	}
	if got := FallbackBranchSlug("修复登录重试问题"); got != "" {
		t.Fatalf("pure CJK title should give empty fallback, got %q", got)
	}
}

func TestGenerateBranchSlugRetriesWithoutThinking(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			// 模拟忽略 thinking.disabled 导致 max_tokens 截断。
			w.Write([]byte(`{"content":[{"type":"thinking","thinking":"..."}],"stop_reason":"max_tokens"}`))
			return
		}
		w.Write([]byte(`{"content":[{"type":"text","text":"optimize-sidebar-layout"}],"stop_reason":"end_turn"}`))
	}))
	defer srv.Close()

	p := Provider{ID: "p", Name: "P", BaseURL: srv.URL, APIKey: "k", Models: []string{"m"}}
	got, err := GenerateBranchSlug(context.Background(), p, "m", "优化侧栏排版", "请把侧栏排版调紧凑一点")
	if err != nil || got != "optimize-sidebar-layout" {
		t.Fatalf("got %q err=%v", got, err)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected 2 attempts, got %d", calls)
	}
	if strings.Contains(got, " ") {
		t.Fatalf("slug has spaces: %q", got)
	}
}
