// 转录游标（投递前记的行数）在三种情况下的取值：
//
//	读到转录（含 ErrNoAnswer）→ 行数可用；
//	转录还不存在           → 新对话首轮，确实是 0；
//	读失败（IO 错）        → 未知，不能回落到 0（那会从第一行回扫）。
//
// 回归的是 issue #21：上一轮只交付文件、没有正文时 ErrNoAnswer 把已读行数丢了，
// 下一轮游标回到 0，历史 present_files 附件被重发一遍。
package gateway

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAnswerTailForKeepsLinesOnNoAnswer(t *testing.T) {
	f := newBotServer(t)
	id := "aaaaaaaa-1111-4222-8333-444444444444"
	// 上一轮只声明了交付文件、没有 assistant 正文：LoadAnswerAfter 报 ErrNoAnswer，
	// 但行数已经数出来了（2 行），必须保留。
	writePresentFilesTranscript(t, f.srv.d.HistoryDir, id, []map[string]any{
		{"type": "user", "message": map[string]any{"role": "user", "content": "生成一份报告"}},
		{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{
			{"type": "tool_use", "id": "t1", "name": "mcp__ccweb__present_files", "input": map[string]any{
				"files": []map[string]any{{"path": "报告.pdf"}},
			}},
		}}},
	})
	lines, known := f.srv.answerTailFor(id)
	if !known {
		t.Fatal("ErrNoAnswer 时游标仍应是可信的（行数算得出来）")
	}
	if lines != 2 {
		t.Fatalf("游标 = %d，应为 2（ErrNoAnswer 不能把已读行数丢掉）", lines)
	}
}

func TestAnswerTailForUnknownWhenTranscriptUnreadable(t *testing.T) {
	f := newBotServer(t)
	// 把 HistoryDir 指到一个**文件**上：os.ReadDir 返回 ENOTDIR（不是 IsNotExist），
	// 走「读失败」分支——游标必须标记为未知，而不是 0。
	bad := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(bad, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.srv.d.HistoryDir = bad
	if lines, known := f.srv.answerTailFor("aaaaaaaa-1111-4222-8333-444444444444"); known || lines != 0 {
		t.Fatalf("读失败应报未知游标，得到 lines=%d known=%v", lines, known)
	}
}

func TestAnswerTailForMissingTranscriptIsKnownZero(t *testing.T) {
	f := newBotServer(t)
	// 转录还不存在 = 新对话首轮：游标确实是 0，必须可用（否则首轮永远不推回聊天）。
	if lines, known := f.srv.answerTailFor("aaaaaaaa-1111-4222-8333-444444444444"); !known || lines != 0 {
		t.Fatalf("转录不存在应是可信的 0 游标，得到 lines=%d known=%v", lines, known)
	}
}
