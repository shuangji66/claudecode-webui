package forge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestGitLabSetAutoMergeNeverTriggersImmediateMerge(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "glab", "versions", "1.0.0", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + logPath + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "glab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "glab", "state.json"), []byte(`{"version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Service{Glab: clitool.New("glab", filepath.Join(dir, "glab"))}
	ref := PRRef{Forge: "gitlab", Host: "gitlab.com", Owner: "group", Repo: "proj", Number: 5, URL: "https://gitlab.com/group/proj/-/merge_requests/5"}
	if err := s.SetAutoMerge(context.Background(), ref, false, "squash", ""); err != nil {
		t.Fatalf("SetAutoMerge(false) err: %v", err)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(b)
	if strings.Contains(calls, "mr merge") {
		t.Fatalf("cancel auto-merge must NEVER call `mr merge`, calls = %s", calls)
	}
	if !strings.Contains(calls, "merge_requests/5/merge") {
		t.Fatalf("expected DELETE .../merge_requests/5/merge, calls = %s", calls)
	}
}
