// Package turnresume 持久化「正在回合中的会话」标记，供重启后提示上次被中断的对话。
//
// 只做检测与提醒，绝不自动起进程或发消息：标记在会话进入 busy 时写入、回到非交棒的
// ready 时删除；会话进程 closed 时故意不动（优雅退出 CloseAll 会把所有进程 closed，
// 若在此删标就永远报不出中断）。上次启动残留的快照在 Open 时读入 interrupted，
// 与本次运行的标记分开：本次新开的回合只更新 running，不会去污染「上次中断」那份列表。
package turnresume

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
)

const fileVersion = 1

// Marker 记录一条会话被中断时所在的目录与回合开始时间。
type Marker struct {
	Cwd       string    `json:"cwd"`
	StartedAt time.Time `json:"started_at"`
}

// Item 是「上次运行中被中断」的一条候选会话（给卡片展示用）。
type Item struct {
	ID        string    `json:"id"`
	Cwd       string    `json:"cwd"`
	StartedAt time.Time `json:"started_at"`
}

type storedFile struct {
	Version int               `json:"version"`
	Running map[string]Marker `json:"running"`
}

// Store 是带锁的内存态 + 原子写盘。
type Store struct {
	opMu sync.Mutex
	mu   sync.RWMutex
	path string

	running     map[string]Marker
	interrupted map[string]Marker
}

// Open 读取标记文件；磁盘上的 running 即上次进程退出时仍在回合中的会话，复制为
// interrupted 候选，同时清掉磁盘 running 重新开始本次运行的记账。文件不存在返回空存储。
func Open(path string) (*Store, error) {
	s := &Store{
		path:        path,
		running:     make(map[string]Marker),
		interrupted: make(map[string]Marker),
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("turnresume: 读取 %s: %w", path, err)
	}
	var f storedFile
	if err := json.Unmarshal(b, &f); err != nil {
		// 坏文件不阻塞启动：当作没有残留标记，本次从干净状态重写。
		return s, nil
	}
	for id, m := range f.Running {
		id = strings.TrimSpace(id)
		if id != "" {
			s.interrupted[id] = m
		}
	}
	if len(s.interrupted) > 0 {
		// 立即把磁盘 running 清空：本次运行若再崩溃，残留标记由本次 busy 重新写入，
		// 不能把上次已经消费/忽略掉的旧标记再留给下一次启动。
		if err := s.persistMap(map[string]Marker{}); err != nil {
			// 写盘失败保留 interrupted 供本次提示，返回错误由上层记降级日志。
			return s, err
		}
	}
	return s, nil
}

// MarkBusy 记录会话进入回合，并把它从「上次中断」候选里移除：
// 一旦在本次运行中真正开跑了新一轮，就不再属于「上次退出被打断、等人决定」的范畴。
// 标记已相同且无候选要清时不写盘，避免每轮重复 fsync。
func (s *Store) MarkBusy(id, cwd string, at time.Time) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.RLock()
	cur, exists := s.running[id]
	_, inInterrupted := s.interrupted[id]
	s.mu.RUnlock()
	if exists && cur.Cwd == cwd && !inInterrupted {
		return nil
	}
	return s.mutateMarkersLocked(id, func(running map[string]Marker) {
		running[id] = Marker{Cwd: cwd, StartedAt: at}
	}, true)
}

// Clear 删除会话的运行标记（回合正常/出错/手动中断收尾时调用）。不存在时不写盘。
func (s *Store) Clear(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.RLock()
	_, exists := s.running[id]
	s.mu.RUnlock()
	if !exists {
		return nil
	}
	return s.mutateMarkersLocked(id, func(running map[string]Marker) {
		delete(running, id)
	}, false)
}

// Rekey 在 `/clear` 等更换会话 id 时迁移运行标记与中断候选的键。
func (s *Store) Rekey(oldID, newID string) error {
	oldID = strings.TrimSpace(oldID)
	newID = strings.TrimSpace(newID)
	if oldID == "" || newID == "" || oldID == newID {
		return nil
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.RLock()
	next := cloneMap(s.running)
	s.mu.RUnlock()

	m, ok := next[oldID]
	delete(next, oldID)
	if ok {
		if _, taken := next[newID]; !taken {
			next[newID] = m
		}
	}
	if err := s.persistMap(next); err != nil {
		return err
	}

	s.mu.Lock()
	s.running = next
	if im, ok := s.interrupted[oldID]; ok {
		delete(s.interrupted, oldID)
		if _, taken := s.interrupted[newID]; !taken {
			s.interrupted[newID] = im
		}
	}
	s.mu.Unlock()
	return nil
}

// Interrupteds 返回本次启动时检测到的、尚未被忽略或开跑的上次中断候选。
func (s *Store) Interrupteds() []Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Item, 0, len(s.interrupted))
	for id, m := range s.interrupted {
		out = append(out, Item{ID: id, Cwd: m.Cwd, StartedAt: m.StartedAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// HasInterrupted 判断某 id 是否还在「上次中断」候选中。
func (s *Store) HasInterrupted(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.interrupted[id]
	return ok
}

// Dismiss 从「上次中断」候选里移除指定 id（ids 为空表示全部忽略），只动内存快照。
func (s *Store) Dismiss(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) == 0 {
		clear(s.interrupted)
		return
	}
	for _, id := range ids {
		delete(s.interrupted, strings.TrimSpace(id))
	}
}

func (s *Store) mutateMarkersLocked(activeID string, fn func(map[string]Marker), markBusy bool) error {
	s.mu.RLock()
	next := cloneMap(s.running)
	s.mu.RUnlock()

	fn(next)
	if err := s.persistMap(next); err != nil {
		return err
	}
	s.mu.Lock()
	s.running = next
	if markBusy && activeID != "" {
		delete(s.interrupted, activeID)
	}
	s.mu.Unlock()
	return nil
}

func (s *Store) persistMap(running map[string]Marker) error {
	err := atomicfile.WriteJSON(s.path, storedFile{Version: fileVersion, Running: running}, atomicfile.Options{
		MkdirPerm: 0o700,
		Perm:      0o600,
		Prefix:    ".turn-resume-",
	})
	if err != nil {
		return fmt.Errorf("turnresume: 写盘失败: %w", err)
	}
	return nil
}

func cloneMap(m map[string]Marker) map[string]Marker {
	out := make(map[string]Marker, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
