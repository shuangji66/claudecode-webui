package forge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestListOpenByRepoWithFakeGH(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "gh", "versions", "2.108.0", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
printf '[{"number":17,"url":"https://github.com/shuangji66/claudecode-webui/pull/17"}]\n'
`
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh", "state.json"), []byte(`{"version":"2.108.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m := clitool.New("gh", filepath.Join(dir, "gh"))
	s := &Service{GH: m}
	refs, err := s.ListOpenByRepo(context.Background(), RepoRemote{Forge: "github", Host: "github.com", Owner: "shuangji66", Name: "claudecode-webui"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0].Number != 17 || refs[0].URL != "https://github.com/shuangji66/claudecode-webui/pull/17" {
		t.Fatalf("unexpected refs: %+v", refs)
	}
}
