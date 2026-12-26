package history

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SubagentState 是子代理收尾状态的摘要，只带前端回放要用的字段。
type SubagentState struct {
	AgentID string `json:"agent_id"`
	// ToolUseID 是发起它的那次 Agent 调用——前端靠它把状态折回对应的工具卡片。
	ToolUseID   string `json:"tool_use_id,omitempty"`
	Description string `json:"description,omitempty"`
	// Finished 表示这个子代理**已经不会再产出内容了**。
	//
	// 两个来源取或：`meta.json` 的 `finished`（claude 正常收尾时写）与转录尾部
	// （见 subagentEnded）。被 TaskStop 打断的子代理**不写 finished 也不写
	// <task-notification>**，只剩转录末尾那条 `[Request interrupted by user…]`，
	// 只看 meta 会把它永远留在「运行中」（截图复现过）。
	//
	// **收尾 ≠ 成功**：真实成败要看通知里的 status，拿不到时按「已结束但原因未知」
	// 处理，不能想当然地标成完成。
	Finished bool `json:"finished"`
	// Tokens 是这个子代理**最后一次请求**的 token 总量（prompt + output，CLI 的
	// `subagent_tokens` 口径），从它自己的转录里读出来。
	//
	// 为什么要从旁路转录补：后台子代理（`run_in_background`）的用量只出现在 stdout 的
	// `system/task_notification` 里，而写进主转录的那条 `<task-notification>` **不带
	// `<usage>`**（CLI 的模板只有 task-id / tool-use-id / task-type / output-file /
	// status / summary）。重启后主转录回放拿不到它，列表上的 token 就整条丢了。
	// 子代理自己的 jsonl 一直带着 assistant 消息的 `message.usage`，同源同口径。
	//
	// **它不是「花了多少」**：这是「最后一次请求的上下文有多大」，见 TotalTokens。
	Tokens int `json:"tokens,omitempty"`
	// TotalTokens 是这个子代理**累计消耗**的 token（每次请求的 prompt + output 求和，
	// 按 `message.id` 去重）。
	//
	// 与 `Tokens` 差一到两个数量级，两者回答的是不同问题：实测一份 97 次请求的审查
	// 子代理，最后一次请求 232K、累计 16.4M（**70 倍**）。子代理的上下文每轮都被重新
	// 读一遍，tokens 只反映最后一轮的窗口大小；要看「这个子代理干了多少活」必须用累计。
	//
	// CLI 自己没有这个数（`task_notification.usage.total_tokens` 也是最后一份快照），
	// 只能由我们整份扫它的转录。成本受 `subagentUsageCache` 兜着：文件没变（路径 +
	// mtime + size）就直接复用，实测 6.6MB / 220 行的一次全扫是 37ms。
	TotalTokens int `json:"total_tokens,omitempty"`
	// EndedAt 是子代理转录最后一行的时刻（unix 毫秒），用来在重启后算「跑了多久」。
	//
	// 后台子代理的 tool_result 只是启动回执，拿它当结束时刻会算出 0 秒；主转录里也
	// 没有 task_* 帧。转录尾部的时刻是磁盘上唯一还留着的收尾时间。
	EndedAt int64 `json:"ended_at,omitempty"`
	// Failed 表示这次 Agent 调用**根本没有起来**（CLI 直接回了 is_error）。
	//
	// 典型是并发子代理打满上限：`Concurrent subagent limit reached. …`。这种调用
	// **没有 agentId、没有转录目录**，所以按 `subagents/*.jsonl` 枚举永远找不到它
	// ——以前它只存在于主转录的那一行 tool_use 里，分页把它翻出窗口之后，页头的
	// 子代理列表就少一条（用户截图报的「子代理列表还是会缺东西」）。
	//
	// 有这条之后，前端可以从整份 `subagents` 里把它补成一张「失败」卡。
	Failed bool `json:"failed,omitempty"`
	// AgentCall 表示这一条确实是 `Agent` / `Task` 调用（而非后台命令）。
	//
	// 前端 `subagentsOnly` 靠它把「子代理」与「后台操作」分开；补建卡片时也需要它
	// ——只有 Agent 调用才该进页头那个列表。
	AgentCall bool `json:"agent_call,omitempty"`
	// Status 是 `<task-notification>` 里那句结论（completed / failed / stopped / killed …）。
	//
	// **为什么非得由后端给**：子代理的成败在磁盘上只有这一处（主转录没有 `system/task_*`
	// 行），而那条 user 行落在哪一页是随机的。翻出窗口之后前端只剩 `Finished`
	// 可用，而它是**收尾 ≠ 成功**的保守值——三个早就跑完的子代理全都显示成「已停止」、
	// 状态灯不是绿的（用户截图报的正是这个）。与用量、轮清单同一个道理：成败是整份
	// 文件的投影，不该随分页漂移。
	//
	// 原样下发、不在后端归一：状态词表（`NOTIFY_STATUS`）在实时与回放两条路径上共用
	// 前端那一张，多一份镜像就是又一次「两个说法」。
	Status string `json:"status,omitempty"`
	// StartedAt 是发起这次 Agent 调用的时刻（unix 毫秒，主转录那条 `tool_use` 的时刻）。
	//
	// 给补建的占位卡用：以前拿「这一页最后一行」当发起时刻，于是运行时长算成 0 秒
	// （截图里的 `41.7M/0s`）。真实时刻只有主转录里有。
	StartedAt int64 `json:"started_at,omitempty"`
}

// mergeAgentCalls 把「主转录里的 Agent 调用与任务通知」并进 `subagents/` 枚举出来的那份清单。
//
// 三件事：
//  1. **补上启动失败的那些**：它们没有转录目录（CLI 直接回 is_error，典型是并发
//     子代理打满上限），`subagentStates` 永远枚举不到。分页又常把它们翻出窗口，
//     于是页头的子代理列表少一条（用户截图报的「子代理列表还是会缺东西」）。
//  2. 给每条打上 `AgentCall` 标记：前端靠它区分「子代理」与「后台操作」。
//  3. **补上结论与发起时刻**：`<task-notification>` 那条 user 行落在哪一页是随机的，
//     翻出窗口之后前端只剩「已收尾」这个保守值，三个跑完的子代理全显示「已停止」。
//     见 `SubagentState.Status`。
//
// 有转录目录的那条：**状态以通知为准**（它是唯一说得出成败的地方），
// `finished` / 用量仍以转录为准（那份更完整）。没有转录目录的：按启动失败处理。
func mergeAgentCalls(states []SubagentState, calls []agentCallRef, outcomes map[string]agentOutcome) []SubagentState {
	byTool := make(map[string]int, len(states))
	byAgent := make(map[string]int, len(states))
	for i := range states {
		states[i].AgentCall = true
		if states[i].ToolUseID != "" {
			byTool[states[i].ToolUseID] = i
		}
		if states[i].AgentID != "" {
			byAgent[states[i].AgentID] = i
		}
	}
	for _, c := range calls {
		i, ok := byTool[c.toolUseID]
		if !ok && c.agentID != "" {
			// forked skill 的 meta.json 没有 toolUseId；靠 tool_result 的 agentId 认领。
			i, ok = byAgent[c.agentID]
		}
		if ok {
			if states[i].ToolUseID == "" && c.toolUseID != "" {
				states[i].ToolUseID = c.toolUseID
				byTool[c.toolUseID] = i
			}
			if states[i].Description == "" {
				states[i].Description = c.description
			}
			if states[i].StartedAt == 0 {
				states[i].StartedAt = c.startedAt
			}
			continue
		}
		// 没有转录目录：普通的 Agent 调用 = 根本没起来（并发上限等），按失败处理；
		// forked skill 是另一回事——CLI 跑了，只是转录文件不在（可能被清理），
		// 不能造一条失败卡。
		if c.forkedSkill {
			finished := true
			if o, ok := outcomes[c.agentID]; ok && o.status == "running" {
				finished = false
			}
			states = append(states, SubagentState{
				AgentID:     c.agentID,
				ToolUseID:   c.toolUseID,
				Description: c.description,
				Finished:    finished,
				AgentCall:   true,
				StartedAt:   c.startedAt,
			})
			byAgent[c.agentID] = len(states) - 1
			if c.toolUseID != "" {
				byTool[c.toolUseID] = len(states) - 1
			}
			continue
		}
		// **没有 agentId**（CLI 没给），前端靠 tool_use_id 认领卡片。
		states = append(states, SubagentState{
			ToolUseID:   c.toolUseID,
			Description: c.description,
			Finished:    true,
			Failed:      true,
			AgentCall:   true,
			StartedAt:   c.startedAt,
		})
	}
	// 结论按 task-id（= agentId）挂上去。通知早于/晚于 `subagents/` 目录出现都可能，
	// 所以这一步单独走一遍，不塞进上面的循环里。
	//
	// **没有匹配到 Agent 调用的通知直接丢掉**：同一种 `<task-notification>` 也发给
	// 后台命令与 MCP 调用，它们本来就不该出现在这份子代理清单里。
	if len(outcomes) == 0 {
		return states
	}
	byAgent = make(map[string]int, len(states))
	byToolID := make(map[string]int, len(states))
	for i := range states {
		if states[i].AgentID != "" {
			byAgent[states[i].AgentID] = i
		}
		if states[i].ToolUseID != "" {
			byToolID[states[i].ToolUseID] = i
		}
	}
	for taskID, o := range outcomes {
		// 先按 task-id（= agentId）认，认不到再按 tool_use_id——meta.json 没写出来
		// 时那条子代理可能没有 tool_use_id。两条身份键通知上都带着，取哪条都能认上。
		i, ok := byAgent[taskID]
		if !ok && o.toolUseID != "" {
			i, ok = byToolID[o.toolUseID]
		}
		if !ok {
			continue
		}
		if o.status != "" {
			states[i].Status = o.status
		}
	}
	return states
}

// LoadSubagentUsage 只取某个会话下各子代理的**累计消耗**与收尾状态。
//
// 为什么需要它：实时流里 CLI 只给「最后一次请求的上下文有多大」，真正的累计值
// 必须扫子代理转录。前端跑完一轮就重读整份主转录（几 MB / 20000 行）只为拿几个
// token 数太重，所以给一条只扫 `subagents/` 的轻量入口。
//
// 返回的是 `subagentStates` 的子集，字段名与转录里的 `subagents[]` 完全一致，
// 前端拿它喂同一个 `settleSubagents`。
func LoadSubagentUsage(projectsDir, id string) ([]SubagentState, error) {
	// 与兄弟函数同一条围栏：id 直接拼进路径，不校验就能把读路径带出 projects 目录
	// （LoadTranscriptPage / LoadSubagentTranscript / ImagePath / TranscriptPath
	// 都做了这件事，只有这里漏了）。
	if !validSessionID(id) {
		return nil, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return nil, err
	}
	return subagentStates(filepath.Dir(path), id), nil
}

// subagentStates 读 <project>/<session>/subagents/ 下每个子代理的收尾状态。
//
// 以**转录文件**为准枚举（`agent-<id>.jsonl`），meta.json 只用来补 tool_use_id /
// 描述 / `finished`。只按 meta 枚举会漏掉没写出 meta 的那些：meta 是 claude 收尾时
// 才补全的，进程被杀、会话被回收、TaskStop 打断都可能只留下 jsonl——它们恰恰是最
// 需要「已结束」判定的（前端本来还挂在 running 上）。
//
// best-effort：目录不存在、单个文件坏掉都只跳过那一条，不能让整份转录读不出来。
func subagentStates(projectDir, sessionID string) []SubagentState {
	dir := filepath.Join(projectDir, sessionID, "subagents")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]SubagentState, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "agent-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		agentID := strings.TrimSuffix(strings.TrimPrefix(name, "agent-"), ".jsonl")
		if !validAgentID(agentID) || seen[agentID] {
			continue
		}
		seen[agentID] = true
		var m SubagentMeta
		// meta 可能不存在或写了一半：读不到时结构体是零值，仍按转录判收尾。
		if b, err := os.ReadFile(filepath.Join(dir, "agent-"+agentID+".meta.json")); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		path := filepath.Join(dir, name)
		tokens, endedAt := subagentTailStats(path)
		out = append(out, SubagentState{
			AgentID:     agentID,
			ToolUseID:   m.ToolUseID,
			Description: m.Description,
			Finished:    m.Finished || subagentEnded(path),
			Tokens:      tokens,
			TotalTokens: subagentTotalTokens(path),
			EndedAt:     endedAt,
		})
	}
	return out
}

// subagentUsageCache 缓存子代理转录的**累计**用量。
//
// 为什么要缓存：`TotalTokens` 必须整份扫（每行都得看），而子代理转录可以到 6.6MB /
// 220 行，一次 37ms。列表页与回放都会走到这里，一个会话里常有十几条子代理。
// 转录只会被追加，所以按「路径 + mtime + size」缓存；文件没变就直接复用。
//
// 与 `summaryCache` 是不同的东西：那份是主转录的列表摘要，键不同、生命周期也不同。
var subagentUsageCache = struct {
	mu sync.Mutex
	m  map[string]subagentUsageEntry
}{m: map[string]subagentUsageEntry{}}

type subagentUsageEntry struct {
	modTime time.Time
	size    int64
	total   int
}

// subagentTotalTokens 从子代理转录里算出**累计** token（每次请求求和）。
//
// 口径与 CLI 的 `subagent_tokens` 不同，这是刻意的：CLI 那个数是「最后一次请求的
// 上下文」（`task_progress.usage.total_tokens` 与结束通知都用它），而一个跑了 97 次
// 请求的审查子代理，最后一次 232K、累计 16.4M——拿前者当「消耗」会小看 70 倍。
//
// 去重按 `message.id`：流式阶段同一条消息会写多行（每行只带一个内容块），
// 累加会把同一次请求算好几遍。
//
// best-effort：读不到就返回 0（调用方按「没有这个数」处理，不拿 0 冒充真值）。
func subagentTotalTokens(path string) int {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	subagentUsageCache.mu.Lock()
	if e, ok := subagentUsageCache.m[path]; ok && e.size == info.Size() && e.modTime.Equal(info.ModTime()) {
		subagentUsageCache.mu.Unlock()
		return e.total
	}
	subagentUsageCache.mu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	seen := make(map[string]bool, 64)
	total := 0
	_ = scanLines(f, 8<<20, func(_ int, line []byte) bool {
		// 粗筛：绝大多数行是 user / attachment，先按两个子串跳过，
		// 省掉整行 JSON 解码（实测这份 6.6MB 的转录里只有 220 行是 assistant）。
		if !bytes.Contains(line, []byte(`"assistant"`)) || !bytes.Contains(line, []byte(`"usage"`)) {
			return true
		}
		var rec struct {
			Type    string `json:"type"`
			Message struct {
				ID    string `json:"id"`
				Usage *struct {
					Input       int `json:"input_tokens"`
					CacheCreate int `json:"cache_creation_input_tokens"`
					CacheRead   int `json:"cache_read_input_tokens"`
					Output      int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.Type != "assistant" || rec.Message.Usage == nil {
			return true
		}
		if id := rec.Message.ID; id != "" {
			if seen[id] {
				return true
			}
			seen[id] = true
		}
		u := rec.Message.Usage
		total += u.Input + u.CacheCreate + u.CacheRead + u.Output
		return true
	})

	subagentUsageCache.mu.Lock()
	subagentUsageCache.m[path] = subagentUsageEntry{modTime: info.ModTime(), size: info.Size(), total: total}
	// 条目在删除对话时由 prunePathCache 清掉；其余时候不做后台清理——
	// 一个会话的子代理数量是个位到几十条，每条只有几个字段。
	subagentUsageCache.mu.Unlock()
	return total
}

// subagentTailStats 从子代理转录的尾部读两样东西：用量与收尾时刻。
//
//   - tokens：**最后一条带 usage 的 assistant 消息**的 `input + cache_creation +
//     cache_read + output`。这就是 CLI 的 `subagent_tokens` 口径（它取「最后一次请求」，
//     不是累加），所以与结束通知里的数字同源。
//   - endedAt：最后一条能解析出 `timestamp` 的行的时刻（unix 毫秒）。
//
// 只读文件尾部（64KB），几百 KB 的子代理转录不会整份进内存；被截断的半行直接丢掉。
// 任何一步失败都返回零值——调用方只在拿得到时补，不能因此读不出整份转录。
func subagentTailStats(path string) (tokens int, endedAt int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	const tailBytes = 64 << 10
	st, err := f.Stat()
	if err != nil {
		return 0, 0
	}
	offset := st.Size() - tailBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0, 0
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return 0, 0
	}
	// 从文件中间开始时，第一行多半是半截 JSON。
	if offset > 0 {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}
	for _, line := range bytes.Split(buf, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				Usage *struct {
					Input       int `json:"input_tokens"`
					CacheCreate int `json:"cache_creation_input_tokens"`
					CacheRead   int `json:"cache_read_input_tokens"`
					Output      int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
			endedAt = ts.UnixMilli()
		}
		if rec.Type != "assistant" || rec.Message.Usage == nil {
			continue
		}
		u := rec.Message.Usage
		// output 为 0 的是流式中间态/工具预填充，不是一次完成的请求。
		if u.Output <= 0 {
			continue
		}
		tokens = u.Input + u.CacheCreate + u.CacheRead + u.Output
	}
	return tokens, endedAt
}

// subagentEnded 判断一个子代理的转录是否已经收尾。
//
// `meta.json` 的 `finished` **不是唯一信号**：子代理被 TaskStop 打断时，claude
// 既不写 `finished`、也不写 `<task-notification>`，只在转录末尾留一条合成的
// `[Request interrupted by user]` / `… for tool use`。只看 meta 的话，这些被中断
// 的子代理重开对话后会永远停在「运行中」（实测复现）。
//
// 判据取「最后一条 user/assistant 行」：中断标记 → 收尾；assistant 的
// `stop_reason` 非空（`end_turn` / `tool_use` 之外的真收尾）→ 收尾。
// 只读文件尾部一段，不把整份子代理转录（可能几百 KB）读进内存。
func subagentEnded(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const tailBytes = 64 << 10
	st, err := f.Stat()
	if err != nil {
		return false
	}
	offset := st.Size() - tailBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return false
	}
	lines := strings.Split(string(buf), "\n")
	// 从后往前找第一条真正的内容行（sidechain 文件里也有 queue-operation 之类）。
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		// offset>0 时第一条可能是被截断的半行，解析失败就跳过。
		var rec struct {
			Type    string `json:"type"`
			Message struct {
				Content    json.RawMessage `json:"content"`
				StopReason string          `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		switch rec.Type {
		case "assistant":
			return rec.Message.StopReason == "end_turn"
		case "user":
			return isInterruptMarker(extractText(rec.Message.Content))
		}
	}
	return false
}

// SubagentMeta 是子代理转录旁的 meta.json（best-effort：读不到不算错）。
type SubagentMeta struct {
	AgentType   string `json:"agentType,omitempty"`
	Description string `json:"description,omitempty"`
	ToolUseID   string `json:"toolUseId,omitempty"`
	SpawnDepth  int    `json:"spawnDepth,omitempty"`
	Finished    bool   `json:"finished,omitempty"`
}

// SubagentTranscript 是一个子代理的对话回放。
type SubagentTranscript struct {
	Transcript
	// Agent 是 claude 给这个子代理的 id（也是任务 id）。
	Agent string        `json:"agent"`
	Meta  *SubagentMeta `json:"meta,omitempty"`
}

// LoadSubagentTranscript 读取子代理的转录。
//
// 子代理的对话**不在主转录里**：主 jsonl 没有 sidechain 行，claude 把它单独写在
// <project>/<session>/subagents/agent-<agent>.jsonl（嵌套子代理再深一层，本函数
// 只取直接子级）。所以「查看子代理对话」必须走这条旁路，不能靠回放主转录。
func LoadSubagentTranscript(projectsDir, sessionID, agentID string) (SubagentTranscript, error) {
	if !validSessionID(sessionID) || !validAgentID(agentID) {
		return SubagentTranscript{}, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, sessionID)
	if err != nil {
		return SubagentTranscript{}, err
	}
	dir := filepath.Join(filepath.Dir(path), sessionID, "subagents")
	f, err := os.Open(filepath.Join(dir, "agent-"+agentID+".jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return SubagentTranscript{}, ErrTranscriptNotFound
		}
		return SubagentTranscript{}, err
	}
	defer f.Close()

	// 子代理转录里的图片也外置：它们落在**主会话**的 `images/` 下（与主转录共用一份
	// 内容寻址目录），所以 `ImagePath(projectsDir, sessionID, sha)` 对两边都成立，
	// 删除 / 分叉也只需处理会话目录一处。
	tr, err := scanTranscript(f, agentID, true, newImageStore(filepath.Join(filepath.Dir(path), sessionID)), nil, ScanOptions{})
	if err != nil {
		return SubagentTranscript{}, err
	}
	out := SubagentTranscript{Transcript: tr, Agent: agentID}
	if b, err := os.ReadFile(filepath.Join(dir, "agent-"+agentID+".meta.json")); err == nil {
		var meta SubagentMeta
		if json.Unmarshal(b, &meta) == nil {
			out.Meta = &meta
		}
	}
	return out, nil
}

// validAgentID 只接受字母数字与 '-' '_'：agent id 来自前端，不能拼路径。
func validAgentID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}
