package webhook

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type capturedRequest struct {
	Method string
	Header http.Header
	Body   []byte
}

func newTestManager(t *testing.T) (*Manager, string, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "webhooks.json")
	state := filepath.Join(dir, "webhooks-state.json")
	m, err := Open(cfg, state, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m.retryBase = 2 * time.Millisecond
	t.Cleanup(m.Close)
	return m, cfg, state
}

func waitUntil(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

func TestDeliverSignatureAndPrivacyHeaders(t *testing.T) {
	reqCh := make(chan capturedRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reqCh <- capturedRequest{Method: r.Method, Header: r.Header.Clone(), Body: body}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	m, _, _ := newTestManager(t)
	wh, err := m.Create(Input{
		Name:    "hook",
		URL:     srv.URL,
		Secret:  "topsecret",
		Events:  []string{EventRunCompleted},
		Retries: 0,
		Enabled: true,
		// 测试服务器在 127.0.0.1，必须显式打开私网开关。
		AllowPrivate: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{
		ID:             "evt-1",
		Type:           EventRunCompleted,
		CreatedAt:      1700000000000,
		ConversationID: "c1",
		Data:           map[string]any{"run_id": "r1"},
		UserText:       "secret user text",
		Content:        map[string]any{"result": "secret reply"},
	})

	var got capturedRequest
	select {
	case got = <-reqCh:
	case <-time.After(3 * time.Second):
		t.Fatal("没有收到投递请求")
	}
	if got.Method != http.MethodPost {
		t.Fatalf("方法 = %s, want POST", got.Method)
	}
	if got.Header.Get("X-CCWeb-Event") != EventRunCompleted || got.Header.Get("X-CCWeb-Event-Id") != "evt-1" {
		t.Fatalf("事件头异常: %v", got.Header)
	}
	ts, err := strconv.ParseInt(got.Header.Get("X-CCWeb-Timestamp"), 10, 64)
	if err != nil {
		t.Fatalf("时间戳头异常: %q", got.Header.Get("X-CCWeb-Timestamp"))
	}
	if want := "sha256=" + signBody("topsecret", ts, got.Body); got.Header.Get("X-CCWeb-Signature") != want {
		t.Fatalf("签名不匹配: got %q want %q", got.Header.Get("X-CCWeb-Signature"), want)
	}
	if !strings.Contains(got.Header.Get("User-Agent"), "ccweb/") {
		t.Fatalf("User-Agent 异常: %q", got.Header.Get("User-Agent"))
	}
	body := string(got.Body)
	if !strings.Contains(body, `"run_id":"r1"`) {
		t.Fatalf("元数据缺失: %s", body)
	}
	if strings.Contains(body, "secret user text") || strings.Contains(body, "secret reply") {
		t.Fatalf("隐私开关关闭时不应带正文: %s", body)
	}

	waitUntil(t, 2*time.Second, func() bool {
		return m.Status(wh.ID).Delivered == 1
	})
	st := m.Status(wh.ID)
	if st.State != "ok" || st.LastStatusCode != http.StatusOK {
		t.Fatalf("状态异常: %+v", st)
	}
	recs := m.Deliveries(10)
	if len(recs) != 1 || recs[0].Status != "delivered" || recs[0].Attempts != 1 || recs[0].EventID != "evt-1" {
		t.Fatalf("投递记录异常: %+v", recs)
	}
}

func TestDeliverPrivacySwitchesIncludeContent(t *testing.T) {
	reqCh := make(chan capturedRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reqCh <- capturedRequest{Header: r.Header.Clone(), Body: body}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	m, _, _ := newTestManager(t)
	_, err := m.Create(Input{
		Name:            "full",
		URL:             srv.URL,
		Events:          []string{EventUserMessageCreated},
		IncludeContent:  true,
		IncludeUserText: true,
		AllowPrivate:    true,
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{
		ID:       "evt-2",
		Type:     EventUserMessageCreated,
		Data:     map[string]any{"source": "web"},
		UserText: "hello",
		Content:  map[string]any{"result": "world"},
	})
	select {
	case got := <-reqCh:
		if !strings.Contains(string(got.Body), "hello") || !strings.Contains(string(got.Body), "world") {
			t.Fatalf("隐私开关打开后应包含文本与内容: %s", got.Body)
		}
		// 没配密钥时不带签名头。
		if got.Header.Get("X-CCWeb-Signature") != "" {
			t.Fatalf("空密钥不应带签名头: %v", got.Header)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("没有收到投递请求")
	}
}

func TestDeliverRetriesAndKeepsOrder(t *testing.T) {
	var mu sync.Mutex
	var seq []string
	var seen = map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		seen[payload.ID]++
		n := seen[payload.ID]
		seq = append(seq, payload.ID+"#"+strconv.Itoa(n))
		mu.Unlock()
		if payload.ID == "e1" && n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	m, _, _ := newTestManager(t)
	wh, err := m.Create(Input{
		Name:         "retry",
		URL:          srv.URL,
		Events:       []string{EventRunCompleted},
		Retries:      2,
		AllowPrivate: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{ID: "e1", Type: EventRunCompleted})
	m.Emit(Event{ID: "e2", Type: EventRunCompleted})

	waitUntil(t, 3*time.Second, func() bool {
		return m.Status(wh.ID).Delivered == 2
	})
	mu.Lock()
	gotSeq := append([]string(nil), seq...)
	mu.Unlock()
	want := []string{"e1#1", "e1#2", "e1#3", "e2#1"}
	if strings.Join(gotSeq, ",") != strings.Join(want, ",") {
		t.Fatalf("投递顺序 / 重试次数异常: got %v want %v", gotSeq, want)
	}
	recs := m.Deliveries(10)
	if len(recs) != 2 {
		t.Fatalf("投递记录条数 = %d, want 2", len(recs))
	}
	// 最新在前：e1 重试成功后 e2 才投递，所以 e2 的记录更新。
	if recs[0].EventID != "e2" || recs[0].Attempts != 1 || recs[1].EventID != "e1" || recs[1].Attempts != 3 {
		t.Fatalf("投递记录异常: %+v", recs)
	}
}

func TestDeliverFailureAfterRetries(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	m, _, _ := newTestManager(t)
	wh, err := m.Create(Input{
		Name:         "fail",
		URL:          srv.URL,
		Events:       []string{EventRunFailed},
		Retries:      1,
		AllowPrivate: true,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{ID: "e-bad", Type: EventRunFailed})
	waitUntil(t, 3*time.Second, func() bool {
		return m.Status(wh.ID).Failed == 1
	})
	if hits.Load() != 2 {
		t.Fatalf("总尝试次数 = %d, want 2（首次 + 1 次重试）", hits.Load())
	}
	st := m.Status(wh.ID)
	if st.State != "failing" || !strings.Contains(st.LastError, "HTTP 502") || st.LastStatusCode != 502 {
		t.Fatalf("失败状态异常: %+v", st)
	}
	recs := m.Deliveries(5)
	if len(recs) != 1 || recs[0].Status != "failed" || recs[0].Attempts != 2 {
		t.Fatalf("失败记录异常: %+v", recs)
	}
}

func TestSSRFGuardBlocksPrivateByDefault(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	m, _, _ := newTestManager(t)
	wh, err := m.Create(Input{
		Name:    "blocked",
		URL:     srv.URL,
		Events:  []string{EventRunStarted},
		Retries: 0,
		Enabled: true,
		// 默认 AllowPrivate=false：127.0.0.1 应被拦截。
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{ID: "e-blocked", Type: EventRunStarted})
	waitUntil(t, 3*time.Second, func() bool {
		return m.Status(wh.ID).Failed == 1
	})
	if hits.Load() != 0 {
		t.Fatalf("内网目标不应收到请求，实际收到 %d 次", hits.Load())
	}
	if st := m.Status(wh.ID); !strings.Contains(st.LastError, "非公网") {
		t.Fatalf("错误信息应说明被拒绝: %q", st.LastError)
	}

	// 即使打开 AllowPrivate，云元数据地址也必须拒绝。
	if err := checkIP(net.ParseIP("169.254.169.254"), "metadata", true); err == nil {
		t.Fatal("云元数据地址应始终被拒绝")
	}
	if err := checkIP(net.ParseIP("127.0.0.1"), "loopback", true); err != nil {
		t.Fatalf("打开 AllowPrivate 后本机地址应放行: %v", err)
	}
}

func TestVirtualInboxAndPersistence(t *testing.T) {
	m, cfgPath, statePath := newTestManager(t)
	wh, err := m.Create(Input{
		Name:    "本机测试接收器",
		URL:     TestInboxURL,
		Events:  EventTypes,
		Retries: DefaultRetries,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{
		ID:             "evt-inbox",
		Type:           EventUserMessageCreated,
		CreatedAt:      1700000000000,
		ConversationID: "c1",
		Data:           map[string]any{"source": "web"},
		UserText:       "no text by default",
	})
	waitUntil(t, 2*time.Second, func() bool {
		return len(m.Inbox()) == 1
	})
	item := m.Inbox()[0]
	if item.EventID != "evt-inbox" || item.EventType != EventUserMessageCreated || item.WebhookID != wh.ID {
		t.Fatalf("收件箱条目异常: %+v", item)
	}
	if strings.Contains(string(item.Payload), "no text by default") {
		t.Fatalf("默认不应包含用户文本: %s", item.Payload)
	}

	if err := m.SendTest(wh.ID); err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		return len(m.Inbox()) == 2
	})
	if m.Inbox()[0].EventType != EventTest {
		t.Fatalf("测试事件应进入收件箱: %+v", m.Inbox()[0])
	}

	// 关闭后重开：配置、收件箱与投递记录都应落盘恢复。
	m.Close()
	m2, err := Open(cfgPath, statePath, nil)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer m2.Close()
	if list := m2.ListPublic(); len(list) != 1 || list[0].ID != wh.ID {
		t.Fatalf("重开后配置异常: %+v", list)
	}
	if items := m2.Inbox(); len(items) != 2 {
		t.Fatalf("重开后收件箱条数 = %d, want 2", len(items))
	}
	if recs := m2.Deliveries(10); len(recs) < 2 {
		t.Fatalf("重开后投递记录应保留，得到 %d 条", len(recs))
	}
	m2.ClearInbox()
	if len(m2.Inbox()) != 0 {
		t.Fatal("清空收件箱失败")
	}
}

func TestPendingQueueRestoredOnRestart(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "webhooks.json")
	statePath := filepath.Join(dir, "webhooks-state.json")
	cfg := `{"webhooks":[{"id":"wh1","name":"inbox","url":"ccweb://inbox","events":["run.completed"],"retries":0,"enabled":true}]}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	state := `{"version":1,"pending":[{"webhook_id":"wh1","event":{"id":"e-pending","type":"run.completed","created_at":1700000000000,"data":{"run_id":"r1"}},"enqueued_at":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(statePath, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(cfgPath, statePath, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer m.Close()
	waitUntil(t, 2*time.Second, func() bool {
		return len(m.Inbox()) == 1
	})
	if got := m.Inbox()[0]; got.EventID != "e-pending" || got.EventType != EventRunCompleted {
		t.Fatalf("恢复的待投递事件异常: %+v", got)
	}
}

func TestDisabledWebhookReceivesNothingAndUpdateClearsPending(t *testing.T) {
	m, _, _ := newTestManager(t)
	wh, err := m.Create(Input{
		Name:    "off",
		URL:     TestInboxURL,
		Events:  EventTypes,
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{ID: "e1", Type: EventRunCompleted})
	time.Sleep(50 * time.Millisecond)
	if len(m.Inbox()) != 0 {
		t.Fatalf("未启用的 Webhook 不应收到事件")
	}
	// 启用后恢复接收。
	if _, err := m.Update(wh.ID, Input{
		Name:    "on",
		URL:     TestInboxURL,
		Events:  EventTypes,
		Enabled: true,
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	m.Emit(Event{ID: "e2", Type: EventRunCompleted})
	waitUntil(t, 2*time.Second, func() bool {
		return len(m.Inbox()) == 1
	})
	if m.Inbox()[0].EventID != "e2" {
		t.Fatalf("启用后应收到新事件: %+v", m.Inbox()[0])
	}
}

func TestPrivacyPrunedAtEnqueueUpdateAndStateFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	failURL := srv.URL
	// 关掉服务器让首次投递立刻失败、进入重试等待，事件留在待投递队列里。
	srv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "webhooks.json")
	statePath := filepath.Join(dir, "webhooks-state.json")
	m, err := Open(cfgPath, statePath, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// 重试间隔调大，避免测试期间重试把队首弹掉。
	m.retryBase = time.Hour
	wh, err := m.Create(Input{
		Name:            "privacy",
		URL:             failURL,
		Events:          EventTypes,
		Retries:         3,
		IncludeContent:  true,
		IncludeUserText: true,
		AllowPrivate:    true,
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	m.Emit(Event{
		ID:             "evt-before-update",
		Type:           EventRunCompleted,
		UserText:       "SECRET-USER-TEXT-1",
		Content:        map[string]any{"result": "SECRET-REPLY-1"},
		Data:           map[string]any{"run_id": "r1"},
		ConversationID: "c1",
	})
	time.Sleep(50 * time.Millisecond)

	// 关闭隐私开关：队列里已经入队的事件也要立刻裁掉。
	if _, err := m.Update(wh.ID, Input{
		Name:            "privacy",
		URL:             failURL,
		Events:          EventTypes,
		Retries:         3,
		IncludeContent:  false,
		IncludeUserText: false,
		AllowPrivate:    true,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	// 开关关闭后新入队的事件：入队时就裁掉。
	m.Emit(Event{
		ID:             "evt-after-update",
		Type:           EventRunCompleted,
		UserText:       "SECRET-USER-TEXT-2",
		Content:        map[string]any{"result": "SECRET-REPLY-2"},
		Data:           map[string]any{"run_id": "r2"},
		ConversationID: "c1",
	})
	time.Sleep(30 * time.Millisecond)
	m.Close()

	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("读取状态文件: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "SECRET-") {
		t.Fatalf("隐私开关关闭后状态文件不应保留正文: %s", text)
	}
	if !strings.Contains(text, "evt-before-update") || !strings.Contains(text, "evt-after-update") {
		t.Fatalf("待投递事件应仍在状态文件里: %s", text)
	}
}

func TestOpenOptionVersionBeforeRestore(t *testing.T) {
	uaCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uaCh <- r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "webhooks.json")
	statePath := filepath.Join(dir, "webhooks-state.json")
	cfg := `{"webhooks":[{"id":"wh1","name":"hook","url":"` + srv.URL + `","events":["run.completed"],"retries":0,"allow_private":true,"enabled":true}]}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(cfgPath, statePath, nil, WithVersion("v2.3.4"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer m.Close()
	m.Emit(Event{ID: "evt-ua", Type: EventRunCompleted})
	select {
	case ua := <-uaCh:
		if ua != "ccweb/v2.3.4" {
			t.Fatalf("User-Agent = %q, want ccweb/v2.3.4", ua)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("没有收到投递请求")
	}
}
