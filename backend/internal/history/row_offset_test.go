package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTranscriptRowsSkipOversizedLineKeepingPhysicalIndex(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	sid := "aaaaaaaa-1111-4222-8333-444444444444"
	bigData := strings.Repeat("A", 9<<20)
	lines := `{"type":"user","uuid":"u1","cwd":"/tmp/w","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"第一问"}}` + "\n" +
		`{"type":"user","uuid":"big1","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + bigData + `"}}]}]}}` + "\n" +
		`{"type":"assistant","uuid":"a2","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"第二答"}]}}` + "\n" +
		`{"type":"user","uuid":"u3","timestamp":"2026-01-01T00:00:03Z","message":{"role":"user","content":"第三问"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	tr, err := LoadTranscriptPage(dir, sid, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// 物理行号应为 0, 2, 3（第 1 行超限被丢弃但仍占物理行号 1）。
	want := []int{0, 2, 3}
	if len(tr.Rows) != len(want) {
		t.Fatalf("Rows = %v, want %v", tr.Rows, want)
	}
	for i := range want {
		if tr.Rows[i] != want[i] {
			t.Fatalf("Rows = %v, want %v", tr.Rows, want)
		}
	}
	located, err := LocateRows(dir, sid, []string{"a2", "u3"})
	if err != nil {
		t.Fatal(err)
	}
	if located["a2"] != 2 || located["u3"] != 3 {
		t.Fatalf("LocateRows = %v, want a2=2 u3=3", located)
	}
}
