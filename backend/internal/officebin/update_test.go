package officebin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// CheckUpdates 从 npm 源的 /latest 同时读出 kit 版本与当前平台引擎版本，
// 并在已安装时据版本比较报告可更新。
func TestCheckUpdatesResolvesKitAndEngine(t *testing.T) {
	pkg := EnginePackage()
	if pkg == "" {
		t.Skip("当前平台没有预编译引擎包")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/latest") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.3.0","optionalDependencies":{"` + pkg + `":"^0.2.9"}}`))
	}))
	defer srv.Close()

	old := npmRegistry
	npmRegistry = srv.URL
	t.Cleanup(func() { npmRegistry = old })

	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.StartUpdate(); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("还没检查过时 StartUpdate 应返回 ErrNoUpdate，得到 %v", err)
	}

	// 造一份默认版本已安装的最小目录树，让 UpdateAvailable 有机会为真。
	base := m.runtimeDirFor(KitVersion)
	cli := filepath.Join(base, "node_modules", "@deepseek-ai", "libreoffice-kit", "lib", "cli.js")
	if err := os.MkdirAll(filepath.Dir(cli), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli, []byte("// cli"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "node_modules", filepath.FromSlash(pkg)), 0o755); err != nil {
		t.Fatal(err)
	}

	m.CheckUpdates(context.Background())
	st := m.Status()
	if st.CheckError != "" || st.Latest != "0.3.0" || !st.UpdateAvailable {
		t.Fatalf("应发现 kit 0.3.0 可更新: %+v", st)
	}
	// 引擎版本取自 optionalDependencies 并去掉 ^/~ 前缀后持久化。
	latestKit, _ := m.latestInfo()
	if latestKit != "0.3.0" {
		t.Fatalf("latest kit = %q", latestKit)
	}
	m.stateMu.RLock()
	gotEngine := m.st.LatestEngine
	m.stateMu.RUnlock()
	if gotEngine != "0.2.9" {
		t.Fatalf("latest engine = %q, want 0.2.9", gotEngine)
	}

	// 旧版本清理只留当前生效版本，临时目录/隐藏目录不碰。
	oldDir := filepath.Join(dir, "office", "0.2.0")
	keep := filepath.Join(dir, "office", ".tmp")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(keep, 0o755); err != nil {
		t.Fatal(err)
	}
	m.pruneOldKitVersions(KitVersion)
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("旧 kit 版本目录应被删除: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("隐藏临时目录不应被删: %v", err)
	}
}

// fakeUpdateFonts 记录字体检查 / 更新分流（安装字体 ≠ 更新字体）。
type fakeUpdateFonts struct {
	checked      int
	updateAvail  bool
	latestCalled int
	installPlain int
	latestDone   chan struct{}
}

func (f *fakeUpdateFonts) FontDirs() []string { return nil }
func (f *fakeUpdateFonts) Install(context.Context) error {
	f.installPlain++
	return nil
}
func (f *fakeUpdateFonts) Remove() error { return nil }
func (f *fakeUpdateFonts) FontsStatus() (string, bool, bool, string, int64) {
	return "ver", true, false, "", 0
}
func (f *fakeUpdateFonts) UpdateInfo() (string, bool, string) {
	if f.updateAvail {
		return "20250718+repack1-1", true, ""
	}
	return "", false, ""
}
func (f *fakeUpdateFonts) CheckUpdate(context.Context) { f.checked++ }
func (f *fakeUpdateFonts) InstallLatest(context.Context) error {
	f.latestCalled++
	if f.latestDone != nil {
		close(f.latestDone)
	}
	return nil
}

func TestFontUpdateRoutesToInstallLatest(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeUpdateFonts{latestDone: make(chan struct{})}
	m.SetFonts(f)
	if err := m.CheckFontsUpdate(context.Background()); err != nil || f.checked != 1 {
		t.Fatalf("CheckFontsUpdate: checked=%d err=%v", f.checked, err)
	}
	if err := m.StartFontUpdate(); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("无可更新时应返回 ErrNoUpdate，得到 %v", err)
	}
	f.updateAvail = true
	if err := m.StartFontUpdate(); err != nil {
		t.Fatalf("StartFontUpdate: %v", err)
	}
	select {
	case <-f.latestDone:
	case <-time.After(2 * time.Second):
		t.Fatal("字体更新后台任务没有启动")
	}
	if f.latestCalled != 1 || f.installPlain != 0 {
		t.Fatalf("应走 InstallLatest 而不是 Install: latest=%d plain=%d", f.latestCalled, f.installPlain)
	}
}
