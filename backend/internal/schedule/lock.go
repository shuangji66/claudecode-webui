package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// withFileLock 在 `schedules.json.lock` 上拿跨进程排他锁（flock），保护读-改-写全程。
//
// 为什么需要它：`schedules.json` 会被三个角色同时写——面板 HTTP、主进程调度器投递记账、
// MCP `mcp-ccweb` 子进程（`schedule_create`/`schedule_edit`）。Store.mu 只是进程内锁，
// 两个进程各自「读 V1 → 改 → 整份覆盖写」时后写者会把前者的改动吞掉；而且 mtime 精度
// 与字节数相同的两次写入会让 `reloadLocked` 误判未变化而跳过重读。
//
// 调用方必须已经持有 `s.mu`（进程内串行，避免同一实例的多个 goroutine 重复叠锁文件）。
func (s *Store) withFileLock(fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("schedule: 创建目录: %w", err)
	}
	f, err := os.OpenFile(s.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("schedule: 打开锁文件: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("schedule: 加文件锁: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	// 拿到锁后强制重读磁盘最新内容：此时其它写者已被挡在锁外，
	// 即使对方写入的 mtime+size 恰好相同，这里也不会漏掉它的修改。
	if err := s.reloadForceLocked(); err != nil {
		return err
	}
	return fn()
}

// reloadForceLocked 不依赖 mtime/size 缓存，直接重读文件。调用方必须持锁。
func (s *Store) reloadForceLocked() error {
	return s.reloadFromDiskLocked(true)
}
