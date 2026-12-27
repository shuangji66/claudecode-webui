// Package history 读取 claude 的会话转录文件，供「会话列表 / 历史回放」使用。
//
// 转录文件位置（claude 自己写入，本应用只读）：
//
//	~/.claude/projects/<cwd-slug>/<session-uuid>.jsonl
//
// 一行一个 JSON 对象。会话标题取 CLI 自己写的标题行（`custom-title` / `ai-title`），
// 没有才退回首条 user 消息的文本。
package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type transcriptLine struct {
	Type string `json:"type"`
	// UUID 是 CLI 给这一行写的身份。插话记账（`interjections.jsonl`）里存的就是它，
	// 判「这一行是不是插话」只认这个（见 `isTurnStartRow`）。
	UUID        string `json:"uuid"`
	Cwd         string `json:"cwd"`
	SessionID   string `json:"sessionId"`
	Timestamp   string `json:"timestamp"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	// 上下文压缩后 CLI 把摘要当一条 user 行塞回上下文（见 isCompactSummary）。
	IsCompactSummary          bool `json:"isCompactSummary"`
	IsVisibleInTranscriptOnly bool `json:"isVisibleInTranscriptOnly"`
	// CustomTitle / AiTitle 是 CLI 自己写进转录的标题行（`type: "custom-title"` /
	// `"ai-title"`）：终端 `/rename`、IDE 插件、`--name` 与它自己的自动标题都落在
	// 这里。同一份转录里可能有多行，**最后一行才是当前名字**。
	CustomTitle string `json:"customTitle"`
	AiTitle     string `json:"aiTitle"`
	Message     struct {
		Content json.RawMessage `json:"content"`
		// Model 只用来认出 CLI 的合成行（见 isSyntheticEmptyReply）。
		Model string `json:"model"`
	} `json:"message"`
}

// scanLines 逐行读取并回调 fn；fn 返回 false 时停止。
//
// 单行超过 limit 时只丢弃这一行、继续读后面的行。原先用 bufio.Scanner：
// 一条带 base64 图片的 tool_result 或一次大文件 Read 就能让某行超过 8MB，
// Scanner 直接返回 ErrTooLong，整次回放变成 500 —— 明明只有一行读不了。
func scanLines(r io.Reader, limit int, fn func(row int, line []byte) bool) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var buf []byte
	dropping := false
	row := 0
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			switch {
			case dropping:
				// 超长行的剩余部分，直接丢。
			case len(buf)+len(chunk) > limit:
				buf = nil
				dropping = true
			default:
				buf = append(buf, chunk...)
			}
		}
		switch {
		case err == nil:
			line := bytes.TrimRight(buf, "\r\n")
			cur := row
			row++
			if !dropping && len(line) > 0 && !fn(cur, line) {
				return nil
			}
			buf = nil
			dropping = false
		case errors.Is(err, bufio.ErrBufferFull):
			// 这一行还没读完，继续。
		case errors.Is(err, io.EOF):
			if !dropping && len(buf) > 0 {
				_ = fn(row, bytes.TrimRight(buf, "\r\n"))
			}
			return nil
		default:
			return err
		}
	}
}

// extractText 从 content（字符串或内容块数组）里取出纯文本。
func extractText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimSpace(str)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		// 图片 / 文件路径旁注是随附件自动附上的英文说明（`protocol.imageHandleText` /
		// `fileHandleText`），不是用户说的话：直接从提取文本里剔除，标题 / 预览 / 搜索
		// 才不会出现「这是啥 [Original file for the image above: …]」。
		var sb strings.Builder
		for _, b := range blocks {
			if b.Type != "text" || b.Text == "" || isImageHandleBlock(b.Text) {
				continue
			}
			if _, ok := fileHandleBlockName(b.Text); ok {
				continue
			}
			if sb.Len() > 0 {
				sb.WriteByte(' ')
			}
			sb.WriteString(b.Text)
		}
		return strings.TrimSpace(sb.String())
	}
	return ""
}

// Transcript 是一次对话的原始事件行，供前端按与实时 CLI 相同的
// normalize 逻辑回放。Lines 已过滤 sidechain / meta 行，按原始顺序排列。
type Transcript struct {
	ID        string            `json:"id"`
	Cwd       string            `json:"cwd,omitempty"`
	Lines     []json.RawMessage `json:"lines"`
	Truncated bool              `json:"truncated,omitempty"`
	// Rows 与 `Lines` **一一对应**：`Rows[i]` 是 `Lines[i]` 在 jsonl 文件里的物理行号
	// （0 基，数的是**所有**行，包括被过滤掉的 sidechain / meta）。
	//
	// 为什么不能拿 `Lines` 的下标当行号：两者差别很大——实测一条真实对话 3427 行
	// 物理行只回放 1397 条（过滤掉 sidechain、meta 与非白名单类型），同一个位置
	// 在两套坐标系里差了 2.45 倍。而「从这条回答处分叉」要把**磁盘上的行**截断到
	// 那一行（`POST /api/conversations/fork` 的 `at_seq`），按回放下标传的话，
	// 前端点「从这条回复分叉」得到的是完全不相干的一段历史（踩过：点第 12 行的
	// 分叉按钮，出来的是文件开头第 12 行的内容）。
	//
	// 少一次转换就少一处出错的机会，所以由后端直接给出，不让前端猜。
	Rows []int `json:"rows,omitempty"`
	// Subagents 是本次对话的子代理状态（`subagents/*.meta.json` 的摘要）。
	//
	// 主转录里**没有** `system/task_*` 行，后台子代理的结论只靠 `<task-notification>`
	// 那条 user 行；而被中断（TaskStop）的子代理**根本不写通知**——重开对话后它们
	// 就永远停在「运行中」，页头上一直转圈（踩过）。meta.json 的 `finished` 是唯一
	// 权威的收尾标记，所以随转录一起下发。
	Subagents []SubagentState `json:"subagents,omitempty"`
	// InterjectedUUIDs 是「哪些 user 行是插话」的 uuid 名单（宿主机记账）。
	//
	// 转录本身**没有任何字段能区分插话**：实测 2.1.330，`priority=now` 的消息与排队
	// 投递的消息在 jsonl 里字段完全相同（连 `queue-operation`、`turnPosition`、
	// `origin` 都一样）。所以这个事实只能在写 stdin 的那一刻、靠 CLI 的回显帧拿到
	// （见 session.KindInterjection），落到 `<session>/interjections.jsonl`，回放时取回。
	//
	// 老会话没有这份文件时为空——那时插话会被当成新一轮（宁可少认，也不要把两轮
	// 折成一整轮、把上一轮的回答藏掉）。
	InterjectedUUIDs []string `json:"interjected_uuids,omitempty"`
	// InjectionSets 是本次对话**按轮分组**的上下文注入清单（见 `InjectionSet`）。
	// **与 `Lines` / `Rows` 彼此独立**——它们各用各的坐标系，但都只是「读一遍这份
	// jsonl」的副产物。
	//
	// 不进 `Lines` 的两个理由：正文体积（会把对话挤出回放窗口）、行号一一对应的
	// 约束（插进去就得同时改 `Rows`，那是分叉按钮定位的命根子）。
	//
	// 按轮打包而不是给一个大列表：CLI 对没变的注入**不重写**，60% 的后续轮一条
	// attachment 都没有。逐条下发时前端分不清「这一轮没注入」与「还没读到」。
	InjectionSets []InjectionSet `json:"injection_sets,omitempty"`
	// Turns 是**整份对话**的轮清单（对齐 DSH 的 `turnOutline`）。
	//
	// 与 `Lines` 的关系：`Lines` 可能只是尾部窗口（见 `Before`），而轮清单永远是整份
	// 的——没有它，分页之后刻度条与「跳到某一轮」就只能看见已加载的那几轮，用户
	// 会以为更早的对话不存在。
	//
	// **比 `Lines` 更早的轮也要在里面**：清单只带预览（提问首行 / 回答首行，各有
	// 字符上限），体积与轮数线性相关（实测 50 轮约 6 KB），换掉的是「整份转录」。
	Turns []TurnOutline `json:"turns,omitempty"`
	// Usage 是**整份**转录的累计用量，与 `Lines` 的窗口无关。
	//
	// 与 `Turns` 同一个理由：回放是分页的（默认最近 8 轮），而「这条对话一共花了
	// 多少 token」必须覆盖整份。让前端拿一页去算会话总量，得到的只是零头——
	// 实测一条真实对话整份 105.3M、8 轮窗口 30.6M，界面上显示的累计因此掉了三分之二。
	//
	// 一次请求都没有时省略（不是 0）：前端据此走「没有这个字段」的老路，不显示累计。
	Usage *UsageState `json:"usage,omitempty"`
	// AgentCalls 是整份转录里所有 `Agent` / `Task` 调用（含**启动失败**的）。
	//
	// 不直接下发（字段是内部用的），由 `LoadTranscriptPage` 拿去和 `subagents/`
	// 那份清单合并——失败的那些没有转录目录，只有这里能知道它们存在过。
	AgentCalls []agentCallRef `json:"-"`
	// AgentOutcomes 是整份转录里每条 `<task-notification>` 给出的结论（键是 task-id）。
	//
	// 同样不直接下发：由 `LoadTranscriptPage` 并进 `Subagents[].Status`。它落在哪一页
	// 是随机的，而结论必须与分页无关（见 `SubagentState.Status`）。
	AgentOutcomes map[string]agentOutcome `json:"-"`
	// MoreBefore 表示 `Lines` 前面还有**没下发的可回放行**：「加载更早」的开关。
	//
	// **判据是「窗口被裁过」，不是「首行物理行号 > 0」**（见 window.go 的 `moreBefore`）：
	// 文件开头那几条记账行（`api-request-route` / `queue-operation`）回放时整类过滤，
	// 单轮对话也会因此长出「加载更早」按钮，点下去只有一份空页。
	MoreBefore bool `json:"more_before,omitempty"`
	// FirstSeq 是 `Lines[0]` 在**整份回放序列**里的序号（0 基）。
	//
	// 窗口从中间开始时它不为 0。前端拿 `TurnOutline.Seq - FirstSeq` 换算成窗口内
	// 下标（`Seq` 与它同一套坐标系，见 `TurnOutline`）。老后端不返回它 → 前端按 0
	// 处理，那时整份下发、两者本来相等。
	FirstSeq int `json:"first_seq,omitempty"`
	// FirstRow 是 `Lines[0]` 的物理行号；下一页的 `before` 游标就用它。
	//
	// **不直接用 `Rows[0]` 是有意的**：`Rows` 是可选字段（老后端没有），而游标不能
	// 因此退化成 0（那会让「加载更早」永远停在第一页、无限重复同一段）。
	FirstRow int `json:"first_row,omitempty"`
}

// TurnOutline 是轮清单里的一条：整份对话里每一轮都要有，**不管它的行有没有下发**。
//
// 字段刻意只留「跳转与预览」用得上的：`Seq` 是这一轮第一个可回放行在**整份转录
// 坐标系**里的下标（0 基，与 `Transcript.Rows` 同一套语义，但不含被过滤的行号——
// 它是回放序号，不是物理行号），`Row` 是物理行号（分页游标与分叉都用它）。
type TurnOutline struct {
	// Index 是轮号（0 基，按轮首 user 行数）。
	Index int `json:"index"`
	// Seq 是这一轮在**完整回放序列**里的起始下标：前端拿它当「跳到这一轮」的目标。
	//
	// **不是 `Lines` 的下标**：分页之后 `Lines` 从中间开始，两者的偏移差就是
	// `Lines[0]` 的 `Seq`。前端用 `Seq - firstSeq` 换算成窗口内的位置。
	Seq int `json:"seq"`
	// Row 是这一轮轮首行在 jsonl 里的**物理行号**（0 基）。
	//
	// 分页游标用它：`before` 传「上一页第一轮的 Row」，后端就从那一行往前取。
	// 用物理行号而不是回放序号，是因为后端必须能在不重建整份回放的前提下找到切点。
	Row int `json:"row"`
	// Prompt 是提问的首行摘要（空白折叠、50 字符上限），没有可读提问时为空串
	// （只发了图片的轮、纯命令回显的轮）。
	Prompt string `json:"prompt,omitempty"`
	// Reply 是这一轮**最后一条带正文的助手消息**的首行摘要（120 字符上限）。
	// 轮还在跑或者被中断、没有任何正文时为空串。
	Reply string `json:"reply,omitempty"`
	// Tools / Subagents 是这一轮的**工具调用次数**与**子代理个数**。
	//
	// 为什么要后端算：轨迹面板按 `Lines` 切轮，而分页时窗口外那几轮一条行都没有
	// ——界面于是显示「3 次工具 · 3 个子代理」却一行步骤都列不出来（用户截图报的
	// 就是这个：计数有、步骤空、全 `+0ms`）。这两个数是整份扫描的副产物，
	// 与窗口无关，所以由这里给。
	//
	// **口径**：`Tools` 数的是 `tool_use` 块（同一轮里重复调同一个工具算多次）；
	// `Subagents` 数的是 `Agent` / `Task` 调用（与前端 `subagentsOnly` 同一判据）。
	Tools     int `json:"tools,omitempty"`
	Subagents int `json:"subagents,omitempty"`
}

// 回放上限：太长会把浏览器和 JSON 响应一起拖垮，只保留最近的一段。
var (
	maxTranscriptLines = 20000
	maxTranscriptBytes = 16 << 20
)

// LoadTranscript 按会话 id 找到转录并读取可回放的行（整份）。
//
// id 来自历史列表 / 对话元数据，只接受字母数字与 '-' '_'，不能拼路径。
//
// **整份**是「不分页」那条路：内部测试、导出、以及没有给窗口参数的调用方。前端打开
// 对话走的是 `LoadTranscriptPage`（只回尾部几轮）。
func LoadTranscript(projectsDir, id string) (Transcript, error) {
	return LoadTranscriptPage(projectsDir, id, ScanOptions{})
}

// LoadTranscriptPage 按 id 读一份转录，只回**尾部窗口**（见 `ScanOptions`）。
//
// 与 `LoadTranscript` 是同一个实现，区别只在窗口参数：`opts` 零值时两者完全等价，
// 所以不存在「分页路径与整份路径行为不一致」这类问题。
//
// **轮清单永远是整份**：即使 `PageTurns` 只给 3 轮，`Turns` 里也有全部轮，前端才能
// 从刻度条跳到还没加载的轮。
func LoadTranscriptPage(projectsDir, id string, opts ScanOptions) (Transcript, error) {
	if !validSessionID(id) {
		return Transcript{}, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return Transcript{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Transcript{}, err
	}
	defer f.Close()
	// 主转录里丢掉 sidechain 行：子代理的消息不能混进主消息流。
	//
	// 图片外置的落点与会话旁路目录同级（`<project>/<session>/images/`），
	// 所以 `DeleteTranscript` 删会话目录时它们跟着走、`cloneSidecar` 分叉时跟着复制。
	//
	// **插话名单必须在扫之前读**：它参与轮切分（插话不新开一轮），而轮切分决定
	// 分页窗口装几轮。先扫后读的话，「窗口 8 轮里有一条插话」就会变成只有 7 轮真对话——
	// 用户报的正是「首屏 7 轮、发句话变 8、刷新又回 7」。
	interjected := loadInterjections(filepath.Dir(path), id)
	set := make(map[string]bool, len(interjected))
	for _, u := range interjected {
		set[u] = true
	}
	tr, err := scanTranscript(f, id, false, newImageStore(filepath.Join(filepath.Dir(path), id)), set, opts)
	if err != nil {
		return Transcript{}, err
	}
	tr.Subagents = mergeAgentCalls(subagentStates(filepath.Dir(path), id), tr.AgentCalls, tr.AgentOutcomes)
	tr.AgentCalls = nil
	tr.AgentOutcomes = nil
	tr.InterjectedUUIDs = interjected
	return tr, nil
}

// LocateRows 把一串「行身份」（CLI 写在每行 `uuid` 字段里的值）映射成物理行号。
//
// 为什么要它：实时流造出来的条目一开始没有行号（那时内容还没落盘），而「从这条回复
// 分叉」需要行号（`at_seq` 截的是磁盘上的行）。回合结束后转录已经写好，用实时帧
// 带回来的 `uuid` 就能把行号补齐——实测 2.1.336，同一条消息在实时帧与转录里的
// `uuid` 是**同一个值**，所以这个映射是可靠的，不需要「重读整份转录再合并」那一套
// 容易把顺序、时间戳、用量弄乱的重建。
//
// 找不到的 key 不出现在返回值里（调用方据此知道「这条还没落盘」）。
// 同一 uuid 出现多次时取**最后一次**：CLI 会把同一条消息的多个内容块拆成多行，
// 行的物理顺序就是内容顺序，取最后一个才是这条消息「结束」的位置。
func LocateRows(projectsDir, id string, keys []string) (map[string]int, error) {
	if len(keys) == 0 {
		return map[string]int{}, nil
	}
	if !validSessionID(id) {
		return nil, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k != "" {
			want[k] = true
		}
	}
	out := make(map[string]int, len(want))
	// 只认 `uuid`（外加 attachment 行的 `source_uuid`）：这里不需要走 `scanTranscript`
	// 那套过滤（被过滤掉的行同样有 uuid，而我们要的正是**所有**行的物理编号）。
	// `source_uuid` 对应被 `absorbed_mid_turn` 吸收的插话气泡（其 `rowKey` 就是 `source_uuid`，
	// 见前端 `transcriptRows.queuedCommandOf`），它的行号就是这条 attachment 所在行。
	err = scanLines(f, 8<<20, func(row int, line []byte) bool {
		var meta struct {
			UUID       string `json:"uuid"`
			Attachment struct {
				SourceUUID string `json:"source_uuid"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &meta) != nil {
			return true
		}
		if meta.UUID != "" && want[meta.UUID] {
			out[meta.UUID] = row
		}
		if meta.Attachment.SourceUUID != "" && want[meta.Attachment.SourceUUID] {
			out[meta.Attachment.SourceUUID] = row
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// TailGoalStatuses 从转录**末尾**读出「只在磁盘上、实时流不下发」的那几行。
//
// 目前两种，都验证过 stream-json **不会**发给我们（实测 2.1.337，判定失败与判定
// 成功两类会话各跑过，带不带 `--include-hook-events` 都一样）：

//   - `attachment/goal_status`（非 sentinel 的那些 = 判定结果）；
//   - `system/stop_hook_summary`（hook 汇总，带不带 hookErrors 都只有它）。
//
// 于是界面只能靠「刷新页面整份回放」才看得到——这正是用户报的「目标已达成 / 停止
// 检查失败都要刷新才出现」。前端在**回合结束**时调这个接口补一次。
//
// 为什么单独一条路径，不复用 `LoadTranscript`：那个会把整份转录扫一遍（最多 20k 行 /
// 16MB）、解每一行的 JSON、还要算行号与子代理状态。这里每轮对话结束都会被调一次，
// 拿整份扫描只为末尾几行不划算。
//
// 从文件尾往前读 `tailBytes`，按行切开、从后往前收；读不全时返回已收到的部分，
// **不报错**：调用方只是少一两条提示，下一轮结束会再试。
func TailGoalStatuses(projectsDir, id string, tailBytes int64, limit int) ([]json.RawMessage, error) {
	if !validSessionID(id) {
		return nil, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return nil, err
	}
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
	if tailBytes > 0 && size > tailBytes {
		start = size - tailBytes
	}
	buf := make([]byte, size-start)
	// ReadAt 读短（尾部那点不足一个块）时返回 io.EOF，但 buf 里已经是全部内容。
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	lines := bytes.Split(buf, []byte("\n"))
	// 起点可能切在一行中间：丢掉第一段（除非我们就是从文件头开始读的）。
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	out := make([]json.RawMessage, 0, limit)
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		// 先做一个便宜的字节预筛：这两串都在 JSON 里以 `"type":"…"` 的形式出现。
		isGoalOrHook := bytes.Contains(line, []byte("goal_status")) || bytes.Contains(line, []byte("stop_hook_summary"))
		isQueued := bytes.Contains(line, []byte("queued_command"))
		if !isGoalOrHook && !isQueued {
			continue
		}
		if !isTailOnlyRow(line) {
			continue
		}
		out = append(out, json.RawMessage(append([]byte(nil), line...)))
	}
	// 倒着收进来的，正回去（调用方按时间顺序接在消息流后面）。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// isTailOnlyRow 判断这一行是不是「只写磁盘、实时流不下发」的那种，且值得补。
//
// 两处过滤都不是多余的：
//   - `goal_status` 的 **sentinel** 行是「设 / 清目标」的回执，条件原文已经在用户的
//     `/goal …` 气泡里（`applyUser` 还原），补回去就是同一句话说两遍；
//   - `stop_hook_summary` **没有 hookErrors 就不值得说**：正常的 Stop hook 每轮都会
//     写一条，全是空数组，补回去只会在消息流末尾刷一串空提示。
func isTailOnlyRow(line []byte) bool {
	var probe struct {
		Type       string `json:"type"`
		Subtype    string `json:"subtype"`
		Attachment struct {
			Type       string `json:"type"`
			Sentinel   bool   `json:"sentinel"`
			SourceUUID string `json:"source_uuid"`
		} `json:"attachment"`
		HookErrors []string `json:"hookErrors"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		return false
	}
	switch probe.Type {
	case "attachment":
		if probe.Attachment.Type == "queued_command" {
			// 只补**人类插话**（带非空 source_uuid，前端再排除 `<task-notification>`）；
			// 通知类走 `system/task_*` 实时流，补回来会多一条「用户消息」。
			return probe.Attachment.SourceUUID != "" && !bytes.Contains(line, []byte("<task-notification>"))
		}
		return probe.Attachment.Type == "goal_status" && !probe.Attachment.Sentinel
	case "system":
		return probe.Subtype == "stop_hook_summary" && len(probe.HookErrors) > 0
	default:
		return false
	}
}
