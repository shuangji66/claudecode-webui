package officefonts

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 从 Debian 索引发现新版字体、记录到 UpdateInfo，并在切换到新版本后清掉旧字体目录。
func TestCheckUpdateAndVersionedFontsDir(t *testing.T) {
	arch := ""
	switch runtime.GOARCH {
	case "amd64":
		arch = "amd64"
	case "arm64":
		arch = "arm64"
	default:
		t.Skip("当前架构没有字体包")
	}
	latestRaw := "1:20250718+repack1-1"
	latest := "20250718+repack1-1"
	filename := "pool/main/f/fonts-noto-cjk/fonts-noto-cjk_20250718+repack1-1_all.deb"
	stanza := "Package: fonts-noto-cjk\nVersion: " + latestRaw + "\nFilename: " + filename +
		"\nSHA256: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nSize: 60000000\n\n"
	var idx bytes.Buffer
	zw := gzip.NewWriter(&idx)
	_, _ = zw.Write([]byte(stanza))
	_ = zw.Close()

	indexPath := "/dists/trixie/main/binary-" + arch + "/Packages.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == indexPath {
			_, _ = w.Write(idx.Bytes())
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldBase := fontMirrorBase
	fontMirrorBase = srv.URL
	t.Cleanup(func() { fontMirrorBase = oldBase })

	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 默认版本已安装（四份文件都在）。
	if err := os.MkdirAll(m.FontDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range Files {
		if err := os.WriteFile(filepath.Join(m.FontDir(), f.Name), []byte("font"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, up, _ := m.UpdateInfo(); up {
		t.Fatal("还没检查过不该报可更新")
	}

	m.CheckUpdate(context.Background())
	gotLatest, up, checkErr := m.UpdateInfo()
	if checkErr != "" || gotLatest != latest || !up {
		t.Fatalf("检查结果不对: latest=%q update=%v err=%q", gotLatest, up, checkErr)
	}

	// 模拟已经切到新版本：旧默认版本目录应在清理时删掉，新版本目录保留。
	newDir := m.FontDirFor(latest)
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range Files {
		if err := os.WriteFile(filepath.Join(newDir, f.Name), []byte("font"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m.stateMu.Lock()
	m.st.Version = latest
	m.st.Filename = filename
	m.st.SHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	m.stateMu.Unlock()
	m.persistState()
	m.pruneFontVersions(latest)
	if _, err := os.Stat(m.FontDirFor(PackageVersion)); !os.IsNotExist(err) {
		t.Fatalf("旧版本字体目录应被删除: %v", err)
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Fatalf("新版本字体目录应保留: %v", err)
	}
	if _, still, _ := m.UpdateInfo(); still {
		t.Fatal("已切到最新版本后不该再报可更新")
	}

	// 状态可跨进程恢复：重新打开后当前生效版本是新版本。
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status().Version != latest {
		t.Fatalf("重启后生效版本 = %q，want %q", again.Status().Version, latest)
	}
}
