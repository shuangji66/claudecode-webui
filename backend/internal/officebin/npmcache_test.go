package officebin

import (
	"os"
	"path/filepath"
	"testing"
)

// 造一个可执行的假 node：`-v` 打印给定版本号。
func fakeNode(t *testing.T, version string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "node")
	script := "#!/bin/sh\necho " + version + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// 钉住历史 bug：Node.js 在进程启动之后才装好时，Office 一直报缺 npm（need_npm），
// 只有重启应用才恢复。根因是 NpmPath 用 sync.Once 把「当时还没有 npm」这个空结果
// 永久缓存了。NpmPath 必须每次都按当前 RuntimeProvider 重新解析。
func TestNpmPathRecoversAfterNodeInstalled(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// 第一步：Node 还没装。
	m.SetRuntimes(&stubRuntime{nodeInstalled: false})
	if _, err := m.NpmPath(); err != ErrNoNpm {
		t.Fatalf("缺 node 时应报 ErrNoNpm，得到 %v", err)
	}
	if st := m.Status(); st.NpmPath != "" {
		t.Fatalf("缺 node 时 NpmPath 应为空，得到 %q", st.NpmPath)
	}

	// 第二步：Node 装好了（真实路径 + 真实文件，os.Stat 要能过）。
	node := fakeNode(t, "v26.15.1")
	npm := filepath.Join(filepath.Dir(node), "npm")
	if err := os.WriteFile(npm, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, nodeBin: node, npmBin: npm})

	got, err := m.NpmPath()
	if err != nil {
		t.Fatalf("Node 装好后 NpmPath 应恢复，仍报错 %v", err)
	}
	if got != npm {
		t.Fatalf("NpmPath = %q，want %q", got, npm)
	}
	if st := m.Status(); st.NpmPath != npm || st.NodeVersion != "v26.15.1" {
		t.Fatalf("Status 未随 Node 安装刷新: %+v", st)
	}
}

// npm 路径指向不存在的文件（或目录）时不能当成「有 npm」：否则安装任务起跑后才炸。
func TestNpmPathRequiresRegularFile(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "npm")
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, npmBin: missing})
	if _, err := m.NpmPath(); err != ErrNoNpm {
		t.Fatalf("npm 文件不存在时应报 ErrNoNpm，得到 %v", err)
	}

	dir := t.TempDir()
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, npmBin: dir})
	if _, err := m.NpmPath(); err != ErrNoNpm {
		t.Fatalf("npm 是目录时应报 ErrNoNpm，得到 %v", err)
	}
}

// NodeVersion 必须跟着当前 node 路径走：托管 Node 升级 / 换版本目录后不能还报旧版本号。
func TestNodeVersionRefreshesOnPathChange(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v1 := fakeNode(t, "v26.15.1")
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, nodeBin: v1})
	if got := m.NodeVersion(); got != "v26.15.1" {
		t.Fatalf("NodeVersion = %q，want v26.15.1", got)
	}

	v2 := fakeNode(t, "v26.16.0")
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, nodeBin: v2})
	if got := m.NodeVersion(); got != "v26.16.0" {
		t.Fatalf("路径变化后 NodeVersion 应刷新，得到 %q", got)
	}
}

// 启动时还没装 node（版本号为空）不能被永久缓存：之后装好要能取到版本号。
func TestNodeVersionNotNegativelyCached(t *testing.T) {
	m, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.SetRuntimes(&stubRuntime{nodeInstalled: false})
	if got := m.NodeVersion(); got != "" {
		t.Fatalf("缺 node 时应为空，得到 %q", got)
	}

	node := fakeNode(t, "v26.15.1")
	m.SetRuntimes(&stubRuntime{nodeInstalled: true, nodeBin: node})
	if got := m.NodeVersion(); got != "v26.15.1" {
		t.Fatalf("Node 就绪后 NodeVersion = %q，want v26.15.1", got)
	}
}
