package gateway

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"time"

	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/history"
	"ccweb/backend/internal/turnresume"
)

// interruptedItem 是恢复提醒卡片上的一个候选项。
type interruptedItem struct {
	ID        string    `json:"id"`
	Cwd       string    `json:"cwd"`
	Title     string    `json:"title"`
	StartedAt time.Time `json:"started_at"`
}

// TurnResumeStorePath 返回标记文件路径（便于测试装配）。
func TurnResumeStorePath(dataDir string) string {
	return filepath.Join(dataDir, "running_turns.json")
}

// initTurnResume 打开上次运行残留的回合标记存储。失败只记日志降级（无提醒），不挡启动。
func (s *Server) initTurnResume() {
	if s.d.Cfg.DataDir == "" {
		return
	}
	store, err := turnresume.Open(TurnResumeStorePath(s.d.Cfg.DataDir))
	if err != nil {
		s.log.Printf("初始化会话中断标记存储异常（本次启动时将重写）: %v", err)
	}
	s.turnResume = store
}

// ObserveTurnResume 在会话状态事件上维护「回合进行中」标记。
// 由 main.go 的会话事件回调调用。
//
// 规则：
//   - busy 写标记（并从「上次中断」候选中移除）；
//   - 非交棒 ready（正常结束 / 上游错误 / 手动中断的 result 都走这里）清标记；
//   - closed 故意不清：优雅退出 CloseAll 与崩溃/OOM 在进程层面都表现为 closed，
//     在这里清标会让所有中断提醒永远消失。
func (s *Server) ObserveTurnResume(sid string, ev session.Event) {
	if s.turnResume == nil || sid == "" {
		return
	}
	switch ev.Kind {
	case session.KindSessionState:
		var payload struct {
			State string `json:"state"`
		}
		if json.Unmarshal(ev.Data, &payload) != nil {
			return
		}
		switch payload.State {
		case session.StateBusy:
			hadCandidate := s.turnResume.HasInterrupted(sid)
			if err := s.turnResume.MarkBusy(sid, s.cwdForSession(sid), time.Now()); err != nil {
				s.log.Printf("写入会话中断标记失败: %v", err)
				return
			}
			if hadCandidate {
				s.broadcastTurnResumeChanged()
			}
		case session.StateReady:
			if err := s.turnResume.Clear(sid); err != nil {
				s.log.Printf("清理会话中断标记失败: %v", err)
			}
		}
	}
}

// NoteTurnResumeReplaced 在 `/clear` 更换会话 id 时迁移中断标记的键。
func (s *Server) NoteTurnResumeReplaced(from, to string) {
	if s.turnResume == nil || from == "" || to == "" || from == to {
		return
	}
	if err := s.turnResume.Rekey(from, to); err != nil {
		s.log.Printf("迁移会话中断标记失败: %v", err)
	}
}

func (s *Server) cwdForSession(sid string) string {
	if s.d.Manager != nil {
		if sess, ok := s.d.Manager.Get(sid); ok && sess != nil {
			if cwd := sess.CurrentCwd(); cwd != "" {
				return cwd
			}
		}
	}
	if s.d.Conversations != nil {
		if rec, ok := s.d.Conversations.Get(sid); ok {
			return rec.Cwd
		}
	}
	return ""
}

func (s *Server) broadcastTurnResumeChanged() {
	if s.d.Hub == nil {
		return
	}
	// 不带载荷：卡片自己重拉 GET，多设备同时收到时口径一致。
	s.d.Hub.Broadcast(systemTopic, WireEvent{Kind: "turnresume.changed", Data: json.RawMessage(`{}`)})
}

// handleInterruptedTurns 列出上次运行被中断、且尚未忽略的会话（只读，不 spawn）。
func (s *Server) handleInterruptedTurns(w http.ResponseWriter, _ *http.Request) {
	items := make([]interruptedItem, 0)
	if s.turnResume != nil {
		cands := s.turnResume.Interrupteds()
		if len(cands) > 0 {
			// 补标题：优先 conversations.json（含改名），退回转录摘要缓存。
			titles := make(map[string]string, len(cands))
			cwds := make(map[string]string, len(cands))
			if s.d.HistoryDir != "" {
				if sessions, err := history.List(s.d.HistoryDir); err == nil {
					for _, hs := range sessions {
						titles[hs.ID] = hs.Title
						cwds[hs.ID] = hs.Cwd
					}
				}
			}
			for _, c := range cands {
				// 已删除（墓碑）/ 已归档 / 已被 /clear 取代 / 没有可 --resume 转录的会话不列。
				if s.d.Conversations != nil {
					if rec, ok := s.d.Conversations.Get(c.ID); ok {
						if rec.Deleted || rec.Archived || rec.SupersededBy != "" {
							continue
						}
						if rec.Cwd != "" {
							cwds[c.ID] = rec.Cwd
						}
					}
				}
				if !s.hasTranscript(c.ID) {
					continue
				}
				title := ""
				if s.d.Conversations != nil {
					if rec, ok := s.d.Conversations.Get(c.ID); ok && rec.Title != "" {
						title = rec.Title
					}
				}
				if title == "" {
					title = titles[c.ID]
				}
				cwd := c.Cwd
				if cwd == "" {
					cwd = cwds[c.ID]
				}
				items = append(items, interruptedItem{
					ID:        c.ID,
					Cwd:       cwd,
					Title:     title,
					StartedAt: c.StartedAt,
				})
			}
		}
	}
	writeJSON(w, map[string]any{"items": items})
}

// handleDismissInterrupted 忽略部分或全部中断候选（ids 空 = 全部忽略）。
func (s *Server) handleDismissInterrupted(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	if s.turnResume != nil {
		s.turnResume.Dismiss(req.IDs)
	}
	s.broadcastTurnResumeChanged()
	writeJSON(w, map[string]any{"ok": true})
}
