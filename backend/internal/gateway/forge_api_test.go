package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitWorktreeRoutesRequireRepoRootAuthorization(t *testing.T) {
	srv, _ := newTestServer(t, "")

	// 工作区只授权 repo/app 子目录，repo 根不在授权范围内 -> 建/删/看 worktree 全部 403。
	repo := t.TempDir()
	app := filepath.Join(repo, "app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "."}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if _, err := srv.d.Workspaces.Add(app); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/git/worktrees?cwd="+app, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("gitScope 在仓库根未授权时应 403，实际 %d (%s)", rec.Code, rec.Body.String())
	}

	body, _ := json.Marshal(map[string]any{"cwd": app, "branch": "feat-x", "from": ""})
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/git/worktrees/create", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("创建 worktree 在仓库根未授权时应 403，实际 %d (%s)", rec.Code, rec.Body.String())
	}

	// 未鉴权 TCP 请求同样 401/403（新路由必须挂 s.authed）
}

func TestGitLocalDiffRouteWorksInsideAuthorizedWorkspace(t *testing.T) {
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
	_ = os.WriteFile(filepath.Join(repo, "f.txt"), []byte("a\n"), 0o644)
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	_ = os.WriteFile(filepath.Join(repo, "f.txt"), []byte("a\nb\n"), 0o644)
	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/git/local-diff?cwd="+repo+"&scope=uncommitted", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("local-diff code = %d body=%s", rec.Code, rec.Body.String())
	}
	var res struct {
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Files) != 1 || res.Files[0].Path != "f.txt" {
		t.Fatalf("local-diff body = %+v err=%v raw=%s", res, err, rec.Body.String())
	}
}

func TestForgeRoutesRejectUnauthenticatedTCPTraffic(t *testing.T) {
	srv, _ := newTestServer(t, "secret-token")
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/forge/auth"},
		{http.MethodPost, "/api/forge/auth/login"},
		{http.MethodPost, "/api/forge/auth/logout"},
		{http.MethodPost, "/api/forge/auth/web-terminal"},
		{http.MethodGet, "/api/forge/pulls"},
		{http.MethodPost, "/api/forge/pulls/discover"},
		{http.MethodPost, "/api/forge/pulls/track"},
		{http.MethodPost, "/api/forge/pulls/dismiss"},
		{http.MethodGet, "/api/forge/pr"},
		{http.MethodGet, "/api/forge/pr/diff"},
		{http.MethodGet, "/api/forge/pr/comments"},
		{http.MethodPost, "/api/forge/pr/ready"},
		{http.MethodPost, "/api/forge/pr/merge"},
		{http.MethodGet, "/api/forge/viewer-list"},
		{http.MethodGet, "/api/forge/viewer-issues"},
		{http.MethodGet, "/api/forge/viewer-discussions"},
		{http.MethodPost, "/api/forge/pr/state"},
		{http.MethodPost, "/api/forge/pr/auto-merge"},
		{http.MethodPost, "/api/forge/pr/update-branch"},
		{http.MethodGet, "/api/forge/pr/commits"},
		{http.MethodGet, "/api/forge/pr/commit-diff"},
		{http.MethodPost, "/api/forge/pr/review"},
		{http.MethodPost, "/api/forge/briefs"},
		{http.MethodGet, "/api/forge/session-bindings"},
		{http.MethodGet, "/api/forge/issues"},
		{http.MethodGet, "/api/forge/issue"},
		{http.MethodGet, "/api/forge/issue/comments"},
		{http.MethodGet, "/api/forge/discussions"},
		{http.MethodGet, "/api/forge/discussion"},
		{http.MethodGet, "/api/forge/discussion/comments"},
		{http.MethodGet, "/api/git/worktrees"},
		{http.MethodPost, "/api/git/worktrees/create"},
		{http.MethodPost, "/api/git/worktrees/remove"},
		{http.MethodPost, "/api/git/worktrees/prune"},
		{http.MethodPost, "/api/git/push"},
		{http.MethodPost, "/api/git/sync"},
		{http.MethodPost, "/api/git/remote-branch/delete"},
		{http.MethodGet, "/api/git/branches/manage"},
		{http.MethodPost, "/api/git/branches/create"},
		{http.MethodPost, "/api/git/branches/checkout-remote"},
		{http.MethodPost, "/api/git/branches/delete"},
		{http.MethodPost, "/api/git/branches/rename"},
		{http.MethodGet, "/api/git/local-diff"},
		{http.MethodPost, "/api/session/worktree"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte("{}")))
		req.RemoteAddr = "192.0.2.10:12345"
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 未鉴权时应拒绝，实际 %d", tc.method, tc.path, rec.Code)
		}
	}
}
