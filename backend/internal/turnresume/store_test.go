package turnresume

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreRestartOnlyCarriesBusyMarkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "running_turns.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// a：回合跑完回到 ready（正常/上游错/手动中断），标记被清掉。
	if err := s.MarkBusy("a", "/w/a", now); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear("a"); err != nil {
		t.Fatal(err)
	}
	// b：跑到一半进程没了（closed 没有调 Clear），标记留在盘上。
	if err := s.MarkBusy("b", "/w/b", now); err != nil {
		t.Fatal(err)
	}

	next, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := next.Interrupteds()
	if len(got) != 1 || got[0].ID != "b" || got[0].Cwd != "/w/b" {
		t.Fatalf("Interrupteds = %+v, want 只剩 b", got)
	}

	// 磁盘上的旧 running 已被清掉：如果 next 这次启动干净退出（没记任何新 busy），
	// 第三次启动不应再报 b；如果 b 又在本次运行中开跑（MarkBusy），它也不该留在候选里。
	if err := next.MarkBusy("b", "/w/b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if next.HasInterrupted("b") {
		t.Fatal("候选会话在本次运行开跑后应从待决定列表移除")
	}

	third, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := third.Interrupteds(); len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("b 在本次运行重新进入 busy 后崩溃，下次仍应报 b：%+v", got)
	}

	fourth, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(fourth.Interrupteds()) != 0 {
		t.Fatalf("未被打断的干净运行不该残留候选：%+v", fourth.Interrupteds())
	}
}

func TestStoreDismissAndRekey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "running_turns.json")
	s, _ := Open(path)
	now := time.Now()
	_ = s.MarkBusy("old", "/w", now)
	_ = s.MarkBusy("other", "/w", now)

	// 未重启前 dismiss 只影响下次候选；重启后生效。
	s.Dismiss([]string{"other"})
	s2, _ := Open(path)
	if len(s2.Interrupteds()) != 2 {
		// Open 读的是磁盘 running（MarkBusy 写的两份都在），本次 dismiss 的是内存快照。
		t.Fatalf("dismiss 不应删磁盘 running 标记：%+v", s2.Interrupteds())
	}

	s2.Dismiss([]string{"other"})
	if s2.HasInterrupted("other") || !s2.HasInterrupted("old") {
		t.Fatalf("Dismiss(ids) 只应去掉指定 id")
	}
	s2.Dismiss(nil)
	if len(s2.Interrupteds()) != 0 {
		t.Fatalf("Dismiss(nil) 应清空候选")
	}

	// Rekey：候选与运行标记一起搬家，不重复保留旧 id。
	s3, _ := Open(path)
	_ = s3.MarkBusy("k1", "/w", time.Now())
	_ = s3.Rekey("k1", "k2")
	s4, _ := Open(path)
	ids := []string{}
	for _, it := range s4.Interrupteds() {
		ids = append(ids, it.ID)
	}
	hasK1, hasK2 := false, false
	for _, id := range ids {
		if id == "k1" {
			hasK1 = true
		}
		if id == "k2" {
			hasK2 = true
		}
	}
	if hasK1 || !hasK2 {
		t.Fatalf("Rekey 后应只有 k2：%v", ids)
	}
}

func TestStoreCorruptFileStartsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "running_turns.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.MarkBusy("a", "/w", time.Now())
	// 写坏文件
	if err := os.WriteFile(path, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil || len(s2.Interrupteds()) != 0 {
		t.Fatalf("坏文件应静默降级为空存储：s=%v err=%v", s2, err)
	}
}
