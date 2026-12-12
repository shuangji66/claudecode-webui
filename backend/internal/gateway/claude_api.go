package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ccweb/backend/internal/claudebin"
)

// ClaudeDeployer 是网关对「claude 版本管理」子域的依赖。
//
// 抽成接口有两个原因：网关单测不该去连 npm registry；以及安装是后台任务，
// 网关只负责触发与查询，不持有任务状态。
type ClaudeDeployer interface {
	Status() claudebin.Status
	Check(ctx context.Context) (claudebin.CheckResult, error)
	StartInstall(version, source string) error
	CancelInstall() error
	// ClearJob 清掉最近一次已完成/失败/取消的安装记录（前端「清除下载记录」）。
	ClearJob() error
	Delete(version string) error
	SetActive(version string) error
	SetSource(source string) error

	// 版本维护（收藏 / 自动切换 / 清理 / 回滚）。
	SetFavorite(version string, favorite bool) error
	Favorites() []string
	SetMaintenanceConfig(autoSwitch *bool, keep int, autoInstall *bool) error
	AutoSwitch() bool
	AutoInstall() bool
	KeepVersions() int
	SetPreviousActive(version string) error
	PreviousActive() string
	LatestInstalled() string
	SetMaintenance(*claudebin.Maintenance) error
	// Prune 执行一轮清理；inUse 用来在删除前复检「这个版本还有会话在跑吗」。
	Prune(inUse func(version string) bool) (deleted, skipped []string, failed []claudebin.Failure)
}

// requireDeploy 在未装配部署管理时直接 503，避免各 handler 重复判空。
func (s *Server) requireDeploy(w http.ResponseWriter) bool {
	if s.d.Claude == nil {
		writeErr(w, "部署管理未启用", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// claudeStatus 在部署状态上补一层「有几个运行中的会话在用这个版本」。
//
// claudebin 只管二进制与目录，不知道会话；「删这个版本会不会打断对话」只有 manager
// 答得出来。前端靠 in_use 在删除确认框里把影响说清楚。
func (s *Server) claudeStatus() claudebin.Status {
	st := s.d.Claude.Status()
	if s.d.Manager == nil {
		return st
	}
	for i := range st.Installed {
		st.Installed[i].InUse = len(s.d.Manager.SessionsUsing(st.Installed[i].Path))
	}
	return st
}

// handleClaudeStatus 返回本机平台、已安装版本、生效版本与安装进度。
func (s *Server) handleClaudeStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	writeJSON(w, s.claudeStatus())
}

// handleClaudeCheck 查询 registry 最新版本与近期版本列表。
//
// 走 registry 可能几十 KB 到 600KB，给 20 秒上限；失败是常态（内网/离线），
// 前端只把错误显示在部署页，不影响其它功能。
func (s *Server) handleClaudeCheck(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.d.Claude.Check(ctx)
	if err != nil {
		writeErr(w, "检查更新失败: "+err.Error(), http.StatusBadGateway)
		return
	}
	// 手动检查的结果也广播一次：开着面板的其它标签页不用自己再点。
	s.BroadcastClaudeUpdate()
	writeJSON(w, res)
}

type installClaudeReq struct {
	Version string `json:"version"`
	Source  string `json:"source"`
}

// handleClaudeInstall 触发后台安装，立即返回；进度靠 /api/claude/status 轮询。
func (s *Server) handleClaudeInstall(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	var req installClaudeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Version) == "" {
		writeErr(w, "缺少要安装的版本号", http.StatusBadRequest)
		return
	}
	err := s.d.Claude.StartInstall(req.Version, req.Source)
	switch {
	case err == nil:
		writeJSON(w, s.claudeStatus())
	case errors.Is(err, claudebin.ErrBusy):
		writeErr(w, err.Error(), http.StatusConflict)
	case errors.Is(err, claudebin.ErrInstalled):
		writeErr(w, err.Error(), http.StatusConflict)
	default:
		writeErr(w, err.Error(), http.StatusBadRequest)
	}
}

// handleClaudeCancel 取消正在进行的安装；没有任务时也返回当前状态（幂等）。
func (s *Server) handleClaudeCancel(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	if err := s.d.Claude.CancelInstall(); err != nil {
		writeErr(w, "取消安装失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.claudeStatus())
}

// handleClaudeJobClear 清掉最近一次安装任务的记录；没有任务时也返回当前状态（幂等）。
//
// 只清终态。任务还在跑时不放开：那条进度是「能不能取消安装」的载体，抹掉它等于
// 让一次仍在进行的下载在界面上彻底消失。
func (s *Server) handleClaudeJobClear(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	if err := s.d.Claude.ClearJob(); err != nil {
		if errors.Is(err, claudebin.ErrBusy) {
			writeErr(w, "安装任务还在进行，不能清除记录", http.StatusConflict)
			return
		}
		writeErr(w, "清除下载记录失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.claudeStatus())
}

// handleClaudeDelete 删除一个已安装且未生效的版本。
//
// 有会话还从这个版本的二进制跑着时，先结束它们再删目录：切换版本只影响新会话，
// 旧进程会把一份已经被删掉的二进制继续跑在内存里，事后既说不清它在跑哪个版本，
// 「这个版本已经卸掉了」也变成一句假话。CloseSessionsUsing 会等进程退出，
// 回到这里时不会再有进程引用该二进制。
func (s *Server) handleClaudeDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if version == "" {
		writeErr(w, "缺少要删除的版本号", http.StatusBadRequest)
		return
	}
	st := s.d.Claude.Status()
	var bin string
	for _, v := range st.Installed {
		if v.Version == version {
			bin = v.Path
			break
		}
	}
	if bin == "" {
		writeErr(w, "该版本未安装", http.StatusNotFound)
		return
	}
	// 生效版本先挡：它可能是下一次新建会话要用的二进制。这一步必须在结束会话
	// 之前做，否则一次注定失败的删除会白白打断用户正在跑的对话。
	if st.Active == version {
		writeErr(w, "该版本是当前生效版本，请先切换到其它版本再删除", http.StatusConflict)
		return
	}
	if s.d.Manager != nil {
		s.d.Manager.CloseSessionsUsing(bin)
	}
	if err := s.d.Claude.Delete(version); err != nil {
		if errors.Is(err, claudebin.ErrActive) {
			writeErr(w, err.Error(), http.StatusConflict)
		} else {
			writeErr(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	writeJSON(w, s.claudeStatus())
}

type activateClaudeReq struct {
	Version string `json:"version"`
}

// handleClaudeActive 切换生效版本；只影响之后新建的会话。
func (s *Server) handleClaudeActive(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	var req activateClaudeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.d.Claude.SetActive(req.Version); err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.claudeStatus())
}

type claudeSourceReq struct {
	Source string `json:"source"`
}

// handleClaudeSource 记住下载源偏好（只影响后续安装）。
func (s *Server) handleClaudeSource(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	var req claudeSourceReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.d.Claude.SetSource(req.Source); err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s.claudeStatus())
}

// ── 版本维护：收藏 / 自动切换 / 清理 / 回滚 ─────────────────────────────

type favoriteClaudeReq struct {
	Version  string `json:"version"`
	Favorite bool   `json:"favorite"`
}

// handleClaudeFavorite 收藏 / 取消收藏一个已安装版本。
//
// 收藏的语义是「自动维护免疫 + 不参与回滚」：不清理；若它正是生效版本，
// 自动切换也不把它换走。手动删除仍会被拒（ErrFavorite）——一次承诺不能静默作废。
func (s *Server) handleClaudeFavorite(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	var req favoriteClaudeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.d.Claude.SetFavorite(req.Version, req.Favorite); err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.BroadcastClaudeUpdate()
	writeJSON(w, s.claudeStatus())
}

type maintenanceConfigReq struct {
	AutoSwitch  *bool `json:"auto_switch"`
	Keep        *int  `json:"keep_versions"`
	AutoInstall *bool `json:"auto_install"`
}

// handleClaudeMaintenanceConfig 保存「自动切换」开关与保留数。
func (s *Server) handleClaudeMaintenanceConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	var req maintenanceConfigReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	keep := 0
	if req.Keep != nil {
		keep = *req.Keep
		if !claudebin.ValidKeepVersions(keep) {
			writeErr(w, "保留版本数需在 2–10 之间", http.StatusBadRequest)
			return
		}
	}
	if err := s.d.Claude.SetMaintenanceConfig(req.AutoSwitch, keep, req.AutoInstall); err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.claudeStatus())
}

// HandleClaudeMaintenance 跑一轮版本维护（自动切换 + 清理），并把账落盘。
//
// 三个入口共用：① 每小时跟着「检查更新」走一次（main 里的 ticker）；
// ② 部署页的「立即维护」按钮；③ 安装完成之后的评估。
//
// 「无对话时才切」的判据在这里：Manager 报告有任何会话处于 starting/busy，
// 本轮就只清理不切换——清理不依赖空闲（新会话只取当前生效版本），切换才会。
// 返回 nil 表示这一轮没有值得推给界面的事。
func (s *Server) HandleClaudeMaintenance(force bool) error {
	if s.d.Claude == nil {
		return nil
	}
	busy := false
	if s.d.Manager != nil {
		for _, in := range s.d.Manager.List() {
			if in.State == "starting" || in.State == "busy" {
				busy = true
				break
			}
		}
	}

	deployer := s.d.Claude
	var rec claudebin.Maintenance
	rec.At = time.Now()
	note := ""

	// ① 切换：只在「自动切换开着」时评估；有回合在跑时只清不切。
	st := deployer.Status()
	if !deployer.AutoSwitch() {
		note = "自动切换已关闭"
	} else if busy {
		note = "有回合在跑，本轮未切换"
	} else if latest := deployer.LatestInstalled(); latest != "" {
		plan := claudebin.PlanMaintenance(claudebin.PlanInput{
			Installed:       installedVersions(st),
			Active:          st.Active,
			PreviousActive:  deployer.PreviousActive(),
			Favorites:       deployer.Favorites(),
			Latest:          latest,
			InstalledLatest: latest == st.Latest,
			Keep:            deployer.KeepVersions(),
			AutoSwitch:      true,
		})
		switch {
		case plan.SwitchTo != "" && plan.SwitchTo != st.Active:
			if plan.NewPrevious != "" {
				_ = deployer.SetPreviousActive(plan.NewPrevious)
			}
			if err := deployer.SetActive(plan.SwitchTo); err != nil {
				rec.Failed = append(rec.Failed, claudebin.Failure{Version: plan.SwitchTo, Error: err.Error()})
			} else {
				rec.SwitchTo = plan.SwitchTo
				rec.Reason = plan.Reason
			}
		case st.Latest != "" && latest != st.Latest:
			// 已装最新 ≠ registry 最新：不自动装（那是另一个开关），如实说明。
			note = "最新版 " + st.Latest + " 尚未安装"
		case len(deployer.Favorites()) > 0 && containsString(deployer.Favorites(), st.Active) &&
			claudebin.Compare(latest, st.Active) > 0:
			// 收藏的生效版本被自动切换跳过：这是设计，但手动点「立即维护」时
			// 必须说明为什么什么都没发生——否则界面留着上一轮的账，读者会以为刚切了。
			note = "当前生效版本 " + st.Active + " 已收藏，未切换"
		default:
			note = "已是最新"
		}
	} else {
		note = "还没有已安装的版本"
	}

	// ② 清理：同一条纯函数，执行层再按「现在还有进程在跑吗」复检。
	inUse := func(version string) bool {
		if s.d.Manager == nil {
			return false
		}
		bin := filepath.Join(st.Dir, version, "claude")
		return len(s.d.Manager.SessionsUsing(bin)) > 0
	}
	del, skip, failed := deployer.Prune(inUse)
	rec.Delete = del
	rec.SkipInUse = skip
	rec.Failed = append(rec.Failed, failed...)
	// 不往 Reason 里再拼「清理 …」：切换那一步的 plan.Reason 已经带了，
	// 再拼一次会出现「清理 X；清理 X」。删除结果看 rec.Delete。
	if rec.Reason == "" {
		if len(del) > 0 {
			rec.Reason = "清理 " + strings.Join(del, "、")
		} else {
			rec.Reason = note
		}
	}

	// 无事可做也不落账：每小时刷一行「什么都没发生」是噪音。
	// **手动触发（force）例外**——用户点了一下，必须给一句「为什么没动」。
	did := rec.SwitchTo != "" || len(rec.Delete) > 0 || len(rec.Failed) > 0
	if !did && !force {
		return nil
	}
	if rec.Reason == "" {
		rec.Reason = "本轮无需操作"
	}
	if err := deployer.SetMaintenance(&rec); err != nil {
		return err
	}
	if did {
		s.BroadcastClaudeUpdate()
	}
	return nil
}

// handleClaudeMaintenanceNow 手动触发一轮维护（部署页「立即维护」）。
func (s *Server) handleClaudeMaintenanceNow(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	if err := s.HandleClaudeMaintenance(true); err != nil {
		writeErr(w, "维护失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.claudeStatus())
}

// handleClaudeRollback 回到上一次生效版本（回滚靶子）。
//
// 与手动切换同一条路，只是版本号由后端自己算：界面上那颗按钮不应该要求用户
// 先去列表里找「上一个是谁」。已经回滚过（PreviousActive 为空或已不在）时明确报错，
// 不猜、不降级到「随便切一个」。
func (s *Server) handleClaudeRollback(w http.ResponseWriter, r *http.Request) {
	if !s.requireDeploy(w) {
		return
	}
	prev := s.d.Claude.PreviousActive()
	if prev == "" {
		writeErr(w, "没有可回滚的上一个版本", http.StatusConflict)
		return
	}
	st := s.d.Claude.Status()
	found := false
	for _, v := range st.Installed {
		if v.Version == prev {
			found = true
			break
		}
	}
	if !found {
		writeErr(w, "上一个版本 "+prev+" 已不在本机，无法回滚", http.StatusConflict)
		return
	}
	// 交换：把当前生效版本记成新的「上一个」，再切到旧版本。这样连续回滚
	// 是 A→B→A 的来回，而不是滚到一半就没靶子。
	if st.Active != "" {
		_ = s.d.Claude.SetPreviousActive(st.Active)
	}
	if err := s.d.Claude.SetActive(prev); err != nil {
		writeErr(w, "回滚失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	s.BroadcastClaudeUpdate()
	writeJSON(w, s.claudeStatus())
}

// installedVersions 从部署状态里取版本号列表（决策函数只要版本号）。
func installedVersions(st claudebin.Status) []string {
	out := make([]string, 0, len(st.Installed))
	for _, v := range st.Installed {
		out = append(out, v.Version)
	}
	return out
}

// containsString 判断 list 里有没有 needle。
func containsString(list []string, needle string) bool {
	for _, v := range list {
		if v == needle {
			return true
		}
	}
	return false
}
