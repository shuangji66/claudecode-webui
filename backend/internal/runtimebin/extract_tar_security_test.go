package runtimebin

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractTarRejectsEscapingSymlink(t *testing.T) {
	outside := t.TempDir()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{
		Name:     "pkg/lib",
		Typeflag: tar.TypeSymlink,
		Linkname: outside,
	})
	body := []byte("pwned")
	_ = tw.WriteHeader(&tar.Header{Name: "pkg/lib/evil", Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o644})
	_, _ = tw.Write(body)
	_ = tw.Close()

	dst := t.TempDir()
	err := extractTar(bytes.NewReader(buf.Bytes()), dst, true)
	if err == nil {
		t.Fatal("expected absolute symlink Linkname to be rejected")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil")); !os.IsNotExist(err) {
		t.Fatal("file was written outside dst through symlink")
	}
}

func TestExtractTarRejectsRelativeSymlinkTraversalAndHardlink(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{
		Name:     "pkg/lib",
		Typeflag: tar.TypeSymlink,
		Linkname: "../../../outside-dir",
	})
	_ = tw.Close()
	if err := extractTar(bytes.NewReader(buf.Bytes()), t.TempDir(), true); err == nil {
		t.Fatal("expected relative traversal symlink to be rejected")
	}

	var hbuf bytes.Buffer
	hw := tar.NewWriter(&hbuf)
	_ = hw.WriteHeader(&tar.Header{
		Name:     "pkg/link",
		Typeflag: tar.TypeLink,
		Linkname: "../outside-secret",
	})
	_ = hw.Close()
	if err := extractTar(bytes.NewReader(hbuf.Bytes()), t.TempDir(), true); err == nil {
		t.Fatal("expected escaping hardlink Linkname to be rejected")
	}
}
