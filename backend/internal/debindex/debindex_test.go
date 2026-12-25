package debindex

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.8.0-2+deb12u1", "0.8.0-2+deb12u1", 0},
		{"0.8.0-2+deb12u2", "0.8.0-2+deb12u1", 1},
		{"0.9.0", "0.8.0-2+deb12u1", 1},
		{"1:20240730+repack1-1", "1:20240729+repack1-1", 1},
		{"1:20240730+repack1-1", "20240730+repack1-1", 1}, // epoch 1 > 0
		{"0.8.0~rc1", "0.8.0", -1},                        // ~ 排前面
		{"0.8.0", "0.8.0-2", -1},                          // 无 revision 视为空（小于数字）
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Fatalf("CompareVersions(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestFetchParsesPackage(t *testing.T) {
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	zw.Write([]byte("Package: other\nVersion: 1.0\n\nPackage: bubblewrap\nVersion: 0.8.0-2+deb12u1\nFilename: pool/main/b/bubblewrap/bubblewrap_0.8.0-2+deb12u1_amd64.deb\nSize: 47320\nSHA256: " + strings.Repeat("a", 64) + "\nDescription: x\n\n"))
	zw.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Fatal("缺 User-Agent")
		}
		w.Write(body.Bytes())
	}))
	defer srv.Close()
	got, err := Fetch(context.Background(), srv.Client(), srv.URL, "ccweb-test", "bubblewrap")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "0.8.0-2+deb12u1" || got.Size != 47320 ||
		got.Filename != "pool/main/b/bubblewrap/bubblewrap_0.8.0-2+deb12u1_amd64.deb" || got.SHA256 != strings.Repeat("a", 64) {
		t.Fatalf("解析不对: %+v", got)
	}
	if _, err := Fetch(context.Background(), srv.Client(), srv.URL, "ccweb-test", "missing"); err == nil {
		t.Fatal("不存在的包应报错")
	}
}
