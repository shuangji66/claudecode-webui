package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"ccweb/backend/internal/sandboxbin"
)

// 命令沙箱依赖（bubblewrap）的路由：探测 / 安装 / 删除托管那份 / 检查更新 / 更新。
//
// 开关本身是设置项（PUT /api/settings 的 sandbox_enabled），这里只回答
// 「这台机器上装没装、能不能跑」「帮我装一个」「删掉托管那份」。分开的理由是：
// 装了没装属于环境事实，与用户的选择是两码事——界面上「开关」与「依赖」必须能
// 各说各话，否则「沙箱开着但起不来」这种状态在界面上无处可表达。
//
// 全部挂 s.authed：它们会 spawn 系统命令、往数据目录写/删可执行文件。

// handleSandboxStatus 返回 bwrap 的探测结果。
func (s *Server) handleSandboxStatus(w http.ResponseWriter, r *http.Request) {
	if s.d.Sandbox == nil {
		writeErr(w, "命令沙箱未启用", http.StatusServiceUnavailable)
		return
	}
	// 探测会 spawn 一次 `bwrap --version`，给它一个上限：正常的 bwrap 是毫秒级，
	// 卡住说明二进制有问题，不该让一次设置页打开挂在那里。
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	writeJSON(w, s.d.Sandbox.Probe(ctx))
}

// handleSandboxInstall 下载并安装托管 bwrap（同步完成，只有 47KB）。
//
// 与内置浏览器不同，这里**不做后台任务 + 轮询**：bwrap 是单个 47KB 的二进制，
// 下载 + 解包 + 自检实测 0.14 秒。为它摆一套进度状态机不划算，而同步返回还能让
// 界面一次拿到最终结论（装完立刻能不能用）。
func (s *Server) handleSandboxInstall(w http.ResponseWriter, r *http.Request) {
	if s.d.Sandbox == nil {
		writeErr(w, "命令沙箱未启用", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	st, err := s.d.Sandbox.Install(ctx)
	if err != nil {
		// 失败时把探测结果一起回：界面据此显示「为什么不可用」，而不是只有一句话。
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":   err.Error(),
			"sandbox": st,
		})
		return
	}
	writeJSON(w, st)
}

// handleSandboxRemove 删除本应用托管的 bubblewrap（不碰系统 PATH 里那份）。
//
// 只做「删托管文件 + 重新探测」：开关与存活会话归 `/api/sandbox/config` 管
// （前端删完发现不可用了会走 `applySandbox(false)`——那条路会统一落盘开关、
// 重开存活会话并把设置/会话快照回给前端，不能在这里另写一套）。直接调本接口的
// 其它客户端需要自己关开关；不关也只是「开着但不可用」，启动检测会再纠正。
func (s *Server) handleSandboxRemove(w http.ResponseWriter, r *http.Request) {
	if s.d.Sandbox == nil {
		writeErr(w, "命令沙箱未启用", http.StatusServiceUnavailable)
		return
	}
	if err := s.d.Sandbox.Remove(); err != nil {
		if errors.Is(err, sandboxbin.ErrBusy) {
			writeErr(w, "正在安装命令沙箱依赖，请稍后再删除", http.StatusConflict)
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	writeJSON(w, s.d.Sandbox.Probe(ctx))
}

// handleSandboxCheck 查 Debian 索引里 bubblewrap 的最新版本。
func (s *Server) handleSandboxCheck(w http.ResponseWriter, r *http.Request) {
	if s.d.Sandbox == nil {
		writeErr(w, "命令沙箱未启用", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	s.d.Sandbox.CheckUpdate(ctx)
	writeJSON(w, s.d.Sandbox.Probe(ctx))
}

// handleSandboxUpdate 把托管的 bubblewrap 更新到最近一次检查到的版本。
func (s *Server) handleSandboxUpdate(w http.ResponseWriter, r *http.Request) {
	if s.d.Sandbox == nil {
		writeErr(w, "命令沙箱未启用", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	st, err := s.d.Sandbox.Update(ctx)
	if err != nil {
		switch {
		case errors.Is(err, sandboxbin.ErrBusy):
			writeErr(w, "已有安装任务在进行，请等它结束", http.StatusConflict)
		case errors.Is(err, sandboxbin.ErrNoUpdate):
			writeErr(w, "没有可更新的版本：请先检查更新，或已经是最新版本", http.StatusConflict)
		default:
			writeErr(w, err.Error(), http.StatusBadGateway)
		}
		return
	}
	writeJSON(w, st)
}
