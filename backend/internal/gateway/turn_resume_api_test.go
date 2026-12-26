package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ccweb/backend/internal/agent/session"
)

func TestInterruptedTurnsSurvivesRestartAndClearsOnResult(t *testing.T) {
	dataDir := t.TempDir()
	srv, _ := newTestServerWith(t, "", dataDir)
	srv.d.HistoryDir = t.TempDir()
	store := withConversationStore(t, srv)

	idDone := "11111111-2222-4333-8444-555555555555"
	idInterrupt := "11111111-2222-4333-8444-666666666666"
	idManual := "11111111-2222-4333-8444-777777777777"
	for _, id := range []string{idDone, idInterrupt, idManual} {
		writeTranscript(t, srv.d.HistoryDir, id, srv.d.ProjectsRoot)
		if err := store.Touch(id, srv.d.ProjectsRoot); err != nil {
			t.Fatal(err)
		}
	}

	// 1) 回合正常结束：busy -> ready（清标）
	srv.ObserveTurnResume(idDone, session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	srv.ObserveTurnResume(idDone, session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"ready"}`)})

	// 2) 手动中断 / 上游报错：同样是 busy -> ready（result 已处理为非交棒 ready）
	srv.ObserveTurnResume(idManual, session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	srv.ObserveTurnResume(idManual, session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"ready"}`)})

	// 3) 真正被进程退出打断：busy 后只来 closed，没有 ready -> 标记保留
	srv.ObserveTurnResume(idInterrupt, session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	srv.ObserveTurnResume(idInterrupt, session.Event{Kind: session.KindClosed})

	// 重启：新网关实例读同一 dataDir
	srv2, _ := newTestServerWith(t, "secret", dataDir)
	srv2.d.HistoryDir = srv.d.HistoryDir
	srv2.d.Conversations = store

	// 鉴权：不带 token 拒绝
	rec := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/session/interrupted", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未带 token 应 401，得到 %d", rec.Code)
	}

	getItems := func() []interruptedItem {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/session/interrupted", nil)
		req.Header.Set("Authorization", "Bearer secret")
		rec := httptest.NewRecorder()
		srv2.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET interrupted code = %d, body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []interruptedItem `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Items
	}

	items := getItems()
	if len(items) != 1 || items[0].ID != idInterrupt {
		t.Fatalf("重启后应只列出被打断的 idInterrupt，得到 %+v", items)
	}

	// 忽略该会话
	req := httptest.NewRequest(http.MethodPost, "/api/session/interrupted/dismiss", bytes.NewBufferString(`{"ids":["`+idInterrupt+`"]}`))
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dismiss code = %d", rec.Code)
	}
	if items := getItems(); len(items) != 0 {
		t.Fatalf("dismiss 后列表应空，得到 %+v", items)
	}

	// 再重启一次也不应再出现（Dismiss 只清内存快照，而磁盘 running 已在 Open 时清空）
	srv3, _ := newTestServerWith(t, "secret", dataDir)
	srv3.d.HistoryDir = srv.d.HistoryDir
	srv3.d.Conversations = store
	req = httptest.NewRequest(http.MethodGet, "/api/session/interrupted", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	srv3.Handler().ServeHTTP(rec, req)
	var body struct {
		Items []interruptedItem `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if len(body.Items) != 0 {
		t.Fatalf("dismiss 后再重启不应复活已忽略的候选：%+v", body.Items)
	}
}
