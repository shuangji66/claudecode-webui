package claudeid

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestUserAgentUsesVersionSource(t *testing.T) {
	t.Cleanup(func() { SetVersionSource(nil) })

	SetVersionSource(func() string { return "2.1.358" })
	if got, want := UserAgent(), "claude-cli/2.1.358 (external, sdk-cli)"; got != want {
		t.Fatalf("UserAgent = %q, want %q", got, want)
	}

	// 未接版本源 / 版本非法时回落到合法的 2.1.x，不把脏字符带进请求头。
	SetVersionSource(nil)
	if got, want := UserAgent(), "claude-cli/"+fallbackVersion+" (external, sdk-cli)"; got != want {
		t.Fatalf("fallback UserAgent = %q, want %q", got, want)
	}
	SetVersionSource(func() string { return "2.1.358\r\nX-Evil: 1" })
	if got := Version(); got != "" {
		t.Fatalf("非法版本应被拒，实际 %q", got)
	}
}

func TestApplySetsClaudeIdentityHeaders(t *testing.T) {
	t.Cleanup(func() { SetVersionSource(nil) })
	SetVersionSource(func() string { return "2.1.358" })

	req, err := http.NewRequest(http.MethodPost, "http://example.test/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	Apply(req)
	if got, want := req.Header.Get("User-Agent"), "claude-cli/2.1.358 (external, sdk-cli)"; got != want {
		t.Fatalf("User-Agent = %q, want %q", got, want)
	}
	if got := req.Header.Get("x-app"); got != "cli" {
		t.Fatalf("x-app = %q", got)
	}
	if got := req.Header.Get("anthropic-beta"); got != claudeCodeBeta {
		t.Fatalf("anthropic-beta = %q", got)
	}
	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if got := req.Header.Get("x-claude-code-session-id"); !uuidRE.MatchString(got) {
		t.Fatalf("x-claude-code-session-id = %q，不是 UUID v4", got)
	}
	// 鉴权头不能被碰。
	if got := req.Header.Get("x-api-key"); got != "" {
		t.Fatalf("不应设置 x-api-key: %q", got)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("不应设置 Authorization: %q", got)
	}

	// 两次请求的 session id 不同（每次随机）。
	req2, _ := http.NewRequest(http.MethodPost, "http://example.test/v1/messages", nil)
	Apply(req2)
	if strings.EqualFold(req.Header.Get("x-claude-code-session-id"), req2.Header.Get("x-claude-code-session-id")) {
		t.Fatal("不同请求应生成不同的 session id")
	}
}

func TestApplyNilSafe(t *testing.T) {
	Apply(nil)
}
