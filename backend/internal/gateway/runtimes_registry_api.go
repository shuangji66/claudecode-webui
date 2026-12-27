// 运行时页注册制门面：内置托管（七项统一接口）+ 自定义添加（模型注册、只删不装）。
//
// 旧接口（/api/runtimes、/api/browser、/api/office、/api/sandbox）全部保留：
// MCP 页卡片、首屏横幅与内部自检还在读它们。本文件只给运行时页和 MCP 工具用。
package gateway

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"ccweb/backend/internal/authz"
	"ccweb/backend/internal/customruntime"
	"ccweb/backend/internal/runtimebin"
	"ccweb/backend/internal/runtimereg"
	"ccweb/backend/internal/settings"
)

// registrySnapshot 是运行时页一次性拉走的全量快照。
type registrySnapshot struct {
	Builtin []runtimereg.BuiltinItem `json:"builtin"`
	Custom  []customruntime.View     `json:"custom"`
	// Supported 与内置语言运行时一致：Linux x64 / arm64 才有预编译运行时。
	Supported bool `json:"supported"`
	// NodeReady / PythonReady 给 MCP runtime_list 判断底座可用性用（前端可不读）。
	NodeReady   bool `json:"node_ready,omitempty"`
	PythonReady bool `json:"python_ready,omitempty"`
}

// runtimeReg 懒初始化统一门面注册表（允许测试只往 d 塞部分 Manager）。
func (s *Server) runtimeReg() *runtimereg.Registry {
	var lang *runtimebin.Manager
	if lm, ok := s.d.Runtimes.(*runtimebin.Manager); ok {
		lang = lm
	}
	return runtimereg.New(runtimereg.Deps{
		Lang:    lang,
		Browser: s.d.Browser,
		Office:  s.d.Office,
		Sandbox: s.d.Sandbox,
		GH:      s.d.GH,
		Glab:    s.d.Glab,
		Lark:    s.d.LarkCLI,
		DWS:     s.d.DWS,
		WeCom:   s.d.WeComCLI,
	})
}

// handleRuntimeRegistry 返回内置托管 + 自定义运行的全量快照（挂 s.authed）。
func (s *Server) handleRuntimeRegistry(w http.ResponseWriter, r *http.Request) {
	if s.connectorCLI != nil {
		s.connectorCLI.SyncSkills()
	}
	snap := registrySnapshot{
		Builtin:   s.runtimeReg().Builtin(r.Context()),
		Custom:    []customruntime.View{},
		Supported: runtimebin.Supported(),
	}
	if s.d.CustomRuntimes != nil {
		snap.Custom = s.d.CustomRuntimes.List()
	}
	writeJSON(w, snap)
}

// builtinRuntimeAction 统一处理内置托管运行时的 install / cancel / check / update / prune / remove。
func (s *Server) builtinRuntimeAction(w http.ResponseWriter, r *http.Request, action string) {
	var body struct {
		ID string `json:"id"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	id := strings.TrimSpace(body.ID)
	reg := s.runtimeReg()
	if action == "check" && id == "" {
		reg.CheckAll(r.Context())
		writeJSON(w, map[string]any{"ok": true})
		return
	}
	ctx := r.Context()
	var err error
	switch action {
	case "install":
		err = reg.Install(ctx, id)

	case "cancel":
		err = reg.Cancel(id)
	case "check":
		err = reg.CheckOne(ctx, id)
	case "update":
		err = reg.Update(ctx, id)
	case "prune":
		err = reg.Prune(id)
	default:
		writeErr(w, "未知操作", http.StatusBadRequest)
		return
	}
	if err != nil {
		writeBuiltinRegistryError(w, err)
		return
	}
	if id == runtimereg.IDGh || id == runtimereg.IDGlab {
		s.disableForgeSwitchIfCLIUninstalled(id)
	}
	if s.connectorCLI != nil {
		// 安装/卸载/更新后收敛入口技能（无变化时内部直接跳过写盘）。
		s.connectorCLI.SyncSkills()
	}
	s.broadcastRuntimesChanged()
	writeJSON(w, map[string]any{"ok": true})
}

func writeBuiltinRegistryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, runtimereg.ErrUnknownID), errors.Is(err, runtimebin.ErrBadTarget):
		writeErr(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, runtimereg.ErrUnsupportedAction), errors.Is(err, runtimebin.ErrBusy):
		writeErr(w, err.Error(), http.StatusConflict)
	case errors.Is(err, runtimebin.ErrNotReady):
		writeErr(w, err.Error(), http.StatusConflict)
	default:
		writeErr(w, err.Error(), http.StatusBadGateway)
	}
}

// handleBuiltinRuntimeAction 对应 POST /api/runtimes/builtin/{action}（挂 s.authed）。
func (s *Server) handleBuiltinRuntimeAction(w http.ResponseWriter, r *http.Request) {
	s.builtinRuntimeAction(w, r, r.PathValue("action"))
}

// handleBuiltinRuntimeRemove 对应 DELETE /api/runtimes/builtin?id=...（也兼容 body {id}）。
func (s *Server) handleBuiltinRuntimeRemove(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		var body struct {
			ID string `json:"id"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body)
		}
		id = strings.TrimSpace(body.ID)
	}
	if err := s.runtimeReg().RemoveFiles(id); err != nil {
		writeBuiltinRegistryError(w, err)
		return
	}
	// 删除后的收尾必须与旧 DELETE 接口完全一致（见各 handler 里踩过的坑）：
	// Office 引擎删掉后清预览缓存；Office / Node / Python / 库删掉后同步 Office MCP。
	if id == runtimereg.IDOffice {
		s.cleanupOfficeAfterRemove()
	}
	if id == runtimereg.IDOffice || id == runtimereg.IDFonts || id == runtimereg.IDNode || id == runtimereg.IDPython {
		if syncErr := s.EnsureOfficeMCP(); syncErr != nil {
			s.log.Printf("运行时已删除，但同步 Office MCP 失败: %v", syncErr)
		}
	}
	s.broadcastRuntimesChanged()
	writeJSON(w, map[string]any{"ok": true})
}

/* ---------------------------------------------------------------- 自定义运行时 */

// handleCustomRuntimeRemove 删除自定义运行时（只删不装，面板上唯一的动作）。
func (s *Server) handleCustomRuntimeRemove(w http.ResponseWriter, r *http.Request) {
	if s.d.CustomRuntimes == nil {
		writeErr(w, "自定义运行时未启用", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		var body struct {
			Name string `json:"name"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body)
		}
		name = strings.TrimSpace(body.Name)
	}
	if err := s.d.CustomRuntimes.Remove(name); err != nil {
		writeCustomRuntimeError(w, err)
		return
	}
	s.broadcastRuntimesChanged()
	writeJSON(w, map[string]any{"ok": true, "custom": s.d.CustomRuntimes.List()})
}

func writeCustomRuntimeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, customruntime.ErrBadRequest):
		writeErr(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, customruntime.ErrAlreadyInstalled):
		writeErr(w, err.Error(), http.StatusConflict)
	case errors.Is(err, customruntime.ErrNotFound):
		writeErr(w, err.Error(), http.StatusNotFound)
	default:
		writeErr(w, err.Error(), http.StatusInternalServerError)
	}
}

// broadcastRuntimesChanged 通知所有设备「运行时清单变了，重拉一次」（不带载荷）。
func (s *Server) broadcastRuntimesChanged() {
	if s.d.Hub != nil {
		s.d.Hub.Broadcast(systemTopic, WireEvent{Kind: "runtimes.changed"})
	}
}

/* ---------------------------------------------------- 内部 RPC（只走 unix socket） */

// internalRuntimesAllowed 拒绝 TCP 与调试通道访问内部运行时 RPC：
// MCP 子进程从主进程 unix socket 进来，TCP 即使猜中接口也不许直接调注册。
func internalRuntimesAllowed(w http.ResponseWriter, r *http.Request) bool {
	if channelOf(r) != authz.ChannelUnix {
		writeErr(w, "内部运行时接口只接受 unix socket 通道", http.StatusForbidden)
		return false
	}
	return true
}

// handleInternalRuntimesList 给 MCP runtime_list：内置精简摘要 + 自定义全量。
func (s *Server) handleInternalRuntimesList(w http.ResponseWriter, r *http.Request) {
	if !internalRuntimesAllowed(w, r) {
		return
	}
	var lang *runtimebin.Manager
	if lm, ok := s.d.Runtimes.(*runtimebin.Manager); ok {
		lang = lm
	}
	type builtinBrief struct {
		ID              string `json:"id"`
		Version         string `json:"version"`
		Installed       bool   `json:"installed"`
		UpdateAvailable bool   `json:"update_available"`
	}
	reg := s.runtimeReg()
	items := reg.Builtin(r.Context())
	brief := make([]builtinBrief, 0, len(items))
	for _, it := range items {
		brief = append(brief, builtinBrief{ID: it.ID, Version: it.Version, Installed: it.Installed, UpdateAvailable: it.UpdateAvailable})
	}
	toolchains := map[string]any{}
	if lang != nil {
		toolchains = map[string]any{
			"node":       map[string]any{"installed": lang.NodeInstalled(), "bin": lang.NodeBin(), "npm": lang.NpmBin()},
			"python":     map[string]any{"installed": lang.PyInstalled(), "bin": lang.PyBin(), "office_venv_python": lang.VenvPython()},
			"uv":         map[string]any{"installed": fileExistsNonDir(lang.UVBin()), "bin": lang.UVBin()},
			"npm_mirror": "https://registry.npmmirror.com",
			"pypi_index": "https://mirrors.aliyun.com/pypi/simple/",
		}
	}
	custom := []customruntime.View{}
	if s.d.CustomRuntimes != nil {
		custom = s.d.CustomRuntimes.List()
	}
	rtDir := s.d.Cfg.RuntimeDir
	if rtDir == "" {
		rtDir = filepath.Join(s.d.Cfg.DataDir, "runtime")
	}
	writeJSON(w, map[string]any{
		"builtin":   brief,
		"custom":    custom,
		"toolchain": toolchains,
		"bin_dir":   filepath.Join(rtDir, "custom", "bin"),
	})
}

func fileExistsNonDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// handleInternalRuntimesRegister 给 MCP runtime_register：模型在 Bash 备好 staging 后调它落位。
func (s *Server) handleInternalRuntimesRegister(w http.ResponseWriter, r *http.Request) {
	if !internalRuntimesAllowed(w, r) {
		return
	}
	if s.d.CustomRuntimes == nil {
		writeErr(w, "自定义运行时未启用", http.StatusServiceUnavailable)
		return
	}
	var req customruntime.RegisterRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	view, err := s.d.CustomRuntimes.Register(req)
	if err != nil {
		writeCustomRuntimeError(w, err)
		return
	}
	s.broadcastRuntimesChanged()
	writeJSON(w, view)
}

// disableForgeSwitchIfCLIUninstalled 删除托管 gh/glab 后自动关掉对应平台的启用开关，
// 保证「未安装 = 功能必关」，不留一个开着却跑不了的死开关。
func (s *Server) disableForgeSwitchIfCLIUninstalled(id string) {
	if s.d.Settings == nil {
		return
	}
	if id == runtimereg.IDGh && (s.d.GH == nil || s.d.GH.InstalledPath() == "") {
		off := false
		_, _ = s.applySettings(settings.Patch{GitHubEnabled: &off})
	}
	if id == runtimereg.IDGlab && (s.d.Glab == nil || s.d.Glab.InstalledPath() == "") {
		off := false
		_, _ = s.applySettings(settings.Patch{GitLabEnabled: &off})
	}
}
