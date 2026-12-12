package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ccweb/backend/internal/agent/manager"
	"ccweb/backend/internal/claudebin"
)

// 版本维护的四条路由：favorite / maintenance·config / maintenance·now / rollback。
//
// 这些测试回答的是「门开没开、参数校验在不在、编排顺序对不对」；
// 「该切谁、该删谁」的判据在 claudebin 的纯函数测试里逐条验过，这里不重复。

func deployWith(t *testing.T, st claudebin.Status) (*Server, *fakeDeploy) {
	t.Helper()
	f := &fakeDeploy{status: st}
	srv := withDeploy(t, f)
	return srv, f
}

func doJSON(srv *Server, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, authedRequest(method, path, body))
	return rec
}

func TestClaudeFavoriteToggles(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed: []claudebin.Version{{Version: "2.1.341"}, {Version: "2.1.346"}},
		Active:    "2.1.346",
	})
	rec := doJSON(srv, http.MethodPost, "/api/claude/favorite", `{"version":"2.1.341","favorite":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("收藏应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.favorites) != 1 || f.favorites[0] != "2.1.341" {
		t.Fatalf("收藏没生效: %v", f.favorites)
	}
	// 返回体是完整状态：前端拿到就能重画，不用再请求一次。
	if !strings.Contains(rec.Body.String(), `"favorites":["2.1.341"]`) {
		t.Fatalf("返回体应带 favorites，实际 %s", rec.Body.String())
	}

	rec = doJSON(srv, http.MethodPost, "/api/claude/favorite", `{"version":"2.1.341","favorite":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("取消收藏应 200，实际 %d", rec.Code)
	}
	if len(f.status.Favorites) != 0 {
		t.Fatalf("取消收藏后应为空: %v", f.status.Favorites)
	}
}

func TestClaudeMaintenanceConfigValidatesKeep(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{Active: "2.1.346"})
	// 越界值必须 400，而不是被后端偷偷夹成默认值——那样界面显示的值和实际不符。
	rec := doJSON(srv, http.MethodPost, "/api/claude/maintenance/config", `{"keep_versions":1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("keep=1 应 400，实际 %d", rec.Code)
	}
	rec = doJSON(srv, http.MethodPost, "/api/claude/maintenance/config", `{"keep_versions":11}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("keep=11 应 400，实际 %d", rec.Code)
	}
	rec = doJSON(srv, http.MethodPost, "/api/claude/maintenance/config", `{"auto_switch":false,"keep_versions":5}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("合法配置应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if f.keepSet != 5 || f.autoSwitchSet == nil || *f.autoSwitchSet {
		t.Fatalf("配置没落到实现层: keep=%d auto=%v", f.keepSet, f.autoSwitchSet)
	}
}

// 自动切换关着时不切；开着且最新已装时才切。两条都是编排层的判据。
func TestClaudeMaintenanceSwitchRespectsAutoSwitch(t *testing.T) {
	base := claudebin.Status{
		Installed:    []claudebin.Version{{Version: "2.1.341"}, {Version: "2.1.346"}},
		Active:       "2.1.341",
		Latest:       "2.1.346",
		KeepVersions: 3,
	}

	srv, f := deployWith(t, base)
	f.status.AutoSwitch = false
	if rec := doJSON(srv, http.MethodPost, "/api/claude/maintenance/now", ""); rec.Code != http.StatusOK {
		t.Fatalf("维护应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.activated) != 0 {
		t.Fatalf("自动切换关闭时不该切，实际切了 %v", f.activated)
	}

	srv2, f2 := deployWith(t, base)
	f2.status.AutoSwitch = true
	if rec := doJSON(srv2, http.MethodPost, "/api/claude/maintenance/now", ""); rec.Code != http.StatusOK {
		t.Fatalf("维护应 200，实际 %d", rec.Code)
	}
	if len(f2.activated) != 1 || f2.activated[0] != "2.1.346" {
		t.Fatalf("应切到最新 2.1.346，实际 %v", f2.activated)
	}
	// 切换前必须先把旧版本记成回滚靶子——顺序反了，回滚就没靶子。
	if len(f2.prevSet) != 1 || f2.prevSet[0] != "2.1.341" {
		t.Fatalf("应把 2.1.341 记成 previous_active，实际 %v", f2.prevSet)
	}
	if f2.maintenanceSaved != 1 {
		t.Fatalf("应落一份维护账，实际 %d", f2.maintenanceSaved)
	}
}

// 回滚：切回 previous_active，并把当前生效版本记成新的靶子（可来回滚）。
func TestClaudeRollbackSwapsPrevious(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed:      []claudebin.Version{{Version: "2.1.341"}, {Version: "2.1.346"}},
		Active:         "2.1.346",
		PreviousActive: "2.1.341",
	})
	rec := doJSON(srv, http.MethodPost, "/api/claude/rollback", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("回滚应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.activated) != 1 || f.activated[0] != "2.1.341" {
		t.Fatalf("应切回 2.1.341，实际 %v", f.activated)
	}
	if len(f.prevSet) != 1 || f.prevSet[0] != "2.1.346" {
		t.Fatalf("应把 2.1.346 记成新的靶子，实际 %v", f.prevSet)
	}
}

func TestClaudeRollbackWithoutTarget(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed: []claudebin.Version{{Version: "2.1.346"}},
		Active:    "2.1.346",
	})
	rec := doJSON(srv, http.MethodPost, "/api/claude/rollback", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("没有靶子应 409，实际 %d", rec.Code)
	}
	if len(f.activated) != 0 {
		t.Fatalf("没有靶子时不该切任何版本，实际 %v", f.activated)
	}

	// 靶子指向一个已经不存在的版本：同样 409，不猜、不降级。
	srv2, f2 := deployWith(t, claudebin.Status{
		Installed:      []claudebin.Version{{Version: "2.1.346"}},
		Active:         "2.1.346",
		PreviousActive: "2.1.300",
	})
	rec = doJSON(srv2, http.MethodPost, "/api/claude/rollback", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("靶子不存在应 409，实际 %d", rec.Code)
	}
	if len(f2.activated) != 0 {
		t.Fatalf("靶子不存在时不该切，实际 %v", f2.activated)
	}
}

// 有回合在跑时不切换：这是「无对话时自动切换」那句承诺的落地判据。
// 清理仍然照做——新会话只取当前生效版本，清理不依赖空闲。
func TestClaudeMaintenanceSkipsSwitchWhileBusy(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed:    []claudebin.Version{{Version: "2.1.341"}, {Version: "2.1.346"}},
		Active:       "2.1.341",
		Latest:       "2.1.346",
		AutoSwitch:   true,
		KeepVersions: 3,
	})
	mgr := srv.d.Manager.(*fakeMgr)
	mgr.listed = []manager.Info{{ID: "sess-1", State: "busy"}}

	if rec := doJSON(srv, http.MethodPost, "/api/claude/maintenance/now", ""); rec.Code != http.StatusOK {
		t.Fatalf("维护应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.activated) != 0 {
		t.Fatalf("有回合在跑时不该切换，实际切了 %v", f.activated)
	}
	if f.pruneCalls == 0 {
		t.Fatal("忙碌时清理仍应执行")
	}

	// 回合结束后才切。
	mgr.listed = []manager.Info{{ID: "sess-1", State: "ready"}}
	srv2, f2 := deployWith(t, f.status)
	f2.status.AutoSwitch = true
	f2.status.KeepVersions = 3
	if rec := doJSON(srv2, http.MethodPost, "/api/claude/maintenance/now", ""); rec.Code != http.StatusOK {
		t.Fatalf("维护应 200，实际 %d", rec.Code)
	}
	// ready 的会话仍在跑，但那一轮没有回合在跑：可以切。
	if len(f2.activated) != 1 || f2.activated[0] != "2.1.346" {
		t.Fatalf("回合结束后应切到 2.1.346，实际 %v", f2.activated)
	}
}

// 维护账里的 reason 不能重复：切换一步的 plan.Reason 已经带「清理 X」，
// 收尾处再拼一遍就会出现「清理 2.1.337；清理 2.1.337」。
func TestMaintenanceReasonNotDuplicated(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed: []claudebin.Version{
			{Version: "2.1.330"}, {Version: "2.1.337"}, {Version: "2.1.341"}, {Version: "2.1.346"},
		},
		Active:       "2.1.341",
		Latest:       "2.1.346",
		AutoSwitch:   true,
		KeepVersions: 3,
	})
	// fake 的 Prune 只报告删除，不改 status；这正好复现「切换后只剩一个删除名额」的场景。
	if rec := doJSON(srv, http.MethodPost, "/api/claude/maintenance/now", ""); rec.Code != http.StatusOK {
		t.Fatalf("维护应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if f.status.Maintenance == nil {
		t.Fatal("应落一份维护账")
	}
	reason := f.status.Maintenance.Reason
	if strings.Count(reason, "清理 ") > 1 {
		t.Fatalf("reason 里清理说明重复了: %q", reason)
	}
}

// 手动维护即使本轮什么都没做，也要落一条说明「为什么没动」。
//
// 否则界面会留着上一轮的账（「切到 2.1.346」），而实际生效的是另一个版本——
// 用户在真机上看过一次就被误导了：账上写着切换，状态里却是旧版本。
func TestManualMaintenanceExplainsNoOp(t *testing.T) {
	// 生效版本被收藏 → 自动切换跳过它。
	srv, f := deployWith(t, claudebin.Status{
		Installed:    []claudebin.Version{{Version: "2.1.341"}, {Version: "2.1.346"}},
		Active:       "2.1.341",
		Latest:       "2.1.346",
		Favorites:    []string{"2.1.341"},
		AutoSwitch:   true,
		KeepVersions: 3,
	})
	if rec := doJSON(srv, http.MethodPost, "/api/claude/maintenance/now", ""); rec.Code != http.StatusOK {
		t.Fatalf("维护应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if f.status.Maintenance == nil {
		t.Fatal("手动维护必须落账，哪怕本轮什么都没做")
	}
	if !strings.Contains(f.status.Maintenance.Reason, "收藏") {
		t.Fatalf("应说明因为收藏所以没切换，实际 %q", f.status.Maintenance.Reason)
	}
	if len(f.activated) != 0 {
		t.Fatalf("收藏的生效版本不该被切走，实际 %v", f.activated)
	}
}

// 自动切换关着时，手动维护也要说明这一点。
func TestManualMaintenanceExplainsAutoSwitchOff(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed:    []claudebin.Version{{Version: "2.1.341"}, {Version: "2.1.346"}},
		Active:       "2.1.341",
		Latest:       "2.1.346",
		AutoSwitch:   false,
		KeepVersions: 3,
	})
	doJSON(srv, http.MethodPost, "/api/claude/maintenance/now", "")
	if f.status.Maintenance == nil || !strings.Contains(f.status.Maintenance.Reason, "自动切换已关闭") {
		t.Fatalf("应说明自动切换已关闭，实际 %+v", f.status.Maintenance)
	}
}

// 最新版还没装：手动维护要说明「尚未安装」，而不是假装已是最新。
func TestManualMaintenanceExplainsMissingLatest(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed:    []claudebin.Version{{Version: "2.1.341"}},
		Active:       "2.1.341",
		Latest:       "2.1.346",
		AutoSwitch:   true,
		KeepVersions: 3,
	})
	doJSON(srv, http.MethodPost, "/api/claude/maintenance/now", "")
	if f.status.Maintenance == nil || !strings.Contains(f.status.Maintenance.Reason, "尚未安装") {
		t.Fatalf("应说明最新版尚未安装，实际 %+v", f.status.Maintenance)
	}
}

// 后台每小时那一轮无事可做时不落账（避免刷噪音）。
func TestBackgroundMaintenanceSilentWhenNoop(t *testing.T) {
	srv, f := deployWith(t, claudebin.Status{
		Installed:    []claudebin.Version{{Version: "2.1.346"}},
		Active:       "2.1.346",
		Latest:       "2.1.346",
		AutoSwitch:   true,
		KeepVersions: 3,
	})
	if err := srv.HandleClaudeMaintenance(false); err != nil {
		t.Fatalf("后台维护: %v", err)
	}
	if f.maintenanceSaved != 0 {
		t.Fatalf("后台无事可做时不该落账，实际落了 %d 次", f.maintenanceSaved)
	}
}
