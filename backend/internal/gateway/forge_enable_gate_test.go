package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/forge"
)

func TestForgeEnableGateBlocksUninstalledCLIs(t *testing.T) {
	srv, _ := newTestServer(t, "")
	// 配两个托管 Manager 但都不安装二进制（临时目录为空）
	srv.d.GH = clitool.New(clitool.ToolGH, filepath.Join(t.TempDir(), "gh"))
	srv.d.Glab = clitool.New(clitool.ToolGlab, filepath.Join(t.TempDir(), "glab"))

	putPatch := func(patch map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(patch)
		req := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewReader(b))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	if rec := putPatch(map[string]any{"github_enabled": true}); rec.Code != http.StatusBadRequest {
		t.Fatalf("gh 未安装时开启 github_enabled 应 400，实际 %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := putPatch(map[string]any{"gitlab_enabled": true}); rec.Code != http.StatusBadRequest {
		t.Fatalf("glab 未安装时开启 gitlab_enabled 应 400，实际 %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := putPatch(map[string]any{"github_enabled": false, "gitlab_enabled": false}); rec.Code != http.StatusOK {
		t.Fatalf("关闭功能始终允许，实际 %d", rec.Code)
	}

	// 装上 gh（写一个可执行文件）后可开启；同时删除文件后 Public 视图压回 false 且禁止再开。
	ghPath := srv.d.GH.BinaryPath()
	if err := os.MkdirAll(filepath.Dir(ghPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ghPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rec := putPatch(map[string]any{"github_enabled": true}); rec.Code != http.StatusOK {
		t.Fatalf("gh 安装后开启应成功，实际 %d (%s)", rec.Code, rec.Body.String())
	}
	_ = os.Remove(ghPath)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var pub struct {
		GitHubEnabled bool `json:"github_enabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	if pub.GitHubEnabled {
		t.Fatal("gh 被删后，Public 的 github_enabled 应压回 false")
	}
	if rec := putPatch(map[string]any{"github_enabled": true}); rec.Code != http.StatusBadRequest {
		t.Fatalf("gh 被删后重新开启应 400，实际 %d", rec.Code)
	}
}

func TestForgeWriteActionsRequireEnabledSwitch(t *testing.T) {
	srv, _ := newTestServer(t, "")
	srv.d.Forge = forge.NewService(srv.d.GH, srv.d.Glab)
	for _, path := range []string{
		"/api/forge/pr/ready", "/api/forge/pr/merge",
		"/api/forge/pr/state", "/api/forge/pr/auto-merge", "/api/forge/pr/update-branch", "/api/forge/pr/review",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path,
			bytes.NewReader([]byte(`{"url":"https://github.com/o/r/pull/1","head_sha":"abc"}`))))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s 开关关闭时应 403，实际 %d (%s)", path, rec.Code, rec.Body.String())
		}
	}
}
