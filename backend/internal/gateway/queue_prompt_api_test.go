package gateway

import (
	"bufio"
	"bytes"
	"ccweb/backend/internal/agent/manager"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/config"
	"ccweb/backend/internal/hub"
	"ccweb/backend/internal/queueprompt"
)

func queueTestServer(t *testing.T, mgr *fakeMgr, events *[]WireEvent) *Server {
	t.Helper()
	d := Deps{
		Cfg:     config.Config{DataDir: t.TempDir(), HistoryDir: t.TempDir()},
		Hub:     hub.New(),
		Manager: mgr,
	}
	// 挂一个内存广播订阅者收集 queue.changed。
	eventsPtr := events
	if eventsPtr != nil {
		// 直接替换 Hub 不可行（类型具体），改为监听队列落盘状态即可；广播通道另外验证 wire JSON。
		_ = eventsPtr
	}
	s := &Server{d: d, log: log.New(io.Discard, "", 0)}
	s.initQueuePrompts()
	return s
}

func TestQueueAPIPersistAndCRUD(t *testing.T) {
	mgr := &fakeMgr{}
	s := queueTestServer(t, mgr, nil)
	sess, _, _ := pipeCallbackSession(t, s, "s1")
	mgr.sessions = map[string]*session.Session{"s1": sess}
	if err := sess.Prompt("进行中"); err != nil {
		t.Fatal(err)
	}

	call := func(fn http.HandlerFunc, method, target string, body any) (*httptest.ResponseRecorder, []queueprompt.Item) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, target, rd)
		rec := httptest.NewRecorder()
		fn(rec, req)
		var payload struct {
			Items []queueprompt.Item `json:"items"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &payload)
		return rec, payload.Items
	}

	rec, items := call(s.handleEnqueueQueue, http.MethodPost, "/api/queue?id=s1", map[string]any{"id": "q1", "text": "  第一条  "})
	if rec.Code != http.StatusOK || len(items) != 1 || items[0].Text != "第一条" {
		t.Fatalf("enqueue failed: %d %s", rec.Code, rec.Body.String())
	}
	// 超过上限拒绝
	for i := 0; i < queueprompt.MaxItems-1; i++ {
		call(s.handleEnqueueQueue, http.MethodPost, "/api/queue?id=s1", map[string]any{"id": string(rune('b' + i)), "text": "x"})
	}
	rec, _ = call(s.handleEnqueueQueue, http.MethodPost, "/api/queue?id=s1", map[string]any{"id": "overflow", "text": "x"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("满队列应回 409，得到 %d", rec.Code)
	}
	// 更新保序
	rec, items = call(s.handleUpdateQueue, http.MethodPatch, "/api/queue?id=s1&qid=q1", map[string]any{"text": "改过"})
	if rec.Code != http.StatusOK || items[0].Text != "改过" || len(items) != queueprompt.MaxItems {
		t.Fatalf("update failed: %v %v", rec.Code, items)
	}
	// 重开存储磁盘还在（持久化验证）
	re, err := queueprompt.Open(filepath.Join(s.d.Cfg.DataDir, "queued_prompts.json"))
	if err != nil || len(re.List("s1")) != queueprompt.MaxItems {
		t.Fatalf("持久化验证失败: %v", err)
	}
	// 删除单条与清空
	_, items = call(s.handleDeleteQueue, http.MethodDelete, "/api/queue?id=s1&qid=q1", nil)
	if len(items) != queueprompt.MaxItems-1 {
		t.Fatalf("delete failed: %v", items)
	}
	call(s.handleDeleteQueue, http.MethodDelete, "/api/queue?id=s1", nil)
	if len(s.queues.List("s1")) != 0 {
		t.Fatalf("clear failed")
	}
}

func TestShouldDeliverQueuedAfter(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{`{"type":"result","subtype":"success","is_error":false}`, true},
		{`{"type":"result","subtype":"interrupted","is_error":true}`, false},
		{`{"type":"result","subtype":"success","is_error":false,"queued_turn_count":1}`, false},
		{`{"type":"result","subtype":"error_during_execution","is_error":false,"result":"[ede_diagnostic] x"}`, false},
		{`{"type":"assistant"}`, false},
	}
	for _, c := range cases {
		if got := shouldDeliverQueuedAfter([]byte(c.line)); got != c.want {
			t.Errorf("shouldDeliverQueuedAfter(%s) = %v, want %v", c.line, got, c.want)
		}
	}
}

// pipeCallbackSession 起一条真实读循环会话，事件回调走 s.ObserveQueuePrompts。
func pipeCallbackSession(t *testing.T, s *Server, id string) (*session.Session, io.Writer, <-chan string) {
	t.Helper()
	sessR, cliW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cliR, sessW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sessR.Close()
		_ = sessW.Close()
		_ = cliR.Close()
		_ = cliW.Close()
	})
	sess := session.New(id, t.TempDir(), &pipeTransport{r: sessR, w: sessW}, func(ev session.Event) {
		s.ObserveQueuePrompts(id, ev)
	})
	go func() { _ = sess.Start() }()
	lines := make(chan string, 64)
	sc := bufio.NewScanner(cliR)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	go func() {
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	initLine := <-lines
	var initReq map[string]any
	_ = json.Unmarshal([]byte(initLine), &initReq)
	rid, _ := initReq["request_id"].(string)
	_, _ = fmt.Fprintf(cliW, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"session_id":%q}}}`+"\n", rid, id)
	deadline := time.Now().Add(2 * time.Second)
	for sess.State() != session.StateReady && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return sess, cliW, lines
}

func nextUserFrame(t *testing.T, lines <-chan string) string {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case line := <-lines:
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["type"] == "user" {
				return line
			}
		case <-deadline:
			t.Fatal("超时未等到写进 stdin 的 user 帧")
		}
	}
}

func TestQueueAutoDeliverOnNormalResultOnly(t *testing.T) {
	mgr := &fakeMgr{}
	s := queueTestServer(t, mgr, nil)
	sess, cliOut, lines := pipeCallbackSession(t, s, "conv-q1")
	mgr.sessions = map[string]*session.Session{"conv-q1": sess}

	if err := sess.Prompt("先跑第一条"); err != nil {
		t.Fatal(err)
	}
	nextUserFrame(t, lines)
	_, _ = s.queues.Enqueue("conv-q1", queueprompt.Item{ID: "q-a", Text: "排队第一条"})
	_, _ = s.queues.Enqueue("conv-q1", queueprompt.Item{ID: "q-b", Text: "排队第二条"})

	// Esc 中断 result：队列保持 2 条不动。
	_, _ = cliOut.Write([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["[Request interrupted by user]"]}` + "\n"))
	time.Sleep(120 * time.Millisecond)
	if got := s.queues.List("conv-q1"); len(got) != 2 {
		t.Fatalf("中断 result 不应投递队列，得到 %d", len(got))
	}

	// 用户手动重开一轮（模拟 Esc 暂停后用户又发了一句话）。
	if err := sess.Prompt("用户自己发的"); err != nil {
		t.Fatal(err)
	}
	nextUserFrame(t, lines)
	// 这一轮正常结束 → 自动发队首「排队第一条」。
	_, _ = cliOut.Write([]byte(`{"type":"result","subtype":"success","is_error":false}` + "\n"))
	gotLine := nextUserFrame(t, lines)
	if !strings.Contains(gotLine, "排队第一条") {
		t.Fatalf("自动投递应写排队第一条，得到 %s", gotLine)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(s.queues.List("conv-q1")) != 1 {
		time.Sleep(5 * time.Millisecond)
	}
	if rest := s.queues.List("conv-q1"); len(rest) != 1 || rest[0].Text != "排队第二条" {
		t.Fatalf("队列应只剩第二条，得到 %+v", rest)
	}

	// 第二轮正常结束 → 自动发「排队第二条」，队列清空。
	_, _ = cliOut.Write([]byte(`{"type":"result","subtype":"success","is_error":false}` + "\n"))
	gotLine2 := nextUserFrame(t, lines)
	if !strings.Contains(gotLine2, "排队第二条") {
		t.Fatalf("第二轮自动投递应是第二条，得到 %s", gotLine2)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(s.queues.List("conv-q1")) != 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if len(s.queues.List("conv-q1")) != 0 {
		t.Fatalf("队列应已清空")
	}
}

// TestQueueAutoDeliverThroughManagerEmit 走真实 manager.New + spawn 假 claude 脚本，
// 事件只经 manager 装配回调（与 main.go 一致地调 ObserveQueuePrompts）触发投递，
// 不在测试里手动调 Observer——专门覆盖「回调没接上」这一类集成断链。
func TestQueueAutoDeliverThroughManagerEmit(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("没有 python3 跑假 claude 脚本")
	}
	dir := t.TempDir()
	binPath := filepath.Join(dir, "claude")
	script := `#!/usr/bin/env python3
import sys, json
init_id = None
for line in sys.stdin:
    try:
        m = json.loads(line)
    except Exception:
        continue
    if m.get("type") == "control_request" and m.get("request", {}).get("subtype") == "initialize":
        sys.stdout.write(json.dumps({"type":"control_response","response":{"subtype":"success","request_id":m["request_id"],"response":{"session_id":"mgr-q"}}}) + "\n")
        sys.stdout.flush()
    elif m.get("type") == "user":
        msg = m.get("message", {}).get("content", "")
        import time as _t
        _t.sleep(0.8)
        sys.stdout.write(json.dumps({"type":"assistant","message":{"id":"m-"+str(len(msg)),"role":"assistant","model":"fake","content":[{"type":"text","text":"ok"}]}}) + "\n")
        sys.stdout.write(json.dumps({"type":"result","subtype":"success","is_error":False,"result":"ok","duration_ms":10}) + "\n")
        sys.stdout.flush()
`
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s := queueTestServer(t, &fakeMgr{}, nil)
	mgr := manager.New(config.Config{DataDir: s.d.Cfg.DataDir}, func() (string, error) { return binPath, nil }, nil, func(sid string, ev session.Event) {
		// 与 main.go 完全同款的挂载方式：只调 ObserveQueuePrompts
		s.ObserveQueuePrompts(sid, ev)
	})
	defer mgr.CloseAll()
	s.d.Manager = mgr

	cwd := t.TempDir()
	id := "11111111-2222-4333-8444-555555555555"
	info, err := mgr.StartFresh(id, cwd, "", "bypassPermissions")
	if err != nil {
		t.Fatalf("StartFresh: %v", err)
	}
	sess, ok := mgr.Get(info.ID)
	if !ok {
		t.Fatal("manager 拿不到刚起的 session")
	}
	// 模拟回合进行中排入队：会话先 busy（手动 prompt 占用一轮）
	if err := sess.Prompt("第一轮问题"); err != nil {
		t.Fatal(err)
	}
	_, _ = s.queues.Enqueue(info.ID, queueprompt.Item{ID: "auto-1", Text: "自动接上的第二条"})

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(s.queues.List(info.ID)) == 0 {
			// 再给第二轮 result 一点时间写完 stdin
			time.Sleep(200 * time.Millisecond)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := s.queues.List(info.ID); len(got) != 0 {
		t.Fatalf("manager 事件回调应自动把队首投递完，队列还剩 %d 条: %+v", len(got), got)
	}
}

// TestSteerQueueNilInflight 覆盖进程刚启动、Server.queueInflight 尚未初始化时
// 调用 POST /api/queue/steer 的路径：修复前这里写 nil map 会 panic 成 500。
func TestSteerQueueNilInflight(t *testing.T) {
	mgr := &fakeMgr{}
	s := queueTestServer(t, mgr, nil)
	// 模拟 New() 之前的行为：显式把 map 置空，走懒初始化分支。
	s.queueInflight = nil

	sess, _, _ := pipeCallbackSession(t, s, "steer-nil")
	mgr.sessions = map[string]*session.Session{"steer-nil": sess}
	if err := sess.Prompt("进行中"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.queues.Enqueue("steer-nil", queueprompt.Item{ID: "q-steer", Text: "插话内容"}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/queue/steer?id=steer-nil&qid=q-steer", nil)
	rec := httptest.NewRecorder()
	// 修复前：assignment to entry in nil map → panic。
	s.handleSteerQueue(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("steer 应成功，得到 %d %s", rec.Code, rec.Body.String())
	}
	if s.queueInflight == nil {
		t.Fatal("queueInflight 应已被懒初始化")
	}
	if s.queueInflight["steer-nil"] {
		t.Fatal("投递结束后应清掉 inflight 标记")
	}
}
