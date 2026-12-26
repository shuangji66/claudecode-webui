package session

import (
	"sync"
	"testing"
	"time"
)

func TestClearResultThenInitDoesNotStuckBusy(t *testing.T) {
	sess, fc, _ := startSession(t)
	defer sess.Close()

	fc.send(map[string]any{"type": "result", "subtype": "success"})
	waitState(t, sess, StateReady)
	fc.send(map[string]any{"type": "conversation_reset", "trigger": "clear", "new_conversation_id": "other"})
	fc.send(map[string]any{"type": "system", "subtype": "background_tasks_changed"})
	fc.send(map[string]any{"type": "system", "subtype": "init", "session_id": "11111111-2222-4333-8444-555555555555", "permissionMode": "default"})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && sess.CLISessionID() != "11111111-2222-4333-8444-555555555555" {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := sess.State(); got != StateReady {
		t.Fatalf("after /clear result->init state = %q, want ready", got)
	}
}

type permBlockingTransport struct {
	mu      sync.Mutex
	writes  [][]byte
	blockCh chan struct{}
	started chan struct{}
	once    sync.Once
}

func (b *permBlockingTransport) Read(p []byte) (int, error) {
	<-b.blockCh
	return 0, nil
}
func (b *permBlockingTransport) Close() error { return nil }
func (b *permBlockingTransport) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.writes = append(b.writes, append([]byte(nil), p...))
	b.mu.Unlock()
	b.once.Do(func() { close(b.started) })
	<-b.blockCh
	return len(p), nil
}

func TestConcurrentReplyPermissionSingleWrite(t *testing.T) {
	tr := &permBlockingTransport{blockCh: make(chan struct{}), started: make(chan struct{})}
	s := New("perm-race", t.TempDir(), tr, nil)
	s.rememberPermission("req-1", []byte(`{"request_id":"req-1"}`))

	errs := make(chan error, 2)
	go func() { errs <- s.ReplyPermission("req-1", PermissionReply{Allow: true}) }()
	<-tr.started
	// 第一笔正卡在 Write 里：第二笔必须立即失败返回，不得进入 writeLine。
	done2 := make(chan error, 1)
	go func() { done2 <- s.ReplyPermission("req-1", PermissionReply{Allow: false, Message: "no"}) }()
	var e2 error
	select {
	case e2 = <-done2:
	case <-time.After(time.Second):
		close(tr.blockCh)
		t.Fatal("second ReplyPermission did not fail fast while first was in flight")
	}
	close(tr.blockCh)
	e1 := <-errs
	if e1 != nil {
		t.Fatalf("first ReplyPermission err = %v", e1)
	}
	if e2 == nil {
		t.Fatal("expected second ReplyPermission to return duplicate error")
	}
	tr.mu.Lock()
	n := len(tr.writes)
	tr.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected exactly 1 control_response written to stdin, got %d", n)
	}
}
