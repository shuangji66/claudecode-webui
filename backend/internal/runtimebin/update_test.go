package runtimebin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVersionHelpers(t *testing.T) {
	for _, v := range []string{"26.15.1", "26.0.0", "26.15.2"} {
		if !validVersion(v, NodeSeries) {
			t.Fatalf("%s 应是合法 26.x 版本", v)
		}
	}
	for _, v := range []string{"25.99.9", "26.15", "26.15.1-rc1", "v26.15.1", ""} {
		if validVersion(v, NodeSeries) {
			t.Fatalf("%s 不该算 26.x 合法版本", v)
		}
	}
	if !validVersion("3.14.11", PythonSeries) || validVersion("3.13.9", PythonSeries) {
		t.Fatal("Python 版本线必须限定 3.14.x")
	}
	cases := []struct {
		a, b string
		want int
	}{
		{"26.16.0", "26.15.1", 1},
		{"26.15.1", "26.15.1", 0},
		{"26.9.9", "26.10.0", -1},
		{"3.14.11", "3.14.9", 1},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Fatalf("compareVersion(%s,%s)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseChecksumFile(t *testing.T) {
	text := "aabb  target.tar.gz\n" + strings.Repeat("a", 64) + "  other.tar.gz\n"
	got, err := parseChecksumFile(text, "other.tar.gz")
	if err != nil || got != strings.Repeat("a", 64) {
		t.Fatalf("解析摘要失败: %q %v", got, err)
	}
	if _, err := parseChecksumFile(text, "missing.tar.gz"); err == nil {
		t.Fatal("缺条目应报错")
	}
	if _, err := parseChecksumFile("bad  other.tar.gz", "other.tar.gz"); err == nil {
		t.Fatal("畸形摘要应报错")
	}
}

func TestPythonArtifactFromName(t *testing.T) {
	name := "cpython-3.14.11+20261215-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz"
	v, rel, ok := pythonArtifactFromName(name, "x86_64", PythonSeries)
	if !ok || v != "3.14.11" || rel != "20261215" {
		t.Fatalf("解析不对: %q %q %v", v, rel, ok)
	}
	for _, bad := range []string{
		"cpython-3.14.11+20261215-x86_64-unknown-linux-gnu-freethreaded-install_only.tar.gz",
		"cpython-3.14.11+20261215-x86_64-unknown-linux-gnu-install_only.tar.gz",
		"cpython-3.13.9+20261215-x86_64-unknown-linux-gnu-install_only.tar.gz",
		"cpython-3.14.11+20261215-aarch64-unknown-linux-gnu-install_only.tar.gz",
	} {
		if _, _, ok := pythonArtifactFromName(bad, "x86_64", PythonSeries); ok {
			t.Fatalf("不该接受 %s", bad)
		}
	}
}

func writeFileForTest(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestActiveVersionPersistsAndDrivesPaths(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.16.0"), "bin", "node"))
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.16.0"), "bin", "npm"))
	writeFileForTest(t, filepath.Join(m.pythonRuntimeDirFor("3.14.11"), "bin", "python3"))
	m.setActiveVersion(TargetNode, "26.16.0")
	m.setActiveVersion(TargetPython, "3.14.11")

	if !strings.Contains(m.NodeBin(), "26.16.0") || !strings.Contains(m.PyRuntimeDir(), "3.14.11") {
		t.Fatalf("路径没跟生效版本走: node=%s py=%s", m.NodeBin(), m.PyRuntimeDir())
	}
	// 重新打开（等价重启）后仍读到更新后的生效版本。
	m2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m2.nodeVersion() != "26.16.0" || m2.pythonVersion() != "3.14.11" {
		t.Fatalf("重启后生效版本丢了: %s / %s", m2.nodeVersion(), m2.pythonVersion())
	}
	if st := m2.Status(); st.Node.Version != "26.16.0" || st.Python.PyVersion != "3.14.11" {
		t.Fatalf("Status 版本不对: %s / %s", st.Node.Version, st.Python.PyVersion)
	}
}

// 状态文件丢失时，从磁盘上的同线目录恢复生效版本（优先默认版本）。
func TestOpenReconcilesInstalledVersions(t *testing.T) {
	dir := t.TempDir()
	m, _ := Open(dir)
	// 默认版本没装，只有 26.14.0 / 26.13.0 两份：应把生效版本落到更高的 26.14.0。
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.14.0"), "bin", "node"))
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.14.0"), "bin", "npm"))
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.13.0"), "bin", "node"))
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.13.0"), "bin", "npm"))
	m2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m2.nodeVersion() != "26.14.0" {
		t.Fatalf("应从磁盘恢复最高已装版本 26.14.0，得到 %s", m2.nodeVersion())
	}
}

func TestPruneOldVersions(t *testing.T) {
	dir := t.TempDir()
	m, _ := Open(dir)
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.15.1"), "bin", "node"))
	writeFileForTest(t, filepath.Join(m.nodeRuntimeDirFor("26.16.0"), "bin", "node"))
	writeFileForTest(t, filepath.Join(m.pythonRuntimeDirFor("3.14.10"), "bin", "python3"))
	writeFileForTest(t, filepath.Join(m.pythonRuntimeDirFor("3.14.11"), "bin", "python3"))
	keepVenv := filepath.Join(m.VenvDir(), ".ready")
	writeFileForTest(t, keepVenv)
	m.pruneNodeVersions("26.16.0")
	m.prunePythonVersions("3.14.11")
	if _, err := os.Stat(m.nodeRuntimeDirFor("26.15.1")); !os.IsNotExist(err) {
		t.Fatal("旧 node 目录应被自动删除")
	}
	if _, err := os.Stat(m.nodeRuntimeDirFor("26.16.0")); err != nil {
		t.Fatal("当前 node 目录被误删")
	}
	if _, err := os.Stat(m.pythonRuntimeDirFor("3.14.10")); !os.IsNotExist(err) {
		t.Fatal("旧 Python 目录应被自动删除")
	}
	if _, err := os.Stat(m.pythonRuntimeDirFor("3.14.11")); err != nil {
		t.Fatal("当前 Python 目录被误删")
	}
	if _, err := os.Stat(keepVenv); err != nil {
		t.Fatal("venv 不该被清理波及")
	}
}

func TestStartUpdateNeedsCheckedLatest(t *testing.T) {
	m, _ := Open(t.TempDir())
	if err := m.StartUpdate(TargetNode); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("没检查过时应回 ErrNoUpdate，得到 %v", err)
	}
	if err := m.StartUpdate(TargetLibs); !errors.Is(err, ErrBadTarget) {
		t.Fatalf("libs 不是可更新目标，应回 ErrBadTarget，得到 %v", err)
	}
}

// 更新 Python 后 venv 从旧解释器改绑到新解释器：符号链接与 pyvenv.cfg 都要更新。
func TestRetargetVenv(t *testing.T) {
	dir := t.TempDir()
	m, _ := Open(dir)
	// 用两个能应答 `-c import ...` 的脚本冒充解释器。
	writeFileForTest(t, filepath.Join(m.pythonRuntimeDirFor("3.14.11"), "bin", "python3.14"))
	// 让测试脚本打印 ok（retargetVenv 的探测只看输出里有没有 ok）。
	pyExe := filepath.Join(m.pythonRuntimeDirFor("3.14.11"), "bin", "python3.14")
	if err := os.WriteFile(pyExe, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.VenvDir(), "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/old/python", filepath.Join(m.VenvDir(), "bin", "python")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("python", filepath.Join(m.VenvDir(), "bin", "python3")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.VenvDir(), "pyvenv.cfg"),
		[]byte("home = /old/bin\nimplementation = CPython\nversion_info = 3.14.10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.VenvDir(), ".ready"), []byte("3.14.10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.retargetVenv(ctx, "3.14.11")
	target, err := os.Readlink(filepath.Join(m.VenvDir(), "bin", "python"))
	if err != nil || target != pyExe {
		t.Fatalf("venv python 应指向新解释器: %q %v", target, err)
	}
	cfg, _ := os.ReadFile(filepath.Join(m.VenvDir(), "pyvenv.cfg"))
	if !strings.Contains(string(cfg), "home = "+filepath.Join(m.pythonRuntimeDirFor("3.14.11"), "bin")) ||
		!strings.Contains(string(cfg), "version_info = 3.14.11") {
		t.Fatalf("pyvenv.cfg 没更新:\n%s", cfg)
	}
	if ready, _ := os.ReadFile(filepath.Join(m.VenvDir(), ".ready")); strings.TrimSpace(string(ready)) != "3.14.11" {
		t.Fatalf(".ready 没更新: %q", ready)
	}
}
