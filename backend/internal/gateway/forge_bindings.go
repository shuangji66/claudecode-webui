package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
	"ccweb/backend/internal/forge"
	"ccweb/backend/internal/gitctl"
	"ccweb/backend/internal/history"
)

// forge-bindings.json 结构：
//
//	{
//	  "tracked":   ["<cwd>|<url>"],            // 旧版按目录手动跟踪（保留兼容）
//	  "dismissed": ["<scope>|<url>"],          // scope = "cwd:<path>" 或 "session:<id>"（旧裸 <cwd> 也认）
//	  "sessions": {
//	    "<sessionID>": { "bindings": [{"url": ..., "origin": "created"}], "dismissed": ["<url>"] }
//	  }
//	}
//
// 会话级绑定优先：有 session_id 的面板按会话维度合并（会话绑定 + 会话所属目录的 cwd 手动跟踪），
// 没传 session_id 时退回旧版纯 cwd 行为。

type sessionForgeBindings struct {
	Bindings  []forge.Binding `json:"bindings,omitempty"`
	Dismissed []string        `json:"dismissed,omitempty"`
}

type forgeBindingsFile struct {
	Tracked   []string                         `json:"tracked"`
	Dismissed []string                         `json:"dismissed"`
	Sessions  map[string]sessionForgeBindings  `json:"sessions,omitempty"`
}

var forgeBindMu sync.Mutex

func (s *Server) forgeBindPath() string {
	return filepath.Join(s.d.Cfg.DataDir, "forge-bindings.json")
}

func (s *Server) readForgeBindings() (tracked, dismissed []string) {
	f := s.readForgeBindingsFile()
	return f.Tracked, f.Dismissed
}

func (s *Server) readForgeBindingsFile() forgeBindingsFile {
	forgeBindMu.Lock()
	defer forgeBindMu.Unlock()
	return s.readForgeBindingsFileLocked()
}

func (s *Server) readForgeBindingsFileLocked() forgeBindingsFile {
	var v forgeBindingsFile
	b, err := os.ReadFile(s.forgeBindPath())
	if err != nil || json.Unmarshal(b, &v) != nil {
		return forgeBindingsFile{}
	}
	if v.Sessions == nil {
		v.Sessions = map[string]sessionForgeBindings{}
	}
	return v
}

func (s *Server) saveForgeBindings(tracked, dismissed []string) error {
	forgeBindMu.Lock()
	defer forgeBindMu.Unlock()
	f := s.readForgeBindingsFileLocked()
	f.Tracked = tracked
	f.Dismissed = dismissed
	return s.saveForgeBindingsFileLocked(f)
}

func (s *Server) saveForgeBindingsFileLocked(f forgeBindingsFile) error {
	return atomicfile.WriteJSON(s.forgeBindPath(), f, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o755})
}

func (s *Server) loadForgeBindings(cwd string) []string {
	tracked, _ := s.readForgeBindings()
	prefix := cwd + "|"
	var out []string
	for _, k := range tracked {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out
}

// sessionDismissedSet 返回某会话（或 cwd 维度）生效的隐藏键集合。
// 会话隐藏记录同时以 "session:<id>|<url>" 与 "cwd:<path>|<url>" 判断（手动 dismiss 记对应维度）。
func isForgeDismissed(f forgeBindingsFile, sid, cwd, rawURL string) bool {
	dset := map[string]bool{}
	for _, d := range f.Dismissed {
		dset[d] = true
	}
	if dset[cwd+"|"+rawURL] || dset["cwd:"+cwd+"|"+rawURL] {
		return true
	}
	if sid != "" {
		if dset["session:"+sid+"|"+rawURL] {
			return true
		}
		sb, ok := f.Sessions[sid]
		if ok {
			for _, u := range sb.Dismissed {
				if u == rawURL {
					return true
				}
			}
		}
	}
	return false
}

// collectForgePullRefs 汇总一次列表查询应展示的 PRRef（已去重、已过滤 dismissed）。
// 返回 manualURLs 供排序优先级参考。
func (s *Server) collectForgePullRefs(f forgeBindingsFile, sid, cwd string, extraURLs []string) []forge.PRRef {
	type item struct {
		u   string
		b   bool // 会话绑定优先于 cwd 绑定排在前面
		ord int
	}
	seen := map[string]bool{}
	var items []item
	push := func(raw string) {
		ref, err := forge.ParsePRURL(raw)
		if err != nil || seen[ref.URL] {
			return
		}
		if isForgeDismissed(f, sid, cwd, ref.URL) {
			return
		}
		seen[ref.URL] = true
		items = append(items, item{u: ref.URL, ord: len(items)})
	}
	if sid != "" {
		if sb, ok := f.Sessions[sid]; ok {
			for _, b := range sb.Bindings {
				push(b.URL)
			}
		}
	}
	for _, u := range extraURLs {
		push(u)
	}
	for _, u := range s.loadForgeBindings(cwd) {
		push(u)
	}
	refs := make([]forge.PRRef, 0, len(items))
	for _, it := range items {
		if ref, err := forge.ParsePRURL(it.u); err == nil {
			refs = append(refs, ref)
		}
	}
	return refs
}

// mergeSessionBindings 向会话写入绑定（幂等，origin=created 覆盖 referenced/discovered）。
func (s *Server) mergeSessionBindings(sid string, add []forge.Binding, removeURL string, manualTrack bool) (bool, error) {
	if sid == "" {
		return false, nil
	}
	forgeBindMu.Lock()
	defer forgeBindMu.Unlock()
	f := s.readForgeBindingsFileLocked()
	sb := f.Sessions[sid]
	changed := false

	if removeURL != "" {
		nb := make([]forge.Binding, 0, len(sb.Bindings))
		for _, b := range sb.Bindings {
			if b.URL == removeURL {
				changed = true
				continue
			}
			nb = append(nb, b)
		}
		sb.Bindings = nb
		// 记录 dismissed（手动移除跟踪后不再自动恢复），同时从 cwd dismissed 里也确保有
		has := false
		for _, u := range sb.Dismissed {
			if u == removeURL {
				has = true
			}
		}
		if !has {
			sb.Dismissed = append(sb.Dismissed, removeURL)
			changed = true
		}
	}

	rank := func(o forge.PRBindingOrigin) int {
		switch o {
		case forge.OriginCreated:
			return 3
		case forge.OriginTracked:
			return 2
		case forge.OriginReferenced:
			return 1
		default:
			return 0
		}
	}
	for _, in := range add {
		if in.URL == "" {
			continue
		}
		ref, err := forge.ParsePRURL(in.URL)
		if err != nil {
			continue
		}
		in.URL = ref.URL
		if in.Origin == "" {
			in.Origin = forge.OriginReferenced
		}
		// 手动 track 清除会话级 dismissed
		if manualTrack || in.Origin == forge.OriginTracked {
			nd := make([]string, 0, len(sb.Dismissed))
			for _, u := range sb.Dismissed {
				if u == in.URL {
					changed = true
					continue
				}
				nd = append(nd, u)
			}
			sb.Dismissed = nd
		}
		// dismissed 且非手动 track 的不自动恢复
		isD := false
		for _, u := range sb.Dismissed {
			if u == in.URL {
				isD = true
			}
		}
		if isD {
			continue
		}
		updated := false
		for i := range sb.Bindings {
			if sb.Bindings[i].URL == in.URL {
				if rank(in.Origin) > rank(sb.Bindings[i].Origin) {
					sb.Bindings[i].Origin = in.Origin
					changed = true
				}
				updated = true
				break
			}
		}
		if !updated {
			sb.Bindings = append(sb.Bindings, in)
			changed = true
		}
	}

	if changed {
		if f.Sessions == nil {
			f.Sessions = map[string]sessionForgeBindings{}
		}
		f.Sessions[sid] = sb
		err := s.saveForgeBindingsFileLocked(f)
		if err != nil {
			return false, err
		}
	}
	return changed, nil
}

func (s *Server) broadcastForgeBindingsChanged(sid string) {
	if s.d.Hub != nil && sid != "" {
		s.d.Hub.Broadcast(sid, WireEvent{Kind: "forge.bindings.changed", SID: sid})
	}
}

/* ------------------------------------------------------------------ 工具结果自动发现 */

// 单会话内 Bash tool_use 的 id → command 映射（带时间戳，超 10 分钟过期清理）。
type bashCmdEntry struct {
	cmd string
	at  time.Time
}

var forgeObserveState = struct {
	mu      sync.Mutex
	pending map[string]map[string]bashCmdEntry // sid -> toolUseID -> entry
	inflight map[string]bool                    // sid|branch 正在后台查推送分支
}{pending: map[string]map[string]bashCmdEntry{}, inflight: map[string]bool{}}

// ObserveForgeFrame 观察一条 CLI 帧，自动从 gh pr create / gh pr view / git push 结果里绑定 PR。
// 只做极轻量的 JSON 解析与正则，推送分支的远端查询放后台 goroutine，绝不阻塞会话读循环。
func (s *Server) ObserveForgeFrame(sid, cliType string, raw json.RawMessage) {
	if sid == "" || len(raw) == 0 || s.d.Forge == nil {
		return
	}
	switch cliType {
	case "assistant":
		uses := forge.BashToolUsesFromAssistantFrame(raw)
		if len(uses) == 0 {
			return
		}
		forgeObserveState.mu.Lock()
		m := forgeObserveState.pending[sid]
		if m == nil {
			m = map[string]bashCmdEntry{}
			forgeObserveState.pending[sid] = m
		}
		now := time.Now()
		for k, v := range m {
			if now.Sub(v.at) > 10*time.Minute {
				delete(m, k)
			}
		}
		for id, cmd := range uses {
			m[id] = bashCmdEntry{cmd: cmd, at: now}
		}
		forgeObserveState.mu.Unlock()
	case "user":
		results := forge.BashResultsFromUserFrame(raw, s.snapshotPendingBash(sid))
		if len(results) == 0 {
			return
		}
		for _, r := range results {
			// 从 pending 消费掉（按 tool_use_id 精确删除）
			forgeObserveState.mu.Lock()
			delete(forgeObserveState.pending[sid], r.ToolUseID)
			forgeObserveState.mu.Unlock()
			urls, origins, branches := forge.ExtractFromBashToolResult(r.Command, r.IsError, r.Text)
			var bindings []forge.Binding
			for i, u := range urls {
				bindings = append(bindings, forge.Binding{URL: u, Origin: origins[i]})
			}
			if len(bindings) == 0 && !r.IsError {
				// 显式编号但输出没 URL：结合命令执行时 cwd（这里用会话当前 cwd）的远端拼 URL
				for _, numRef := range forge.ExplicitNumberRefs(r.Command) {
					if u := s.buildPRURLForSessionCwd(sid, numRef.Number, r.Command); u != "" {
						bindings = append(bindings, forge.Binding{URL: u, Origin: numRef.Origin})
					}
				}
			}
			if len(bindings) > 0 {
				changed, err := s.mergeSessionBindings(sid, bindings, "", false)
				if err == nil && changed {
					s.broadcastForgeBindingsChanged(sid)
				}
			}
			if len(branches) > 0 {
				s.schedulePushBranchDiscovery(sid, r.Command, branches)
			}
		}
	}
}

func (s *Server) snapshotPendingBash(sid string) map[string]string {
	forgeObserveState.mu.Lock()
	defer forgeObserveState.mu.Unlock()
	m := forgeObserveState.pending[sid]
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v.cmd
	}
	return out
}

// buildPRURLForSessionCwd 从命令里的 --repo owner/name 或会话当前目录的 git 远端推仓库，拼 PR URL。
func (s *Server) buildPRURLForSessionCwd(sid string, num int, command string) string {
	// 优先解析命令中的 -R / --repo
	parts := strings.Fields(command)
	ownerRepo := ""
	for i, p := range parts {
		if (p == "--repo" || p == "-R") && i+1 < len(parts) {
			ownerRepo = parts[i+1]
		} else if strings.HasPrefix(p, "--repo=") {
			ownerRepo = strings.TrimPrefix(p, "--repo=")
		}
	}
	cwd := s.sessionCwdFor(sid)
	repo := forgeRepoAt(context.Background(), cwd)
	if ownerRepo != "" {
		o := strings.SplitN(strings.TrimSuffix(ownerRepo, ".git"), "/", 2)
		if len(o) == 2 && o[0] != "" && o[1] != "" {
			host := repo.Host
			if host == "" {
				host = "github.com"
			}
			return fmt.Sprintf("https://%s/%s/%s/pull/%d", host, o[0], o[1], num)
		}
	}
	if repo.Host == "" || repo.Forge != "github" {
		return ""
	}
	return fmt.Sprintf("https://%s/%s/%s/pull/%d", repo.Host, repo.Owner, repo.Name, num)
}

func (s *Server) sessionCwdFor(sid string) string {
	if s.d.Manager != nil {
		if sess, ok := s.d.Manager.Get(sid); ok && sess != nil {
			if c := sess.CurrentCwd(); c != "" {
				return c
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

// schedulePushBranchDiscovery 对推送涉及的分支去查开放 PR（替代「查当前 checkout 分支」）。
func (s *Server) schedulePushBranchDiscovery(sid, command string, branches []string) {
	// 提取 push 远端名（若有）
	remoteName := ""
	fields := strings.Fields(command)
	for i, f := range fields {
		if f == "push" && i+1 < len(fields) && !strings.HasPrefix(fields[i+1], "-") {
			remoteName = fields[i+1]
			break
		}
	}
	go func() {
		for _, br := range branches {
			key := sid + "|" + br
			forgeObserveState.mu.Lock()
			if forgeObserveState.inflight[key] {
				forgeObserveState.mu.Unlock()
				continue
			}
			forgeObserveState.inflight[key] = true
			forgeObserveState.mu.Unlock()

			func(branch string) {
				defer func() {
					forgeObserveState.mu.Lock()
					delete(forgeObserveState.inflight, key)
					forgeObserveState.mu.Unlock()
				}()
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				cwd := s.sessionCwdFor(sid)
				if cwd == "" {
					return
				}
				// 从远端名找 URL（找不到退回默认 remote URLs 匹配）
				repo := forge.RepoRemote{}
				for _, u := range s.gitRemoteURLsForDiscovery(ctx, cwd) {
					r, err := forge.ParseRepoRemote(u)
					if err != nil || r.Forge == "" {
						continue
					}
					// push 到哪个远端：优先名字匹配（remoteName 为空时取第一个 github/gitlab 远端）
					if remoteName == "" || strings.Contains(u, remoteName+":") || strings.HasSuffix(strings.TrimSuffix(u, ".git"), "/"+remoteName) {
						repo = r
						break
					}
					if repo.Forge == "" {
						repo = r
					}
				}
				if repo.Forge == "" || !s.forgeEnabledForRepo(repo) {
					return
				}
				refs, err := s.d.Forge.FindByBranch(ctx, repo, branch)
				if err != nil || len(refs) == 0 {
					return
				}
				bindings := make([]forge.Binding, 0, len(refs))
				for _, ref := range refs {
					bindings = append(bindings, forge.Binding{URL: ref.URL, Origin: forge.OriginDiscovered})
				}
				if changed, err := s.mergeSessionBindings(sid, bindings, "", false); err == nil && changed {
					s.broadcastForgeBindingsChanged(sid)
				}
			}(br)
		}
	}()
}

func (s *Server) gitRemoteURLsForDiscovery(ctx context.Context, cwd string) []string {
	urls, err := gitctl.RemoteURLs(ctx, cwd)
	if err != nil {
		return nil
	}
	return urls
}

// BackfillSessionForgeBindings 在会话未运行（只打开转录回放）时，从落盘转录尾部回扫工具结果
// 补一次绑定（幂等，只增不删，尊重 dismissed）。仅在 GET /api/forge/pulls 带 session_id 且
// 该会话尚无绑定记录时触发一次，避免每次打开面板都扫整个转录。
func (s *Server) BackfillSessionForgeBindings(sid string) {
	if sid == "" || s.d.Forge == nil || s.d.Cfg.HistoryDir == "" {
		return
	}
	forgeBindMu.Lock()
	_, exists := s.readForgeBindingsFileLocked().Sessions[sid]
	forgeBindMu.Unlock()
	if exists {
		return
	}
	path, err := history.TranscriptPath(s.d.Cfg.HistoryDir, sid)
	if err != nil || path == "" {
		return
	}
	// 只读尾部最多 2MB（避免巨大历史会话全量进内存）
	b, err := readTailBytes(path, 2<<20)
	if err != nil {
		return
	}
	lines := strings.Split(string(b), "\n")
	pending := map[string]string{}
	var all []forge.Binding
	cwd := s.sessionCwdFor(sid)
	if cwd == "" {
		// 从转录里的 cwd 字段兜底
		for i := len(lines) - 1; i >= 0; i-- {
			var c struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal([]byte(lines[i]), &c) == nil && c.Cwd != "" {
				cwd = c.Cwd
				break
			}
		}
	}
	repoForExplicit := forge.RepoRemote{}
	if cwd != "" {
		repoForExplicit = forgeRepoAt(context.Background(), cwd)
	}
	// 按时间顺序正序扫：工具调用在前、结果在后
	for _, ln := range lines {
		if ln == "" {
			continue
		}
		raw := json.RawMessage(ln)
		var t struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &t) != nil {
			continue
		}
		if t.Type == "assistant" {
			for id, cmd := range forge.BashToolUsesFromAssistantFrame(raw) {
				pending[id] = cmd
			}
		} else if t.Type == "user" {
			// 构造临时 map（backfill 用本地 pending 而非全局状态）
			for _, r := range forge.BashResultsFromUserFrame(raw, pending) {
				delete(pending, findToolUseID(pending, r.Command))
				urls, origins, _ := forge.ExtractFromBashToolResult(r.Command, r.IsError, r.Text)
				for i, u := range urls {
					all = append(all, forge.Binding{URL: u, Origin: origins[i]})
				}
				if len(urls) == 0 && !r.IsError && cwd != "" {
					for _, numRef := range forge.ExplicitNumberRefs(r.Command) {
						repo := repoForExplicit
						if repo.Forge == "github" {
							all = append(all, forge.Binding{
								URL:    fmt.Sprintf("https://%s/%s/%s/pull/%d", repo.Host, repo.Owner, repo.Name, numRef.Number),
								Origin: numRef.Origin,
							})
						}
					}
				}
			}
		}
	}
	if len(all) == 0 {
		// 写空记录防止每次请求都重扫转录
		forgeBindMu.Lock()
		f := s.readForgeBindingsFileLocked()
		if _, ok := f.Sessions[sid]; !ok {
			f.Sessions[sid] = sessionForgeBindings{}
			_ = s.saveForgeBindingsFileLocked(f)
		}
		forgeBindMu.Unlock()
		return
	}
	changed, _ := s.mergeSessionBindings(sid, all, "", false)
	// 确保占位记录存在（即使提取到的绑定全部已被 dismissed 过滤，也不要下次再重扫转录）
	forgeBindMu.Lock()
	f := s.readForgeBindingsFileLocked()
	if _, ok := f.Sessions[sid]; !ok {
		f.Sessions[sid] = sessionForgeBindings{}
		_ = s.saveForgeBindingsFileLocked(f)
	}
	forgeBindMu.Unlock()
	if changed {
		s.broadcastForgeBindingsChanged(sid)
	}
}

func findToolUseID(m map[string]string, cmd string) string {
	for k, v := range m {
		if v == cmd {
			return k
		}
	}
	return ""
}

func readTailBytes(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
	}
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return nil, err
	}
	buf = buf[:n]
	// 丢弃第一个可能被截断的半行
	if start > 0 {
		if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
			buf = buf[idx+1:]
		}
	}
	return buf, nil
}

var backfillInflight = struct {
	mu sync.Mutex
	m  map[string]bool
}{m: map[string]bool{}}

func (s *Server) scheduleBackfillSessionForgeBindings(sid string) {
	backfillInflight.mu.Lock()
	if backfillInflight.m[sid] {
		backfillInflight.mu.Unlock()
		return
	}
	backfillInflight.m[sid] = true
	backfillInflight.mu.Unlock()
	go func() {
		defer func() {
			backfillInflight.mu.Lock()
			delete(backfillInflight.m, sid)
			backfillInflight.mu.Unlock()
		}()
		s.BackfillSessionForgeBindings(sid)
	}()
}
