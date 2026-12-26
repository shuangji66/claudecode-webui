package manager

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ccweb/backend/internal/config"
)

func TestForkFailureRemovesClonedTranscript(t *testing.T) {
	cwd := t.TempDir()
	histDir := filepath.Join(t.TempDir(), "projects")
	proj := filepath.Join(histDir, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	oldID := "11111111-2222-4333-8444-555555555555"
	if err := os.WriteFile(filepath.Join(proj, oldID+".jsonl"),
		[]byte(`{"type":"user","sessionId":"`+oldID+`","message":{"role":"user","content":"hi"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	m := New(config.Config{HistoryDir: histDir}, func() (string, error) { return fakeBin, nil }, nil, nil)
	// 占满 spawning 让 createWith 在克隆之后立即返回 ErrTooMany。
	m.mu.Lock()
	m.spawning = m.maxSessions()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.spawning = 0
		m.mu.Unlock()
	}()

	_, err := m.ForkWithModel(oldID, cwd, ModelRef{}, "", "", 0)
	if !errors.Is(err, ErrTooMany) {
		t.Fatalf("expected ErrTooMany from post-clone createWith, got %v", err)
	}
	entries, rerr := os.ReadDir(proj)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, e := range entries {
		if e.Name() != oldID+".jsonl" {
			t.Fatalf("failed fork left transcript file behind: %s", e.Name())
		}
	}
}
