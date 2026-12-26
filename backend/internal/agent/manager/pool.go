package manager

import (
	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/settings"
	"fmt"
	"sort"
	"time"
)

// SessionsUsing 返回从 bin 启动、仍在运行的会话 id（按字典序，便于比对）。
//
// 已经 closed 但还没被 pruneClosed 摘掉的会话不算：它不再持有进程，删掉它的
// 二进制也不会影响任何东西。
func (m *Manager) SessionsUsing(bin string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, 2)
	for id, proc := range m.procs {
		if proc.Bin() != bin {
			continue
		}
		if s, ok := m.sessions[id]; ok && s.State() == session.StateClosed {
			continue
		}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// CloseSessionsUsing 结束从 bin 启动的全部会话，返回真正关掉的 id。
//
// 删除某个版本目录前必须走这一趟：切换版本只影响新会话，旧进程会把一份已经
// 被删掉的二进制继续跑在内存里——事后既说不清它跑的是哪个版本，进程本身也可能
// 因为再也找不到自己的文件而行为异常。Close 内部等进程真正退出（SIGTERM →
// 2 秒 → SIGKILL → Wait），所以返回之后不会再有进程引用这个二进制。
func (m *Manager) CloseSessionsUsing(bin string) []string {
	ids := m.SessionsUsing(bin)
	closed := make([]string, 0, len(ids))
	for _, id := range ids {
		if err := m.Close(id); err != nil {
			continue
		}
		closed = append(closed, id)
	}
	return closed
}

// Get 按 id 取会话。
//
// **口径与 `List` / `infoByID` 不同：这里连已退出的会话也返回**（它只查 map，
// 不看 State）。这是刻意的——`Get` 的调用方多数是「我要对这个会话对象做一件事」
// （回审批、停任务、读挂起表、归档活动清单），进程刚退出但对象还在的那一刻，
// 那些操作要么无害、要么能给出更准确的原因；而 `List` / `infoByID` 回答的是
// 「这条对话现在活着吗」，必须把 closed 当不存在。
//
// 新增调用方前先想清楚要哪一个：要「活着吗」用 `infoByID`，要「这个对象」用 `Get`。
func (m *Manager) Get(id string) (*session.Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// List 返回全部会话，按创建时间倒序。
//
// **已退出的会话不列**：进程自己退出（OOM / 被 kill / CLI fatal）后记录要等到
// 下一次 `createWith` 里的 pruneClosed 才被摘掉，中间这段时间它一直躺在这张表里。
// 网关的 `handleListConversations` 会把 List 里每一条都标成 `live:true`，于是侧栏那
// 一行看起来和「活着但空闲」一模一样（连灰点都没有），行菜单还给出「重启 / 结束」。
// 更要命的是 `handleCreateSession` 用 conversationInfo（= List）判断 wasLive，
// 命中就会吞掉「进程被拉起来」那次广播（AGENTS 4.18 ④）。
//
// 口径与 infoByID 保持一致：那里早就把 closed 当不存在。`pruneClosed` 仍然要留着——
// 它负责把记录真正摘掉、腾出常驻会话槽位，这里只是不再对外报告。
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.sessions))
	for id, s := range m.sessions {
		if s.State() == session.StateClosed {
			continue
		}
		out = append(out, m.infoWithMeta(id, s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// pruneClosed 清理已经退出但还占着槽位的会话。
func (m *Manager) pruneClosed() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		if s.State() != session.StateClosed {
			continue
		}
		delete(m.sessions, id)
		delete(m.procs, id)
		delete(m.metas, id)
	}
}

// Close 关闭并移除一个会话。
//
// 顺序是「标记 closing → 收掉进程 → 摘表」：旧实现先摘表再 kill，中间那段窗口里
// 并发的 Resume 会判定「不存在」，于是以同一个 uuid 再 spawn 一个进程，两个进程
// 同时往同一份转录追加。
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	if ch, ok := m.closingSessions[id]; ok {
		// 已经有人在关，等它收完即可（幂等）。
		m.mu.Unlock()
		<-ch
		return nil
	}
	sess, ok := m.sessions[id]
	proc := m.procs[id]
	var done chan struct{}
	if ok {
		done = make(chan struct{})
		m.closingSessions[id] = done
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("manager: 会话 %s 不存在", id)
	}

	err := sess.Close()
	if proc != nil {
		_ = proc.Close()
	}

	m.mu.Lock()
	delete(m.sessions, id)
	delete(m.procs, id)
	delete(m.metas, id)
	delete(m.closingSessions, id)
	m.mu.Unlock()
	close(done)
	return err
}

// waitClosed 等待某个 id 的关闭流程结束（可能连续多轮）。
func (m *Manager) waitClosed(id string) {
	for {
		m.mu.Lock()
		ch, ok := m.closingSessions[id]
		m.mu.Unlock()
		if !ok {
			return
		}
		<-ch
	}
}

// CloseAll 关闭全部会话（进程退出时调用）。可重入：见 closeAllOnce。
func (m *Manager) CloseAll() {
	m.closeAllOnce.Do(func() {
		close(m.closing)
		m.mu.Lock()
		ids := make([]string, 0, len(m.sessions))
		for id := range m.sessions {
			ids = append(ids, id)
		}
		m.mu.Unlock()
		for _, id := range ids {
			_ = m.Close(id)
		}
	})
}

// reapLoop 周期性回收空闲会话，避免 NAS 上常驻进程无限堆积。
func (m *Manager) reapLoop() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.closing:
			return
		case <-t.C:
			m.reapIdle()
		}
	}
}

// slotsExhausted 判断常驻槽位是否已满。
//
// `sessions` 是已登记的会话数，`spawning` 是**尚未登记进 sessions** 的在途创建数
// （登记那一刻就在同一把锁里从 spawning 减掉，见 createWith），两者相加每个会话
// 恰好计一次：登记前只在 spawning，登记后只在 sessions。
func slotsExhausted(sessions, spawning, limit int) bool {
	return sessions+spawning >= limit
}

// maxSessions 返回当前允许的常驻会话数。
//
// 唯一来源是设置项（设置 → CLI 的「常驻会话数」），每次新建会话现读：改完下一次创建就
// 生效，降下限不会踢掉已经在跑的会话，只是新建会拿到 ErrTooMany。
// `store` 为 nil 只会出现在单测装配里，那时才回落到默认值——**不要**再加环境变量：
// 「端口 = 设置项，不是环境变量」是同一条规矩，两处都配只会让人猜哪个先生效。
func (m *Manager) maxSessions() int {
	if m.store == nil {
		return settings.DefaultMaxSessions
	}
	return m.store.MaxSessions()
}

// idleTimeout 返回当前的回收阈值。
//
// 唯一来源是设置项（设置 → 通用的「空闲回收」，单位分钟），改完下一次扫描就生效。
// store 为 nil 只会出现在单测装配里，那时才回落到默认值——**不要**再加环境变量：
// 「端口 = 设置项，不是环境变量」是同一条规矩，两处都配只会让人猜哪个先生效。
func (m *Manager) idleTimeout() time.Duration {
	if m.store == nil {
		return settings.DefaultIdleMinutes * time.Minute
	}
	return time.Duration(m.store.IdleMinutes()) * time.Minute
}

// reapIdle 回收空闲超时的会话。
//
// 判定整个交给 `session.Reclaimable`：状态、闲置时间，以及「空对话」的两条例外。
// 例外不能漏——新建的对话在 CLI 那边没有转录，收掉之后没有「下次打开重新接上」
// 这回事，用户回来只会看到「连接已关闭」，而那一页正是他马上要打字的地方。
//
// 会话表先在锁内收集、再在锁外判定与关闭：`watched` 要走 hub 的锁，session 的
// 关停会等进程退出，两者都不该压在 `m.mu` 上（见 backend/AGENTS.md 第 2 节）。
func (m *Manager) reapIdle() {
	timeout := m.idleTimeout()
	if timeout <= 0 {
		return
	}
	now := time.Now()
	type candidate struct {
		id string
		s  *session.Session
	}
	m.mu.Lock()
	all := make([]candidate, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, candidate{id, s})
	}
	m.mu.Unlock()
	var victims []string
	for _, it := range all {
		if it.s.Reclaimable(now, timeout, m.isWatched(it.id)) {
			victims = append(victims, it.id)
		}
	}
	for _, id := range victims {
		_ = m.Close(id)
	}
}
