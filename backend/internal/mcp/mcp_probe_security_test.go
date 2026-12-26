package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbeRemoteDoesNotLeakQuerySecretInError(t *testing.T) {
	// 连接一个保证拒绝的端口（启动后立即关闭）
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	urlStr := strings.Replace(srv.URL, "http://", "http://", 1) + "/mcp?apikey=TOPSECRET123"
	srv.Close()

	res := probeRemote(context.Background(), Server{Type: TypeHTTP, URL: urlStr})
	if res.OK || res.Error == "" {
		t.Fatalf("expected connection error, got %+v", res)
	}
	if strings.Contains(res.Error, "TOPSECRET123") {
		t.Fatalf("query secret leaked in probe error: %s", res.Error)
	}
}

func TestProbeRedirectStripsCustomHeadersCrossOrigin(t *testing.T) {
	got := make(chan string, 1)
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("X-Api-Key") + "|" + r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"x","version":"1"}}}`))
	}))
	defer dst.Close()

	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst.URL, http.StatusFound)
	}))
	defer src.Close()

	res := probeRemote(context.Background(), Server{
		Type:    TypeHTTP,
		URL:     src.URL,
		Headers: map[string]string{"X-Api-Key": "KEYSECRET", "Authorization": "Bearer TOKSECRET"},
	})
	if res.Error != "" && !res.OK {
		t.Logf("probe result: %+v", res)
	}
	select {
	case h := <-got:
		if strings.Contains(h, "KEYSECRET") || strings.Contains(h, "TOKSECRET") {
			t.Fatalf("credentials leaked on cross-origin redirect: %q", h)
		}
	default:
		t.Fatal("redirect target never received request")
	}
}
