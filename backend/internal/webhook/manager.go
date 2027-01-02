package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// queueCap 是每条 Webhook 的待投递上限：基本事件量不大，满了说明接收方已经
	// 长时间不可用；丢新事件并计数，比无限占内存好。
	queueCap = 64
	// stateFlushDelay 合并短时间内的多次状态变化，避免每个事件都 fsync 一次。
	stateFlushDelay = 150 * time.Millisecond
	maxDeliveries   = 200
	maxInbox        = 100
	maxRetryDelay   = 30 * time.Second
	maxResponseBody = 4 << 10
)

// DeliveryRecord 是一次最终投递结果（成功 / 重试耗尽失败），用于「投递记录」页。
type DeliveryRecord struct {
	ID          string    `json:"id"`
	WebhookID   string    `json:"webhook_id"`
	WebhookName string    `json:"webhook_name,omitempty"`
	EventID     string    `json:"event_id"`
	EventType   string    `json:"event_type"`
	Status      string    `json:"status"` // delivered / failed
	Attempts    int       `json:"attempts"`
	HTTPStatus  int       `json:"http_status,omitempty"`
	Error       string    `json:"error,omitempty"`
	At          time.Time `json:"at"`
	DurationMS  int64     `json:"duration_ms,omitempty"`
}

// InboxItem 是本机测试接收器收到的一条事件。
type InboxItem struct {
	ID         string          `json:"id"`
	WebhookID  string          `json:"webhook_id,omitempty"`
	EventID    string          `json:"event_id"`
	EventType  string          `json:"event_type"`
	ReceivedAt time.Time       `json:"received_at"`
	Payload    json.RawMessage `json:"payload"`
}

// whQueue 是单个 Webhook 的有界 FIFO 队列 + worker。
type whQueue struct {
	id       string
	mu       sync.Mutex
	items    []PendingDelivery
	wake     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
	// ctx 在停队列 / 删除 / 禁用该 Webhook 时取消：正在进行的投递尝试要立刻
	// 收手，而不是等 10 秒超时（Sync 之后这个队列已经没人要了）。
	ctx    context.Context
	cancel context.CancelFunc
}

func stopQueue(q *whQueue) {
	if q == nil {
		return
	}
	q.stopOnce.Do(func() {
		if q.cancel != nil {
			q.cancel()
		}
		close(q.stop)
	})
}

// Option 配置 Manager 的启动参数。
//
// 版本号与代理取值函数必须在 loadState 之前生效：恢复出来的待投递队列会立刻
// 启动 worker，晚一步设置就会让首批投递绕过代理、带上 dev 的 User-Agent。
type Option func(*Manager)

// WithVersion 设置 User-Agent 里带的版本号。
func WithVersion(v string) Option {
	return func(m *Manager) { m.SetVersion(v) }
}

// WithProxySource 接上「当前代理地址」的取值函数（与搜索 / 模型 / 机器人同一套
// netproxy 规则；不读进程环境变量）。
func WithProxySource(fn func() string) Option {
	return func(m *Manager) { m.SetProxySource(fn) }
}

// runStats 是进程内运行统计（不落盘，重启归零）。
type runStats struct {
	delivered      int
	failed         int
	dropped        int
	lastAttemptAt  time.Time
	lastStatusCode int
	lastError      string
	lastOK         bool
}

// Manager 是 Webhook 的门面：配置 CRUD + 事件投递 + 状态查询。
type Manager struct {
	store     *Store
	statePath string
	logger    *log.Logger

	metaMu      sync.RWMutex
	version     string
	proxySource func() string

	// retryBase 可在测试里调小，避免用例真的等 1 秒退避。
	retryBase time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	mu         sync.Mutex
	closed     bool
	queues     map[string]*whQueue
	stats      map[string]*runStats
	deliveries []DeliveryRecord
	inbox      []InboxItem

	// 投递 client 按「代理 + 是否允许私网」缓存，避免每次重试都新建 transport
	// 与连接池（连接复用对连续事件很重要）。
	clientsMu sync.Mutex
	clients   map[string]*http.Client

	saveCh    chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// Open 打开配置与状态文件并启动后台落盘循环。
//
// statePath 里的状态文件损坏或读不出来时只记日志并从空状态开始：配置还在，
// 功能仍然可用，不该因为一份投递队列坏了让整个 Webhook 功能消失。
func Open(configPath, statePath string, logger *log.Logger, opts ...Option) (*Manager, error) {
	store, err := openStore(configPath)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		store:       store,
		statePath:   statePath,
		logger:      logger,
		version:     "dev",
		proxySource: func() string { return "" },
		retryBase:   time.Second,
		ctx:         ctx,
		cancel:      cancel,
		queues:      make(map[string]*whQueue),
		stats:       make(map[string]*runStats),
		clients:     make(map[string]*http.Client),
		saveCh:      make(chan struct{}, 1),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	m.loadState()
	m.wg.Add(1)
	go m.stateLoop()
	return m, nil
}

// SetLogger 更新日志器（测试 / 启动顺序）。
func (m *Manager) SetLogger(l *log.Logger) {
	if l != nil {
		m.logger = l
	}
}

// SetVersion 设置 User-Agent 里带的版本号。
func (m *Manager) SetVersion(v string) {
	v = strings.TrimSpace(v)
	if v == "" {
		return
	}
	m.metaMu.Lock()
	m.version = v
	m.metaMu.Unlock()
}

// SetProxySource 接上「当前代理地址」的取值函数（与搜索 / 模型 / 机器人同一套
// netproxy 规则；不读进程环境变量）。
func (m *Manager) SetProxySource(fn func() string) {
	m.metaMu.Lock()
	if fn == nil {
		m.proxySource = func() string { return "" }
	} else {
		m.proxySource = fn
	}
	m.metaMu.Unlock()
}

func (m *Manager) proxy() string {
	m.metaMu.RLock()
	fn := m.proxySource
	m.metaMu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn()
}

func (m *Manager) userAgent() string {
	m.metaMu.RLock()
	v := m.version
	m.metaMu.RUnlock()
	if v == "" {
		v = "dev"
	}
	return "ccweb/" + v
}

func (m *Manager) httpClient(proxy string, allowPrivate bool) *http.Client {
	key := proxy + "\x00" + strconv.FormatBool(allowPrivate)
	m.clientsMu.Lock()
	defer m.clientsMu.Unlock()
	if c := m.clients[key]; c != nil {
		return c
	}
	if m.clients == nil {
		m.clients = make(map[string]*http.Client)
	}
	// 代理地址可在设置里改：缓存只留最近几种组合，超出就丢掉旧的空闲连接。
	if len(m.clients) >= 8 {
		for _, old := range m.clients {
			old.CloseIdleConnections()
		}
		m.clients = make(map[string]*http.Client)
	}
	c := newHTTPClient(proxy, allowPrivate)
	m.clients[key] = c
	return c
}

func (m *Manager) closeClients() {
	m.clientsMu.Lock()
	for _, c := range m.clients {
		c.CloseIdleConnections()
	}
	m.clients = nil
	m.clientsMu.Unlock()
}

// Close 停止后台 worker 并把当前队列 / 记录落盘。
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		for _, q := range m.queues {
			stopQueue(q)
		}
		m.mu.Unlock()
		m.wg.Wait()
		m.closeClients()
		m.saveState()
	})
}

// GetPublic 按 id 返回一条配置的对外视图（含运行时状态）。
func (m *Manager) GetPublic(id string) (PublicWebhook, bool) {
	w, ok := m.store.Get(id)
	if !ok {
		return PublicWebhook{}, false
	}
	p := w.Public()
	p.Status = m.Status(id)
	return p, true
}

// ListPublic 返回全部配置的对外视图（含运行时状态）。
func (m *Manager) ListPublic() []PublicWebhook {
	list := m.store.List()
	out := make([]PublicWebhook, 0, len(list))
	for _, w := range list {
		p := w.Public()
		p.Status = m.Status(w.ID)
		out = append(out, p)
	}
	return out
}

// Create 新增一条 Webhook 并同步队列。
func (m *Manager) Create(in Input) (PublicWebhook, error) {
	w, err := m.store.Add(in)
	if err != nil {
		return PublicWebhook{}, err
	}
	m.Sync()
	p := w.Public()
	p.Status = m.Status(w.ID)
	return p, nil
}

// Update 修改一条 Webhook 并同步队列（禁用 / 删除时清空待投递）。
func (m *Manager) Update(id string, in Input) (PublicWebhook, error) {
	w, err := m.store.Update(id, in)
	if err != nil {
		return PublicWebhook{}, err
	}
	m.Sync()
	m.pruneQueue(id, w.IncludeContent, w.IncludeUserText)
	p := w.Public()
	p.Status = m.Status(w.ID)
	return p, nil
}

// Delete 删除一条 Webhook；它的待投递队列一并清空，历史投递记录保留。
func (m *Manager) Delete(id string) error {
	if err := m.store.Delete(id); err != nil {
		return err
	}
	m.Sync()
	return nil
}

// SendTest 给指定 Webhook 投递一条测试事件（绕过事件订阅过滤，但仍进同一队列，
// 与真实事件共用重试 / 签名 / 测试收件箱链路）。
func (m *Manager) SendTest(id string) error {
	wh, ok := m.store.Get(id)
	if !ok {
		return ErrNotFound
	}
	if !wh.Enabled {
		return errors.New("Webhook 未启用，请先启用再测试")
	}
	ev := Event{
		ID:        newID(),
		Type:      EventTest,
		CreatedAt: time.Now().UnixMilli(),
		Data: map[string]any{
			"message": "这是一条来自 ccweb 的测试事件",
			"webhook": wh.Name,
		},
	}
	m.enqueue(id, PendingDelivery{WebhookID: id, Event: ev, EnqueuedAt: time.Now().UTC()})
	return nil
}

// Emit 把事件扇出到所有启用且订阅了该类型的 Webhook。
//
// **绝不阻塞调用方**：这里只做内存入队（会话事件回调跑在读循环上）；队列满时
// 直接丢弃并计数。
func (m *Manager) Emit(ev Event) {
	if m == nil || ev.Type == "" {
		return
	}
	if ev.ID == "" {
		ev.ID = newID()
	}
	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().UnixMilli()
	}
	list := m.store.List()
	for _, wh := range list {
		if !wh.Enabled || !eventSubscribed(wh.Events, ev.Type) {
			continue
		}
		// 入队前按这条 Webhook 的隐私开关裁剪：队列与状态文件只保留允许投递的字段。
		pruned := cloneEvent(ev).PruneForWebhook(wh.IncludeContent, wh.IncludeUserText)
		m.enqueue(wh.ID, PendingDelivery{
			WebhookID:  wh.ID,
			Event:      pruned,
			EnqueuedAt: time.Now().UTC(),
		})
	}
}

func eventSubscribed(events []string, typ string) bool {
	for _, e := range events {
		if e == typ {
			return true
		}
	}
	return false
}

func cloneEvent(ev Event) Event {
	out := ev
	if ev.Data != nil {
		out.Data = make(map[string]any, len(ev.Data))
		for k, v := range ev.Data {
			out.Data[k] = v
		}
	}
	if ev.Content != nil {
		out.Content = make(map[string]any, len(ev.Content))
		for k, v := range ev.Content {
			out.Content[k] = v
		}
	}
	return out
}

func (m *Manager) enqueue(id string, item PendingDelivery) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	q := m.queues[id]
	if q == nil {
		qctx, qcancel := context.WithCancel(m.ctx)
		q = &whQueue{id: id, wake: make(chan struct{}, 1), stop: make(chan struct{}), ctx: qctx, cancel: qcancel}
		m.queues[id] = q
		m.wg.Add(1)
		go m.runWorker(q)
	}
	m.mu.Unlock()

	q.mu.Lock()
	if len(q.items) >= queueCap {
		q.mu.Unlock()
		m.noteDropped(id, "投递队列已满，事件被丢弃")
		return
	}
	q.items = append(q.items, item)
	q.mu.Unlock()
	m.markDirty()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// pruneQueue 在 Webhook 的隐私开关被关掉后立刻裁掉队列里已入队的事件；
// 状态文件下一次落盘（Update 触发的 markDirty）就不会再带那些字段。
func (m *Manager) pruneQueue(id string, includeContent, includeUserText bool) {
	m.mu.Lock()
	q := m.queues[id]
	m.mu.Unlock()
	if q == nil {
		return
	}
	changed := false
	q.mu.Lock()
	for i := range q.items {
		before := q.items[i].Event
		after := before.PruneForWebhook(includeContent, includeUserText)
		if after.UserText != before.UserText || (len(before.Content) > 0 && after.Content == nil) {
			changed = true
		}
		q.items[i].Event = after
	}
	q.mu.Unlock()
	if changed {
		m.markDirty()
	}
}

func (m *Manager) noteDropped(id, reason string) {
	m.mu.Lock()
	st := m.ensureStatsLocked(id)
	st.dropped++
	st.lastError = reason
	m.mu.Unlock()
	m.markDirty()
}

func (m *Manager) ensureStatsLocked(id string) *runStats {
	st := m.stats[id]
	if st == nil {
		st = &runStats{}
		m.stats[id] = st
	}
	return st
}

// Sync 按当前配置对齐 worker：删掉 / 禁用 / 不存在的 Webhook 清空待投递并停掉
// worker；其余保持不变（更新 URL / 密钥后下一次尝试自然读到新配置）。
func (m *Manager) Sync() {
	enabled := make(map[string]bool)
	for _, w := range m.store.List() {
		if w.Enabled {
			enabled[w.ID] = true
		}
	}
	var dropped []*whQueue
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	for id, q := range m.queues {
		if !enabled[id] {
			stopQueue(q)
			dropped = append(dropped, q)
			delete(m.queues, id)
		}
	}
	m.mu.Unlock()
	for _, q := range dropped {
		q.mu.Lock()
		n := len(q.items)
		q.items = nil
		q.mu.Unlock()
		if n > 0 {
			m.noteDropped(q.id, "Webhook 已停用或删除，未投递事件已清空")
		}
	}
	m.markDirty()
}

func (m *Manager) runWorker(q *whQueue) {
	defer m.wg.Done()
	for {
		select {
		case <-q.wake:
		case <-q.stop:
			return
		case <-q.ctx.Done():
			return
		case <-m.ctx.Done():
			return
		}
		for {
			select {
			case <-q.stop:
				return
			case <-q.ctx.Done():
				return
			default:
			}
			q.mu.Lock()
			if len(q.items) == 0 {
				q.mu.Unlock()
				break
			}
			item := q.items[0]
			q.mu.Unlock()

			wh, ok := m.store.Get(q.id)
			if !ok || !wh.Enabled {
				// 配置在 Sync 之前刚被改掉：清空并等下一次唤醒 / 停止。
				q.mu.Lock()
				n := len(q.items)
				q.items = nil
				q.mu.Unlock()
				if n > 0 {
					m.noteDropped(q.id, "Webhook 已停用或删除，未投递事件已清空")
				}
				break
			}

			res := m.deliverWithRetries(q, wh, item)
			if res.stopped {
				return
			}
			// 只有当前 worker 会从队首弹出；与队列清空并发时用事件 id 核对一下。
			q.mu.Lock()
			if len(q.items) > 0 && q.items[0].Event.ID == item.Event.ID && q.items[0].EnqueuedAt.Equal(item.EnqueuedAt) {
				q.items = q.items[1:]
			}
			q.mu.Unlock()
			m.recordDelivery(wh, item, res)
			m.markDirty()
		}
	}
}

type attemptResult struct {
	delivered  bool
	stopped    bool
	attempts   int
	httpStatus int
	errMsg     string
	duration   time.Duration
}

func (m *Manager) deliverWithRetries(q *whQueue, wh Webhook, item PendingDelivery) attemptResult {
	start := time.Now()
	retries := wh.Retries
	if retries < MinRetries {
		retries = MinRetries
	}
	if retries > MaxRetries {
		retries = MaxRetries
	}
	maxAttempts := 1 + retries
	var lastStatus int
	var lastErr string
	for attempts := 1; attempts <= maxAttempts; attempts++ {
		select {
		case <-q.stop:
			return attemptResult{stopped: true}
		case <-q.ctx.Done():
			return attemptResult{stopped: true}
		default:
		}
		ok, status, err := m.attempt(wh, item.Event, q.ctx)
		lastStatus = status
		if err == nil && ok {
			return attemptResult{delivered: true, attempts: attempts, httpStatus: status, duration: time.Since(start)}
		}
		if err != nil {
			lastErr = err.Error()
		} else {
			lastErr = fmt.Sprintf("HTTP %d", status)
		}
		if attempts >= maxAttempts {
			break
		}
		delay := m.retryDelay(attempts)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-q.stop:
			timer.Stop()
			return attemptResult{stopped: true}
		case <-q.ctx.Done():
			timer.Stop()
			return attemptResult{stopped: true}
		}
	}
	return attemptResult{
		attempts:   maxAttempts,
		httpStatus: lastStatus,
		errMsg:     TruncateText(lastErr, 400),
		duration:   time.Since(start),
	}
}

func (m *Manager) retryDelay(attempt int) time.Duration {
	base := m.retryBase
	if base <= 0 {
		base = time.Second
	}
	d := base << (attempt - 1)
	if d <= 0 || d > maxRetryDelay {
		d = maxRetryDelay
	}
	return d
}

// attempt 做一次投递尝试。虚拟地址（ccweb://inbox）直接写测试收件箱，不联网。
func (m *Manager) attempt(wh Webhook, ev Event, baseCtx context.Context) (bool, int, error) {
	body, err := json.Marshal(ev.PayloadFor(wh.IncludeContent, wh.IncludeUserText))
	if err != nil {
		return false, 0, fmt.Errorf("序列化事件: %w", err)
	}
	if wh.URL == TestInboxURL {
		item := InboxItem{
			ID:         newID(),
			WebhookID:  wh.ID,
			EventID:    ev.ID,
			EventType:  ev.Type,
			ReceivedAt: time.Now().UTC(),
			Payload:    append(json.RawMessage(nil), body...),
		}
		m.mu.Lock()
		m.inbox = append(m.inbox, item)
		if len(m.inbox) > maxInbox {
			m.inbox = append([]InboxItem(nil), m.inbox[len(m.inbox)-maxInbox:]...)
		}
		m.mu.Unlock()
		return true, http.StatusOK, nil
	}

	if err := checkTarget(baseCtx, wh.URL, wh.AllowPrivate); err != nil {
		return false, 0, err
	}
	ctx, cancel := context.WithTimeout(baseCtx, deliveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(body))
	if err != nil {
		return false, 0, fmt.Errorf("构造请求: %w", err)
	}
	ts := time.Now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", m.userAgent())
	req.Header.Set("X-CCWeb-Event", ev.Type)
	req.Header.Set("X-CCWeb-Event-Id", ev.ID)
	req.Header.Set("X-CCWeb-Timestamp", strconv.FormatInt(ts, 10))
	if wh.Secret != "" {
		req.Header.Set("X-CCWeb-Signature", "sha256="+signBody(wh.Secret, ts, body))
	}
	client := m.httpClient(m.proxy(), wh.AllowPrivate)
	resp, err := client.Do(req)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	// 小上限读完响应体：既能让连接复用，也不会被异常接收方的大响应拖住。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBody))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, resp.StatusCode, nil
	}
	return false, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
}

// signBody 生成 HMAC-SHA256 签名：对 `${timestamp}.${body}` 做 MAC。
// 绑定时间戳防止重放；接收方用同一份 secret 与原始 body 重算即可校验。
func signBody(secret string, timestamp int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *Manager) recordDelivery(wh Webhook, item PendingDelivery, res attemptResult) {
	status := "failed"
	if res.delivered {
		status = "delivered"
	}
	now := time.Now().UTC()
	rec := DeliveryRecord{
		ID:          newID(),
		WebhookID:   wh.ID,
		WebhookName: wh.Name,
		EventID:     item.Event.ID,
		EventType:   item.Event.Type,
		Status:      status,
		Attempts:    res.attempts,
		HTTPStatus:  res.httpStatus,
		Error:       res.errMsg,
		At:          now,
		DurationMS:  res.duration.Milliseconds(),
	}
	m.mu.Lock()
	m.deliveries = append(m.deliveries, rec)
	if len(m.deliveries) > maxDeliveries {
		m.deliveries = append([]DeliveryRecord(nil), m.deliveries[len(m.deliveries)-maxDeliveries:]...)
	}
	st := m.ensureStatsLocked(wh.ID)
	st.lastAttemptAt = now
	st.lastStatusCode = res.httpStatus
	if res.delivered {
		st.delivered++
		st.lastOK = true
		st.lastError = ""
	} else {
		st.failed++
		st.lastOK = false
		st.lastError = res.errMsg
	}
	m.mu.Unlock()
	if !res.delivered && m.logger != nil {
		m.logger.Printf("Webhook %s（%s）投递失败: %s", wh.Name, wh.ID, res.errMsg)
	}
}

// Status 返回一条 Webhook 的运行时状态。
func (m *Manager) Status(id string) PublicStatus {
	m.mu.Lock()
	var st runStats
	if cur := m.stats[id]; cur != nil {
		st = *cur
	}
	q := m.queues[id]
	m.mu.Unlock()
	pending := 0
	if q != nil {
		q.mu.Lock()
		pending = len(q.items)
		q.mu.Unlock()
	}
	out := PublicStatus{
		Pending:        pending,
		Delivered:      st.delivered,
		Failed:         st.failed,
		Dropped:        st.dropped,
		LastStatusCode: st.lastStatusCode,
		LastError:      st.lastError,
	}
	if !st.lastAttemptAt.IsZero() {
		at := st.lastAttemptAt
		out.LastAttemptAt = &at
		if st.lastOK {
			out.State = "ok"
		} else {
			out.State = "failing"
		}
	} else {
		out.State = "idle"
	}
	return out
}

// Deliveries 返回最近投递记录（最新在前）。
func (m *Manager) Deliveries(limit int) []DeliveryRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 || limit > maxDeliveries {
		limit = 50
	}
	n := len(m.deliveries)
	if n > limit {
		n = limit
	}
	out := make([]DeliveryRecord, 0, n)
	for i := len(m.deliveries) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.deliveries[i])
	}
	return out
}

// Inbox 返回本机测试接收器最近收到的消息（最新在前）。
func (m *Manager) Inbox() []InboxItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]InboxItem, 0, len(m.inbox))
	for i := len(m.inbox) - 1; i >= 0; i-- {
		it := m.inbox[i]
		it.Payload = append(json.RawMessage(nil), it.Payload...)
		out = append(out, it)
	}
	return out
}

// ClearInbox 清空测试收件箱。
func (m *Manager) ClearInbox() {
	m.mu.Lock()
	m.inbox = nil
	m.mu.Unlock()
	m.markDirty()
}

// sortedQueueIDs 返回排好序的队列 id，保证状态文件内容稳定、便于排查。
func (m *Manager) sortedQueueIDsLocked() []string {
	ids := make([]string, 0, len(m.queues))
	for id := range m.queues {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
