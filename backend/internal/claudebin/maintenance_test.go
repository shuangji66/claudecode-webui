package claudebin

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 这一组测的是**执行层与持久化**：纯函数的判据已经在 prune_test.go 里逐条验过，
// 这里只回答「落盘能不能读回来」「删之前会不会被收藏/在用挡住」这类问题。

// readState 直接读磁盘，用来验证「写出去的东西能不能读回来」——
// 不经过 Manager 的内存态，否则测的是缓存不是持久化。
func readState(t *testing.T, dir string) state {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("读 state.json: %v", err)
	}
	var st state
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("解析 state.json: %v", err)
	}
	return st
}

// 老配置（没有 favorites / auto_switch / keep_versions 这些字段）必须能读进来，
// 且按「自动切换开启、保留 3 个」的默认值工作。
func TestLegacyStateDefaults(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	legacy := `{"active":"2.1.341","source":"npmmirror"}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o644); err != nil {
		t.Fatalf("写老配置: %v", err)
	}
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !m.AutoSwitch() {
		t.Fatal("老配置没 auto_switch 字段时应默认开启")
	}
	if got := m.KeepVersions(); got != DefaultKeepVersions {
		t.Fatalf("老配置没 keep_versions 时应默认 %d，实际 %d", DefaultKeepVersions, got)
	}
	if got := m.Favorites(); len(got) != 0 {
		t.Fatalf("老配置不应有收藏，实际 %v", got)
	}
	// 读完之后写回，新字段也要落盘（下一次 Open 才不依赖默认值推断）。
	if err := m.SetFavorite("2.1.341", true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}
	st := readState(t, dir)
	if len(st.Favorites) != 1 || st.Favorites[0] != "2.1.341" {
		t.Fatalf("收藏没落盘，读回 = %v", st.Favorites)
	}
}

// 收藏 → Open（模拟重启）→ 收藏还在、且删除被挡住。
func TestFavoritePersistsAndBlocksDelete(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	writeFakeVersion(t, dir, "2.1.346")

	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetActive("2.1.346"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	if err := m.SetFavorite("2.1.341", true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}

	// 重启
	m2, err := Open(dir)
	if err != nil {
		t.Fatalf("重启 Open: %v", err)
	}
	if got := m2.Favorites(); len(got) != 1 || got[0] != "2.1.341" {
		t.Fatalf("重启后收藏丢了: %v", got)
	}
	// 收藏的版本不能被手动删——否则「收藏 = 永久保存」这句承诺是假的。
	if err := m2.Delete("2.1.341"); !errors.Is(err, ErrFavorite) {
		t.Fatalf("删收藏版本应返回 ErrFavorite，实际 %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "2.1.341", "claude")); err != nil {
		t.Fatalf("收藏版本目录被删了: %v", err)
	}
	// 取消收藏之后可以删。
	if err := m2.SetFavorite("2.1.341", false); err != nil {
		t.Fatalf("取消收藏: %v", err)
	}
	if err := m2.Delete("2.1.341"); err != nil {
		t.Fatalf("取消收藏后应能删: %v", err)
	}
}

// 收藏一个没装的版本必须被拒：否则会留下悬空的免疫标记。
func TestSetFavoriteRejectsMissingVersion(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetFavorite("9.9.9", true); err == nil {
		t.Fatal("收藏未安装版本应报错")
	}
	// 但「取消收藏」一个不存在的版本是幂等的，不报错（用户可能手抖点了两次）。
	if err := m.SetFavorite("9.9.9", false); err != nil {
		t.Fatalf("取消一个不存在的收藏不该报错: %v", err)
	}
}

// Prune 的执行层：收藏与在用都要在「删之前」再挡一次。
func TestPruneRespectsFavoriteAndInUse(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"2.1.330", "2.1.337", "2.1.341", "2.1.346"} {
		writeFakeVersion(t, dir, v)
	}
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetActive("2.1.346"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	if err := m.SetFavorite("2.1.330", true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}
	if err := m.SetMaintenanceConfig(nil, 2, nil); err != nil {
		t.Fatalf("SetMaintenanceConfig: %v", err)
	}

	// 本轮：生效 2.1.346、收藏 2.1.330、在用 2.1.337 三者必留；
	// 唯一可删的是 2.1.341。Keep=2 但必保留集合本身就有 3 个，
	// 所以删到「不能再删」为止是对的——剩下 3 个全部有保留理由。
	inUse := map[string]bool{"2.1.337": true}
	del, skip, failed := m.Prune(func(v string) bool { return inUse[v] })
	if len(failed) > 0 {
		t.Fatalf("不该有失败: %+v", failed)
	}
	if len(del) != 1 || del[0] != "2.1.341" {
		t.Fatalf("只该删可删的 2.1.341，实际删了 %v", del)
	}
	if len(skip) != 0 {
		t.Fatalf("在用版本在计划阶段就被保住了，不该进「跳过」名单，实际 %v", skip)
	}
	for _, v := range []string{"2.1.330", "2.1.337"} {
		if _, err := os.Stat(filepath.Join(dir, v, "claude")); err != nil {
			t.Fatalf("%s 不该被删: %v", v, err)
		}
	}

	// 那个会话结束之后再跑一次：2.1.337 变成可删（Keep=2，生效 2.1.346 + 收藏
	// 2.1.330 已占满两个名额）。
	del2, skip2, _ := m.Prune(nil)
	found := false
	for _, v := range del2 {
		if v == "2.1.337" {
			found = true
		}
	}
	if !found {
		t.Fatalf("会话结束后 2.1.337 应被清理，实际删了 %v（跳过 %v）", del2, skip2)
	}
	if _, err := os.Stat(filepath.Join(dir, "2.1.330", "claude")); err != nil {
		t.Fatalf("收藏的 2.1.330 永远不能被自动清理: %v", err)
	}
}

// 切到新版本时，旧版本必须被记成「上一次生效」——回滚按钮的靶子。
func TestSetPreviousActivePersists(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	writeFakeVersion(t, dir, "2.1.346")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetPreviousActive("2.1.341"); err != nil {
		t.Fatalf("SetPreviousActive: %v", err)
	}
	m2, err := Open(dir)
	if err != nil {
		t.Fatalf("重启 Open: %v", err)
	}
	if got := m2.PreviousActive(); got != "2.1.341" {
		t.Fatalf("重启后 previous_active 丢了: %q", got)
	}
	// 空串不清除已有值（切换失败时会把 "" 传进来，不该把靶子抹掉）。
	_ = m2.SetPreviousActive("")
	if got := m2.PreviousActive(); got != "2.1.341" {
		t.Fatalf("空串不该清掉 previous_active，实际 %q", got)
	}
}

// 保留数越界 / 0 都要收束到合法值，不能把 0 直接传进决策（那等于关掉清理）。
func TestKeepVersionsNormalization(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, in := range []int{0, 1, -5, 999} {
		if err := m.SetMaintenanceConfig(nil, in, nil); err != nil {
			t.Fatalf("SetMaintenanceConfig(%d): %v", in, err)
		}
		if in == 0 {
			// 0 = 「不改」，保留默认值
			if got := m.KeepVersions(); got != DefaultKeepVersions {
				t.Fatalf("keep=0 应保持默认 %d，实际 %d", DefaultKeepVersions, got)
			}
			continue
		}
		got := m.KeepVersions()
		if !ValidKeepVersions(got) {
			t.Fatalf("keep=%d 收束后仍越界: %d", in, got)
		}
	}
}

// 维护账要能落盘并原样读回：界面靠它解释「上一轮做了什么」。
func TestMaintenanceRecordRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	rec := &Maintenance{
		SwitchTo:  "2.1.346",
		Delete:    []string{"2.1.330"},
		SkipInUse: []string{"2.1.337"},
		Failed:    []Failure{{Version: "2.1.320", Error: "permission denied"}},
		Reason:    "清理 2.1.330",
	}
	if err := m.SetMaintenance(rec); err != nil {
		t.Fatalf("SetMaintenance: %v", err)
	}
	m2, err := Open(dir)
	if err != nil {
		t.Fatalf("重启 Open: %v", err)
	}
	got := m2.LastMaintenance()
	if got == nil {
		t.Fatal("维护账丢了")
	}
	if got.SwitchTo != "2.1.346" || len(got.Delete) != 1 || len(got.Failed) != 1 {
		t.Fatalf("维护账读回不符: %+v", got)
	}
	if !strings.Contains(got.Failed[0].Error, "permission") {
		t.Fatalf("失败原因丢了: %+v", got.Failed[0])
	}
	// 返回的是副本：改它不能影响内存态。
	got.Delete[0] = "tampered"
	if again := m2.LastMaintenance(); again.Delete[0] != "2.1.330" {
		t.Fatal("LastMaintenance 必须返回副本")
	}
}

// 计划与执行之间的竞态：计划时没在用，真删之前忽然有会话起了进程。
//
// 这条守的不是「在用就跳过」（计划阶段已经挡了），而是**删前再问一次**。
// 没有那一次复检，一个刚被新会话握住的二进制会被 os.RemoveAll 掉，
// 而那个会话的进程还在内存里跑——事后既说不清它在跑哪个版本，
// 「这个版本已经删了」也变成假话。
func TestPruneRechecksInUseRightBeforeDelete(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"2.1.320", "2.1.330", "2.1.341"} {
		writeFakeVersion(t, dir, v)
	}
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetActive("2.1.341"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	// Keep=2、已装 3 个 → 计划里恰好有一个待删（最旧的 2.1.320）。
	if err := m.SetMaintenanceConfig(nil, 2, nil); err != nil {
		t.Fatalf("SetMaintenanceConfig: %v", err)
	}
	// 计划阶段（每个已装版本问一次，共 3 次）都说没人用；之后的第 4 次
	// ——也就是**删前复检**——说有人在用。
	calls := 0
	n := len(m.InstalledVersions())
	flip := func(v string) bool {
		calls++
		return calls > n
	}
	del, skip, failed := m.Prune(flip)
	if len(failed) > 0 {
		t.Fatalf("不该有失败: %+v", failed)
	}
	if len(del) != 0 {
		t.Fatalf("删前已有人在用，不该删任何东西，实际删了 %v", del)
	}
	if len(skip) != 1 || skip[0] != "2.1.320" {
		t.Fatalf("应记下 2.1.320 被复检拦下，实际 %v", skip)
	}
	if _, err := os.Stat(filepath.Join(dir, "2.1.320", "claude")); err != nil {
		t.Fatalf("复检拦下的版本不该被删: %v", err)
	}
}

// 状态里要把维护字段带出去（前端一次请求画完整页）。
func TestStatusCarriesMaintenanceFields(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetFavorite("2.1.341", true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}
	if err := m.SetMaintenanceConfig(boolPtr(false), 5, nil); err != nil {
		t.Fatalf("SetMaintenanceConfig: %v", err)
	}
	st := m.Status()
	if len(st.Favorites) != 1 || st.Favorites[0] != "2.1.341" {
		t.Fatalf("Status.Favorites 不符: %v", st.Favorites)
	}
	if st.AutoSwitch {
		t.Fatal("Status.AutoSwitch 应为 false")
	}
	if st.KeepVersions != 5 {
		t.Fatalf("Status.KeepVersions 应为 5，实际 %d", st.KeepVersions)
	}
}

func boolPtr(b bool) *bool { return &b }

// 悬空收藏：收藏了但目录已经不在了。不进保留集合，但要出现在 Status 里，
// 让界面能显示「收藏已失效」并让用户清掉——静默留下悬空名就是界面在骗人。
func TestStatusReportsDanglingFavorites(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetFavorite("2.1.341", true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}
	// 外部把目录删掉（模拟手动 rm / 迁移），模拟重启。
	if err := os.RemoveAll(filepath.Join(dir, "2.1.341")); err != nil {
		t.Fatalf("移除目录: %v", err)
	}
	writeFakeVersion(t, dir, "2.1.346")
	m2, err := Open(dir)
	if err != nil {
		t.Fatalf("重启 Open: %v", err)
	}
	st := m2.Status()
	if len(st.Favorites) != 0 {
		t.Fatalf("目录不在的收藏不该出现在 favorites 里: %v", st.Favorites)
	}
	if len(st.DanglingFavorites) != 1 || st.DanglingFavorites[0] != "2.1.341" {
		t.Fatalf("应报出悬空收藏 2.1.341，实际 %v", st.DanglingFavorites)
	}
	// 悬空收藏不影响清理决策：2.1.346 是唯一可用的版本，不能被当成「有收藏所以不删」。
	if got := m2.Favorites(); len(got) != 1 {
		t.Fatalf("底层收藏名单应保留意图（1 条），实际 %v", got)
	}
}

// 收藏与保留数必须能在重启后读回来——这是「永久保存」这句承诺的落地点。
// 单测覆盖的是 claudebin 层；真机上另有对应验证（见报告）。
func TestFavoriteAndConfigSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	writeFakeVersion(t, dir, "2.1.341")
	writeFakeVersion(t, dir, "2.1.346")
	m, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := m.SetFavorite("2.1.346", true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}
	off := false
	if err := m.SetMaintenanceConfig(nil, 5, &off); err != nil {
		t.Fatalf("SetMaintenanceConfig: %v", err)
	}
	m2, err := Open(dir)
	if err != nil {
		t.Fatalf("重启 Open: %v", err)
	}
	if got := m2.Favorites(); len(got) != 1 || got[0] != "2.1.346" {
		t.Fatalf("重启后收藏丢了: %v", got)
	}
	if got := m2.KeepVersions(); got != 5 {
		t.Fatalf("重启后保留数丢了: %d", got)
	}
	if m2.AutoInstall() {
		t.Fatal("重启后自动安装开关丢了（应为关）")
	}
}
