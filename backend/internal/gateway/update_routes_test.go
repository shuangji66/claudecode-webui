package gateway

import (
	"net/http"
	"testing"
)

// 运行时页新增的检查 / 更新路由都必须挂鉴权；未装配管理器时回 503（不能 panic）。
func TestUpdateRoutesRequireAuthAndManager(t *testing.T) {
	srv, _ := newTestServer(t, "secret")
	for _, path := range []string{
		"/api/sandbox/check",
		"/api/sandbox/update",
		"/api/browser/check",
		"/api/browser/update",
		"/api/office/check",
		"/api/office/update",
		"/api/office/fonts/check",
		"/api/office/fonts/update",
	} {
		if rec := mcpReq(t, srv, http.MethodPost, path, "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST %s 无 token 应 401，实际 %d", path, rec.Code)
		}
		if rec := mcpReq(t, srv, http.MethodPost, path, "secret", ""); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("POST %s 未装配管理器应 503，实际 %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}
