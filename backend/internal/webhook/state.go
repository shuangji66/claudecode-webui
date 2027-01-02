package webhook

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"ccweb/backend/internal/atomicfile"
)

const stateVersion = 1

// PendingDelivery 是队列里等待投递的一条事件。
type PendingDelivery struct {
	WebhookID  string    `json:"webhook_id"`
	Event      Event     `json:"event"`
	EnqueuedAt time.Time `json:"enqueued_at"`
}

// persistedState 是 webhooks-state.json 的文件形状。
type persistedState struct {
	Version    int               `json:"version"`
	Pending    []PendingDelivery `json:"pending,omitempty"`
	Deliveries []DeliveryRecord  `json:"deliveries,omitempty"`
	Inbox      []InboxItem       `json:"inbox,omitempty"`
}

// loadState 读取落盘状态并恢复待投递队列。
//
// 只恢复配置仍然存在且启用的 Webhook；已被删除 / 禁用的待投递直接丢弃。
func (m *Manager) loadState() {
	if m.statePath == "" {
		return
	}
	b, err := os.ReadFile(m.statePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && m.logger != nil {
			m.logger.Printf("读取 Webhook 状态文件失败（从空状态开始）: %v", err)
		}
		return
	}
	var st persistedState
	if err := json.Unmarshal(b, &st); err != nil {
		if m.logger != nil {
			m.logger.Printf("解析 Webhook 状态文件失败（从空状态开始）: %v", err)
		}
		return
	}
	m.mu.Lock()
	if len(st.Deliveries) > maxDeliveries {
		st.Deliveries = st.Deliveries[len(st.Deliveries)-maxDeliveries:]
	}
	if len(st.Inbox) > maxInbox {
		st.Inbox = st.Inbox[len(st.Inbox)-maxInbox:]
	}
	m.deliveries = append([]DeliveryRecord(nil), st.Deliveries...)
	m.inbox = append([]InboxItem(nil), st.Inbox...)
	m.mu.Unlock()

	for _, item := range st.Pending {
		if item.WebhookID == "" || item.Event.ID == "" || item.Event.Type == "" {
			continue
		}
		if item.Event.Type != EventTest && !eventKnown(item.Event.Type) {
			continue
		}
		wh, ok := m.store.Get(item.WebhookID)
		if !ok || !wh.Enabled {
			continue
		}
		// 旧状态文件里可能还留着开关关闭时的字段，恢复时按当前配置再裁一次。
		item.Event = item.Event.PruneForWebhook(wh.IncludeContent, wh.IncludeUserText)
		m.enqueue(item.WebhookID, item)
	}
}

// saveState 把待投递队列、投递记录与测试收件箱原子写盘。
func (m *Manager) saveState() {
	if m.statePath == "" {
		return
	}
	m.mu.Lock()
	deliveries := append([]DeliveryRecord(nil), m.deliveries...)
	inbox := make([]InboxItem, 0, len(m.inbox))
	for _, it := range m.inbox {
		it.Payload = append(json.RawMessage(nil), it.Payload...)
		inbox = append(inbox, it)
	}
	ids := m.sortedQueueIDsLocked()
	queues := make([]*whQueue, 0, len(ids))
	for _, id := range ids {
		if q := m.queues[id]; q != nil {
			queues = append(queues, q)
		}
	}
	m.mu.Unlock()

	var pending []PendingDelivery
	for _, q := range queues {
		q.mu.Lock()
		pending = append(pending, q.items...)
		q.mu.Unlock()
	}
	st := persistedState{
		Version:    stateVersion,
		Pending:    pending,
		Deliveries: deliveries,
		Inbox:      inbox,
	}
	if err := atomicfile.WriteJSON(m.statePath, st, atomicfile.Options{
		Perm:      0o600,
		MkdirPerm: 0o700,
		Prefix:    ".webhooks-state-",
	}); err != nil && m.logger != nil {
		m.logger.Printf("保存 Webhook 状态失败: %v", err)
	}
}

// markDirty 通知后台落盘循环：状态有变化，稍后合并写一次。
func (m *Manager) markDirty() {
	select {
	case m.saveCh <- struct{}{}:
	default:
	}
}

// stateLoop 合并短时间内的多次状态变化，避免每个事件都 fsync 一次。
func (m *Manager) stateLoop() {
	defer m.wg.Done()
	var timer *time.Timer
	var tick <-chan time.Time
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(stateFlushDelay)
		} else {
			timer.Reset(stateFlushDelay)
		}
		tick = timer.C
	}
	for {
		select {
		case <-m.saveCh:
			arm()
		case <-tick:
			timer = nil
			tick = nil
			m.saveState()
		case <-m.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		}
	}
}
