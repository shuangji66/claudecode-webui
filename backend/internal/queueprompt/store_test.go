package queueprompt

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestQueuePersistAndReorder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "queued_prompts.json")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue("s1", Item{ID: "q1", Text: "第一条"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue("s1", Item{ID: "q2", Text: "第二条"}); err != nil {
		t.Fatal(err)
	}
	// 编辑保持位置
	items, err := s.Update("s1", "q1", "改过的第一条", nil)
	if err != nil || items[0].Text != "改过的第一条" {
		t.Fatalf("Update = %v, %v", items, err)
	}
	// 重开磁盘仍在
	re, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	items = re.List("s1")
	if len(items) != 2 || items[0].Text != "改过的第一条" || items[0].Attachments == nil {
		t.Fatalf("重开后队列不对: %+v", items)
	}
	head, ok, err := re.PopHead("s1")
	if err != nil || !ok || head.ID != "q1" {
		t.Fatalf("PopHead = %+v %v %v", head, ok, err)
	}
	if err := re.PushHead("s1", head); err != nil {
		t.Fatal(err)
	}
	if got := re.List("s1"); len(got) != 2 || got[0].ID != "q1" {
		t.Fatalf("PushHead 后顺序不对: %+v", got)
	}
	// 清空正文与附件等于删掉
	if got, err := re.Update("s1", "q2", "  ", nil); err != nil || len(got) != 1 || got[0].ID != "q1" {
		t.Fatalf("清空删除失败: %+v %v", got, err)
	}
}

func TestQueueLimitsAndRekey(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "q.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxItems; i++ {
		if _, err := s.Enqueue("old", Item{ID: string(rune('a' + i)), Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Enqueue("old", Item{ID: "overflow", Text: "x"}); !errors.Is(err, ErrFull) {
		t.Fatalf("满队列应返回 ErrFull，得到 %v", err)
	}
	if err := s.Rekey("old", "new"); err != nil {
		t.Fatal(err)
	}
	if len(s.List("old")) != 0 || len(s.List("new")) != MaxItems {
		t.Fatalf("Rekey 结果不对: old=%d new=%d", len(s.List("old")), len(s.List("new")))
	}
	if err := s.Clear("new"); err != nil || len(s.List("new")) != 0 {
		t.Fatalf("Clear 失败: %v", err)
	}
}
