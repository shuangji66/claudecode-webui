package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ccweb/backend/internal/history"
	"ccweb/backend/internal/settings"
)

func configureWindowProvider(t *testing.T, srv *Server, baseURL, model string, declaredWindow int) {
	t.Helper()
	meta := settings.ModelSpec{}
	if declaredWindow > 0 {
		meta.ContextWindow = declaredWindow
	}
	patch := settings.Patch{
		Providers: &[]settings.ProviderPatch{{
			ID:      "relay",
			Name:    "relay",
			BaseURL: baseURL,
			APIKey:  "k",
			Auth:    settings.AuthXAPIKey,
			Models:  []string{model},
			ModelMeta: map[string]settings.ModelSpec{
				model: meta,
			},
		}},
	}
	if _, err := srv.d.Settings.Apply(patch); err != nil {
		t.Fatal(err)
	}
}

func TestUsageProjectionWindowFromDeclaredSettingsBeforeResult(t *testing.T) {
	srv, _ := newTestServer(t, "")
	store := withConversationStore(t, srv)
	configureWindowProvider(t, srv, "http://127.0.0.1:1", "kimi-flash", 1_000_000)
	if err := store.Touch("s1", "/w"); err != nil {
		t.Fatal(err)
	}
	// 对话记录按这条会话自己的 provider/model 记（全局 Selected 可能指向别的模型）。
	if err := store.UpdateMeta("s1", "relay", "kimi-flash", ""); err != nil {
		t.Fatal(err)
	}

	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(
		`{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":50000,"output_tokens":1}}}`, ""), time.Unix(100, 0))
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(
		`{"type":"message_delta","usage":{"output_tokens":50}}`, ""), time.Unix(101, 0))
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(`{"type":"message_stop"}`, ""), time.Unix(102, 0))

	rec, _ := store.Get("s1")
	var saved history.UsageState
	if err := json.Unmarshal(rec.Usage, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ContextTokens != 50000 || saved.ContextWindow != 1_000_000 {
		t.Fatalf("首轮 message_stop（result 之前）就应带出窗口: %+v", saved)
	}

	// result 报了一个别的窗口（热切换/旧进程残留）：设置声明优先。
	srv.ObserveCLIFrame("s1", "result", json.RawMessage(
		`{"type":"result","subtype":"success","modelUsage":{"m":{"contextWindow":200000}}}`), time.Unix(103, 0))
	rec2, _ := store.Get("s1")
	if err := json.Unmarshal(rec2.Usage, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ContextWindow != 1_000_000 {
		t.Fatalf("设置声明的窗口不应被 result 覆盖: %+v", saved)
	}
}

func TestUsageProjectionWindowFromGatewayModelsList(t *testing.T) {
	// 模拟 wb2api：模型条目只有 context_window 对象（没有 context_length），或提供 context_length。
	// 上游窗口必须与默认兜底 1M 不同，否则「等到 1M」会在后台拉取完成前就命中默认值，
	// 测试变成竞态（CI 上看到过 before=0 after=1）。
	const upstreamWindow = 131_072
	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":[{"id":"kimi-flash","context_length":%d}]}`, upstreamWindow)
	}))
	defer upstream.Close()

	srv, _ := newTestServer(t, "")
	store := withConversationStore(t, srv)
	configureWindowProvider(t, srv, upstream.URL, "kimi-flash", 0)
	if err := store.Touch("s1", "/w"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateMeta("s1", "relay", "kimi-flash", ""); err != nil {
		t.Fatal(err)
	}

	// 第一条请求结算时缓存还没查到窗口：同步不阻塞（上下文占用先结算出来），后台去拉模型列表。
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(
		`{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":42000,"output_tokens":1}}}`, ""), time.Unix(100, 0))
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(
		`{"type":"message_delta","usage":{"output_tokens":30}}`, ""), time.Unix(101, 0))
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(`{"type":"message_stop"}`, ""), time.Unix(102, 0))

	// 后台拉取完成后窗口会回填进 tracker 并落盘。
	deadline := time.Now().Add(5 * time.Second)
	var saved history.UsageState
	for time.Now().Before(deadline) {
		rec, _ := store.Get("s1")
		saved = history.UsageState{}
		_ = json.Unmarshal(rec.Usage, &saved)
		if saved.ContextWindow == upstreamWindow {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := srv.usageSnapshotForSession("s1")
	if st == nil || st.ContextWindow != upstreamWindow || st.ContextTokens != 42000 {
		t.Fatalf("网关列表查到的窗口未回填: %+v", st)
	}
	if saved.ContextWindow != upstreamWindow {
		t.Fatalf("回填后的窗口未落盘: %+v", saved)
	}

	// 缓存命中：下一次再触发 fill 不应再去打上游 HTTP。
	before := hits.Load()
	srv.fillUsageWindow("s1", &st.ContextWindow)
	time.Sleep(50 * time.Millisecond)
	if after := hits.Load(); after != before {
		t.Fatalf("缓存有效期内不应重复请求模型列表: before=%d after=%d", before, after)
	}
}

func TestUsageProjectionWindowDefaultFallbackWhenGatewayHasNoWindow(t *testing.T) {
	// 网关 /v1/models 里没给这个模型报 context_length：拉不到时也要用 1M 兜底分母，不等 result。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"kimi-flash"}]}`)
	}))
	defer upstream.Close()

	srv, _ := newTestServer(t, "")
	store := withConversationStore(t, srv)
	configureWindowProvider(t, srv, upstream.URL, "kimi-flash", 0)
	if err := store.Touch("s1", "/w"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateMeta("s1", "relay", "kimi-flash", ""); err != nil {
		t.Fatal(err)
	}

	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(
		`{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":20000,"output_tokens":1}}}`, ""), time.Unix(100, 0))
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(
		`{"type":"message_delta","usage":{"output_tokens":10}}`, ""), time.Unix(101, 0))
	srv.ObserveCLIFrame("s1", "stream_event", usageStreamFrame(`{"type":"message_stop"}`, ""), time.Unix(102, 0))

	rec, _ := store.Get("s1")
	var saved history.UsageState
	if err := json.Unmarshal(rec.Usage, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ContextWindow != defaultContextWindow || saved.ContextTokens != 20000 {
		t.Fatalf("拉不到网关窗口时也应立即带默认 1M 分母: %+v", saved)
	}
	// 再触发一次 fill：已知窗口兜底后也不该把默认 1M 留在 result 之前的快照里变成 0。
	st := srv.hostUsageState("s1", nil, rec.Usage)
	if st == nil || st.ContextWindow != defaultContextWindow {
		t.Fatalf("hostUsageState 兜底窗口不对: %+v", st)
	}
}
