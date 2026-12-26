package session

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// timelineToolPrefix 是内置时间线 MCP 工具名前缀（与 gateway.TimelineMCPServer 一致）。
const timelineToolPrefix = "mcp__ccweb-timeline__"

// 子代理时间线工具调用归属记录：
// 文件 `<dataDir>/timeline/<convID>.subtools.jsonl`（0600），每行一个 tool_use id 的 JSON 字符串。
//
// 为什么需要这份表：mcp-timeline 子进程与主代理共享同一个 claude 进程，环境变量里只有主会话的
// `CCWEB_CONVERSATION_ID`，MCP `tools/call` 的 `_meta` 也只有 `claudecode/toolUseId` 而没有
// agent_id；`--allowedTools` 预放行 / bypassPermissions / dontAsk 模式下连 can_use_tool 都不发。
// 实测 claude 会先把带 `parent_tool_use_id`/`agent_id` 的 `assistant` 帧写到 stdout，
// 随后（约 3ms 后）MCP 才收到 `tools/call`，且 `tool_use.id == _meta["claudecode/toolUseId"]`。
// 因此主进程读 stdout 时把「子代理发起的 timeline 写工具 id」记下来，MCP 收到调用时按 id 查表，
// 即可在不弹审批卡的前提下精准拒绝子代理修改主对话时间线（主代理完全不受影响）。

// subToolWriteMu 串行化同进程内对归属文件的追加写（多条会话各写各的 key，跨会话互不干扰）。
var subToolWriteMu sync.Mutex

// NoteSubagentTimelineToolUse 解析一条 stdout 原始行，若其中有子代理发起的 timeline 工具
// 调用，把 tool_use id 追加到归属文件。非 assistant 帧 / 非子代理 / 非时间线工具直接忽略。
func NoteSubagentTimelineToolUse(dataDir, convID string, rawLine []byte) {
	if dataDir == "" || convID == "" || len(rawLine) == 0 {
		return
	}
	// 粗筛避免对每条文本增量做整行 JSON 解码。
	if !bytes.Contains(rawLine, []byte(timelineToolPrefix)) || !bytes.Contains(rawLine, []byte(`"tool_use"`)) {
		return
	}
	var frame struct {
		Type            string `json:"type"`
		ParentToolUseID string `json:"parent_tool_use_id"`
		AgentID         string `json:"agent_id"`
		IsSidechain     bool   `json:"isSidechain"`
		Message         struct {
			Content []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(rawLine, &frame); err != nil || frame.Type != "assistant" {
		return
	}
	// 子代理帧：parent_tool_use_id / agent_id 非空，或 isSidechain=true（fork 子代理两种实测形态都覆盖）。
	if frame.ParentToolUseID == "" && frame.AgentID == "" && !frame.IsSidechain {
		return
	}
	var ids []string
	for _, c := range frame.Message.Content {
		if c.Type == "tool_use" && c.ID != "" && strings.HasPrefix(c.Name, timelineToolPrefix) {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	writeSubToolIDs(dataDir, convID, ids)
}

func writeSubToolIDs(dataDir, convID string, ids []string) {
	subToolWriteMu.Lock()
	defer subToolWriteMu.Unlock()
	dir := filepath.Join(dataDir, "timeline")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	path := filepath.Join(dir, subToolLogName(convID))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	var lines [][]byte
	for _, id := range ids {
		b, _ := json.Marshal(id)
		lines = append(lines, append(b, '\n'))
	}
	_, _ = f.Write(bytes.Join(lines, nil))
}

// subToolLogName 校验 convID 是安全文件名（UUID 36 位）后再拼后缀；非法返回空。
func subToolLogName(convID string) string {
	if len(convID) != 36 {
		return "invalid"
	}
	return convID + ".subtools.jsonl"
}

// IsSubagentTimelineToolUse 报告某个 toolUseID 是否由子代理发起（查归属文件）。
// toolUseID 为空时一律返回 false（正常 MCP 主调用都会带 _meta，缺失时不误拦主代理）。
func IsSubagentTimelineToolUse(dataDir, convID, toolUseID string) bool {
	if dataDir == "" || convID == "" || toolUseID == "" {
		return false
	}
	name := subToolLogName(convID)
	if name == "invalid" {
		return false
	}
	// 文件很小（只在子代理调时间线工具时追加几行）；若长期堆积超 256KB，只读末尾。
	path := filepath.Join(dataDir, "timeline", name)
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var data []byte
	if st.Size() > 256<<10 {
		if _, err := f.Seek(st.Size()-(256<<10), 0); err != nil {
			return false
		}
	}
	data = make([]byte, 256<<10)
	n, _ := f.Read(data)
	data = data[:n]
	// 逐行精确匹配，防止子串误撞（如 toolu_1 匹配 toolu_10）。
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var id string
		if json.Unmarshal(line, &id) == nil && id == toolUseID {
			return true
		}
	}
	return false
}
