package history

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadUsageStateExcludesSubagentRows(t *testing.T) {
	dir := t.TempDir()
	sid := "11111111-2222-4333-8444-555555555555"
	proj := filepath.Join(dir, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"assistant","isSidechain":false,"timestamp":"2026-01-01T00:00:01Z","message":{"id":"m-main","usage":{"input_tokens":100,"cache_read_input_tokens":900,"output_tokens":50}}}` + "\n" +
		`{"type":"assistant","isSidechain":true,"timestamp":"2026-01-01T00:00:02Z","message":{"id":"m-sub1","usage":{"input_tokens":5000,"cache_read_input_tokens":50000,"output_tokens":2000}}}` + "\n" +
		`{"type":"assistant","parent_tool_use_id":"toolu_1","timestamp":"2026-01-01T00:00:03Z","message":{"id":"m-sub2","usage":{"input_tokens":7000,"cache_read_input_tokens":60000,"output_tokens":3000}}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	st, _, err := LoadUsageState(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	if st == nil {
		t.Fatal("expected usage state")
	}
	if st.ContextTokens != 1000 || st.SessionInputTokens != 1000 || st.SessionOutputTokens != 50 {
		t.Fatalf("subagent rows leaked into main usage: %+v", st)
	}
}
