package browserbin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 内核 build / 浏览器版本必须从安装包自带的 browsers.json 读：写死 Kernels
// 只能覆盖默认版本，在线更新到新 playwright 后内核目录名会对不上。
func TestKernelsFollowInstalledBrowsersJSON(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ver := "1.67.0"
	metaDir := filepath.Join(m.nodeModulesDirFor(ver), "playwright-core")
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"browsers":[{"name":"chromium-headless-shell","revision":"1300","browserVersion":"162.0.1.2"}]}`
	if err := os.WriteFile(filepath.Join(metaDir, "browsers.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	kernels := m.kernelsFor(ver)
	if len(kernels) != 1 || kernels[0].Build != "1300" || kernels[0].Version != "162.0.1.2" {
		t.Fatalf("应读到 browsers.json 的内核信息，得到 %+v", kernels)
	}
	// 动态 build 目录存在时 Ready 才算就绪（静态 1260 不再适用）。
	if err := os.WriteFile(m.runnerPathFor(ver), []byte("// runner"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.browsersDirFor(ver), "chromium_headless_shell-1300"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !m.readyFor(ver) {
		t.Fatal("browsers.json 对应的内核目录就位后应判就绪")
	}
	m.setActiveVersion(ver)
	m.selfTested.Store(true)
	st := m.Status()
	if !st.Installed || st.Playwright != ver {
		t.Fatalf("状态应反映生效版本 %s 与就绪状态: %+v", ver, st)
	}
	if len(st.Kernels) != 1 || st.Kernels[0].Build != "1300" || st.Kernels[0].Version != "162.0.1.2" {
		t.Fatalf("Status.Kernels 应使用动态内核信息: %+v", st.Kernels)
	}
}

// 生效版本与检查结果要持久化；重启进程后不能回退到默认常量。
func TestUpdateStatePersists(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.setActiveVersion("1.67.0")
	m.stateMu.Lock()
	m.st.Latest = "1.68.0"
	m.stateMu.Unlock()
	m.persistState()

	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := again.Status()
	if st.Playwright != "1.67.0" || st.Latest != "1.68.0" {
		t.Fatalf("重启后应读回生效版本与最新检查结果: %+v", st)
	}
}

// CheckUpdates 从当前 npm 源读 latest，并在已安装时算 update_available。
func TestCheckUpdatesAndStartUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/playwright/latest" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"1.67.0"}`))
	}))
	defer srv.Close()

	old := registries[SourceOfficial]
	registries[SourceOfficial] = srv.URL
	t.Cleanup(func() { registries[SourceOfficial] = old })

	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetSource(SourceOfficial); err != nil {
		t.Fatal(err)
	}
	// 默认版本（1.66.1）处于已安装状态。
	m.selfTested.Store(true)
	if err := os.MkdirAll(m.runtimeDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.RunnerPath(), []byte("// runner"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, k := range Kernels {
		if err := os.MkdirAll(filepath.Join(m.browsersDir(), k.Dir+"-"+k.Build), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.StartUpdate(); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("还没检查过时应返回 ErrNoUpdate，得到 %v", err)
	}

	m.CheckUpdates(context.Background())
	st := m.Status()
	if st.Latest != "1.67.0" || !st.UpdateAvailable || st.CheckError != "" {
		t.Fatalf("应发现 1.67.0 可更新: %+v", st)
	}

	// 检查失败要写进 CheckError，且不把旧 Latest 清掉。
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	registries[SourceOfficial] = bad.URL
	m.CheckUpdates(context.Background())
	st = m.Status()
	if !st.UpdateAvailable || !strings.Contains(st.CheckError, "HTTP 500") {
		t.Fatalf("检查失败应记下错误: %+v", st)
	}
}

// 更新/切换后清理旧版本目录，但保留当前生效版本与隐藏暂存目录。
func TestPruneOldVersionsAndSwap(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.runtimeDirFor("1.66.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.runtimeDirFor("1.67.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.setActiveVersion("1.67.0")
	m.pruneOldVersions("1.67.0")
	if _, err := os.Stat(m.runtimeDirFor("1.66.1")); !os.IsNotExist(err) {
		t.Fatalf("旧版本目录应被删除: %v", err)
	}
	if _, err := os.Stat(m.runtimeDirFor("1.67.0")); err != nil {
		t.Fatalf("当前版本目录应保留: %v", err)
	}

	// 暂存目录原子换入；已有同版本目录时也要整体替换。
	stage := filepath.Join(dir, "playwright", stageName)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, RunnerName), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.swapRuntime(stage, "1.67.0"); err != nil {
		t.Fatalf("swapRuntime: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(m.runtimeDirFor("1.67.0"), RunnerName))
	if err != nil || string(got) != "v2" {
		t.Fatalf("换入内容不对: %q / %v", got, err)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("暂存目录应已被移走: %v", err)
	}
}
