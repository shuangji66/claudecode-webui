package forge

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ccweb/backend/internal/clitool"
)

func TestGHAuthStatusWithFakeBinary(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "gh", "versions", "2.108.0", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "status" ] && [ "$3" = "--active" ]; then
  printf '{"hosts":{"github.com":[{"state":"success","active":true,"host":"github.com","login":"shuangji66","gitProtocol":"https"}]}}\n'
  exit 0
fi
exit 1
`
	binPath := filepath.Join(binDir, "gh")
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	// active version 默认从 defaultRelease 取（2.108.0），InstalledPath 会命中 fake bin。
	svc := NewService(m, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := svc.AuthStatus(ctx, clitool.ToolGH)
	if err != nil || len(list) != 1 {
		t.Fatalf("AuthStatus = %+v err=%v", list, err)
	}
	ha := list[0]
	if !ha.LoggedIn || ha.User != "shuangji66" || ha.Host != "github.com" || ha.GitProtocol != "https" {
		t.Fatalf("unexpected HostAuth: %+v", ha)
	}
}
