// Webhook 管理接口：配置增删改查、测试发送、投递记录与本机测试收件箱。
//
// 全部挂 s.authed；配置里的签名密钥只进不出（列表返回 secret_set / secret_mask），
// 更新时密钥留空或回传脱敏串表示不修改，清除必须显式带 clear_secret。
package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ccweb/backend/internal/webhook"
)

// webhookReq 是新增 / 修改 Webhook 的请求体。
type webhookReq struct {
	Name            string   `json:"name"`
	URL             string   `json:"url"`
	Secret          string   `json:"secret"`
	ClearSecret     bool     `json:"clear_secret"`
	Events          []string `json:"events"`
	Retries         int      `json:"retries"`
	IncludeContent  bool     `json:"include_content"`
	IncludeUserText bool     `json:"include_user_text"`
	AllowPrivate    bool     `json:"allow_private"`
	Enabled         bool     `json:"enabled"`
}

func (r webhookReq) input() webhook.Input {
	return webhook.Input{
		Name:            r.Name,
		URL:             r.URL,
		Secret:          r.Secret,
		ClearSecret:     r.ClearSecret,
		Events:          r.Events,
		Retries:         r.Retries,
		IncludeContent:  r.IncludeContent,
		IncludeUserText: r.IncludeUserText,
		AllowPrivate:    r.AllowPrivate,
		Enabled:         r.Enabled,
	}
}

func (s *Server) requireWebhooks(w http.ResponseWriter) bool {
	if s.d.Webhooks == nil {
		writeErr(w, "Webhook 未启用", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, _ *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	writeJSON(w, map[string]any{
		"webhooks":       s.d.Webhooks.ListPublic(),
		"events":         webhook.EventTypes,
		"test_inbox_url": webhook.TestInboxURL,
	})
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	var req webhookReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	created, err := s.d.Webhooks.Create(req.input())
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, created)
}

func (s *Server) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "缺少 id", http.StatusBadRequest)
		return
	}
	var req webhookReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	// 与 IM 机器人同一条语义：脱敏串原样交回来 / 空串 = 用户没动密钥框。
	prev, ok := s.d.Webhooks.GetPublic(id)
	if !ok {
		writeErr(w, "Webhook 不存在", http.StatusNotFound)
		return
	}
	if strings.TrimSpace(req.Secret) == "" || req.Secret == prev.SecretMask {
		req.Secret = ""
	}
	updated, err := s.d.Webhooks.Update(id, req.input())
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, webhook.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, err.Error(), code)
		return
	}
	writeJSON(w, updated)
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "缺少 id", http.StatusBadRequest)
		return
	}
	if err := s.d.Webhooks.Delete(id); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, webhook.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, err.Error(), code)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "缺少 id", http.StatusBadRequest)
		return
	}
	if err := s.d.Webhooks.SendTest(id); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, webhook.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, err.Error(), code)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	writeJSON(w, map[string]any{"deliveries": s.d.Webhooks.Deliveries(limit)})
}

func (s *Server) handleWebhookInbox(w http.ResponseWriter, _ *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	writeJSON(w, map[string]any{"items": s.d.Webhooks.Inbox()})
}

func (s *Server) handleClearWebhookInbox(w http.ResponseWriter, _ *http.Request) {
	if !s.requireWebhooks(w) {
		return
	}
	s.d.Webhooks.ClearInbox()
	writeJSON(w, map[string]any{"ok": true})
}
