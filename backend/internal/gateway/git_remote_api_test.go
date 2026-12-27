package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/forge"
	"ccweb/backend/internal/settings"
)

func TestRemoteBranchDeleteCleansStaleLocalRefAndUsesGhCredentialHelper(t *testing.T) {
	srv, _ := newTestServer(t, "")
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", "."}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		_ = c.Run()
	}
	originDir := filepath.Join(t.TempDir(), "origin.git")
	c := exec.Command("git", "init", "--bare", "-q", originDir)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("init bare: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"remote", "add", "origin", originDir},
		{"push", "-q", "origin", "main:main"},
		{"push", "-q", "origin", "main:refs/heads/topic-a"},
		{"fetch", "-q", "origin"},
	} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	// 在本地 bare origin 里直接删掉 topic-a，模拟 GitHub 远端分支已被删，本地 origin/topic-a 残留。
	c = exec.Command("git", "--git-dir", originDir, "update-ref", "-d", "refs/heads/topic-a")
	_ = c.Run()

	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}

	// 配假 gh：删除 topic-a 返回 404，以此验证走远端检查分支。
	ghDir := filepath.Join(t.TempDir(), "gh")
	srv.d.GH = clitool.New(clitool.ToolGH, ghDir)
	ghBin := srv.d.GH.BinaryPath()
	if err := os.MkdirAll(filepath.Dir(ghBin), 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$*" >> "` + filepath.Join(t.TempDir(), "gh.log") + `"
echo "gh: Branch not found (HTTP 404)" >&2
exit 1
`
	if err := os.WriteFile(ghBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.d.Forge = forge.NewService(srv.d.GH, nil)

	// 启用 github 开关，让删除走 gh 路径。
	on := true
	if _, err := srv.d.Settings.Apply(settings.Patch{GitHubEnabled: &on}); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"cwd": repo, "ref": "refs/remotes/origin/topic-a",
	})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/remote-branch/delete", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete stale remote ref code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["deleted_remote"] != false {
		t.Fatalf("远端已不存在的分支 deleted_remote 应为 false: %v", resp)
	}
	// 本地跟踪引用 origin/topic-a 必须已被清理。
	out, _ := exec.Command("git", "-C", repo, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/topic-a").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("本地 origin/topic-a 跟踪引用未被清理: %q", string(out))
	}
}

func TestGitPushBlockedWhenForgeSwitchesDisabled(t *testing.T) {
	srv, _ := newTestServer(t, "")
	repo := t.TempDir()
	c := exec.Command("git", "init", "-q", "-b", "main", ".")
	c.Dir = repo
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}
	// 默认 github_enabled / gitlab_enabled 都为 false：推送与同步应回 403。
	for _, p := range []string{"/api/git/push", "/api/git/sync"} {
		body, _ := json.Marshal(map[string]any{"cwd": repo})
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, p, bytes.NewReader(body)))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s should be 403 when forge disabled, got %d (%s)", p, rec.Code, rec.Body.String())
		}
	}
}

func TestRemoteBranchDeleteNonRemoteNamespaceOnlyRemovesLocalRef(t *testing.T) {
	srv, _ := newTestServer(t, "")
	repo := t.TempDir()
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main", ".")
	git("config", "user.email", "t@t")
	git("config", "user.name", "t")
	git("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("remote", "add", "origin", "https://github.com/example/nonexistent-repo.git")
	git("update-ref", "refs/remotes/pr1/head", "HEAD")

	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"cwd": repo, "ref": "refs/remotes/pr1/head"})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/remote-branch/delete", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete pr1/head code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["deleted_remote"] != false || resp["local_only"] != true {
		t.Fatalf("非远程前缀引用不应尝试删远端: %v", resp)
	}
	out, _ := exec.Command("git", "-C", repo, "for-each-ref", "--format=%(refname)", "refs/remotes/pr1/head").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("本地引用 pr1/head 未被清理: %q", string(out))
	}
}
