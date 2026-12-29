package browserbin

import (
	"os"
	"path/filepath"
	"testing"
)

// nodeProviderStub 顶掉托管 node（单测不装 210MB 的 node）。
type nodeProviderStub struct {
	installed bool
	bin       string
}

func (s *nodeProviderStub) NodeBin() string     { return s.bin }
func (s *nodeProviderStub) NodeInstalled() bool { return s.installed }

func fakeNodeBin(t *testing.T, version string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// 钉住与 officebin.NpmPath 同一条坑：托管 node 在进程启动之后才装好时，
// NodeVersion 不能把「当时还没有 node」的空结果永久缓存下去。
func TestNodeVersionNotNegativelyCached(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m.SetRuntimes(&nodeProviderStub{installed: false})
	if got := m.NodeVersion(); got != "" {
		t.Fatalf("缺 node 时应为空，得到 %q", got)
	}
	if st := m.Status(); st.NodeVersion != "" || st.NodePath != "" {
		t.Fatalf("缺 node 时状态不该带版本: %+v", st)
	}

	node := fakeNodeBin(t, "v26.15.1")
	m.SetRuntimes(&nodeProviderStub{installed: true, bin: node})
	if got := m.NodeVersion(); got != "v26.15.1" {
		t.Fatalf("node 就绪后 NodeVersion = %q，want v26.15.1", got)
	}
	if st := m.Status(); st.NodeVersion != "v26.15.1" {
		t.Fatalf("Status.NodeVersion = %q，want v26.15.1", st.NodeVersion)
	}
}

// 托管 node 升级 / 换版本目录后，版本号必须跟着路径刷新。
func TestNodeVersionRefreshesOnPathChange(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	v1 := fakeNodeBin(t, "v26.15.1")
	m.SetRuntimes(&nodeProviderStub{installed: true, bin: v1})
	if got := m.NodeVersion(); got != "v26.15.1" {
		t.Fatalf("NodeVersion = %q，want v26.15.1", got)
	}

	v2 := fakeNodeBin(t, "v26.16.0")
	m.SetRuntimes(&nodeProviderStub{installed: true, bin: v2})
	if got := m.NodeVersion(); got != "v26.16.0" {
		t.Fatalf("路径变化后 NodeVersion 应刷新，得到 %q", got)
	}
}
