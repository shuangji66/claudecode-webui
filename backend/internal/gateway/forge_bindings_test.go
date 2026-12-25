package gateway

import (
	"testing"

	"ccweb/backend/internal/config"
	"ccweb/backend/internal/forge"
)

func TestMergeSessionBindingsAndDismiss(t *testing.T) {
	s := &Server{d: Deps{Cfg: config.Config{DataDir: t.TempDir()}}}
	const url = "https://github.com/o/r/pull/17"

	changed, err := s.mergeSessionBindings("s1", []forge.Binding{{URL: url, Origin: forge.OriginReferenced}}, "", false)
	if err != nil || !changed {
		t.Fatalf("first merge: changed=%v err=%v", changed, err)
	}
	// 重复同一来源幂等
	changed, _ = s.mergeSessionBindings("s1", []forge.Binding{{URL: url, Origin: forge.OriginReferenced}}, "", false)
	if changed {
		t.Fatal("duplicate merge should be no-op")
	}
	// 同一 URL 规范化（带 fragment 也视作同一个）
	changed, _ = s.mergeSessionBindings("s1", []forge.Binding{{URL: url + "#issuecomment-1", Origin: forge.OriginCreated}}, "", false)
	if !changed {
		t.Fatal("origin upgrade referenced -> created should change")
	}
	// dismiss 后自动绑定不再恢复，手动 track 才恢复
	_, _ = s.mergeSessionBindings("s1", nil, url, false)
	changed, _ = s.mergeSessionBindings("s1", []forge.Binding{{URL: url, Origin: forge.OriginDiscovered}}, "", false)
	if changed {
		t.Fatal("dismissed url must not be re-added by auto discovery")
	}
	f := s.readForgeBindingsFile()
	if isForgeDismissed(f, "s1", "/repo", url) != true {
		t.Fatal("expected dismissed")
	}
	changed, _ = s.mergeSessionBindings("s1", []forge.Binding{{URL: url, Origin: forge.OriginTracked}}, "", true)
	if !changed {
		t.Fatal("manual track should restore dismissed url")
	}
	f = s.readForgeBindingsFile()
	if isForgeDismissed(f, "s1", "/repo", url) {
		t.Fatal("manual track should clear dismissed")
	}
	refs := s.collectForgePullRefs(f, "s1", "/repo", nil)
	if len(refs) != 1 || refs[0].Number != 17 {
		t.Fatalf("refs = %#v", refs)
	}
}
