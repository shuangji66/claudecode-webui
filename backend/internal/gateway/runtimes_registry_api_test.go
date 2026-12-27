package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/authz"
	"ccweb/backend/internal/customruntime"
)

// 运行时统一门面与自定义运行时路由：鉴权、通道边界与删除闭环。
func TestRuntimeRegistryRoutes(t *testing.T) {
	srv, _ := newTestServer(t, "secret")
	cr, err := customruntime.Open(filepath.Join(t.TempDir(), "custom"))
	if err != nil {
		t.Fatal(err)
	}
	srv.d.CustomRuntimes = cr

	tcpHandler := srv.channelHandler(authz.ChannelTCP, "")
	// 未带 token 走 TCP 一律 401（unix 本机可信入口在 CCWEB_AUTH_TOKEN 为空时免密）。
	for method, paths := range map[string][]string{
		"GET":    {"/api/runtimes/registry", "/api/connector-cli"},
		"POST":   {"/api/runtimes/builtin/install", "/api/internal/runtimes/list", "/api/internal/runtimes/register", "/api/connector-cli/auth", "/api/connector-cli/auth/cancel", "/api/connector-cli/wecom/manual", "/api/connector-cli/wecom/doctor"},
		"DELETE": {"/api/runtimes/builtin"},
	} {
		for _, p := range paths {
			req := httptest.NewRequest(method, p, strings.NewReader("{}"))
			rec := httptest.NewRecorder()
			tcpHandler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("TCP 无 token %s %s 应 401，实际 %d", method, p, rec.Code)
			}
		}
	}
	// 模型经 unix socket 调内部注册（带 token 且走 unix 通道）。
	stage := filepath.Join(t.TempDir(), "payload")
	if err := os.MkdirAll(filepath.Join(stage, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "bin", "hello"), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"hello-tool","version":"1.2.3","description":"打招呼测试工具","source_type":"url","source_ref":"https://example.com/hello","staging_dir":` + mustJSONQuote(stage) + `,"bins":[{"name":"hello","path":"bin/hello"}]}`
	rec := internalUnixReq(srv, http.MethodPost, "/api/internal/runtimes/register", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("unix 通道内部注册应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	// 同一份请求改从 TCP 通道进（带有效 token）：仍必须 403（只允许 unix socket 通道）
	tcpRec := httptest.NewRecorder()
	tcpReq := httptest.NewRequest(http.MethodPost, "/api/internal/runtimes/register", strings.NewReader(body))
	tcpReq.Header.Set("Authorization", "Bearer secret")
	tcpReq.Header.Set("Content-Type", "application/json")
	tcpHandler.ServeHTTP(tcpRec, tcpReq)
	if tcpRec.Code != http.StatusForbidden {
		t.Fatalf("TCP 通道调内部注册应 403，实际 %d: %s", tcpRec.Code, tcpRec.Body.String())
	}

	// 列表能看到刚注册的，且 runtime_list 只放行 list。
	lst := internalUnixReq(srv, http.MethodPost, "/api/internal/runtimes/list", "{}")
	if lst.Code != http.StatusOK || !strings.Contains(lst.Body.String(), "hello-tool") {
		t.Fatalf("list 未返回 hello-tool: %d %s", lst.Code, lst.Body.String())
	}

	// 面板只删不装：DELETE /api/runtimes/custom 删掉后列表清空（用 TCP + token 模拟端口访问登录后）。
	delReq := httptest.NewRequest(http.MethodDelete, "/api/runtimes/custom?name=hello-tool", nil)
	delReq.Header.Set("Authorization", "Bearer secret")
	delRec := httptest.NewRecorder()
	tcpHandler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("删除自定义运行时应 200，实际 %d: %s", delRec.Code, delRec.Body.String())
	}
	if got := cr.List(); len(got) != 0 {
		t.Fatalf("删除后清单未空: %+v", got)
	}

	// 未知内置 id 应 400 而不是 panic 或 500。
	badID := mcpReq(t, srv, http.MethodPost, "/api/runtimes/builtin/install", "secret", `{"id":"not-exist"}`)
	if badID.Code != http.StatusBadRequest {
		t.Fatalf("未知内置 id 应 400，实际 %d", badID.Code)
	}
}

func internalUnixReq(s *Server, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret")
	s.channelHandler(authz.ChannelUnix, "").ServeHTTP(rec, req)
	return rec
}

func mustJSONQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
