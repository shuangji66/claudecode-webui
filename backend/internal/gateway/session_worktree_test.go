package gateway

import (
	"ccweb/backend/internal/agent/protocol"
	"testing"
)

func TestWorktreeCwdOfEnterAndExit(t *testing.T) {
	// EnterWorktree 结果
	enterRaw := []byte(`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]},"tool_use_result":{"worktreePath":"/tmp/wt1","worktreeBranch":"feat","message":"Entered"}}`)
	// ExitWorktree 结果同时带 worktreePath（原工作树）与 restoredCwd（源目录）：
	// 必须取 restoredCwd，绝不能误取 worktreePath 留在工作树里。
	exitRaw := []byte(`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]},"tool_use_result":{"worktreePath":"/tmp/wt1","restoredCwd":"/tmp/repo"}}`)
	errRaw := []byte(`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":"fail"}]},"tool_use_result":{"worktreePath":"/tmp/wt2"}}`)

	got, ok := protocol.WorktreeCwdOf(enterRaw)
	if !ok || got != "/tmp/wt1" {
		t.Fatalf("enter = %q ok=%v", got, ok)
	}
	got, ok = protocol.WorktreeCwdOf(exitRaw)
	if !ok || got != "/tmp/repo" {
		t.Fatalf("exit = %q ok=%v (want /tmp/repo)", got, ok)
	}
	if _, ok := protocol.WorktreeCwdOf(errRaw); ok {
		t.Fatal("is_error 的工具结果不应更新 cwd")
	}
}
