package main

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"testing"
	"time"

	"ccweb/backend/internal/claudebin"
)

type fakeChecker struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeChecker) Check(context.Context) (claudebin.CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return claudebin.CheckResult{Latest: "2.1.326"}, f.err
}

func (f *fakeChecker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeNotifier struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeNotifier) BroadcastClaudeUpdate() {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
}

func (f *fakeNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

// waitCond 轮询等待；这类测试只能说「最终会发生」，不能断言精确时刻。
func waitCond(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

// 启动即查一次，之后按间隔重复；成功一次就推一次。
func TestUpdateWatchChecksOnStartAndOnEveryTick(t *testing.T) {
	check := &fakeChecker{}
	notify := &fakeNotifier{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startClaudeUpdateWatch(ctx, check, notify, 10*time.Millisecond, discardLogger())

	// 先看启动那次：不该等到第一个 tick 才有结果。
	waitCond(t, "启动即检查一次", func() bool { return check.count() >= 1 })
	waitCond(t, "按间隔继续检查", func() bool { return check.count() >= 3 })
	waitCond(t, "每次成功都推送", func() bool { return notify.count() >= 3 })
}

// 检查失败只记日志，不推送，也不能让循环停掉。
func TestUpdateWatchKeepsRunningOnError(t *testing.T) {
	check := &fakeChecker{err: errors.New("registry 502")}
	notify := &fakeNotifier{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	startClaudeUpdateWatch(ctx, check, notify, 10*time.Millisecond, discardLogger())

	waitCond(t, "失败后继续下一轮", func() bool { return check.count() >= 3 })
	if n := notify.count(); n != 0 {
		t.Fatalf("检查失败推送了 %d 次，want 0", n)
	}
}

// ctx 取消后循环要退出，不能留着 goroutine。
func TestUpdateWatchStopsOnContextCancel(t *testing.T) {
	check := &fakeChecker{}
	ctx, cancel := context.WithCancel(context.Background())
	startClaudeUpdateWatch(ctx, check, &fakeNotifier{}, 5*time.Millisecond, discardLogger())

	waitCond(t, "启动即检查", func() bool { return check.count() >= 1 })
	cancel()
	time.Sleep(30 * time.Millisecond)
	stopped := check.count()

	time.Sleep(50 * time.Millisecond)
	if n := check.count(); n != stopped {
		t.Fatalf("取消后仍在检查（%d → %d）", stopped, n)
	}
}

// ── 维护循环：自动安装 + 版本维护 ──

type fakeMaintainer struct {
	mu    sync.Mutex
	calls int
	force []bool
	err   error
}

func (f *fakeMaintainer) HandleClaudeMaintenance(force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.force = append(f.force, force)
	return f.err
}

func (f *fakeMaintainer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeInstaller struct {
	mu       sync.Mutex
	versions []string
	err      error
}

func (f *fakeInstaller) StartInstall(version, source string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.versions = append(f.versions, version)
	return nil
}

func (f *fakeInstaller) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.versions...)
}

// 维护循环**第一次 tick 才动手**：启动瞬间就切版本/删目录，用户会看到
// 一个自己没要求的变动。
func TestMaintenanceWatchWaitsFirstTick(t *testing.T) {
	m := &fakeMaintainer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startClaudeMaintenanceWatch(ctx, m, nil, nil, 50*time.Millisecond, discardLogger())

	time.Sleep(20 * time.Millisecond)
	if n := m.count(); n != 0 {
		t.Fatalf("第一个周期前不该维护，实际 %d 次", n)
	}
	waitCond(t, "到点后维护一次", func() bool { return m.count() >= 1 })
}

// 自动安装开关关着：gate 返回 want=false，一个都不装，但维护照常跑。
func TestMaintenanceWatchRespectsAutoInstallOff(t *testing.T) {
	m := &fakeMaintainer{}
	inst := &fakeInstaller{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startClaudeMaintenanceWatch(ctx, m, func() (string, bool) { return "2.1.346", false }, inst, 10*time.Millisecond, discardLogger())

	waitCond(t, "维护照常跑", func() bool { return m.count() >= 2 })
	if got := inst.got(); len(got) != 0 {
		t.Fatalf("开关关着不该安装，实际装了 %v", got)
	}
}

// 开关开着且最新没装：先装，再维护（切/清要基于装好的版本）。
func TestMaintenanceWatchAutoInstallsThenMaintains(t *testing.T) {
	m := &fakeMaintainer{}
	inst := &fakeInstaller{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startClaudeMaintenanceWatch(ctx, m, func() (string, bool) { return "2.1.346", true }, inst, 10*time.Millisecond, discardLogger())

	waitCond(t, "自动安装一次", func() bool { return len(inst.got()) >= 1 })
	if got := inst.got()[0]; got != "2.1.346" {
		t.Fatalf("应安装 2.1.346，实际 %s", got)
	}
	waitCond(t, "安装后仍然维护", func() bool { return m.count() >= 1 })
}

// 重复安装同一个版本时 StartInstall 会报 ErrInstalled：那不是故障，不能刷日志、
// 也不能让循环停下（下一轮 gate 会自己变成 want=false）。
func TestMaintenanceWatchIgnoresAlreadyInstalled(t *testing.T) {
	inst := &fakeInstaller{err: claudebin.ErrInstalled}
	m := &fakeMaintainer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startClaudeMaintenanceWatch(ctx, m, func() (string, bool) { return "2.1.346", true }, inst, 10*time.Millisecond, discardLogger())

	waitCond(t, "循环不被 ErrInstalled 打断", func() bool { return m.count() >= 2 })
}

// ctx 取消后维护循环要退出。
func TestMaintenanceWatchStopsOnCancel(t *testing.T) {
	m := &fakeMaintainer{}
	ctx, cancel := context.WithCancel(context.Background())
	startClaudeMaintenanceWatch(ctx, m, nil, nil, 5*time.Millisecond, discardLogger())
	waitCond(t, "先跑起来", func() bool { return m.count() >= 1 })
	cancel()
	time.Sleep(30 * time.Millisecond)
	stopped := m.count()
	time.Sleep(60 * time.Millisecond)
	if n := m.count(); n != stopped {
		t.Fatalf("取消后仍在维护（%d → %d）", stopped, n)
	}
}
