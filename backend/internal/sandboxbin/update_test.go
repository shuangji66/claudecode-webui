package sandboxbin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// 从 Debian 索引发现新版并更新托管 bwrap：校验摘要后原子覆盖，生效版本持久化，
// 更新后不再报可更新；删除托管那份要把状态清回默认。
func TestCheckAndUpdateFromIndex(t *testing.T) {
	arch, err := archName()
	if err != nil {
		t.Skipf("本平台无 Debian 包架构: %v", err)
	}
	if _, ok := debSHA256[arch]; !ok {
		t.Skip("当前架构不在默认摘要表里")
	}

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	script := []byte("#!/bin/sh\necho bubblewrap 0.9.0\n")
	if err := tw.WriteHeader(&tar.Header{Name: "usr/bin/bwrap", Mode: 0o755, Size: int64(len(script)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(script); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(tarBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var deb bytes.Buffer
	deb.WriteString("!<arch>\n")
	writeArMember(&deb, "debian-binary", []byte("2.0\n"))
	writeArMember(&deb, "data.tar.gz", gz.Bytes())
	debBytes := deb.Bytes()
	sum := sha256.Sum256(debBytes)
	shaHex := hex.EncodeToString(sum[:])

	version := "0.9.0-1"
	debPath := fmt.Sprintf("/pool/main/b/bubblewrap/bubblewrap_%s_%s.deb", version, arch)
	indexPath := "/dists/bookworm/main/binary-" + arch + "/Packages.gz"
	stanza := fmt.Sprintf(
		"Package: bubblewrap\nVersion: %s\nFilename: %s\nSHA256: %s\nSize: %d\n\n",
		version, debPath[1:], shaHex, len(debBytes),
	)
	var idx bytes.Buffer
	igz := gzip.NewWriter(&idx)
	_, _ = igz.Write([]byte(stanza))
	_ = igz.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case indexPath:
			_, _ = w.Write(idx.Bytes())
		case debPath:
			_, _ = w.Write(debBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := debBaseURL
	debBaseURL = srv.URL
	t.Cleanup(func() { debBaseURL = oldBase })

	dir := t.TempDir()
	m := New(dir)
	// 模拟已经装过默认版本的托管 bwrap；否则本机 PATH 里的系统 bwrap 会抢先被探到，
	// 而「来自系统」的那份本来就不该被在线更新。
	if err := os.WriteFile(filepath.Join(dir, BinaryName), []byte("#!/bin/sh\necho bubblewrap 0.8.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(context.Background()); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("还没检查过时 Update 应返回 ErrNoUpdate，得到 %v", err)
	}

	m.CheckUpdate(context.Background())
	st := m.Probe(context.Background())
	if st.CheckError != "" || st.Latest != version {
		t.Fatalf("检查结果不对: %+v", st)
	}
	if !st.UpdateAvailable {
		t.Fatalf("应报告可更新到 %s: %+v", version, st)
	}
	st, err = m.Update(context.Background())
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !st.Available || !st.Managed || st.CheckError != "" || st.UpdateAvailable {
		t.Fatalf("更新后应为托管可用且无可更新: %+v", st)
	}
	if st.Version != "bubblewrap 0.9.0" {
		t.Fatalf("更新的版本不对: %q", st.Version)
	}
	// 生效版本落盘：重新打开 manager 仍按新版本报告。
	again := New(dir)
	if got := again.activePackageVersion(); got != version {
		t.Fatalf("重新打开后生效版本 = %q，want %q", got, version)
	}
	if err := again.Remove(); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := again.activePackageVersion(); got != bwrapVersion {
		t.Fatalf("删除后应回到默认版本，得到 %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, BinaryName)); !os.IsNotExist(err) {
		t.Fatalf("删除后托管二进制应不存在: %v", err)
	}
}
