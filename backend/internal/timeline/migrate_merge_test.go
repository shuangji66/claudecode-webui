package timeline

import (
	"os"
	"testing"
)

func TestMigrateMergesWhenTargetAlreadyCreated(t *testing.T) {
	dir := t.TempDir()
	from, to := "conv-old-1", "conv-new-1"
	// 旧 id 上已有两棵树（A、B，active=B）
	if err := Save(dir, from, State{
		Trees:        []Tree{{ID: "tA", Title: "A", Tasks: []Task{{ID: "a1", Title: "x"}}}, {ID: "tB", Title: "B"}},
		ActiveTreeID: "tB",
		UpdatedAt:    200,
	}); err != nil {
		t.Fatal(err)
	}
	// 迁移还没执行，MCP 子进程已顺着 superseded_by 往新 id 写了一棵 C
	if err := Save(dir, to, State{
		Trees:        []Tree{{ID: "tC", Title: "C"}},
		ActiveTreeID: "tC",
		UpdatedAt:    100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(dir, from, to); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, to)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, tr := range got.Trees {
		ids[tr.ID] = true
	}
	if !ids["tA"] || !ids["tB"] || !ids["tC"] || len(got.Trees) != 3 {
		t.Fatalf("expected merged trees A/B/C, got %+v", ids)
	}
	if got.ActiveTreeID != "tB" {
		t.Fatalf("expected newer old ActiveTreeID tB preserved, got %q", got.ActiveTreeID)
	}
	if _, err := os.Stat(FilePath(dir, from)); !os.IsNotExist(err) {
		t.Fatalf("old file should be removed after migration, stat err=%v", err)
	}
}
