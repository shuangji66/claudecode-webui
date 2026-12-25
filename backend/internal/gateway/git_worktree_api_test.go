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

func TestBranchManageAndExistingWorktreeRoutes(t *testing.T) {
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
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}

	post := func(path string, body map[string]any) (*httptest.ResponseRecorder, map[string]any) {
		raw, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}

	rec, out := post("/api/git/branches/create", map[string]any{"cwd": repo, "branch": "topic-a", "checkout": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("branch create code=%d body=%s", rec.Code, rec.Body.String())
	}
	// 从已有分支建工作树。
	rec, out = post("/api/git/worktrees/create", map[string]any{"cwd": repo, "existing_branch": "topic-a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("worktree from existing branch code=%d body=%s", rec.Code, rec.Body.String())
	}
	wtPath, _ := out["path"].(string)
	if wtPath == "" {
		t.Fatalf("missing worktree path in %v", out)
	}
	// 分支列表能看到 topic-a 挂在工作树下。
	recList := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/git/branches/manage?cwd="+repo, nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("branches/manage code=%d", recList.Code)
	}
	// 占用中的分支删除报错。
	recDel, _ := post("/api/git/branches/delete", map[string]any{"cwd": repo, "branch": "topic-a"})
	if recDel.Code == http.StatusOK {
		t.Fatal("占用中分支删除应失败")
	}
	// 移除工作树后删除分支成功。
	recRem, _ := post("/api/git/worktrees/remove", map[string]any{"cwd": repo, "path": wtPath})
	if recRem.Code != http.StatusOK {
		t.Fatalf("worktree remove code=%d body=%s", recRem.Code, recRem.Body.String())
	}
	recDel2, _ := post("/api/git/branches/delete", map[string]any{"cwd": repo, "branch": "topic-a", "force": true})
	if recDel2.Code != http.StatusOK {
		t.Fatalf("branch delete after remove code=%d body=%s", recDel2.Code, recDel2.Body.String())
	}
}
