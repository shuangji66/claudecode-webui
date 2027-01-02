// Webhook 事件旁路：把会话事件流翻译成对外推送的基础生命周期事件。
//
// 观察者挂在 main.go 的 manager 事件回调上（与 ObserveCLIFrame / ObserveTurnFrame
// 并列）。这个回调跑在会话读循环 / 事件发射路径上，所以这里只做内存读写与
// Dispatcher.Emit（非阻塞入队），绝不发 HTTP、不读写磁盘。
package gateway

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/agent/protocol"
	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/webhook"
)

// webhookRun 是一次「运行」（一轮对话）的 Webhook 事件身份。
type webhookRun struct {
	ID        string
	StartedAt time.Time
}

// webhookPermMeta 是审批请求到达时顺手记下的元数据，等 resolved 时补进事件里。
// 挂起审批只有几条，量很小；会话关闭 / `/clear` 时清理 / 迁移。
type webhookPermMeta struct {
	ToolName    string
	ToolUseID   string
	AgentID     string
	Description string
}

type webhookObserver struct {
	mu    sync.Mutex
	runs  map[string]*webhookRun
	perms map[string]map[string]webhookPermMeta
}

// webhookCwd 取当前会话的工作目录，仅用于事件里的展示字段；取不到就省略。
func (s *Server) webhookCwd(sid string) string {
	if s.d.Manager == nil || sid == "" {
		return ""
	}
	if sess, ok := s.d.Manager.Get(sid); ok && sess != nil {
		return sess.CurrentCwd()
	}
	return ""
}

// prepareWebhookRun 在写 stdin 之前登记一轮运行，返回 runID 与是否新建。
//
// 必须在 Prompt 之前登记：session.prompt 会先 setState(busy) 再写 stdin，而
// setState 的事件是同步广播的——等 Prompt 返回再登记就晚了，observer 会在
// state=busy 时先造出一个合成 run。已有运行（插话 / 排队投递）时沿用原 run。
func (s *Server) prepareWebhookRun(sid string) (string, bool) {
	if s.d.Webhooks == nil || sid == "" {
		return "", false
	}
	s.webhookObs.mu.Lock()
	defer s.webhookObs.mu.Unlock()
	if s.webhookObs.runs == nil {
		s.webhookObs.runs = make(map[string]*webhookRun)
	}
	if run := s.webhookObs.runs[sid]; run != nil {
		return run.ID, false
	}
	run := &webhookRun{ID: mustUUID(), StartedAt: time.Now()}
	s.webhookObs.runs[sid] = run
	return run.ID, true
}

// cancelWebhookRun 撤销一次还没发出去的运行登记（Prompt 写 stdin 失败时用）。
func (s *Server) cancelWebhookRun(sid, runID string, created bool) {
	if s.d.Webhooks == nil || !created || sid == "" || runID == "" {
		return
	}
	s.webhookObs.mu.Lock()
	if run := s.webhookObs.runs[sid]; run != nil && run.ID == runID {
		delete(s.webhookObs.runs, sid)
	}
	s.webhookObs.mu.Unlock()
}

func (s *Server) currentWebhookRunID(sid string) string {
	s.webhookObs.mu.Lock()
	defer s.webhookObs.mu.Unlock()
	if run := s.webhookObs.runs[sid]; run != nil {
		return run.ID
	}
	return ""
}

// takeWebhookRun 取出并清除当前运行；没有时返回 nil。
func (s *Server) takeWebhookRun(sid string) *webhookRun {
	s.webhookObs.mu.Lock()
	defer s.webhookObs.mu.Unlock()
	run := s.webhookObs.runs[sid]
	if run != nil {
		delete(s.webhookObs.runs, sid)
	}
	return run
}

// ensureWebhookRun 在没有登记运行但会话已经进入 busy 时补一条 run.started
// （典型：后台子代理回报唤醒的新一轮，没有新的用户 prompt）。
func (s *Server) ensureWebhookRun(sid string) {
	if s.d.Webhooks == nil || sid == "" {
		return
	}
	s.webhookObs.mu.Lock()
	if s.webhookObs.runs == nil {
		s.webhookObs.runs = make(map[string]*webhookRun)
	}
	if s.webhookObs.runs[sid] != nil {
		s.webhookObs.mu.Unlock()
		return
	}
	run := &webhookRun{ID: mustUUID(), StartedAt: time.Now()}
	s.webhookObs.runs[sid] = run
	s.webhookObs.mu.Unlock()

	data := map[string]any{"run_id": run.ID}
	if cwd := s.webhookCwd(sid); cwd != "" {
		data["cwd"] = cwd
	}
	s.d.Webhooks.Emit(webhook.Event{
		ID:             mustUUID(),
		Type:           webhook.EventRunStarted,
		CreatedAt:      time.Now().UnixMilli(),
		ConversationID: sid,
		Data:           data,
	})
}

// noteWebhookUserMessage 在一条用户消息写进 stdin 成功后发 user.message.created
// （以及新运行开始时的 run.started）。
//
// 调用点覆盖全部 prompt 入口：网页发消息、待发送队列投递、IM 机器人、自动化任务、
// 时间线讨论投递。source 让接收方分得清消息从哪来。
func (s *Server) noteWebhookUserMessage(
	sess *session.Session,
	promptID, text string,
	atts []protocol.Attachment,
	source string,
	interjected bool,
	runID string,
	runStarted bool,
) {
	if s.d.Webhooks == nil || sess == nil {
		return
	}
	sid := sess.CurrentID()
	if runID == "" && interjected {
		runID = s.currentWebhookRunID(sid)
	}
	data := map[string]any{
		"message_id":  promptID,
		"source":      source,
		"interjected": interjected,
	}
	if runID != "" {
		data["run_id"] = runID
	}
	if cwd := sess.CurrentCwd(); cwd != "" {
		data["cwd"] = cwd
	}
	if len(atts) > 0 {
		list := make([]map[string]any, 0, len(atts))
		for i, a := range atts {
			if i >= webhook.MaxAttachments {
				break
			}
			item := map[string]any{"name": a.Name}
			if a.MediaType != "" {
				item["media_type"] = a.MediaType
			}
			list = append(list, item)
		}
		data["attachments"] = list
	}
	s.d.Webhooks.Emit(webhook.Event{
		ID:             mustUUID(),
		Type:           webhook.EventUserMessageCreated,
		CreatedAt:      time.Now().UnixMilli(),
		ConversationID: sid,
		Data:           data,
		UserText:       webhook.TruncateText(text, webhook.MaxUserTextBytes),
	})
	if runStarted && runID != "" {
		startData := map[string]any{"run_id": runID, "source": source}
		if cwd := sess.CurrentCwd(); cwd != "" {
			startData["cwd"] = cwd
		}
		s.d.Webhooks.Emit(webhook.Event{
			ID:             mustUUID(),
			Type:           webhook.EventRunStarted,
			CreatedAt:      time.Now().UnixMilli(),
			ConversationID: sid,
			Data:           startData,
		})
	}
}

// ObserveWebhookEvent 是 main.go 会话事件回调里的 Webhook 观察入口。
func (s *Server) ObserveWebhookEvent(sid string, ev session.Event) {
	if s.d.Webhooks == nil || sid == "" {
		return
	}
	switch ev.Kind {
	case session.KindSessionState:
		var p struct {
			State string `json:"state"`
		}
		if json.Unmarshal(ev.Data, &p) != nil {
			return
		}
		if p.State == session.StateBusy {
			s.ensureWebhookRun(sid)
		}
	case session.KindCLI:
		if ev.CLIType == "result" {
			// 插话交棒 result：本轮并没真正收尾，随后会来一条新的 init 把状态推回
			// busy；不跳过会先报 completed 再报 started。判据以会话状态为准（见
			// webhookResultIsHandoff）。
			if s.webhookResultIsHandoff(sid, ev.Data) {
				return
			}
			s.handleWebhookResult(sid, ev.Data)
		}
	case session.KindPermission:
		s.handleWebhookPermission(sid, ev.Data)
	case session.KindPermissionResolved:
		s.handleWebhookPermissionResolved(sid, ev.Data)
	case session.KindClosed:
		s.handleWebhookClosed(sid)
	case session.KindSessionReplaced:
		s.migrateWebhookSession(ev.Data)
	}
}

func (s *Server) handleWebhookResult(sid string, raw json.RawMessage) {
	stopped := isWebhookResultStopped(raw)
	var msg struct {
		Subtype    string   `json:"subtype"`
		IsError    bool     `json:"is_error"`
		Result     string   `json:"result"`
		Errors     []string `json:"errors"`
		DurationMS int64    `json:"duration_ms"`
		NumTurns   int      `json:"num_turns"`
	}
	_ = json.Unmarshal(raw, &msg)
	now := time.Now()
	run := s.takeWebhookRun(sid)
	if run == nil {
		run = &webhookRun{ID: mustUUID()}
	}
	data := map[string]any{"run_id": run.ID}
	if msg.Subtype != "" {
		data["subtype"] = msg.Subtype
	}
	if msg.DurationMS > 0 {
		data["duration_ms"] = msg.DurationMS
	} else if !run.StartedAt.IsZero() {
		data["duration_ms"] = now.Sub(run.StartedAt).Milliseconds()
	}
	if msg.NumTurns > 0 {
		data["num_turns"] = msg.NumTurns
	}
	if cwd := s.webhookCwd(sid); cwd != "" {
		data["cwd"] = cwd
	}
	evType := webhook.EventRunCompleted
	content := map[string]any{}
	if stopped {
		evType = webhook.EventRunFailed
		data["reason"] = webhookFailureReason(msg.Subtype, msg.Result, msg.Errors)
		if text := firstNonEmptyStr(msg.Result, firstString(msg.Errors)); text != "" {
			content["error"] = webhook.TruncateText(text, webhook.MaxReplyBytes)
		}
	} else {
		data["is_error"] = msg.IsError
		if msg.Result != "" {
			content["result"] = webhook.TruncateText(msg.Result, webhook.MaxReplyBytes)
		}
	}
	ev := webhook.Event{
		ID:             mustUUID(),
		Type:           evType,
		CreatedAt:      now.UnixMilli(),
		ConversationID: sid,
		Data:           data,
	}
	if len(content) > 0 {
		ev.Content = content
	}
	s.d.Webhooks.Emit(ev)
}

// isWebhookResultStopped 与 session.resultStopped / 前端 shouldFlushAfter 同一判据：
// 出错、中断诊断文本、或 subtype 带 interrupt/abort/cancel。
func isWebhookResultStopped(raw json.RawMessage) bool {
	var msg struct {
		IsError bool     `json:"is_error"`
		Subtype string   `json:"subtype"`
		Result  string   `json:"result"`
		Errors  []string `json:"errors"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return false
	}
	if msg.IsError {
		return true
	}
	sub := strings.ToLower(msg.Subtype)
	if strings.Contains(sub, "interrupt") || strings.Contains(sub, "abort") || strings.Contains(sub, "cancel") {
		return true
	}
	for _, t := range append([]string{msg.Result}, msg.Errors...) {
		trimmed := strings.TrimSpace(t)
		if strings.HasPrefix(trimmed, "[ede_diagnostic]") || strings.HasPrefix(trimmed, "[Request interrupted by user") {
			return true
		}
	}
	return false
}

// webhookResultIsHandoff 判断一条 result 是不是「插话交棒」：本轮并没有真正收尾，
// 几十毫秒后 CLI 会再发 init 开下一轮。
//
// 与会话层同一判据：session.handleLine 处理 result 时，只有 `!takeInterjected()
// || (stopped && queued_turn_count == 0)` 才会 setState(ready)，并且是在 emitCLI
// 之前做的——所以这里读 Session.State() 是权威答案。不要只按载荷形状猜（正常
// success 带 queued_turn_count 或插话后 success 收尾都会误判）。
// 没有 Manager / 会话取不到（纯单测构造的 Server）时才退回形状判断。
func (s *Server) webhookResultIsHandoff(sid string, raw json.RawMessage) bool {
	if s.d.Manager != nil {
		if sess, ok := s.d.Manager.Get(sid); ok && sess != nil {
			return sess.State() == session.StateBusy
		}
	}
	return isWebhookResultHandoff(raw)
}

// isWebhookResultHandoff 是交棒 result 的载荷形状（没有会话对象时的兜底）：
// 出错 result + queued_turn_count > 0。
func isWebhookResultHandoff(raw json.RawMessage) bool {
	return isWebhookResultStopped(raw) && protocol.QueuedTurnCount(raw) > 0
}

func webhookFailureReason(subtype, result string, errors []string) string {
	sub := strings.ToLower(subtype)
	if strings.Contains(sub, "interrupt") || strings.Contains(sub, "abort") || strings.Contains(sub, "cancel") {
		return "interrupted"
	}
	for _, t := range append([]string{result}, errors...) {
		trimmed := strings.TrimSpace(t)
		if strings.HasPrefix(trimmed, "[Request interrupted by user") {
			return "interrupted"
		}
	}
	return "error"
}

func (s *Server) handleWebhookPermission(sid string, raw json.RawMessage) {
	var p struct {
		RequestID   string          `json:"request_id"`
		ToolName    string          `json:"tool_name"`
		Description string          `json:"description"`
		ToolUseID   string          `json:"tool_use_id"`
		AgentID     string          `json:"agent_id"`
		Input       json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &p) != nil || p.RequestID == "" {
		return
	}
	meta := webhookPermMeta{
		ToolName:    p.ToolName,
		ToolUseID:   p.ToolUseID,
		AgentID:     p.AgentID,
		Description: p.Description,
	}
	s.webhookObs.mu.Lock()
	if s.webhookObs.perms == nil {
		s.webhookObs.perms = make(map[string]map[string]webhookPermMeta)
	}
	if s.webhookObs.perms[sid] == nil {
		s.webhookObs.perms[sid] = make(map[string]webhookPermMeta)
	}
	s.webhookObs.perms[sid][p.RequestID] = meta
	s.webhookObs.mu.Unlock()

	data := map[string]any{"request_id": p.RequestID}
	if p.ToolName != "" {
		data["tool_name"] = p.ToolName
	}
	if p.Description != "" {
		data["description"] = p.Description
	}
	if p.ToolUseID != "" {
		data["tool_use_id"] = p.ToolUseID
	}
	if p.AgentID != "" {
		data["agent_id"] = p.AgentID
	}
	if cwd := s.webhookCwd(sid); cwd != "" {
		data["cwd"] = cwd
	}
	ev := webhook.Event{
		ID:             mustUUID(),
		Type:           webhook.EventApprovalRequested,
		CreatedAt:      time.Now().UnixMilli(),
		ConversationID: sid,
		Data:           data,
	}
	if input := webhook.TruncateJSON(p.Input, webhook.MaxInputBytes); len(input) > 0 {
		ev.Content = map[string]any{"input": input}
	}
	s.d.Webhooks.Emit(ev)
}

func (s *Server) handleWebhookPermissionResolved(sid string, raw json.RawMessage) {
	var p struct {
		RequestID string `json:"request_id"`
		Outcome   string `json:"outcome"`
		Allow     *bool  `json:"allow"`
	}
	if json.Unmarshal(raw, &p) != nil || p.RequestID == "" {
		return
	}
	outcome := p.Outcome
	if outcome == "" {
		switch {
		case p.Allow == nil:
			outcome = "cancelled"
		case *p.Allow:
			outcome = "allowed"
		default:
			outcome = "denied"
		}
	}
	s.webhookObs.mu.Lock()
	var meta webhookPermMeta
	if m := s.webhookObs.perms[sid]; m != nil {
		meta = m[p.RequestID]
		delete(m, p.RequestID)
		if len(m) == 0 {
			delete(s.webhookObs.perms, sid)
		}
	}
	s.webhookObs.mu.Unlock()

	s.emitWebhookApprovalResolved(sid, p.RequestID, outcome, meta)
}

// emitWebhookApprovalResolved 发一条 approval.resolved（含审批请求到达时记下的元数据）。
func (s *Server) emitWebhookApprovalResolved(sid, requestID, outcome string, meta webhookPermMeta) {
	data := map[string]any{
		"request_id": requestID,
		"outcome":    outcome,
	}
	if meta.ToolName != "" {
		data["tool_name"] = meta.ToolName
	}
	if meta.ToolUseID != "" {
		data["tool_use_id"] = meta.ToolUseID
	}
	if meta.AgentID != "" {
		data["agent_id"] = meta.AgentID
	}
	if cwd := s.webhookCwd(sid); cwd != "" {
		data["cwd"] = cwd
	}
	s.d.Webhooks.Emit(webhook.Event{
		ID:             mustUUID(),
		Type:           webhook.EventApprovalResolved,
		CreatedAt:      time.Now().UnixMilli(),
		ConversationID: sid,
		Data:           data,
	})
}

func (s *Server) handleWebhookClosed(sid string) {
	now := time.Now()
	run := s.takeWebhookRun(sid)
	s.webhookObs.mu.Lock()
	pendingPerms := s.webhookObs.perms[sid]
	delete(s.webhookObs.perms, sid)
	s.webhookObs.mu.Unlock()
	// 进程没了，挂起的审批永远不可能再被处理：先逐条发 cancelled 让接收方撤卡，
	// 再发 run.failed。排序没有硬性要求，但和前端 closed 清卡的口径对齐。
	for requestID, meta := range pendingPerms {
		s.emitWebhookApprovalResolved(sid, requestID, "cancelled", meta)
	}
	if run == nil {
		return
	}
	data := map[string]any{
		"run_id": run.ID,
		"reason": "closed",
	}
	if !run.StartedAt.IsZero() {
		data["duration_ms"] = now.Sub(run.StartedAt).Milliseconds()
	}
	if cwd := s.webhookCwd(sid); cwd != "" {
		data["cwd"] = cwd
	}
	s.d.Webhooks.Emit(webhook.Event{
		ID:             mustUUID(),
		Type:           webhook.EventRunFailed,
		CreatedAt:      now.UnixMilli(),
		ConversationID: sid,
		Data:           data,
	})
}

// migrateWebhookSession 在 `/clear` 换会话 id 时迁移运行与审批元数据
// （与 pendingTurns / turnGit / usage 同一条迁移链路）。
func (s *Server) migrateWebhookSession(raw json.RawMessage) {
	var p struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if json.Unmarshal(raw, &p) != nil || p.From == "" || p.To == "" || p.From == p.To {
		return
	}
	s.webhookObs.mu.Lock()
	defer s.webhookObs.mu.Unlock()
	if run := s.webhookObs.runs[p.From]; run != nil {
		if s.webhookObs.runs[p.To] == nil {
			s.webhookObs.runs[p.To] = run
		}
		delete(s.webhookObs.runs, p.From)
	}
	if perms := s.webhookObs.perms[p.From]; perms != nil {
		if s.webhookObs.perms[p.To] == nil {
			s.webhookObs.perms[p.To] = make(map[string]webhookPermMeta)
		}
		for id, meta := range perms {
			s.webhookObs.perms[p.To][id] = meta
		}
		delete(s.webhookObs.perms, p.From)
	}
}

func firstString(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}
