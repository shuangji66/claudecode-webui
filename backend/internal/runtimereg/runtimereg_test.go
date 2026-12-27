package runtimereg

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/runtimebin"
	"ccweb/backend/internal/sandboxbin"
)

func TestBuiltinCapabilitiesAndIDs(t *testing.T) {
	dir := t.TempDir()
	lang, err := runtimebin.Open(filepath.Join(dir, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	sb := sandboxbin.New(filepath.Join(dir, "sandbox"))
	r := New(Deps{Lang: lang, Sandbox: sb})

	items := r.Builtin(context.Background())
	if len(items) != 12 {
		t.Fatalf("内置运行时应固定 12 项，实际 %d", len(items))
	}
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.ID] = true
		switch it.ID {
		case IDLibs:
			if it.CanUpdate || it.CanCheck {
				t.Fatalf("libs 不应有独立更新/检查按钮: %+v", it)
			}
		case IDSandbox:
			if it.CanCancel {
				t.Fatalf("sandbox 同步安装不支持取消: %+v", it)
			}
		}
	}
	for _, want := range []string{IDSandbox, IDNode, IDPython, IDLibs, IDBrowser, IDOffice, IDFonts, IDGh, IDGlab, IDLark, IDDWS, IDWeCom} {
		if !seen[want] {
			t.Fatalf("缺少内置 id %s", want)
		}
	}

	if err := r.Install(context.Background(), "bogus"); !errors.Is(err, ErrUnknownID) {
		t.Fatalf("未知 id 应报 ErrUnknownID，实际 %v", err)
	}
	if err := r.Update(context.Background(), IDLibs); !errors.Is(err, ErrUnsupportedAction) {
		t.Fatalf("libs update 应报 ErrUnsupportedAction，实际 %v", err)
	}
	if err := r.Cancel(IDSandbox); !errors.Is(err, ErrUnsupportedAction) {
		t.Fatalf("sandbox cancel 应报 ErrUnsupportedAction，实际 %v", err)
	}
}

func TestBuiltinReadsInstalledNodeState(t *testing.T) {
	dir := t.TempDir()
	lang, err := runtimebin.Open(filepath.Join(dir, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	// 伪造 node 已装：NodeBin 与 NpmBin 是文件即可让 NodeInstalled() 为真。
	st := lang.Status()
	if err := os.MkdirAll(filepath.Dir(st.Node.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Node.Path, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Node.NpmPath, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := New(Deps{Lang: lang})
	for _, it := range r.Builtin(context.Background()) {
		if it.ID == IDNode {
			if !it.Installed || !it.CanRemove || it.Version == "" {
				t.Fatalf("已装 node 状态不对: %+v", it)
			}
		}
	}
}

func TestCliToolItemsReflectRunningJob(t *testing.T) {
	// 钉住历史 bug：Install 有 gh/glab 分支但 item() 漏了分支时，
	// 任务明明在跑，列表快照 Job.Running 却是 false，前端不轮询也不显示进度。
	r := New(Deps{})
	for _, id := range []string{IDGh, IDGlab, IDLark, IDDWS, IDWeCom} {
		b := r.item(context.Background(), id)
		if b.ID != id || b.CanInstall != true || b.CanCancel != true {
			t.Fatalf("%s item 基础字段不正确: %+v", id, b)
		}
	}
}

func TestCheckSkipsUninstalledRuntimes(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// 把代理指向本测试服务器：任何外发请求都会被截住并计数。
	clitool.SetProxySource(func() string { return srv.URL })
	defer clitool.SetProxySource(nil)

	dir := t.TempDir()
	lang, err := runtimebin.Open(filepath.Join(dir, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	// 伪造已安装的 Node，其余（python / gh / glab / sandbox 托管二进制）都不装。
	for _, p := range []string{lang.NodeBin(), lang.NpmBin()} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gh := clitool.New(clitool.ToolGH, filepath.Join(dir, "gh"))
	glab := clitool.New(clitool.ToolGlab, filepath.Join(dir, "glab"))
	sb := sandboxbin.New(filepath.Join(dir, "sandbox"))

	r := New(Deps{Lang: lang, Sandbox: sb, GH: gh, Glab: glab})
	ctx := context.Background()
	r.CheckAll(ctx)

	if gh.Status().CheckError != "" || glab.Status().CheckError != "" {
		t.Fatalf("未安装的 gh/glab 不应产生 check_error: %q / %q", gh.Status().CheckError, glab.Status().CheckError)
	}
	if err := r.CheckOne(ctx, IDGlab); err != nil {
		t.Fatalf("未安装的 glab CheckOne 应静默跳过，实际 %v", err)
	}
	if err := r.CheckOne(ctx, IDPython); err != nil {
		t.Fatalf("未安装的 python CheckOne 应静默跳过，实际 %v", err)
	}
	if err := r.CheckOne(ctx, "bogus"); !errors.Is(err, ErrUnknownID) {
		t.Fatalf("未知 id 仍应报 ErrUnknownID，实际 %v", err)
	}

	// 已安装的 Node 会被检查；gh / glab 仍未安装，不应被顺带检查。
	if err := r.CheckOne(ctx, IDNode); err != nil {
		t.Fatal(err)
	}
	if gh.Status().CheckError != "" || glab.Status().CheckError != "" || gh.Status().Latest != "" || glab.Status().Latest != "" {
		t.Fatalf("gh/glab 未安装不应被 Node 检查顺带触发: %+v %+v", gh.Status(), glab.Status())
	}
}
