package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"ccweb/backend/internal/connectorcli"
)

// handleConnectorCLIStatus 返回 lark-cli / dws 的账号状态与最近/进行中的登录流程（挂 s.authed）。
func (s *Server) handleConnectorCLIStatus(w http.ResponseWriter, r *http.Request) {
	if s.connectorCLI == nil {
		writeJSON(w, map[string]any{"accounts": []connectorcli.Account{}, "flows": map[string]any{}})
		return
	}
	s.connectorCLI.SyncSkills()
	accounts := s.connectorCLI.Accounts(r.Context())
	flows := map[string]*connectorcli.Flow{}
	for _, id := range []string{connectorcli.ToolLark, connectorcli.ToolDWS, connectorcli.ToolWeCom} {
		if f := s.connectorCLI.FlowStatus(id); f != nil {
			flows[id] = f
		}
	}
	writeJSON(w, map[string]any{"accounts": accounts, "flows": flows})
}

// handleConnectorCLIAuthStart 发起账号操作（link_app / sign_in / sign_out）（挂 s.authed）。
func (s *Server) handleConnectorCLIAuthStart(w http.ResponseWriter, r *http.Request) {
	if s.connectorCLI == nil {
		writeErr(w, "连接器 CLI 服务未启用", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Tool string `json:"tool"`
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, "请求体解析失败", http.StatusBadRequest)
		return
	}
	body.Tool = strings.TrimSpace(body.Tool)
	body.Kind = strings.TrimSpace(body.Kind)
	f, err := s.connectorCLI.StartFlow(body.Tool, body.Kind)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, connectorcli.ErrFlowRunning) {
			status = http.StatusConflict
		}
		writeErr(w, err.Error(), status)
		return
	}
	writeJSON(w, f)
}

// handleConnectorCLIAuthCancel 取消正在进行的账号授权流程（挂 s.authed）。
func (s *Server) handleConnectorCLIAuthCancel(w http.ResponseWriter, r *http.Request) {
	if s.connectorCLI == nil {
		writeErr(w, "连接器 CLI 服务未启用", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Tool string `json:"tool"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body)
	if !connectorcli.IsTool(body.Tool) {
		writeErr(w, "未知的连接器工具", http.StatusBadRequest)
		return
	}
	if err := s.connectorCLI.CancelFlow(body.Tool); err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleConnectorCLIWeComManual 使用 Bot ID + Secret 直接连接企业微信（挂 s.authed，免活跃会话）。
func (s *Server) handleConnectorCLIWeComManual(w http.ResponseWriter, r *http.Request) {
	if s.connectorCLI == nil {
		writeErr(w, "连接器 CLI 服务未启用", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		BotID  string `json:"bot_id"`
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeErr(w, "请求体解析失败", http.StatusBadRequest)
		return
	}
	f, err := s.connectorCLI.ConnectWeComBot(r.Context(), body.BotID, body.Secret)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, connectorcli.ErrFlowRunning) {
			code = http.StatusConflict
		}
		writeErr(w, err.Error(), code)
		return
	}
	if f.Phase == "error" {
		writeJSON(w, map[string]any{"ok": false, "error": f.Error})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "flow": f})
}

// handleConnectorCLIWeComDoctor 运行 wecom-cli doctor 环境自检（挂 s.authed，结果脱敏）。
func (s *Server) handleConnectorCLIWeComDoctor(w http.ResponseWriter, r *http.Request) {
	if s.connectorCLI == nil {
		writeErr(w, "连接器 CLI 服务未启用", http.StatusServiceUnavailable)
		return
	}
	res, err := s.connectorCLI.RunWeComDoctor(r.Context())
	if err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, res)
}
