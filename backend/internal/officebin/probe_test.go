package officebin

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stubRuntime 是 officebin.RuntimeProvider 的最小替身。
type stubRuntime struct {
	nodeInstalled bool
	nodeBin       string
	npmBin        string
}

func (s *stubRuntime) NodeBin() string     { return s.nodeBin }
func (s *stubRuntime) NpmBin() string      { return s.npmBin }
func (s *stubRuntime) NodeInstalled() bool { return s.nodeInstalled }
func (s *stubRuntime) VenvPython() string  { return "" }
func (s *stubRuntime) VenvInstalled() bool { return false }
func (s *stubRuntime) PathDirs() []string  { return nil }
func (s *stubRuntime) PyPkgs() []PyPkgRef  { return nil }

// 造一份「文件在」的最小 Office 安装（只供 Installed() 判定）。
func fakeInstalledOffice(t *testing.T, m *Manager) {
	t.Helper()
	if EnginePackage() == "" {
		t.Skip("当前平台没有预编译引擎包")
	}
	cli := m.CLIPath()
	if err := os.MkdirAll(filepath.Dir(cli), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli, []byte("// cli"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.nodeModulesDir(), filepath.FromSlash(EnginePackage())), 0o755); err != nil {
		t.Fatal(err)
	}
}

// 找不到 node 时自检只能回答「未检测」，不能把 unavailable 缓存下去；
// 之后 node 就绪，探测要能恢复成真实后端。
func TestProbeMissingNodeIsNotCachedUnavailable(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fakeInstalledOffice(t, m)

	m.SetRuntimes(&stubRuntime{nodeInstalled: false})
	if got := m.Probe(context.Background()); got != "" {
		t.Fatalf("缺 node 时 Probe 应返回空串，得到 %q", got)
	}
	if st := m.Status(); st.Backend != "" {
		t.Fatalf("缺 node 不该把 backend 缓存成 unavailable: %+v", st)
	}

	// 换上一个会打印 capabilities 结果的假 node，探测应恢复成 native。
	node := filepath.Join(t.TempDir(), "node")
	script := "#!/bin/sh\nprintf '{\"runtime\":{\"backend\":\"native\"}}'\n"
	if err := os.WriteFile(node, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, nodeBin: node})
	if got := m.Probe(context.Background()); got != "native" {
		t.Fatalf("node 就绪后 Probe = %q，want native", got)
	}
	if st := m.Status(); st.Backend != "native" {
		t.Fatalf("Status.Backend = %q，want native", st.Backend)
	}
}

// Warmup 由装配层在 SetRuntimes 之后调用：后台补跑自检并写入真实后端。
func TestWarmupRunsAfterRuntimeWired(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fakeInstalledOffice(t, m)
	node := filepath.Join(t.TempDir(), "node")
	script := "#!/bin/sh\nprintf '{\"runtime\":{\"backend\":\"native\"}}'\n"
	if err := os.WriteFile(node, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, nodeBin: node})
	m.Warmup()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.Status().Backend == "native" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Warmup 后 backend 未变为 native: %+v", m.Status())
}
