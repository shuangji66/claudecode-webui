package gateway

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ccweb/backend/internal/agent/manager"
	"ccweb/backend/internal/agent/protocol"
	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/project"
	"ccweb/backend/internal/queueprompt"
)

// 待发送队列的后端持久化与投递（对齐 DSH 的宿主 inbox）：
//   - 队列落盘在 <dataDir>/queued_prompts.json，浏览器刷新 / 关闭 / 切走都不丢；
//   - 只有「本轮正常结束的 result」触发自动投递队首，被中断 / 出错时留在队列里；
//   - 每次投递与队列变化通过系统通道广播 `queue.changed`（带 `{id, items}` 全量），
//     所有打开该对话的设备实时一致。

const queueChangedEvent = "queue.changed"

type queueChangedPayload struct {
	ID    string             `json:"id"`
	Items []queueprompt.Item `json:"items"`
}

func (s *Server) initQueuePrompts() {
	if s.d.Cfg.DataDir == "" {
		return
	}
	store, err := queueprompt.Open(filepath.Join(s.d.Cfg.DataDir, "queued_prompts.json"))
	if err != nil {
		s.log.Printf("初始化待发送队列存储异常（本次启动将重建）: %v", err)
		return
	}
	s.queues = store
}

func (s *Server) broadcastQueueChanged(sid string, items []queueprompt.Item) {
	if s.d.Hub == nil || sid == "" {
		return
	}
	if items == nil {
		items = []queueprompt.Item{}
	}
	data, err := json.Marshal(queueChangedPayload{ID: sid, Items: items})
	if err != nil {
		return
	}
	s.d.Hub.Broadcast(systemTopic, WireEvent{Kind: queueChangedEvent, Data: data})
}

// shouldDeliverQueuedAfter 判定这条原始 result 帧是否允许自动发下一条排队消息。
// 口径与 session.resultStopped / protocol.QueuedTurnCount 一致：
// 中断 / 出错 / CLI 手上还压着插队消息（queued_turn_count > 0）都不发。
func shouldDeliverQueuedAfter(raw []byte) bool {
	var msg struct {
		Type    string   `json:"type"`
		IsError bool     `json:"is_error"`
		Subtype string   `json:"subtype"`
		Result  string   `json:"result"`
		Errors  []string `json:"errors"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "result" {
		return false
	}
	if protocol.QueuedTurnCount(raw) > 0 || msg.IsError {
		return false
	}
	sub := strings.ToLower(msg.Subtype)
	if strings.Contains(sub, "interrupt") || strings.Contains(sub, "abort") || strings.Contains(sub, "cancel") {
		return false
	}
	for _, t := range append([]string{msg.Result}, msg.Errors...) {
		t = strings.TrimSpace(t)
		if strings.HasPrefix(t, "[ede_diagnostic]") || strings.HasPrefix(t, "[Request interrupted by user") {
			return false
		}
	}
	return true
}

// ObserveQueuePrompts 挂在 main.go 的会话事件回调上，负责轮末自动投递队首与 closed 后释放投递锁。
func (s *Server) ObserveQueuePrompts(sid string, ev session.Event) {
	if s.queues == nil || sid == "" {
		return
	}
	switch ev.Kind {
	case session.KindCLI:
		if ev.CLIType != "result" || !shouldDeliverQueuedAfter(ev.Data) {
			return
		}
		items := s.queues.List(sid)
		if len(items) == 0 {
			return
		}
		// 队首正被某个客户端编辑：按住本轮投递并记账，等编辑结束后补发，
		// 防止把用户改到一半的旧文本发出去（浏览器中途关掉时编辑态超时自愈）。
		if s.queueEditHeld(sid, items[0].ID, true) {
			return
		}
		s.enqueueQueueDelivery(sid)
	case session.KindClosed:
		s.queueMu.Lock()
		delete(s.queueInflight, sid)
		s.queueMu.Unlock()
	}
}

func (s *Server) enqueueQueueDelivery(sid string) {
	s.queueMu.Lock()
	if s.queueInflight == nil {
		s.queueInflight = make(map[string]bool)
	}
	if s.queueInflight[sid] {
		s.queueMu.Unlock()
		return
	}
	s.queueInflight[sid] = true
	s.queueMu.Unlock()
	go func() {
		// 写 stdin 不在读循环 goroutine 上做（ResumeWithModel 握手可能花几秒）。
		defer func() {
			s.queueMu.Lock()
			delete(s.queueInflight, sid)
			s.queueMu.Unlock()
		}()
		s.deliverNextQueued(sid, false)
	}()
}

// deliverNextQueued 弹出队首并写入目标会话；失败放回队首并保留在队列里等用户处理。
func (s *Server) deliverNextQueued(sid string, steer bool) {
	if s.queues == nil {
		return
	}
	if !steer {
		// 自动投递前再核一遍会话当前不在忙（且队首没被按住编辑）：防止与手动发送抢跑。
		if sess, ok := s.d.Manager.Get(sid); ok && sess != nil {
			switch sess.State() {
			case session.StateBusy, session.StateStarting:
				return
			}
		}
		if items := s.queues.List(sid); len(items) > 0 && s.queueEditHeld(sid, items[0].ID, false) {
			return
		}
	}
	item, ok, err := s.queues.PopHead(sid)
	if err != nil {
		s.log.Printf("弹出待发送队首失败（会话 %s）: %v", sid, err)
		return
	}
	if !ok {
		return
	}
	remaining := s.queues.List(sid)
	s.unrefRemovedAttachments(sid, item.Attachments, remaining)
	s.broadcastQueueChanged(sid, remaining)

	if err := s.sendQueuedItem(sid, item, steer); err != nil {
		// 放回队首（消息不丢），且不再由这次 result 继续重试——队列留在原处，用户可点箭头手动发。
		if perr := s.queues.PushHead(sid, item); perr != nil {
			s.log.Printf("投递失败后放回待发送队首失败（会话 %s）: %v", sid, perr)
		} else {
			// 放回队首后恢复 queue: 附件引用，防止投递期间字节失去引用被清掉。
			after := s.queues.List(sid)
			s.restoreAttachmentRefs(sid, item.Attachments, after)
		}
		s.broadcastQueueChanged(sid, s.queues.List(sid))
		s.log.Printf("自动投递待发送消息失败（会话 %s）: %v", sid, err)
	}
}

func (s *Server) sendQueuedItem(sid string, item queueprompt.Item, steer bool) error {
	sess, ok := s.d.Manager.Get(sid)
	if !ok || sess == nil {
		if s.d.Manager == nil {
			return errors.New("会话管理器未启用")
		}
		cwd := strings.TrimSpace(item.Cwd)
		if s.d.Conversations != nil {
			if rec, ok := s.d.Conversations.Get(sid); ok {
				if rec.Deleted {
					return errors.New("对话已删除")
				}
				if rec.Archived {
					return errors.New("对话已归档")
				}
				if rec.Cwd != "" {
					cwd = rec.Cwd
				}
			}
		}
		if cwd == "" {
			return errors.New("找不到对话的工作目录，无法恢复会话投递")
		}
		abs, err := project.Validate(cwd)
		if err != nil {
			return err
		}
		if err := s.ensureCwdAuthorizedReal(abs); err != nil {
			return err
		}
		mode := s.conversationMode(sid, "")
		permMode := s.conversationPermissionMode(sid, "")
		ref := s.conversationModelRef(sid, manager.ModelRef{})
		if s.hasTranscript(sid) {
			if _, err := s.d.Manager.ResumeWithModel(sid, abs, ref, permMode, mode); err != nil {
				return err
			}
		} else {
			if _, err := s.d.Manager.StartFreshWithModel(sid, abs, ref, permMode, mode); err != nil {
				return err
			}
		}
		sess, ok = s.d.Manager.Get(sid)
		if !ok || sess == nil {
			return errors.New("会话恢复后不可用")
		}
	}
	atts, err := s.decodeAttachments(sess.CurrentID(), toWireAttachments(item.Attachments))
	if err != nil {
		return err
	}
	s.NoteTurnStart(sess.CurrentID(), sess.CurrentCwd())
	interjected := steer && (sess.State() == session.StateBusy || sess.State() == session.StateStarting)
	var promptID string
	var runID string
	var runStarted bool
	// 已有运行（插话）时 prepareWebhookRun 沿用原 runID、不报 started；新运行
	// 写完 stdin 失败由 cancelWebhookRun 撤销，所以这里统一先登记。
	runID, runStarted = s.prepareWebhookRun(sess.CurrentID())
	if interjected {
		promptID, err = sess.PromptInterjectID(item.Text, atts)
	} else {
		promptID, err = sess.PromptWithAttachmentsID(item.Text, atts)
	}
	if err != nil {
		s.cancelWebhookRun(sess.CurrentID(), runID, runStarted)
		return err
	}
	// 没人亲手在浏览器里点「发」，气泡靠 prompt.echo 广播（先发气泡再做磁盘 touch）。
	echo := promptEchoOf(clientCmd{Text: item.Text, Attachments: toWireAttachments(item.Attachments), Priority: map[bool]string{true: "now", false: ""}[interjected]}, s.attachmentBytes)
	echo.ID = promptID
	echo.At = time.Now().UnixMilli()
	s.broadcastPromptEcho(sess, echo)
	s.noteWebhookUserMessage(sess, promptID, item.Text, atts, "queue", interjected, runID, runStarted)
	if info, ok := s.conversationInfo(sid); ok {
		created := s.touchConversation(info)
		s.noteConversationMessage(info.ID, time.Now())
		if created {
			s.BroadcastConversationsChanged()
		}
	}
	return nil
}

func toWireAttachments(in []queueprompt.Attachment) []wireAttachment {
	out := make([]wireAttachment, 0, len(in))
	for _, a := range in {
		out = append(out, wireAttachment{Name: a.Name, MediaType: a.MediaType, ID: a.ID, Data: a.Data})
	}
	return out
}

// normalizeQueuedAttachments 把内联 base64 兜底转成服务端内容地址（小字节），
// 并给队列里的 sha256 附件登记一个 `queue:` 引用，防止排队期间用户在设置页把字节清掉。
func (s *Server) normalizeQueuedAttachments(sid string, in []wireAttachment) ([]queueprompt.Attachment, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > 32 {
		return nil, errors.New("单条消息附件过多")
	}
	out := make([]queueprompt.Attachment, 0, len(in))
	for _, a := range in {
		ref := queueprompt.Attachment{Name: a.Name, MediaType: a.MediaType, ID: a.ID}
		if a.ID != "" {
			if s.d.Attachments != nil {
				meta, err := s.d.Attachments.Adopt(a.ID, queueAttachRef(sid), a.Name, a.MediaType)
				if err != nil {
					return nil, err
				}
				ref.Name = meta.Name
				ref.MediaType = meta.MediaType
			}
		} else if a.Data != "" {
			// 内联兜底：入队时直接落盘成附件字节，队列文件里绝不存大段 base64。
			if s.d.Attachments == nil {
				return nil, errors.New("附件存储未启用，无法保存排队附件")
			}
			raw, err := base64.StdEncoding.DecodeString(a.Data)
			if err != nil || len(raw) == 0 {
				return nil, errors.New("附件字节无效")
			}
			id, err := s.d.Attachments.Put(queueAttachRef(sid), a.Name, attMediaType(ref.MediaType), raw)
			if err != nil {
				return nil, err
			}
			ref.ID = id
		} else {
			return nil, errors.New("附件缺少内容地址")
		}
		out = append(out, ref)
	}
	return out, nil
}

func attMediaType(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" {
		return "application/octet-stream"
	}
	return t
}

func queueAttachRef(sid string) string {
	return "queue:" + sid
}

func (s *Server) releaseQueueAttachmentRefs(sid string) {
	if s.d.Attachments == nil {
		return
	}
	for _, it := range s.queues.List(sid) {
		for _, a := range it.Attachments {
			if a.ID != "" {
				_ = s.d.Attachments.Unref(queueAttachRef(sid), a.ID)
			}
		}
	}
}

func (s *Server) requireQueueStore(w http.ResponseWriter) bool {
	if s.queues == nil {
		writeErr(w, "待发送队列存储未启用", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// handleListQueue GET /api/queue?id=<sid>
func (s *Server) handleListQueue(w http.ResponseWriter, r *http.Request) {
	if !s.requireQueueStore(w) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("id"))
	if sid == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"items": s.queues.List(sid)})
}

type queueUpsertReq struct {
	ID          string           `json:"id,omitempty"`
	Cwd         string           `json:"cwd,omitempty"`
	Text        string           `json:"text"`
	Attachments []wireAttachment `json:"attachments,omitempty"`
	Label       string           `json:"label,omitempty"`
}

// handleEnqueueQueue POST /api/queue?id=<sid>
func (s *Server) handleEnqueueQueue(w http.ResponseWriter, r *http.Request) {
	if !s.requireQueueStore(w) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("id"))
	if sid == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	var req queueUpsertReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" && len(req.Attachments) == 0 {
		writeErr(w, "消息不能为空", http.StatusBadRequest)
		return
	}
	atts, err := s.normalizeQueuedAttachments(sid, req.Attachments)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	itemID := strings.TrimSpace(req.ID)
	if itemID == "" {
		id, err := manager.NewUUID()
		if err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
		itemID = id
	}
	cwd := strings.TrimSpace(req.Cwd)
	if s.d.Conversations != nil {
		if rec, ok := s.d.Conversations.Get(sid); ok && rec.Cwd != "" {
			cwd = rec.Cwd
		}
	}
	items, err := s.queues.Enqueue(sid, queueprompt.Item{
		ID: itemID, Cwd: cwd, Text: text, Attachments: atts, Label: req.Label, TS: time.Now().UnixMilli(),
	})
	if err != nil {
		// 入队失败：刚登记上的 queue: 引用不能留垃圾。
		for _, a := range atts {
			if a.ID != "" && s.d.Attachments != nil {
				_ = s.d.Attachments.Unref(queueAttachRef(sid), a.ID)
			}
		}
		status := http.StatusInternalServerError
		if errors.Is(err, queueprompt.ErrFull) {
			status = http.StatusConflict
		}
		writeErr(w, err.Error(), status)
		return
	}
	s.broadcastQueueChanged(sid, items)
	// 空闲时提交（比如队列里压着中断后暂停的消息、用户又追加了一条）也走队列投递。
	s.kickIdleQueue(sid)
	writeJSON(w, map[string]any{"items": items})
}

// kickIdleQueue：会话空闲且队列非空时投递队首（对齐 enqueuePrompt 空闲即发的语义）。
// 注意它只在「刚入队」与「取消暂停恢复」时调用，不挂在 session.state ready 上——
// 否则用户按 Esc 中断后队列会被立刻自动发出去。
func (s *Server) kickIdleQueue(sid string) {
	if s.queues == nil || len(s.queues.List(sid)) == 0 {
		return
	}
	if sess, ok := s.d.Manager.Get(sid); ok && sess != nil {
		switch sess.State() {
		case session.StateBusy, session.StateStarting:
			return
		}
	}
	// 对「用户显式入队但当前没在跑」的情况投递；如果用户刚按 Esc 中断，前端不会调 enqueue。
	s.enqueueQueueDelivery(sid)
}

// handleUpdateQueue PATCH /api/queue?id=<sid>&qid=<qid>
func (s *Server) handleUpdateQueue(w http.ResponseWriter, r *http.Request) {
	if !s.requireQueueStore(w) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("id"))
	qid := strings.TrimSpace(r.URL.Query().Get("qid"))
	if sid == "" || qid == "" {
		writeErr(w, "missing id or qid", http.StatusBadRequest)
		return
	}
	var req queueUpsertReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	var newAtts []queueprompt.Attachment
	if req.Attachments != nil {
		atts, err := s.normalizeQueuedAttachments(sid, req.Attachments)
		if err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return
		}
		newAtts = atts
	}
	beforeItems := s.queues.List(sid)
	items, err := s.queues.Update(sid, qid, req.Text, newAtts)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, queueprompt.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, err.Error(), status)
		return
	}
	s.unrefRemovedAttachments(sid, collectDiffAttachments(beforeItems, items), items)
	s.broadcastQueueChanged(sid, items)
	writeJSON(w, map[string]any{"items": items})
}

func collectDiffAttachments(before, after []queueprompt.Item) []queueprompt.Attachment {
	count := map[string]int{}
	for _, it := range after {
		for _, a := range it.Attachments {
			count[a.ID]++
		}
	}
	var out []queueprompt.Attachment
	for _, it := range before {
		for _, a := range it.Attachments {
			if a.ID != "" && count[a.ID] > 0 {
				count[a.ID]--
			} else if a.ID != "" {
				out = append(out, a)
			}
		}
	}
	return out
}

// handleDeleteQueue DELETE /api/queue?id=<sid>[&qid=<qid>]
func (s *Server) handleDeleteQueue(w http.ResponseWriter, r *http.Request) {
	if !s.requireQueueStore(w) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("id"))
	qid := strings.TrimSpace(r.URL.Query().Get("qid"))
	if sid == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	var (
		items []queueprompt.Item
		err   error
	)
	if qid == "" {
		s.releaseQueueAttachmentRefs(sid)
		err = s.queues.Clear(sid)
		items = []queueprompt.Item{}
	} else {
		before := s.queues.List(sid)
		items, err = s.queues.Remove(sid, qid)
		if removedAtts := collectDiffAttachments(before, items); len(removedAtts) > 0 {
			s.unrefRemovedAttachments(sid, removedAtts, items)
		}
	}
	if err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.broadcastQueueChanged(sid, items)
	writeJSON(w, map[string]any{"items": items})
}

func (s *Server) restoreAttachmentRefs(sid string, atts []queueprompt.Attachment, items []queueprompt.Item) {
	if s.d.Attachments == nil {
		return
	}
	present := make(map[string]bool)
	for _, it := range items {
		for _, a := range it.Attachments {
			present[a.ID] = true
		}
	}
	restored := make(map[string]bool)
	for _, a := range atts {
		if a.ID != "" && present[a.ID] && !restored[a.ID] {
			if _, err := s.d.Attachments.Adopt(a.ID, queueAttachRef(sid), a.Name, a.MediaType); err == nil {
				restored[a.ID] = true
			}
		}
	}
}

func (s *Server) unrefRemovedAttachments(sid string, removed []queueprompt.Attachment, remaining []queueprompt.Item) {
	if s.d.Attachments == nil {
		return
	}
	for _, a := range removed {
		if a.ID == "" {
			continue
		}
		_ = s.d.Attachments.Unref(queueAttachRef(sid), a.ID)
		// 同一条队列里还有引用同一个内容地址的其它项时补回来（Unref 按布尔 key 去重）。
		for _, it := range remaining {
			found := false
			for _, b := range it.Attachments {
				if b.ID == a.ID {
					found = true
					break
				}
			}
			if found {
				_, _ = s.d.Attachments.Adopt(a.ID, queueAttachRef(sid), a.Name, a.MediaType)
				break
			}
		}
	}
}

// handleSteerQueue POST /api/queue/steer?id=<sid>&qid=<qid>：把指定排队项立刻投递出去。
func (s *Server) handleSteerQueue(w http.ResponseWriter, r *http.Request) {
	if !s.requireQueueStore(w) {
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("id"))
	qid := strings.TrimSpace(r.URL.Query().Get("qid"))
	if sid == "" || qid == "" {
		writeErr(w, "missing id or qid", http.StatusBadRequest)
		return
	}
	// 先把这一项挪到队首，然后交给投递逻辑发它。
	list := s.queues.List(sid)
	idx := -1
	for i, it := range list {
		if it.ID == qid {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeJSON(w, map[string]any{"ok": false, "message": "队列项不存在"})
		return
	}
	s.queueMu.Lock()
	if s.queueInflight == nil {
		s.queueInflight = make(map[string]bool)
	}
	if s.queueInflight[sid] {
		s.queueMu.Unlock()
		writeErr(w, "上一条正在投递中，请稍后再试", http.StatusConflict)
		return
	}
	s.queueInflight[sid] = true
	s.queueMu.Unlock()
	defer func() {
		s.queueMu.Lock()
		delete(s.queueInflight, sid)
		s.queueMu.Unlock()
	}()

	if idx != 0 {
		if _, err := s.queues.Remove(sid, qid); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := s.queues.PushHead(sid, list[idx]); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	item, ok, err := s.queues.PopHead(sid)
	if err != nil || !ok {
		writeErr(w, "取出队首失败", http.StatusInternalServerError)
		return
	}
	afterPop := s.queues.List(sid)
	s.unrefRemovedAttachments(sid, item.Attachments, afterPop)
	s.broadcastQueueChanged(sid, afterPop)
	if err := s.sendQueuedItem(sid, item, true); err != nil {
		_ = s.queues.PushHead(sid, item)
		afterFail := s.queues.List(sid)
		s.restoreAttachmentRefs(sid, item.Attachments, afterFail)
		s.broadcastQueueChanged(sid, afterFail)
		writeErr(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "items": s.queues.List(sid)})
}

// dropQueueForSession 在对话归档 / 删除时丢弃队列（同步释放附件引用）。
func (s *Server) dropQueueForSession(sid string) {
	if s.queues == nil || sid == "" {
		return
	}
	had := len(s.queues.List(sid)) > 0
	s.releaseQueueAttachmentRefs(sid)
	if err := s.queues.Clear(sid); err != nil {
		s.log.Printf("清理对话 %s 的待发送队列失败: %v", sid, err)
		return
	}
	if had {
		s.broadcastQueueChanged(sid, []queueprompt.Item{})
	}
}

// NoteQueueReplaced 在 `/clear` 更换会话 id 时把队列迁到新 id（含 queue: 附件引用键迁移）。
func (s *Server) NoteQueueReplaced(from, to string) {
	if s.queues == nil || from == "" || to == "" || from == to {
		return
	}
	oldItems := s.queues.List(from)
	if err := s.queues.Rekey(from, to); err != nil {
		s.log.Printf("迁移对话 %s 的待发送队列到 %s 失败: %v", from, to, err)
		return
	}
	if len(oldItems) > 0 && s.d.Attachments != nil {
		for _, it := range oldItems {
			for _, a := range it.Attachments {
				if a.ID != "" {
					_, _ = s.d.Attachments.Adopt(a.ID, queueAttachRef(to), a.Name, a.MediaType)
					_ = s.d.Attachments.Unref(queueAttachRef(from), a.ID)
				}
			}
		}
	}
	s.broadcastQueueChanged(from, []queueprompt.Item{})
	s.broadcastQueueChanged(to, s.queues.List(to))
}

type queueEditingEntry struct {
	qid      string
	at       time.Time
	holdTurn bool // 本轮正常 result 因编辑被按住，结束编辑时需补发
}

// queueEditHeld 判断队首是否因「正被编辑」而按住；过期（10 分钟）视为客户端已离开，自动放开。
func (s *Server) queueEditHeld(sid, headID string, markTurn bool) bool {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if s.queueEditing == nil {
		s.queueEditing = make(map[string]queueEditingEntry)
	}
	cur, ok := s.queueEditing[sid]
	if !ok || cur.qid == "" {
		return false
	}
	if time.Since(cur.at) > 10*time.Minute {
		delete(s.queueEditing, sid)
		return false
	}
	// 编辑的是队首才挡队首；编辑排在后面的项不影响队首先发。
	if cur.qid != headID {
		return false
	}
	if markTurn {
		cur.holdTurn = true
		s.queueEditing[sid] = cur
	}
	return true
}

// handleQueueEditing POST /api/queue/editing：进入/退出队首编辑态（只存内存，浏览器关掉不会永久锁死队列）。
func (s *Server) handleQueueEditing(w http.ResponseWriter, r *http.Request) {
	if !s.requireQueueStore(w) {
		return
	}
	var req struct {
		ID  string `json:"id"`
		Qid string `json:"qid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	sid, qid := strings.TrimSpace(req.ID), strings.TrimSpace(req.Qid)
	s.queueMu.Lock()
	if s.queueEditing == nil {
		s.queueEditing = make(map[string]queueEditingEntry)
	}
	prev := s.queueEditing[sid]
	shouldFlush := qid == "" && prev.holdTurn
	if qid == "" {
		delete(s.queueEditing, sid)
	} else {
		s.queueEditing[sid] = queueEditingEntry{qid: qid, at: time.Now(), holdTurn: prev.qid == qid && prev.holdTurn}
	}
	s.queueMu.Unlock()
	if shouldFlush && len(s.queues.List(sid)) > 0 {
		s.kickIdleQueue(sid)
	}
	writeJSON(w, map[string]any{"ok": true})
}
