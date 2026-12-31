package main

import (
	"os"
	"strings"
	"testing"
)

// TestQueuePromptDeliveryWiredInMain 锁住「待发送队列投递」在 manager 事件回调里的装配：
// 2027-01-01 曾漏挂 `srv.ObserveQueuePrompts(sid, ev)`，导致消息持久化进 queued_prompts.json
// 但没有任何代码在轮末触发投递。这里直接检查装配源码，防止再被脚本替换或重构静默删掉。
func TestQueuePromptDeliveryWiredInMain(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "srv.ObserveQueuePrompts(sid, ev)") {
		t.Fatal("main.go 的会话事件回调必须调用 srv.ObserveQueuePrompts(sid, ev)，否则待发送队列永远不会被投递")
	}
	if !strings.Contains(src, "srv.NoteQueueReplaced(from, to)") {
		t.Fatal("main.go 的 session.replaced 分支必须调用 srv.NoteQueueReplaced 迁移队列")
	}
}
