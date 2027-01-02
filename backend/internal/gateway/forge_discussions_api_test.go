package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/forge"
)

func TestForgeDiscussionsRoutesReadOnlyFlow(t *testing.T) {
	srv, _ := newTestServer(t, "")
	gh := clitool.New(clitool.ToolGH, filepath.Join(t.TempDir(), "gh"))
	srv.d.GH = gh
	srv.d.Forge = forge.NewService(srv.d.GH, srv.d.Glab)

	p := gh.BinaryPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$1 $2" in
  "discussion list") printf '{"discussions":[{"number":9,"title":"接口测试讨论","closed":false,"updatedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/discussions/9","author":{"login":"alice"},"category":{"name":"Q&A"},"labels":[],"answered":false}],"totalCount":1}' ;;
  "discussion view")
    case "$*" in
      *"--json comments"*) printf '{"comments":{"nodes":[{"id":"DC_1","author":{"login":"bob"},"body":"评论","url":"https://github.com/o/r/discussions/9#discussioncomment-1","createdAt":"2026-01-02T01:00:00Z","isAnswer":false,"replies":{"nodes":[],"totalCount":0}}],"totalCount":1}}' ;;
      *) printf '{"number":9,"title":"接口测试讨论","body":"正文","state":"OPEN","closed":false,"url":"https://github.com/o/r/discussions/9","author":{"login":"alice"},"category":{"name":"Q&A"},"labels":[],"answered":false}' ;;
    esac ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "."},
		{"remote", "add", "origin", "https://github.com/o/r.git"},
	} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}

	q := url.Values{"cwd": {repo}, "state": {"open"}}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/discussions?"+q.Encode(), nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("开关关闭时 /api/forge/discussions 应 403，实际 %d (%s)", rec.Code, rec.Body.String())
	}

	body, _ := json.Marshal(map[string]any{"github_enabled": true})
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("开启 github_enabled 失败: %d (%s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/discussions?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/forge/discussions code=%d body=%s", rec.Code, rec.Body.String())
	}
	var listRes struct {
		Repo        *forge.RepoRemote          `json:"repo"`
		Discussions []forge.DiscussionListItem `json:"discussions"`
		Disabled    bool                       `json:"disabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listRes); err != nil {
		t.Fatal(err)
	}
	if listRes.Repo == nil || listRes.Repo.Forge != "github" || listRes.Disabled || len(listRes.Discussions) != 1 ||
		listRes.Discussions[0].Title != "接口测试讨论" {
		t.Fatalf("discussions 响应 = %+v", listRes)
	}

	discURL := "https://github.com/o/r/discussions/9"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/discussion?url="+url.QueryEscape(discURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/forge/discussion code=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail forge.DiscussionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.Title != "接口测试讨论" || detail.Body != "正文" {
		t.Fatalf("discussion detail = %+v err=%v", detail, err)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/discussion/comments?url="+url.QueryEscape(discURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/forge/discussion/comments code=%d body=%s", rec.Code, rec.Body.String())
	}
	var cmtRes struct {
		Comments []forge.DiscussionComment `json:"comments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cmtRes); err != nil || len(cmtRes.Comments) != 1 || cmtRes.Comments[0].Author != "bob" {
		t.Fatalf("discussion comments = %+v err=%v", cmtRes, err)
	}
}
