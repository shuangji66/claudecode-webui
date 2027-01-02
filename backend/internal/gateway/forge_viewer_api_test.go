package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/forge"
)

func TestForgeViewerIssuesAndDiscussionsRoutes(t *testing.T) {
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
  "search issues") printf '[{"number":11,"title":"跨仓库议题","url":"https://github.com/o/r/issues/11","state":"open","updatedAt":"2026-01-01T00:00:00Z","author":{"login":"alice"},"labels":[]}]' ;;
  api*) printf '{"data":{"search":{"nodes":[{"number":5,"title":"跨仓库讨论","url":"https://github.com/o/r/discussions/5","closed":false,"updatedAt":"2026-01-02T00:00:00Z","category":{"name":"Q&A"},"author":{"login":"bob"},"answerChosenAt":null}]}}}' ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/viewer-issues?forge=github&filter=review-requested", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("开关关闭时 viewer-issues 应 403，实际 %d (%s)", rec.Code, rec.Body.String())
	}

	body, _ := json.Marshal(map[string]any{"github_enabled": true})
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("开启 github_enabled 失败: %d (%s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/viewer-issues?forge=github&filter=review-requested", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer-issues code=%d body=%s", rec.Code, rec.Body.String())
	}
	var issueRes struct {
		Issues []forge.IssueListItem `json:"issues"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issueRes); err != nil || len(issueRes.Issues) != 1 || issueRes.Issues[0].Title != "跨仓库议题" {
		t.Fatalf("viewer-issues = %+v err=%v", issueRes, err)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/viewer-discussions?forge=github&filter=involved", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer-discussions code=%d body=%s", rec.Code, rec.Body.String())
	}
	var discRes struct {
		Discussions []forge.DiscussionListItem `json:"discussions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &discRes); err != nil || len(discRes.Discussions) != 1 || discRes.Discussions[0].Title != "跨仓库讨论" {
		t.Fatalf("viewer-discussions = %+v err=%v", discRes, err)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/forge/viewer-discussions?forge=gitlab&filter=review-requested", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GitLab Discussions 应 400，实际 %d", rec.Code)
	}
}
