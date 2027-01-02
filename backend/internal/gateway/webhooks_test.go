package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/webhook"
)

func newWebhookGateway(t *testing.T, includeContent, includeUserText bool) (*Server, *webhook.Manager, webhook.PublicWebhook) {
	t.Helper()
	dir := t.TempDir()
	mgr, err := webhook.Open(filepath.Join(dir, "webhooks.json"), filepath.Join(dir, "webhooks-state.json"), nil)
	if err != nil {
		t.Fatalf("webhook.Open: %v", err)
	}
	t.Cleanup(mgr.Close)
	wh, err := mgr.Create(webhook.Input{
		Name:            "测试接收器",
		URL:             webhook.TestInboxURL,
		Events:          webhook.EventTypes,
		Retries:         0,
		IncludeContent:  includeContent,
		IncludeUserText: includeUserText,
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("Create webhook: %v", err)
	}
	return &Server{d: Deps{Webhooks: mgr}}, mgr, wh
}

func waitWebhookInbox(t *testing.T, mgr *webhook.Manager, n int) []webhook.InboxItem {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if items := mgr.Inbox(); len(items) >= n {
			return items
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待测试收件箱达到 %d 条超时（当前 %d 条）", n, len(mgr.Inbox()))
	return nil
}

func payloadData(t *testing.T, item webhook.InboxItem) map[string]any {
	t.Helper()
	var body struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(item.Payload, &body); err != nil {
		t.Fatalf("解析测试收件箱载荷: %v / %s", err, item.Payload)
	}
	if body.Type != item.EventType {
		t.Fatalf("载荷 type = %q，事件类型 = %q", body.Type, item.EventType)
	}
	return body.Data
}

func TestObserveWebhookEventsLifecycle(t *testing.T) {
	srv, mgr, _ := newWebhookGateway(t, true, true)

	// 1. 运行开始（没有 prompt 时由 state=busy 兜底，例如后台任务唤醒的新一轮）。
	srv.ObserveWebhookEvent("s1", session.Event{
		Kind: session.KindSessionState,
		Data: json.RawMessage(`{"state":"busy"}`),
	})
	items := waitWebhookInbox(t, mgr, 1)
	if items[0].EventType != webhook.EventRunStarted {
		t.Fatalf("首个事件应为 run.started，得到 %s", items[0].EventType)
	}
	startData := payloadData(t, items[0])
	runID, _ := startData["run_id"].(string)
	if runID == "" {
		t.Fatalf("run.started 缺少 run_id: %s", items[0].Payload)
	}

	// 2. 审批请求 / 处理。元数据在 resolved 里要能补上 tool_name。
	permRaw := json.RawMessage(`{"request_id":"p1","tool_name":"Bash","description":"运行命令","tool_use_id":"t1","input":{"command":"ls"}}`)
	srv.ObserveWebhookEvent("s1", session.Event{Kind: session.KindPermission, Data: permRaw})
	items = waitWebhookInbox(t, mgr, 2)
	if items[0].EventType != webhook.EventApprovalRequested {
		t.Fatalf("应为 approval.requested，得到 %s", items[0].EventType)
	}
	reqData := payloadData(t, items[0])
	if reqData["tool_name"] != "Bash" || reqData["request_id"] != "p1" {
		t.Fatalf("审批请求数据异常: %+v", reqData)
	}
	if input, ok := reqData["input"].(map[string]any); !ok || input["command"] != "ls" {
		t.Fatalf("include_content 打开时应带 input: %+v", reqData)
	}

	srv.ObserveWebhookEvent("s1", session.Event{
		Kind: session.KindPermissionResolved,
		Data: json.RawMessage(`{"request_id":"p1","outcome":"allowed","allow":true}`),
	})
	items = waitWebhookInbox(t, mgr, 3)
	if items[0].EventType != webhook.EventApprovalResolved {
		t.Fatalf("应为 approval.resolved，得到 %s", items[0].EventType)
	}
	resolved := payloadData(t, items[0])
	if resolved["outcome"] != "allowed" || resolved["tool_name"] != "Bash" {
		t.Fatalf("审批结论数据异常: %+v", resolved)
	}

	// 3. `/clear` 换会话 id：运行状态要迁到新 id，result 才能收尾同一个 run。
	srv.ObserveWebhookEvent("s1", session.Event{
		Kind: session.KindSessionReplaced,
		Data: json.RawMessage(`{"from":"s1","to":"s2"}`),
	})
	srv.ObserveWebhookEvent("s2", session.Event{
		Kind:    session.KindCLI,
		CLIType: "result",
		Data:    json.RawMessage(`{"type":"result","subtype":"success","result":"done","duration_ms":12,"num_turns":2}`),
	})
	items = waitWebhookInbox(t, mgr, 4)
	if items[0].EventType != webhook.EventRunCompleted {
		t.Fatalf("应为 run.completed，得到 %s", items[0].EventType)
	}
	doneData := payloadData(t, items[0])
	if doneData["run_id"] != runID {
		t.Fatalf("run_id 应迁移到新会话 id，got %v want %v", doneData["run_id"], runID)
	}
	if doneData["result"] != "done" {
		t.Fatalf("include_content 打开时应带 result: %+v", doneData)
	}
	if doneData["duration_ms"] != float64(12) {
		t.Fatalf("duration_ms = %v, want 12", doneData["duration_ms"])
	}
	if items[0].Payload == nil || !strings.Contains(string(items[0].Payload), `"conversation_id":"s2"`) {
		t.Fatalf("事件应使用新会话 id: %s", items[0].Payload)
	}
}

func TestObserveWebhookResultFailureAndClosed(t *testing.T) {
	srv, mgr, _ := newWebhookGateway(t, false, false)

	// 失败 result：不带内容（开关关闭），但元数据能看出原因。
	srv.ObserveWebhookEvent("s3", session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	waitWebhookInbox(t, mgr, 1)
	srv.ObserveWebhookEvent("s3", session.Event{
		Kind:    session.KindCLI,
		CLIType: "result",
		Data:    json.RawMessage(`{"type":"result","subtype":"error","is_error":true,"result":"boom"}`),
	})
	items := waitWebhookInbox(t, mgr, 2)
	if items[0].EventType != webhook.EventRunFailed {
		t.Fatalf("应为 run.failed，得到 %s", items[0].EventType)
	}
	failData := payloadData(t, items[0])
	if failData["reason"] != "error" {
		t.Fatalf("reason = %v, want error", failData["reason"])
	}
	if strings.Contains(string(items[0].Payload), "boom") {
		t.Fatalf("隐私开关关闭时不应带错误正文: %s", items[0].Payload)
	}

	// 进程在运行中被关闭：报 run.failed（reason=closed）。
	srv.ObserveWebhookEvent("s4", session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	waitWebhookInbox(t, mgr, 3)
	srv.ObserveWebhookEvent("s4", session.Event{Kind: session.KindClosed})
	items = waitWebhookInbox(t, mgr, 4)
	if items[0].EventType != webhook.EventRunFailed {
		t.Fatalf("关闭进程应报 run.failed，得到 %s", items[0].EventType)
	}
	if d := payloadData(t, items[0]); d["reason"] != "closed" {
		t.Fatalf("关闭原因异常: %+v", d)
	}
}

func TestObserveWebhookIgnoresHandoffResult(t *testing.T) {
	srv, mgr, _ := newWebhookGateway(t, false, false)
	srv.ObserveWebhookEvent("s5", session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	waitWebhookInbox(t, mgr, 1)
	// 插话交棒 result：出错形状 + queued_turn_count>0，不应报 run.completed/failed。
	srv.ObserveWebhookEvent("s5", session.Event{
		Kind:    session.KindCLI,
		CLIType: "result",
		Data:    json.RawMessage(`{"type":"result","subtype":"error_during_execution","is_error":true,"queued_turn_count":1,"result":"[Request interrupted by user]"}`),
	})
	time.Sleep(60 * time.Millisecond)
	if items := mgr.Inbox(); len(items) != 1 {
		t.Fatalf("交棒 result 不应产生新事件，当前 %d 条: %+v", len(items), items)
	}
}

func TestWebhookResultHelpers(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		stopped bool
		handoff bool
		reason  string
	}{
		{"成功", `{"type":"result","subtype":"success","is_error":false,"result":"ok"}`, false, false, ""},
		{"出错", `{"type":"result","subtype":"error","is_error":true,"result":"boom"}`, true, false, "error"},
		{"中断", `{"type":"result","subtype":"error","is_error":true,"result":"[Request interrupted by user]"}`, true, false, "interrupted"},
		{"交棒", `{"type":"result","subtype":"error","is_error":true,"queued_turn_count":1,"result":"[Request interrupted by user]"}`, true, true, "interrupted"},
	}
	for _, tc := range cases {
		raw := json.RawMessage(tc.raw)
		if got := isWebhookResultStopped(raw); got != tc.stopped {
			t.Fatalf("%s: stopped = %v, want %v", tc.name, got, tc.stopped)
		}
		if got := isWebhookResultHandoff(raw); got != tc.handoff {
			t.Fatalf("%s: handoff = %v, want %v", tc.name, got, tc.handoff)
		}
		if tc.stopped {
			var msg struct {
				Subtype string `json:"subtype"`
				Result  string `json:"result"`
			}
			_ = json.Unmarshal(raw, &msg)
			if got := webhookFailureReason(msg.Subtype, msg.Result, nil); got != tc.reason {
				t.Fatalf("%s: reason = %q, want %q", tc.name, got, tc.reason)
			}
		}
	}
}

func TestWebhookAPICRUDAndSecretMasking(t *testing.T) {
	srv, mgr, _ := newWebhookGateway(t, false, false)
	defer mgr.Close()

	do := func(method, target, body string, fn http.HandlerFunc) (*httptest.ResponseRecorder, map[string]any) {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, target, bytes.NewBufferString(body))
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		w := httptest.NewRecorder()
		fn(w, r)
		var out map[string]any
		if w.Body.Len() > 0 {
			_ = json.Unmarshal(w.Body.Bytes(), &out)
		}
		return w, out
	}

	w, created := do(http.MethodPost, "/api/webhooks", `{
		"name":"新钩子","url":"https://example.com/h","secret":"TOP-SECRET-VALUE",
		"events":["run.completed"],"retries":2,"enabled":true
	}`, srv.handleCreateWebhook)
	if w.Code != http.StatusOK {
		t.Fatalf("创建失败: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "TOP-SECRET-VALUE") {
		t.Fatalf("响应泄漏了明文密钥: %s", w.Body.String())
	}
	if created["secret_set"] != true || created["secret_mask"] == "" {
		t.Fatalf("创建响应缺少脱敏信息: %+v", created)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatal("缺少 id")
	}

	// 列表：带事件目录，且请求体里不含明文密钥。
	w, list := do(http.MethodGet, "/api/webhooks", "", srv.handleListWebhooks)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "TOP-SECRET-VALUE") {
		t.Fatalf("列表异常: %d %s", w.Code, w.Body.String())
	}
	if evs, ok := list["events"].([]any); !ok || len(evs) != len(webhook.EventTypes) {
		t.Fatalf("事件目录异常: %+v", list["events"])
	}

	// 更新时回传脱敏串：密钥保持不变。
	mask, _ := created["secret_mask"].(string)
	w, updated := do(http.MethodPatch, "/api/webhooks?id="+id, `{
		"name":"改名","url":"https://example.com/h","secret":"`+mask+`",
		"events":["run.failed"],"retries":0,"enabled":true
	}`, srv.handleUpdateWebhook)
	if w.Code != http.StatusOK {
		t.Fatalf("更新失败: %d %s", w.Code, w.Body.String())
	}
	if updated["name"] != "改名" || updated["secret_set"] != true {
		t.Fatalf("更新结果异常: %+v", updated)
	}

	// 显式清除密钥。
	w, cleared := do(http.MethodPatch, "/api/webhooks?id="+id, `{
		"name":"改名","url":"https://example.com/h","clear_secret":true,
		"events":["run.failed"],"enabled":true
	}`, srv.handleUpdateWebhook)
	if w.Code != http.StatusOK || cleared["secret_set"] != false {
		t.Fatalf("清除密钥失败: %d %+v", w.Code, cleared)
	}

	// 删除。
	w, _ = do(http.MethodDelete, "/api/webhooks?id="+id, "", srv.handleDeleteWebhook)
	if w.Code != http.StatusOK {
		t.Fatalf("删除失败: %d %s", w.Code, w.Body.String())
	}
	w, _ = do(http.MethodDelete, "/api/webhooks?id="+id, "", srv.handleDeleteWebhook)
	if w.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404，得到 %d", w.Code)
	}
}

func TestObserveWebhookClosedEmitsCancelledForPendingApproval(t *testing.T) {
	srv, mgr, _ := newWebhookGateway(t, false, false)
	srv.ObserveWebhookEvent("s6", session.Event{Kind: session.KindSessionState, Data: json.RawMessage(`{"state":"busy"}`)})
	waitWebhookInbox(t, mgr, 1)
	srv.ObserveWebhookEvent("s6", session.Event{
		Kind: session.KindPermission,
		Data: json.RawMessage(`{"request_id":"p9","tool_name":"Bash","description":"ls","input":{"command":"ls"}}`),
	})
	waitWebhookInbox(t, mgr, 2)
	// 审批还挂着时进程关闭：要补一条 approval.resolved(cancelled)，再发 run.failed。
	srv.ObserveWebhookEvent("s6", session.Event{Kind: session.KindClosed})
	items := waitWebhookInbox(t, mgr, 4)
	var resolved, failed bool
	for _, it := range items {
		switch it.EventType {
		case webhook.EventApprovalResolved:
			d := payloadData(t, it)
			if d["request_id"] != "p9" || d["outcome"] != "cancelled" || d["tool_name"] != "Bash" {
				t.Fatalf("关闭时的 approval.resolved 异常: %+v", d)
			}
			resolved = true
		case webhook.EventRunFailed:
			failed = true
		}
	}
	if !resolved || !failed {
		t.Fatalf("关闭时应同时发 cancelled 审批与 run.failed，resolved=%v failed=%v", resolved, failed)
	}
}
