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

func TestForgeIssuesRoutesReadOnlyFlow(t *testing.T) {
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
  "issue list") printf '[{"number":7,"title":"接口测试议题","state":"CLOSED","author":{"login":"alice"},"labels":[{"name":"bug"}],"updatedAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/issues/7"}]' ;;
  "issue view") printf '{"number":7,"title":"接口测试议题","body":"正文","state":"CLOSED","author":{"login":"alice"},"labels":[],"assignees":[],"url":"https://github.com/o/r/issues/7"}' ;;
  api*) printf '[{"body":"评论","html_url":"https://github.com/o/r/issues/7#issuecomment-1","created_at":"2026-01-02T01:00:00Z","user":{"login":"bob"}}]' ;;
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

	q := url.Values{"cwd": {repo}, "state": {"closed"}}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/issues?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("开关关闭时 /api/forge/issues 应 200 + disabled，实际 %d (%s)", rec.Code, rec.Body.String())
	}
	var disabledRes struct {
		Disabled bool                  `json:"disabled"`
		Issues   []forge.IssueListItem `json:"issues"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &disabledRes); err != nil || !disabledRes.Disabled || len(disabledRes.Issues) != 0 {
		t.Fatalf("开关关闭时应 disabled=true 且空列表，实际 %+v err=%v", disabledRes, err)
	}

	body, _ := json.Marshal(map[string]any{"github_enabled": true})
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("开启 github_enabled 失败: %d (%s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/issues?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/forge/issues code=%d body=%s", rec.Code, rec.Body.String())
	}
	var listRes struct {
		Repo     *forge.RepoRemote     `json:"repo"`
		Issues   []forge.IssueListItem `json:"issues"`
		Disabled bool                  `json:"disabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listRes); err != nil {
		t.Fatal(err)
	}
	if listRes.Repo == nil || listRes.Repo.Forge != "github" || listRes.Disabled || len(listRes.Issues) != 1 || listRes.Issues[0].Title != "接口测试议题" {
		t.Fatalf("issues 响应 = %+v", listRes)
	}

	issueURL := "https://github.com/o/r/issues/7"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/issue?url="+url.QueryEscape(issueURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/forge/issue code=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail forge.IssueDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.Title != "接口测试议题" || detail.Body != "正文" {
		t.Fatalf("issue detail = %+v err=%v", detail, err)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/issue/comments?url="+url.QueryEscape(issueURL), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/forge/issue/comments code=%d body=%s", rec.Code, rec.Body.String())
	}
	var cmtRes struct {
		Comments []forge.IssueComment `json:"comments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cmtRes); err != nil || len(cmtRes.Comments) != 1 || cmtRes.Comments[0].Author != "bob" {
		t.Fatalf("issue comments = %+v err=%v", cmtRes, err)
	}

	// 配置 GitHub 开关后 FORGE 返回的详情缓存会再次命中；这里验证非法 state 被拒绝。
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/issues?cwd="+url.QueryEscape(repo)+"&state=bogus", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 state 应 400，实际 %d", rec.Code)
	}
}
