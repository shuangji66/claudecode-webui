package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWithBaseURLPreservesBaseOnPathCleanRedirect(t *testing.T) {
	h := withBaseURL("/app/ccweb", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/ccweb//api/info?x=1", nil))
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/app/ccweb/api/info?x=1" {
		t.Fatalf("Location lost base prefix: %q", loc)
	}
}
