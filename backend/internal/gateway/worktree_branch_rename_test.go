package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ccweb/backend/internal/conversation"
	"ccweb/backend/internal/settings"
)

func TestCreateSessionWorktreeAutoBranchUsesSessionPrefix(t *testing.T) {
	srv, mgr := newTestServer(t, "")
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", "."}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if _, err := srv.d.Workspaces.Add(repo); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]any{"cwd": repo, "worktree": map[string]any{"branch": "", "from": "refs/heads/main"}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/session", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String())
	}
	var info struct {
		ID  string `json:"id"`
		Cwd string `json:"cwd"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	// 会话 id 被预生成，worktree 分支名应为 ccweb/<id 前 8 位>。
	if len(info.ID) < 8 || len(mgr.fresh) != 1 || mgr.fresh[0] != info.ID {
		t.Fatalf("expected preallocated id via StartFreshWithModel, info=%+v fresh=%v", info, mgr.fresh)
	}
	srv.worktreeMu.Lock()
	wt := srv.pendingWorktrees[info.ID]
	srv.worktreeMu.Unlock()
	if wt == nil || wt.Branch != "ccweb/"+info.ID[:8] || !wt.Auto {
		t.Fatalf("pending worktree = %+v", wt)
	}
}

func TestMaybeSemanticWorktreeBranchRenamesOnceAndKeepsManual(t *testing.T) {
	var slugCalls int32
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&slugCalls, 1)
		_, _ = io.ReadAll(r.Body)
		w.Write([]byte(`{"content":[{"type":"text","text":"fix-login-retry"}],"stop_reason":"end_turn"}`))
	}))
	defer modelSrv.Close()

	srv, _ := newTestServer(t, "")
	if _, err := srv.d.Settings.Apply(settings.Patch{
		Providers: &[]settings.ProviderPatch{{
			ID: "p", Name: "P", BaseURL: modelSrv.URL, APIKey: "k", Models: []string{"m"},
		}},
		Selected: &settings.Selection{Provider: "p", Model: "m"},
	}); err != nil {
		t.Fatal(err)
	}
	conv, err := conversation.Open(filepath.Join(t.TempDir(), "conversations.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv.d.Conversations = conv

	repo := t.TempDir()
	gitRun := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	gitRun("init", "-q", "-b", "main", ".")
	gitRun("config", "user.email", "t@t")
	gitRun("config", "user.name", "t")
	gitRun("commit", "-q", "--allow-empty", "-m", "init")
	gitRun("worktree", "add", "-q", "-b", "ccweb/15b93e8a", filepath.Join(repo, ".claude", "worktrees", "ccweb-15b93e8a"))
	wtPath := filepath.Join(repo, ".claude", "worktrees", "ccweb-15b93e8a")

	// 1) Auto=true 且 cwd 在 worktree 内：改名成功，且不改路径、Auto 清 false。
	sid := "11111111-1111-1111-1111-111111111111"
	if err := conv.Touch(sid, wtPath); err != nil {
		t.Fatal(err)
	}
	_ = conv.SetCwd(sid, wtPath)
	_ = conv.SetWorktree(sid, &conversation.WorktreeRecord{
		Path: wtPath, Branch: "ccweb/15b93e8a", SourceCwd: repo, Auto: true,
	})
	srv.maybeSemanticWorktreeBranch(sid, "修复登录重试", "登录一直转圈")
	rec, _ := conv.Get(sid)
	if rec.Worktree == nil || rec.Worktree.Branch != "ccweb/fix-login-retry" || rec.Worktree.Auto {
		t.Fatalf("branch not renamed: %+v", rec.Worktree)
	}
	if filepath.Clean(rec.Cwd) != filepath.Clean(wtPath) {
		t.Fatalf("Record.Cwd changed: %s", rec.Cwd)
	}
	// 目录里的分支确实换了，目录本身还在。
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree dir missing: %v", err)
	}
	out, _ := exec.Command("git", "-C", wtPath, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if strings.TrimSpace(string(out)) != "ccweb/fix-login-retry" {
		t.Fatalf("git branch = %s", string(out))
	}

	// 2) Auto 已清 false：不再改第二次。
	srv.maybeSemanticWorktreeBranch(sid, "另一个标题", "别的请求")
	_ = rec
	rec, _ = conv.Get(sid)
	if rec.Worktree.Branch != "ccweb/fix-login-retry" || atomic.LoadInt32(&slugCalls) != 1 {
		t.Fatalf("renamed twice or extra model call: %+v calls=%d", rec.Worktree, slugCalls)
	}

	// 3) 用户手填分支名（Auto=false）：绝不动。
	sid2 := "22222222-2222-2222-2222-222222222222"
	gitRun("worktree", "add", "-q", "-b", "feat/custom-topic", filepath.Join(repo, ".claude", "worktrees", "custom"))
	wtPath2 := filepath.Join(repo, ".claude", "worktrees", "custom")
	_ = conv.Touch(sid2, wtPath2)
	_ = conv.SetCwd(sid2, wtPath2)
	_ = conv.SetWorktree(sid2, &conversation.WorktreeRecord{
		Path: wtPath2, Branch: "feat/custom-topic", SourceCwd: repo, Auto: false,
	})
	srv.maybeSemanticWorktreeBranch(sid2, "修复别的问题", "修 bug")
	rec2, _ := conv.Get(sid2)
	if rec2.Worktree.Branch != "feat/custom-topic" {
		t.Fatalf("manual branch was renamed: %+v", rec2.Worktree)
	}

	// 4) Auto=true 但会话已 ExitWorktree 离开：不改。
	sid3 := "33333333-3333-3333-3333-333333333333"
	gitRun("worktree", "add", "-q", "-b", "ccweb/abcd1234", filepath.Join(repo, ".claude", "worktrees", "ccweb-abcd1234"))
	wtPath3 := filepath.Join(repo, ".claude", "worktrees", "ccweb-abcd1234")
	_ = conv.Touch(sid3, repo)
	_ = conv.SetCwd(sid3, repo)
	_ = conv.SetWorktree(sid3, &conversation.WorktreeRecord{
		Path: wtPath3, Branch: "ccweb/abcd1234", SourceCwd: repo, Auto: true,
	})
	srv.maybeSemanticWorktreeBranch(sid3, "修复问题", "修 bug")
	time.Sleep(50 * time.Millisecond)
	rec3, _ := conv.Get(sid3)
	if rec3.Worktree.Branch != "ccweb/abcd1234" {
		t.Fatalf("renamed after leaving worktree: %+v", rec3.Worktree)
	}
}

func TestManualBranchRenameScopedToSameRepo(t *testing.T) {
	srv, _ := newTestServer(t, "")
	conv, err := conversation.Open(filepath.Join(t.TempDir(), "conversations.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv.d.Conversations = conv

	mkRepoWt := func(dir, branch string) (string, string) {
		wt := filepath.Join(dir, ".claude", "worktrees", branch)
		for _, args := range [][]string{
			{"init", "-q", "-b", "main", "."}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
			{"commit", "-q", "--allow-empty", "-m", "init"}, {"worktree", "add", "-q", "-b", branch, wt},
		} {
			c := exec.Command("git", args...)
			c.Dir = dir
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		return wt, filepath.Join(dir, ".git")
	}
	wtA, gitA := mkRepoWt(t.TempDir(), "ccweb/topic-a")
	wtB, _ := mkRepoWt(t.TempDir(), "ccweb/topic-a")
	_ = conv.Touch("a", wtA)
	_ = conv.SetWorktree("a", &conversation.WorktreeRecord{Path: wtA, Branch: "ccweb/topic-a", SourceCwd: filepath.Dir(gitA), Auto: true})
	_ = conv.Touch("b", wtB)
	_ = conv.SetWorktree("b", &conversation.WorktreeRecord{Path: wtB, Branch: "ccweb/topic-a", SourceCwd: wtB, Auto: true})

	if err := exec.Command("git", "-C", wtA, "branch", "-m", "ccweb/topic-a", "ccweb/renamed-a").Run(); err != nil {
		t.Fatal(err)
	}
	srv.noteManualBranchRename(wtA, "ccweb/topic-a", "ccweb/renamed-a")

	recA, _ := conv.Get("a")
	recB, _ := conv.Get("b")
	if recA.Worktree.Branch != "ccweb/renamed-a" || recA.Worktree.Auto {
		t.Fatalf("repo A not updated: %+v", recA.Worktree)
	}
	if recB.Worktree.Branch != "ccweb/topic-a" || !recB.Worktree.Auto {
		t.Fatalf("repo B wrongly modified: %+v", recB.Worktree)
	}
}
