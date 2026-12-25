package clitool

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeTarGz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractBinaryMatchesBinPath(t *testing.T) {
	gh := makeTarGz(t, map[string]string{
		"gh_2.108.0_linux_amd64/README.md": "readme",
		"gh_2.108.0_linux_amd64/bin/gh":    "#!/bin/sh\necho gh\n",
	})
	p := filepath.Join(t.TempDir(), "gh.tar.gz")
	if err := os.WriteFile(p, gh, 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "bin", "gh")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractBinary(p, "", "gh", dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dst)
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("dst 不可执行: %v %v", fi, err)
	}
}

func TestInstallFromOfficialURLWithChecksum(t *testing.T) {
	archive := makeTarGz(t, map[string]string{"bin/gh": "#!/bin/sh\necho gh version 2.108.0\n"})
	sum := sha256.Sum256(archive)
	sums := hex.EncodeToString(sum[:]) + "  gh_2.108.0_linux_amd64.tar.gz\n"
	// 对任意版本都吐同一份 checksums + tar，验证「镜像换包也不通过」。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "checksums.txt"):
			_, _ = w.Write([]byte(sums))
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			_, _ = w.Write(archive)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	m := New(ToolGH, t.TempDir())
	// 把官方 URL 重写到测试 server（生产代码只请求 GitHub Releases 官方地址）。
	origTransport := m.client.Transport
	m.client.Transport = &rewriteTransport{base: srv.URL, next: origTransport}

	if err := m.StartInstall("2.108.0", true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !m.Status().Job.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := m.Status()
	if !st.Installed || st.Job.Error != "" || st.Version != "2.108.0" {
		t.Fatalf("install status = %+v", st)
	}
}

type rewriteTransport struct {
	base string
	next http.RoundTripper
}

func (r *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Path, "checksums.txt") || strings.HasSuffix(req.URL.Path, ".tar.gz") {
		clone := req.Clone(req.Context())
		u, err := req.URL.Parse(r.base + "/" + req.URL.Path[strings.LastIndexByte(req.URL.Path, '/')+1:])
		if err != nil {
			return nil, err
		}
		clone.URL = u
		clone.Host = u.Host
		return r.next.RoundTrip(clone)
	}
	return nil, &badURLError{}
}

type badURLError struct{}

func (*badURLError) Error() string { return "unexpected external URL in test" }

func TestCompareSemver(t *testing.T) {
	cases := [][3]string{
		{"2.10.0", "2.9.0", "1"},
		{"1.141.0", "1.141.0", "0"},
		{"1.10.0", "1.10.1", "-1"},
		{"v2.0.0", "2.0.0", "0"},
	}
	for _, c := range cases {
		got := compareSemver(c[0], c[1])
		want := 0
		if c[2] == "1" {
			want = 1
		} else if c[2] == "-1" {
			want = -1
		}
		if got != want {
			t.Fatalf("compareSemver(%s,%s)=%d want %d", c[0], c[1], got, want)
		}
	}
}

func TestLookupSHA256(t *testing.T) {
	sums := "abc  gh_2.108.0_linux_amd64.tar.gz\ndef  gh_2.108.0_linux_arm64.tar.gz\n"
	if got := lookupSHA256(sums, "gh_2.108.0_linux_amd64.tar.gz"); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

func TestTagFromURL(t *testing.T) {
	if got := tagFromURL("https://github.com/cli/cli/releases/tag/v2.108.0"); got != "2.108.0" {
		t.Fatalf("got %q", got)
	}
	if got := tagFromURL("https://gitlab.com/gitlab-org/cli/-/releases/v1.141.0"); got != "1.141.0" {
		t.Fatalf("glab got %q", got)
	}
}
