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
	for _, id := range []string{connectorcli.ToolLark, connectorcli.ToolDWS} {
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
