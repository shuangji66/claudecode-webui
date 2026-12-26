package customruntime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeStageFile(t *testing.T, root, rel, content string, perm os.FileMode) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterMovesVenvAndRewritesShebang(t *testing.T) {
	base := t.TempDir()
	m, err := Open(filepath.Join(base, "custom"))
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(base, "rt-ruff")
	// 模拟 uv venv 生成的 console script：shebang 写死了 staging 路径。
	pyPath := filepath.Join(stage, "bin", "python3")
	writeStageFile(t, stage, "bin/python3", "#!/usr/bin/env python3\n", 0o755)
	script := "#!" + pyPath + "\nprint('ruff')\n"
	writeStageFile(t, stage, "bin/ruff", script, 0o644) // 故意不给执行位

	view, err := m.Register(RegisterRequest{
		Name:        "ruff",
		Version:     "0.14.0",
		Description: "Python 代码检查工具",
		SourceType:  SourcePyPI,
		SourceRef:   "ruff==0.14.0",
		StagingDir:  stage,
		Bins:        []BinLink{{Name: "ruff", Path: "bin/ruff"}},
	})
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	if !view.Installed || view.SizeBytes <= 0 {
		t.Fatalf("快照不对: %+v", view)
	}
	// staging 原目录不能被删（安全底线）。
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("staging 被删了: %v", err)
	}
	// 软链可用且 shebang 已改到落位目录。
	linkPath := filepath.Join(m.BinDir(), "ruff")
	data, err := os.ReadFile(linkPath)
	if err != nil {
		t.Fatalf("读软链目标失败: %v", err)
	}
	wantPrefix := "#!" + filepath.Join(m.root, "ruff", "0.14.0", "bin", "python3")
	if string(data[:len(wantPrefix)]) != wantPrefix {
		t.Fatalf("shebang 未改写: %q", string(data))
	}
	info, err := os.Stat(linkPath)
	if err != nil || info.Mode()&0o100 == 0 {
		t.Fatalf("未补可执行权限: %v", err)
	}

	// 重复同版本拒绝（防循环重装）。
	_, err = m.Register(RegisterRequest{
		Name: "ruff", Version: "0.14.0", Description: "x", SourceType: SourcePyPI,
		StagingDir: stage, Bins: []BinLink{{Name: "ruff", Path: "bin/ruff"}},
	})
	if !errors.Is(err, ErrAlreadyInstalled) {
		t.Fatalf("重复注册应返回 ErrAlreadyInstalled，实际 %v", err)
	}

	// 升级到新版本：软链切过去，旧版本目录清掉。
	stage2 := filepath.Join(base, "rt-ruff-2")
	writeStageFile(t, stage2, "bin/ruff", "#!/usr/bin/env python3\nprint('ruff2')\n", 0o755)
	if _, err := m.Register(RegisterRequest{
		Name: "ruff", Version: "0.15.0", Description: "新版 ruff", SourceType: SourcePyPI,
		StagingDir: stage2, Bins: []BinLink{{Name: "ruff", Path: "bin/ruff"}},
	}); err != nil {
		t.Fatalf("升级失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.root, "ruff", "0.14.0")); !os.IsNotExist(err) {
		t.Fatalf("旧版本目录未清理: %v", err)
	}
	data, _ = os.ReadFile(linkPath)
	if string(data) != "#!/usr/bin/env python3\nprint('ruff2')\n" {
		t.Fatalf("软链未切到新版: %q", string(data))
	}

	// 删除：目录、软链、清单一起清。
	if err := m.Remove("ruff"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("软链未删除: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.root, "ruff")); !os.IsNotExist(err) {
		t.Fatalf("运行目录未删除: %v", err)
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("清单未清空: %+v", got)
	}
}

func TestRegisterRejectsUnsafeInputs(t *testing.T) {
	base := t.TempDir()
	m, err := Open(filepath.Join(base, "custom"))
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(base, "stage")
	writeStageFile(t, stage, "bin/ok", "hi\n", 0o755)
	outside := filepath.Join(base, "outside")
	writeStageFile(t, base, "outside", "secret", 0o755)
	if err := os.Symlink(outside, filepath.Join(stage, "evil")); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		req  RegisterRequest
	}{
		{"保留名 node", RegisterRequest{Name: "mytool", Version: "1.0.0", Description: "x", SourceType: "url", StagingDir: stage, Bins: []BinLink{{Name: "node", Path: "bin/ok"}}}},
		{"latest 版本", RegisterRequest{Name: "mytool", Version: "latest", Description: "x", SourceType: "url", StagingDir: stage, Bins: []BinLink{{Name: "ok", Path: "bin/ok"}}}},
		{"空描述", RegisterRequest{Name: "mytool", Version: "1.0.0", Description: "  ", SourceType: "url", StagingDir: stage, Bins: []BinLink{{Name: "ok", Path: "bin/ok"}}}},
		{"逃逸 path", RegisterRequest{Name: "mytool", Version: "1.0.0", Description: "x", SourceType: "url", StagingDir: stage, Bins: []BinLink{{Name: "ok", Path: "../outside"}}}},
		{"软链指到外面", RegisterRequest{Name: "mytool", Version: "1.0.0", Description: "x", SourceType: "url", StagingDir: stage, Bins: []BinLink{{Name: "ok", Path: "evil"}}}},
		{"staging 指向 custom 内部", RegisterRequest{Name: "mytool", Version: "1.0.0", Description: "x", SourceType: "url", StagingDir: m.root, Bins: []BinLink{{Name: "ok", Path: "bin/ok"}}}},
	}
	for _, tc := range cases {
		if _, err := m.Register(tc.req); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: 期望 ErrBadRequest，实际 %v", tc.name, err)
		}
	}

	// 跨自定义运行时抢同名命令也要挡。
	if _, err := m.Register(RegisterRequest{
		Name: "tool-a", Version: "1.0.0", Description: "a", SourceType: "npm",
		StagingDir: stage, Bins: []BinLink{{Name: "shared", Path: "bin/ok"}},
	}); err != nil {
		t.Fatalf("tool-a 注册失败: %v", err)
	}
	if _, err := m.Register(RegisterRequest{
		Name: "tool-b", Version: "1.0.0", Description: "b", SourceType: "npm",
		StagingDir: stage, Bins: []BinLink{{Name: "shared", Path: "bin/ok"}},
	}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("抢同名命令应报 ErrBadRequest，实际 %v", err)
	}
}

func TestStagingRejectsAncestorAndReservedHostBins(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "runtime", "custom")
	m, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	// staging_dir 传 m.root 的祖先目录（包含 custom 目录）必须拒绝，防止自复制。
	if _, err := m.Register(RegisterRequest{
		Name: "t1", Version: "1.0.0", Description: "x", SourceType: "other",
		StagingDir: filepath.Join(dir, "runtime"),
		Bins:       []BinLink{{Name: "mytool-x", Path: "bin/x"}},
	}); err == nil {
		t.Fatal("expected ancestor staging_dir to be rejected")
	}
	// staging_dir 含软链指向祖先目录也要被拒。
	stage := filepath.Join(dir, "work")
	writeStageFile(t, stage, "bin/mytool-x", "#!/bin/sh\n", 0o755)
	if _, err := m.Register(RegisterRequest{
		Name: "t2", Version: "1.0.0", Description: "x", SourceType: "other",
		StagingDir: stage,
		Bins:       []BinLink{{Name: "git", Path: "bin/mytool-x"}},
	}); err == nil {
		t.Fatal("expected reserved host command name 'git' to be rejected")
	}
}
