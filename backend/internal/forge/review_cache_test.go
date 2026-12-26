package forge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestListForViewerShortTTLCache(t *testing.T) {
	dir := t.TempDir()
	m := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	script := `#!/bin/sh
echo "x" >> "` + filepath.Join(dir, "count") + `"
echo '[{"number":17,"title":"fix","url":"https://github.com/o/r/pull/17","state":"OPEN","isDraft":false,"author":{"login":"me"}}]'
`
	if err := os.MkdirAll(filepath.Dir(m.BinaryPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.BinaryPath(), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := NewService(m, nil)
	items, err := svc.ListForViewer(context.Background(), "github", "github.com", FilterReviewRequested, false)
	if err != nil || len(items) != 1 {
		t.Fatalf("first list: %v %v", items, err)
	}
	if _, err := svc.ListForViewer(context.Background(), "github", "github.com", FilterReviewRequested, false); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "count"))
	if n := strings.Count(string(raw), "\n"); n != 1 {
		t.Fatalf("expected 1 CLI invocation, got %d", n)
	}
	if _, err := svc.ListForViewer(context.Background(), "github", "github.com", FilterReviewRequested, true); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "count"))
	if n := strings.Count(string(raw), "\n"); n != 2 {
		t.Fatalf("expected forced refresh to bypass cache, got %d lines", n)
	}

	// invalidatePR 同时清掉视角列表缓存
	svc.invalidatePR(items[0].Ref)
	if _, err := svc.ListForViewer(context.Background(), "github", "github.com", FilterReviewRequested, false); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "count"))
	if n := strings.Count(string(raw), "\n"); n != 3 {
		t.Fatalf("expected invalidatePR to clear viewer cache, got %d lines", n)
	}
}
