package forge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestSubmitReviewHeadCheckAndNoRetry(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "gh", "versions", "2.108.0", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "args.log")
	// 模拟 gh：pr view 返回实时 head = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + logPath + `"
case "$*" in
  "pr view "*) printf '{"number":1,"title":"t","state":"OPEN","headRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}' ;;
  "api "*) printf 'HTTP 502 Bad Gateway' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh", "state.json"), []byte(`{"version":"2.108.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Service{GH: clitool.New("gh", filepath.Join(dir, "gh"))}
	ref := PRRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 1, URL: "https://github.com/o/r/pull/1"}

	// 1. head 过期：直接拒绝且绝不发写请求（log 里不出现 pulls/1/reviews）
	_, err := s.SubmitReview(context.Background(), ref, ReviewSubmitInput{
		HeadSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Event: "COMMENT", Body: "hi",
	})
	if err != ErrStaleHead {
		t.Fatalf("expected ErrStaleHead, got %v", err)
	}
	b, _ := os.ReadFile(logPath)
	if strings.Contains(string(b), "pulls/1/reviews") {
		t.Fatalf("stale head must not post review, log=%s", b)
	}

	// 2. head 匹配但写入返回 502：绝不重试，只尝试一次写请求，返回结果未知提示
	_, err = s.SubmitReview(context.Background(), ref, ReviewSubmitInput{
		HeadSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Event: "COMMENT", Body: "hi",
		Comments: []InlineCommentDraft{{Path: "a.go", Line: 10, Body: "inline check"}},
	})
	if err == nil || !strings.Contains(err.Error(), "结果未知") {
		t.Fatalf("expected unknown-result error, got %v", err)
	}
	b, _ = os.ReadFile(logPath)
	if got := strings.Count(string(b), "pulls/1/reviews"); got != 1 {
		t.Fatalf("write must not be retried, count=%d log=%s", got, b)
	}
}
