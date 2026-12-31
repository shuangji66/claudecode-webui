// 游标来源不明时**不推回聊天**（issue #21）。
//
// 回归点：
//   - 投递时网关没取到游标（读转录失败）：那一轮不记待回复，轮末不回；
//   - 崩溃重启恢复：升级前写下的零游标（没有 since_known）分不出「新对话首轮确实是 0」
//     与「当时没取到游标」，宁可丢弃也不从第 0 行回扫（那会重发历史附件）；
//   - 首轮的可信零游标（since_known=true）仍然照常补发。
package bot

import (
	"path/filepath"
	"testing"
	"time"
)

// 投递时游标未知：不记待回复、轮末也不回。
func TestInboundWithUnknownCursorSkipsReply(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "bots.json"))
	if _, err := s.Add(Bot{
		ID: "b1", Platform: PlatformDingtalk, Label: "运维", AppID: "a", Secret: "s", Enabled: true,
		Defaults: BotDefaults{Workspace: "/w/proj"},
	}); err != nil {
		t.Fatal(err)
	}
	fa := &fakeAdapter{runC: make(chan struct{}, 1)}
	registerAdapter(PlatformDingtalk, fa)
	defer registerAdapter(PlatformDingtalk, dingtalkAdapter{})

	deliver := &fakeDeliverer{onDeliver: func(req DeliverRequest) (DeliverResult, error) {
		return DeliverResult{SessionID: "conv-1", ConversationID: "conv-1", SinceUnknown: true}, nil
	}}
	sup := NewSupervisor(s, deliver, "hist", nil)
	sup.UseAnswerProvider(AnswerProvider{After: func(string, string, int) (string, error) {
		t.Error("游标未知时不该去读答案（会从第 0 行回扫）")
		return "", nil
	}})
	b, _ := s.Get("b1")
	sup.handleInbound(b, Inbound{ChatID: "c1", Kind: "group", MsgID: "m1", Text: "看下磁盘"})

	if sup.PendingReplies() != 0 {
		t.Fatalf("游标未知不该记待回复，实际 %d", sup.PendingReplies())
	}
	if got := s.ListPendingDeliveries(); len(got) != 0 {
		t.Fatalf("游标未知不该落盘待回复记录: %+v", got)
	}
	// 即便有人误触发轮末，也不会回出任何东西。
	sup.OnSessionTurnEnd("conv-1")
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.sent) != 0 {
		t.Fatalf("不该发任何消息: %v", fa.sent)
	}
}

// Web 端 / 定时任务的显式版：sinceKnown=false 时不记推送。
func TestPushTurnEndKnownSkipsUnknownCursor(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "bots.json"))
	b, err := s.Add(Bot{ID: "b1", Platform: PlatformQQ, Label: "QQ", AppID: "a", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bind(b.ID, Binding{ChatID: "chat-1", Kind: "single", ConversationID: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	sup := NewSupervisor(s, &fakeDeliverer{}, "", nil)
	if sup.PushTurnEndKnown("conv-1", 0, false) {
		t.Fatal("游标未知时不该记推送")
	}
	if sup.PendingReplies() != 0 {
		t.Fatalf("不该有待回复记录: %d", sup.PendingReplies())
	}
	if !sup.PushTurnEndKnown("conv-1", 0, true) {
		t.Fatal("可信的零游标（新对话首轮）应当照记")
	}
}

// 恢复：升级前的老记录（零游标、没有 since_known）丢弃不补发；可信的零游标照常补发。
func TestRecoveryDropsLegacyZeroCursor(t *testing.T) {
	origPoll := botRecoveryPoll
	botRecoveryPoll = 10 * time.Millisecond
	t.Cleanup(func() { botRecoveryPoll = origPoll })

	s, _ := Open(filepath.Join(t.TempDir(), "bots.json"))
	if _, err := s.Add(Bot{
		ID: "b1", Platform: PlatformDingtalk, Label: "运维", AppID: "a", Secret: "s", Enabled: true,
		Defaults: BotDefaults{Workspace: "/w/proj"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bind("b1", Binding{ChatID: "c1", Kind: "group", Workspace: "/w/proj", ConversationID: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	// 老记录：Since=0 且没有 since_known（升级前写下的）。
	legacy := s.PutPendingDelivery(PendingDelivery{
		BotID: "b1", ChatID: "c1", Kind: "group", ConversationID: "conv-1", SessionID: "conv-1",
		Since: 0, At: time.Now(),
	})
	fa := &fakeAdapter{runC: make(chan struct{}, 1)}
	registerAdapter(PlatformDingtalk, fa)
	defer registerAdapter(PlatformDingtalk, dingtalkAdapter{})

	sup := NewSupervisor(s, &fakeDeliverer{}, "hist", nil)
	sup.UseAnswerProvider(AnswerProvider{After: func(string, string, int) (string, error) {
		t.Error("来源不明的零游标不该去读答案（会重发历史附件）")
		return "", nil
	}})
	sup.Start()
	waitUntil(t, func() bool { return !s.HasPendingDelivery(legacy.ID) }, "老零游标记录被丢弃")
	sup.Stop()
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.sent) != 0 {
		t.Fatalf("不该补发任何消息: %v", fa.sent)
	}
}
