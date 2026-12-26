package history

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Injection 是一条「上下文注入」的摘要（转录里的 `type:"attachment"` + `rendered`）。
//
// **只有元数据，没有正文**：CLI 把每次拼 prompt 塞进去的东西都写成一条 attachment，
// `rendered[0].content` 就是那段正文（实测 2.1.337，与 `api-request-blob` 里的真实
// message 逐字一致）。但它的量很大——单条 `instructions`（AGENTS.md 全文）15 KB、
// `hook_additional_context` 最大 100 KB，一份转录去重后中位仍有 **279 KB**（实测 195 份）。
// 正文进不了 `Lines`（那会把用户的对话挤出 20k 行 / 16MB 的回放窗口，而窗口是
// **从头部剪**的），展开时另走 `GET /api/history/injection-body`。
//
// 界面上它是**过程组的一类**（对齐 DSH 的 `ProcessActivity` 里的 `context`）：
// 一整组里只有注入时组头说「已注入上下文」，混在工具调用里则是透明的。
//
// **Row 的坐标系与 `Transcript.Rows` 相同**（物理行号，含被过滤的行）：摘要与
// 回放行一一对应，前端按 row 把它们插回原位。只给 row 不给下标，理由见 `Rows` 的注释。
type Injection struct {
	// Row 是这条注入在 jsonl 里的物理行号（与 `Rows` 同一套坐标系）。
	Row int `json:"row"`
	// Type 是 attachment 的类型（`environment` / `skill_listing` / `instructions` …）。
	Type string `json:"type"`
	// Role 是这条注入在线上落在哪个角色里（`system` / `user`）；空表示 CLI 没写。
	//
	// 它决定「这是系统侧提醒还是塞进用户消息里的东西」：`instructions` 的 role 是
	// `user`，而它的正文是整份 AGENTS.md——渲染时**绝不能**画成用户气泡。
	Role string `json:"role,omitempty"`
	// Size 是 `rendered` 正文的字节数（不是整行 JSON：整行还含 CLI 自己的记账字段，
	// 会大 2–3 倍，那个数字对用户没有意义）。
	Size int `json:"size"`
	// Names 是这条注入**自己写着的**结构化名单（不从正文里解析）。
	//
	// 只有界面上**单独成行**的三类才带它——因为它们各自有可读的实体名，
	// 而不是只有一句「注入了 8 KB」：
	//
	//   - `mcp_instructions_delta` → `addedNames`：连上了哪几个 MCP 服务；
	//   - `skill_listing`         → `names`：装了哪几个技能；
	//   - `instructions`          → `files[].path`：载入了哪几份 AGENTS.md。
	//
	// 其余类型（`environment` / `date` / `task_reminder` / `agent_listing_delta` …）
	// 界面上**完全不渲染**，见前端 `lib/injection`。
	Names []string `json:"names,omitempty"`
}

// InjectionSet 是一轮里的注入清单，只回**新增的那部分**。
//
// 为什么按轮打包而不是逐条：CLI 对没变的注入**不重写**（下一次 `api-request` 带
// `base` 指向上一次的 shape），实测 714 个后续轮里 **60% 一条 attachment 都没有**。
// 逐条下发时前端无法区分「这一轮没有注入」与「还没读到」，只能按轮给一个明确的空集。
//
// `Added` 为空就是「本轮沿用上一轮的上下文，没有新增」——这是最常见的形态，
// 界面据此不画任何东西。
type InjectionSet struct {
	// Turn 是这一轮的序号（0 基，按 user 行切）。前端拿它对齐到消息流里的轮次。
	Turn int `json:"turn"`
	// Added 是这一轮新写入的注入摘要（可能为空）。
	Added []Injection `json:"added,omitempty"`
}

// InjectionBody 是一条注入的正文（按物理行号取）。
//
// **只有展开时才拉**：正文的量很大（`instructions` 是整份 AGENTS.md、
// `hook_additional_context` 实测 101 KB），随转录一起下发会让每次打开对话多传几百 KB
// ——而绝大多数展开操作都不会发生。所以摘要随转录走、正文按行号现取。
type InjectionBody struct {
	// Row 是这条注入的物理行号（与 `Injection.Row` 同一个坐标系）。
	Row int `json:"row"`
	// Type 是 attachment 的类型名。
	Type string `json:"type"`
	// Role 是线上落在哪个角色里（`system` / `user`）。
	Role string `json:"role,omitempty"`
	// Text 是 `rendered` 的正文（多块按原顺序拼接）。
	Text string `json:"text"`
	// Truncated 表示正文超长被截断（`Total` 是截断前的字符数）。
	Truncated bool `json:"truncated,omitempty"`
	Total     int  `json:"total,omitempty"`
	// Files 是这条注入**涉及的文件路径**（`instructions` 才有：它一次载入多份
	// AGENTS.md）。「注入了哪几个文件」比「注入了多少字节」有用得多。
	Files []string `json:"files,omitempty"`
}

// injectionScanner 在一次扫描里积累注入摘要，并按轮分组、只留下**这一轮真正新增的**。
//
// 三件事一起做，因为都要看同一份文件、同一个行号坐标系：
//
//  1. **按轮分组**：一轮从一条轮首 user 行开始（判据只有一份，见 `isTurnStartRow`——
//     工具回包、插话、命令回显、中断标记都不算）。60% 的后续轮没有任何新注入
//     ——那个空组本身是要承认的事实。
//  2. **跨轮去重**：一条注入若与**前面任何一轮已经出现过的**同类型正文逐字相同，
//     就不算新增。依据是 CLI 的增量语义：上下文没变时它压根不重写（下一次
//     `api-request` 带 `base` 指向上一轮的 shape），写了的都是真变了的东西。
//     实测 `environment` 是唯一高频重写的：4959 条里 4764 条是 `# Environment update`，
//     内容是「工作目录从 A 换到 B」——那确实变了、该显示；而同一段文字反复写
//     （`07f42b15` 那份 66 条里 27 条逐字相同）就只是噪音。
//  3. **按类型判**：`environment` 与 `date` 各算各的，跨类型同内容不算重复。
type injectionScanner struct {
	// seen 是**整个会话里已经出现过的**「类型 → 正文集合」，跨轮累积、不重置：
	// 同一条环境说明在十轮里出现十次，只有第一次算「新增」。
	seen  map[string]map[string]bool
	turn  int // 当前轮序号（0 基；-1 表示还没见到 user 行）
	start int // 从第几轮开始收（实时补读只要末尾那几轮）
	// sets 按轮攒。**`Added` 为空的轮也在里面**——「这一轮没有新增」本身就是要
	// 回给前端的事实（60% 的后续轮如此，界面据此不画任何东西）。
	sets []InjectionSet
}

// newInjectionScanner 建一个扫描器。`start` 是**从第几轮开始收**（实时补读时只要
// 末尾那几轮，不必把整份历史都回给前端）；0 表示从头收。
func newInjectionScanner(start int) *injectionScanner {
	return &injectionScanner{turn: -1, start: start}
}

// turnStart 在见到一条轮首 user 行时推进轮号。
func (s *injectionScanner) turnStart() {
	s.turn++
	if s.turn >= s.start || s.start == 0 {
		s.sets = append(s.sets, InjectionSet{Turn: s.turn})
	}
}

// current 返回当前轮的集合；轮号还没开始或早于 `start` 时返回 nil（丢弃）。
func (s *injectionScanner) current() *InjectionSet {
	if s.turn < 0 || len(s.sets) == 0 {
		return nil
	}
	last := &s.sets[len(s.sets)-1]
	if last.Turn != s.turn {
		return nil
	}
	return last
}

// renderedBlock 是 `rendered` 数组里的一块。CLI 现在只放 `content`，
// 但数组形态意味着以后可能加别的字段，所以只声明要用的那个。
//
// **`content` 有两种形态，两种都必须认**（2026-12 实测 2.1.337）：
//
//	"content": "# Environment update\n…"                    ← 绝大多数注入
//	"content": [{"type":"text","text":"…"}, …]              ← 插话（queued_command）
//
// 早先把它声明成 `string`，于是插话那一行**整行 unmarshal 失败**，`scanTranscript`
// 的 `if json.Unmarshal(line, &meta) != nil { return true }` 直接把这一行丢掉：
// 用户亲手打的那句插话在回放里消失（刷新前有、刷新后没有），而同一行里的
// `attachment.source_uuid` 也跟着没了——插话记账认不出它，连「它是不是插话」都无从判断。
// 全库 422 份转录里 33 行踩到，全都是 `queued_command`。
//
// 所以这里自己解：字符串原样收，数组按 `text` 块拼起来。**不认识的值不报错**
// （`null` / 数字之类照旧当空串）——一行解析失败丢掉的是整条对话里的一条消息，
// 代价远大于少一段注入正文。
type renderedBlock struct {
	Content string
}

// UnmarshalJSON 同时接受字符串与 `[{type,text}]` 两种 `content`。
func (b *renderedBlock) UnmarshalJSON(data []byte) error {
	var raw struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	b.Content = renderedText(raw.Content)
	return nil
}

// renderedText 把 `content` 的两种形态折成一段文本；认不出的形态返回空串。
func renderedText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var sb strings.Builder
		for _, block := range blocks {
			// 非 text 块（图片之类）在注入里没有出现过，也没有可读正文，跳过。
			if block.Type != "" && block.Type != "text" {
				continue
			}
			sb.WriteString(block.Text)
		}
		return sb.String()
	}
	return ""
}

// 不参与渲染的 attachment：它们各有自己的通路，把它们算进「注入」会让界面重复。
//
//   - `queued_command`：插话 / 后台子代理通知，`normalize` 会还原成气泡或折进卡片；
//   - `goal_status`：`/goal` 的判定结果，走 `GoalRow`；
//   - `prompt_snapshot`：整个 system prompt + 28 个工具定义（单条 75 KB），
//     它是「这次请求的完整快照」而非一次注入，CLI 也从不给它 `rendered`；
//   - `deferred_tools_record`：CLI 自己的记账，同样从不带 `rendered`。
var injectionExcluded = map[string]bool{
	"queued_command":        true,
	"goal_status":           true,
	"prompt_snapshot":       true,
	"deferred_tools_record": true,
}

// attachmentOf 从一整行里取出 `attachment` 对象原样的 JSON。
//
// 不能把它当成 `meta` 结构体里的又一个字段（`json:"attachment"`）一起解：它与那个
// 已有的 `Attachment struct{...}` 同名同标签，encoding/json 只填其中一个、另一个
// 静默留空（实测症状是「名单全丢，连插话 / goal_status 的放行都失效」）。
func attachmentOf(line []byte) json.RawMessage {
	var probe struct {
		Attachment json.RawMessage `json:"attachment"`
	}
	if json.Unmarshal(line, &probe) != nil {
		return nil
	}
	return probe.Attachment
}

// injectionNames 从 attachment 的**结构化字段**里取实体名单（不从正文里解析：那份
// 正文可能有 100 KB，而且格式随 CLI 版本变）。
//
// 只认界面上单独成行的三类，其余返回 nil（它们完全不渲染）。
func injectionNames(attType string, att json.RawMessage) []string {
	if len(att) == 0 {
		return nil
	}
	switch attType {
	case "mcp_instructions_delta":
		// `{"addedNames":["ccweb-browser"],"addedBlocks":[…]}`：连上了哪几个服务。
		var rec struct {
			AddedNames []string `json:"addedNames"`
		}
		if json.Unmarshal(att, &rec) != nil {
			return nil
		}
		return compactNames(rec.AddedNames)
	case "skill_listing":
		// `{"names":["create-adaptable-composable",…],"skillCount":22}`：装了哪几个技能。
		var rec struct {
			Names []string `json:"names"`
		}
		if json.Unmarshal(att, &rec) != nil {
			return nil
		}
		return compactNames(rec.Names)
	case "instructions":
		// `{"files":[{"path":"/w/AGENTS.md","type":"Project","content":"…"},…]}`：
		// 载入了哪几份说明文件。**只给绝对路径**，压缩成 basename 会让人分不清
		// 根目录那份与 `frontend/AGENTS.md`——它们内容完全不同。
		var rec struct {
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		}
		if json.Unmarshal(att, &rec) != nil {
			return nil
		}
		out := make([]string, 0, len(rec.Files))
		for _, entry := range rec.Files {
			if entry.Path != "" {
				out = append(out, entry.Path)
			}
		}
		return out
	default:
		return nil
	}
}

// compactNames 去掉空串。名单可能很长（22 个技能），但它是用户要看的东西，
// 不截断——截断交给渲染层（它知道行宽）。
func compactNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, name := range in {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// observe 看一行是不是「带正文的附件注入」，是就返回一条摘要。
//
// 判据只有「类型不在排除名单里、且真的带了非空 `rendered` 正文」——**不按类型白名单**：
// CLI 的注入种类会随版本增减（2.1.335 才有 `sandbox_instructions`，2.1.330 才有
// `mcp_instructions_delta`），写死名单一定会漏掉新版那几种。
func (s *injectionScanner) observe(attType, role string, rendered []renderedBlock, att json.RawMessage, row int) (Injection, bool) {
	if attType == "" || injectionExcluded[attType] || len(rendered) == 0 {
		return Injection{}, false
	}
	// 一行的 `rendered` 通常是单块；多块时拼起来算总字节（同一段注入被拆成几块的情况
	// 实测没出现，但按块相加不会错，取首块反而会少算）。
	size := 0
	var joined strings.Builder
	for _, block := range rendered {
		size += len(block.Content)
		joined.WriteString(block.Content)
	}
	if size == 0 {
		return Injection{}, false
	}
	if s.seen == nil {
		s.seen = make(map[string]map[string]bool, 8)
	}
	content := joined.String()
	byType := s.seen[attType]
	if byType == nil {
		byType = make(map[string]bool, 4)
		s.seen[attType] = byType
	}
	// 整个会话里出现过的同一段正文就算「没变化」——不管隔了多少轮、中间夹了什么。
	dup := byType[content]
	byType[content] = true
	inj := Injection{Row: row, Type: attType, Role: role, Size: size}
	// 三类有实体名的注入带上名单（见 `Injection.Names`）：界面上它们各自单独成行。
	if names := injectionNames(attType, att); len(names) > 0 {
		inj.Names = names
	}
	// **没变化的不进清单**：它没往上下文里加任何新东西，展示出来只会让「这一轮
	// 准备了什么」变成几十行「（同前）」。这是「后续轮没变化就不渲染」的落点——
	// 过滤之后，一轮里若全是重复，`Added` 自然是空的，前端什么都不画。
	if !dup {
		if set := s.current(); set != nil {
			set.Added = append(set.Added, inj)
		}
	}
	return inj, true
}

// scanTranscript 读一份 jsonl 里可回放的行。
//
// keepSidechain 在两种调用里相反：主转录要丢掉 sidechain（那是子代理的话），
// 而子代理自己的转录文件里每一行都带 isSidechain，正是要保留的内容。
//
// interjected 是插话 uuid 名单（主转录才非空：`LoadTranscriptPage` 先读
// `interjections.jsonl` 再扫，见那里的注释）。它参与**轮切分**——插话不新开一轮，
// 所以必须与前端 `transcriptRows.interjectedPromptRows` 用同一份名单。
func scanTranscript(r io.Reader, id string, keepSidechain bool, images *imageStore, interjected map[string]bool, opts ScanOptions) (Transcript, error) {
	out := Transcript{ID: id, Lines: make([]json.RawMessage, 0, 128), Rows: make([]int, 0, 128)}
	// win 累积窗口内容并守住行数 / 字节上限（见 window.go）。
	win := newWindow(opts)
	// physical 是**文件里的物理行号**（0 基，含被过滤掉的行）：`Rows` 要用它，
	// 而 `out.Lines` 的下标是「回放序号」，两者不能混。
	physical := 0
	// turns 收整份轮清单：**不管这一轮的行有没有下发**。分页之后 `Lines` 只有尾部，
	// 而清单必须完整——否则用户以为更早的对话不存在。
	turns := newTurnCollector()
	// injections 跟着这次扫描一起积累：注入摘要与回放行走的是同一份文件、同一个
	// 物理行号坐标系，分开扫两遍只会让两份结果漂移。
	injections := newInjectionScanner(0)
	// usage 同理：**整份**累计用量。分页只影响下发多少行，不影响这里——前端拿到的
	// 一页算不出会话总量（见 usage.go 的说明）。
	usage := newUsageFold()
	// calls 收集整份转录里的 Agent 调用**与任务通知的结论**：启动失败的那些没有
	// 转录目录（`subagentStates` 枚举不到），而结论只写在 `<task-notification>`
	// 那条 user 行里、落在哪一页是随机的。两头都只能从整份扫描里补
	// （见 agentCalls 的注释）。
	calls := &agentCalls{}
	err := scanLines(r, 8<<20, func(line []byte) bool {
		row := physical
		physical++
		// 用量要在**所有过滤之前**喂：它按 message.id 去重、只看 assistant 行，
		// 与「这一行会不会下发」无关。
		usage.observe(line)
		calls.observe(line)
		var meta struct {
			Type        string `json:"type"`
			UUID        string `json:"uuid"`
			IsSidechain bool   `json:"isSidechain"`
			IsMeta      bool   `json:"isMeta"`
			Cwd         string `json:"cwd"`
			// 压缩后的续接提示（一条 16KB 的 user 行）不参与回放：前端有同一条过滤，
			// 但先在这里丢掉能省下每次压缩 16KB 的传输与解析。
			IsCompactSummary          bool `json:"isCompactSummary"`
			IsVisibleInTranscriptOnly bool `json:"isVisibleInTranscriptOnly"`
			// 被 `absorbed_mid_turn` 吸收的插话**不写 user 行**，而是写成一条
			// `type: "attachment"` 的 `queued_command`（实测 2.1.334）：
			//
			//   {"type":"attachment","attachment":{"type":"queued_command",
			//    "prompt":[{"type":"text","text":"…"}],
			//    "source_uuid":"<插话的 uuid>","humanTurn":true}}
			//
			// 插话的 uuid 在 `attachment.source_uuid` 里，不是顶层 `uuid`
			// （顶层那条是 attachment 自己的 id）。
			//
			// **出现在哪个窗口**：全库 54 条插话里 16 条走这条路，它们的前一条
			// 无一例外是 `tool_result`、后一条紧跟 `api-request`——也就是
			// 「工具调用之间」那个窗口（工具刚返回、下一次请求还没发出）。
			// 那个时刻 CLI 判成不需要打断模型，于是并进当前回合。
			// 另外 38 条落在 `assistant` 之后（工具调用还没发出），写成普通 user 行。
			//
			// 不放行的话，用户重进前端就少掉这 16 条气泡，而界面上没有任何提示——
			// 见 `interjectionRow`。
			Attachment struct {
				Type       string `json:"type"`
				SourceUUID string `json:"source_uuid"`
			} `json:"attachment"`
			// `rendered` 是 CLI 为这次注入**真正拼进 prompt 的正文**（详见 `Injection`）。
			// 这里只取字节数与角色，正文本身用完就丢——它可能有 100 KB。
			Rendered     []renderedBlock `json:"rendered"`
			RenderedRole string          `json:"renderedRole"`
			// Message 只为轮切分而留：`isTurnStartRow` 要看正文与内容块类型
			// （插话 / 命令回显 / 中断标记 / 任务通知 / 纯图片提问的判据都在正文上）。
			// `Model` 与 `transcriptLine.Message` 保持同形：`isTurnStartRow` 的入参
			// 是那个类型，字段对不上就编译不过（它的内容不参与轮切分）。
			Message struct {
				Content json.RawMessage `json:"content"`
				Model   string          `json:"model"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &meta); err != nil {
			return true
		}
		if out.Cwd == "" && meta.Cwd != "" {
			out.Cwd = meta.Cwd
		}
		// **序号先记下来**：不管这一行最终收不收，它都在整份回放序列里占一格。
		// 轮清单的 `Seq` 与窗口的 `FirstSeq` 用的是同一个计数器，漏计一格就让
		// 刻度条整体错位。
		seq := win.seqOf()
		// 轮首 user 行推进轮号（注入按轮分组，见 `InjectionSet`）。判据与前端
		// `isPromptRow` / `model.isTurnHead` 的轮切分对齐：工具回包、meta / 压缩续接行、
		// 插话、本地命令回显、中断标记、`stopped` 的后台通知都不算新一轮——
		// 用错了会让「有工具调用的那一轮」被切成好几段，界面上一轮变成多轮，
		// 分页还会按这个错数切窗口（见 `isTurnStartRow` 的注释）。
		//
		// **轮清单与注入清单在同一条判据上分叉**：轮清单要整份（含窗口外的轮），
		// 注入只收窗口内的。`isTurnStartRow` 是唯一的判据来源，别在两处各写一遍。
		turnStart := isTurnStartRow(transcriptLine{
			Type:                      meta.Type,
			UUID:                      meta.UUID,
			IsMeta:                    meta.IsMeta,
			IsCompactSummary:          meta.IsCompactSummary,
			IsVisibleInTranscriptOnly: meta.IsVisibleInTranscriptOnly,
			IsSidechain:               meta.IsSidechain,
			Message:                   meta.Message,
		}, interjected)
		if turnStart {
			injections.turnStart()
		}
		// 窗口外（`before` 之外）的行：轮清单照样要记（见下），但**行与注入都不下发**。
		stale := win.gated(row)
		// 上下文注入的摘要（见 `Injection`）。**放在所有过滤之前**：这些行本来就是
		// `attachment`，后面那个 switch 会整类丢掉；而插话 / 目标状态虽然也是
		// attachment，却各有自己的渲染路径，由 `injectionScanner` 排除。
		// 摘要**不在 `Transcript` 上逐条回传**，按轮打包见 `InjectionSets`。
		//
		// **窗口外的注入一条都不能收**：前端 `mergeInjections` 是按 `row` 把它们插回
		// 消息流原位的，而窗口里根本没有那些 row——它们会被一股脑插在**第一行之前**，
		// 变成一堆独立条目（典型症状：分页之后刷新，首轮的「上下文注入 · MCP 说明」
		// 等三行被渲染成单独的一轮）。注入只对**这一页真的下发了的行**有意义。
		if !stale {
			injections.observe(meta.Attachment.Type, meta.RenderedRole, meta.Rendered, attachmentOf(line), row)
		}
		if turnStart {
			// `seq` 是这一轮在整份序列里的起点，`row` 是物理行号。
			// `win.beginTurn` 记的是窗口内的下标（按轮裁剪要用），所以只有窗口内的
			// 轮才登记——窗口外的轮本来就不在 `win.lines` 里。
			if !stale {
				win.beginTurn()
			}
			turns.turnStart(seq, row)
			turns.setPrompt(turnPromptOf(line))
		}
		// 助手正文：记下这一轮**最新**一条的预览（轮到结尾才落定，见 `turnCollector`）。
		//
		// **必须放在 `stale` 早退之前**：轮清单是整份的，窗口外那几轮也要有回答
		// 预览——否则「还有 11 轮没加载」的悬停卡片里只有提问、没有回答，与窗口内
		// 的轮长得不一样（同一个字段在两处语义不同，是最容易留下误解的那种不一致）。
		// 轮还在跑 / 被中断时 `pendingReply` 是空串，`settleReply` 会跳过。
		//
		// **但 sidechain 与 meta 必须挡掉**（`isTurnStartRow` 之外还要单独判一次）：
		// 子代理的回答写在同一份文件里，只带 `isSidechain: true`。不挡的话「这一轮
		// 答了什么」会变成子代理说的话——界面上显示一句与实际回答无关的摘要，
		// 而主对话的真实回答被它盖掉（`setReply` 取的是最新一条）。
		if meta.Type == "assistant" && !meta.IsSidechain && !meta.IsMeta {
			turns.setReply(lineText(line))
			// 工具与子代理计数同样要覆盖整份（窗口外那几轮也要有）：
			// 轨迹面板按 `Lines` 切轮，分页时窗口外那几轮一条行都没有，界面上就
			// 只剩一个「3 次工具 · 3 个子代理」的标题、步骤区空空（用户截图报的）。
			// 放在 `stale` 早退之前，理由与 setReply 完全相同。
			turns.countTools(line)
		}
		if stale {
			return true
		}
		// 被吸收的插话：只要 source_uuid 出现在插话记账里就放行。判据用记账文件
		// （`interjected` 在下面才读得到，这里先按类型收下，真正的判定在前端——
		// 后端不该为了这一条把记账文件提前读进来，而 attachment 行本身量很小）。
		if meta.Type == "attachment" && meta.Attachment.Type == "queued_command" && meta.Attachment.SourceUUID != "" {
			win.push(line, row, seq)
			return true
		}
		if meta.IsMeta || (meta.IsSidechain && !keepSidechain) {
			return true
		}
		if meta.Type == "user" && isInjectedUserRow(meta.IsCompactSummary, meta.IsVisibleInTranscriptOnly) {
			return true
		}
		// `/goal` 的目标状态（`attachment/goal_status`）。实测 2.1.337 的四种形态：
		//
		//   {"type":"attachment","attachment":{"type":"goal_status",
		//    "met":false,"sentinel":true,"condition":"分阶段找50篇新闻"}}      ← 快照（设/清）
		//   {"...","met":false,"condition":"…","reason":"…"}                   ← 本轮未达成
		//   {"...","met":true,"condition":"…","iterations":7,"tokens":134900}  ← 达成
		//   {"...","met":false,"failed":true,"condition":"…","reason":"…"}     ← 不可能达成
		//
		// 它**只以 attachment 的形式存在**：用户敲的 `/goal …` 在转录里是
		// `<command-name>` 包装（前端 `isLocalCommandEcho` 丢掉），CLI 回显的
		// `Goal set: …` 是 `system/local_command`（同样丢掉）。而下面那个 switch 的
		// `default` 会把所有 attachment 丢掉，不放行的话目标状态条在实时流里看得见、
		// 一刷新就没了——同一个「实时造得出来、回放造不出来」的坑（见 AGENTS 的横切规则）。
		//
		// 只放行这一种：别的 attachment（`deferred_tools_record` 之类）仍然丢掉，
		// 它们的量可能不小，而且前端也不渲染。
		if meta.Type == "attachment" && meta.Attachment.Type == "goal_status" {
			win.push(line, row, seq)
			return true
		}
		switch meta.Type {
		case "user", "assistant", "system", "result":
		default:
			return true
		}
		// line 的底层数组会被复用，必须复制后再保留（`win.push` 内部会复制）。
		// 内联图片外置（见 images.go）：先改再收，截断预算算的是外置之后的体积。
		lean := externalizeOrKeep(line, images)
		win.push(lean, row, seq)
		return true
	})
	if err != nil {
		return Transcript{}, err
	}
	out.InjectionSets = injections.sets
	out.Turns = turns.finish()
	out.Usage = usage.result()
	out.AgentCalls = calls.calls
	out.AgentOutcomes = calls.outcomes
	win.result(&out)
	return out, nil
}

// isTurnStartRow 判断这一行是不是「一轮的开始」。
//
// **这是轮切分的唯一判据来源**：注入清单、轮清单、列表摘要三处都用它，别在两处各
// 写一遍（漏一条的表现是「有工具调用的那一轮被切成几段」，界面上轮次与用量全错）。
//
// 与前端 `lib/transcriptRows.isPromptRow` 是同一条规则的两份镜像：**两边都要改**。
//
// **「一轮」的判据必须以界面上看得到的轮为准**。这条曾经只挡了 tool_result / meta /
// 压缩续接行，而插话、本地命令回显、中断标记、`stopped` 的任务通知在转录里同样是
// `type:"user"` 的普通行——后端把它们都算成一轮，前端 `model.isTurnHead` 一个都不算。
// 代价不是数字难看：分页按这个数切（`PageTurns`），切点落在一条插话上，首屏就少了
// 一轮真对话，刷新前后轮数还会跳（实测 8 轮窗口装进 7 轮真对话，发一句话变 8、
// 刷新又回 7）。本机 513 份转录里这类"后端算、前端不算"的 user 行有 247 条。
//
// 四个额外判据的**数据来源**分两种，别混：
//   - 插话靠**宿主机记账**（`interjected` 名单，来自 `interjections.jsonl`）。转录里
//     `priority=now` 与排队投递的 user 行字段完全相同（实测 2.1.330，18/18 一致），
//     没有任何可推断的形状——前端 `transcriptRows.interjectedPromptRows` 用的是同一份
//     名单。名单为空（老会话）时一条都不认，插话退化成新一轮（与前端同一取舍）。
//   - 其余三种是**行本身自带的形状**（`isLocalCommandEcho` / `isInterruptMarker` /
//     `isTaskNotification` + `opensTurn`），与前端逐字同一套判据。
func isTurnStartRow(l transcriptLine, interjected map[string]bool) bool {
	if l.Type != "user" || l.IsMeta || l.IsCompactSummary || l.IsVisibleInTranscriptOnly || l.IsSidechain {
		return false
	}
	// 插话并进当前回合：它不新开一轮（与 `model.isTurnHead` 的 `!interjected` 同一条）。
	if l.UUID != "" && interjected[l.UUID] {
		return false
	}
	// 内容块形态的判定顺序与前端的 `isPromptRow` 逐条对齐：
	// 有 tool_result 就不是提问（混排也一样——`applyUser` 对那种行只回填工具卡片，
	// 不造用户气泡）；只发了图片 / PDF 的提问**是**一轮。
	var blocks []struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(l.Message.Content, &blocks) // 字符串形态解不出来时 blocks 为空
	hasToolResult, hasBinary := false, false
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			hasToolResult = true
		case "image", "document":
			hasBinary = true
		}
	}
	if hasToolResult {
		return false
	}
	if hasBinary {
		return true
	}
	text := stripContinuation(extractText(l.Message.Content))
	if text == "" {
		return false
	}
	// `/goal <条件>` 的包装行**是**一轮的开始（前端把它还原成气泡），要在
	// `isLocalCommandEcho` 之前先认领——那条正则同样匹配 `<command-name>` 包装。
	if _, ok := userInputCommandText(text); ok {
		return true
	}
	// 本地命令回显 / 中断标记 / 附图注解：都不是人说的话，不占一轮。
	if isLocalCommandEcho(text) || isInterruptMarker(text) || isImageAnnotation(text) {
		return false
	}
	// 后台任务通知：`completed` / `failed` 真的开了新一轮（前端造一条 `wake`，
	// `isTurnHead` 认它），`stopped` 不会——见 `opensTurn`。
	if isTaskNotification(text) {
		return opensTurn(text)
	}
	return true
}

// opensTurn 判定一条 `<task-notification>` 是否**真的开了新一轮**。
//
// 与前端 `transcriptRows.opensTurn` 是同一份规则（**两边都要改**）：
//   - `completed` / `failed` 会：CLI 拿到任务结果后开一轮去回答那个回报；
//   - `stopped` **不会**（实测 2.1.337）：它来自用户手动停止与「上个会话残留任务」
//     的补发，两种都没有新 init、没有正文、没有 result；
//   - 认不出状态时按老行为（算一轮）。
func opensTurn(text string) bool {
	status := strings.ToLower(tagText(text, "status"))
	if status == "" {
		return true
	}
	return status == "completed" || status == "failed"
}

// externalizeOrKeep 把内联图片换成内容地址；没有图片或没改成时返回原行。
//
// 单独抽出来是为了让调用点读起来是「一行代码」——`scanTranscript` 那段已经很长，
// 再嵌一个 `if changed` 就看不到主线了。
func externalizeOrKeep(line []byte, images *imageStore) []byte {
	if images == nil {
		return line
	}
	// 先复制：`line` 的底层数组会被 `scanLines` 复用，直接交给 `externalizeLine`
	// 再收进窗口时，窗口里留下的可能是被下一行覆盖过的内容。
	copied := append([]byte(nil), line...)
	if lean, changed := externalizeLine(copied, images); changed {
		return lean
	}
	return copied
}

// maxInjectionBody 是一次正文回传的上限（**字符数**，不是字节）。
//
// 与 DSH 的 `MAX_CHARS = 20_000` 取同一个量级：展开面板是个 141px 高的滚动区，
// 再多也读不完；而 `hook_additional_context` 实测最大 101 KB，不截断会把一次点击
// 变成一次几 MB 的传输。按字符而不是字节：中文一个字 3 字节，按字节切会切出半个字。
const maxInjectionBody = 20_000

// TailInjections 读整份转录，返回**末尾几轮**的注入清单（实时补读用）。
//
// 为什么不能像 `TailGoalStatuses` 那样只读尾部：注入是**按轮分组**的，而轮号只有
// 从文件头数才准确（工具回包也是 user 行，得逐条判）。代价不大——一次发送只读一遍，
// 而扫描本身是流式的，不保留任何行。
//
// **读不到就返回空**：新建的对话第一轮还在跑时转录可能只有一两条记账行，那不是错误。
func TailInjections(projectsDir, id string, wantTurns int) ([]InjectionSet, error) {
	empty := []InjectionSet{}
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
	// 插话名单要参与轮切分（见 `isTurnStartRow`）：这里的分组轮号必须与回放
	// （`scanTranscript`）数出来的是同一套，否则实时补读的注入会被挂到别的轮上。
	interjected := make(map[string]bool)
	for _, u := range loadInterjections(filepath.Dir(path), id) {
		interjected[u] = true
	}
	sc := newInjectionScanner(0)
	total := 0
	err = scanLines(f, 8<<20, func(line []byte) bool {
		// **行号必须在这一行处理完之前取**：用 `defer total++` 的话，回调返回时
		// 计数器已经加过了，`total-1` 拿到的是「上一行」的行号——整份清单错位一格。
		// 症状是每一行展开都拉到它**前一条**注入的正文（实测：MCP 说明那行显示的是
		// 子代理清单、技能清单那行显示的是 MCP 说明，最后一行落到 `prompt_snapshot`
		// 上、压根没有 `rendered`，于是显示「正文不可用」）。
		row := total
		total++
		var meta struct {
			Type                      string `json:"type"`
			UUID                      string `json:"uuid"`
			IsSidechain               bool   `json:"isSidechain"`
			IsMeta                    bool   `json:"isMeta"`
			IsCompactSummary          bool   `json:"isCompactSummary"`
			IsVisibleInTranscriptOnly bool   `json:"isVisibleInTranscriptOnly"`
			Attachment                struct {
				Type string `json:"type"`
			} `json:"attachment"`
			Rendered     []renderedBlock `json:"rendered"`
			RenderedRole string          `json:"renderedRole"`
			Message      struct {
				Content json.RawMessage `json:"content"`
				Model   string          `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &meta) != nil {
			return true
		}
		// **判据只有一份**（`isTurnStartRow`）：这里曾经自己抄了一份「user 且非
		// meta/sidechain 且非工具回包」，于是插话 / 命令回显 / 中断标记在这里各自
		// 多算一轮，与回放的轮号对不上。
		if isTurnStartRow(transcriptLine{
			Type:                      meta.Type,
			UUID:                      meta.UUID,
			IsMeta:                    meta.IsMeta,
			IsCompactSummary:          meta.IsCompactSummary,
			IsVisibleInTranscriptOnly: meta.IsVisibleInTranscriptOnly,
			IsSidechain:               meta.IsSidechain,
			Message:                   meta.Message,
		}, interjected) {
			sc.turnStart()
		}
		sc.observe(meta.Attachment.Type, meta.RenderedRole, meta.Rendered, attachmentOf(line), row)
		return true
	})
	if err != nil {
		return nil, err
	}
	sets := sc.sets
	if len(sets) > wantTurns {
		sets = sets[len(sets)-wantTurns:]
	}
	if sets == nil {
		return empty, nil
	}
	return sets, nil
}

// LoadInjectionBody 按物理行号读一条注入的正文。
//
// 为什么按行号而不是按类型名：同一类型的注入会出现很多次（`environment` 一份转录
// 里 66 次），按类型取只能拿到最后一条，而用户点的可能是中间那条。
//
// 行号对不上（文件在两次请求之间被压缩改写、或换了对话）时返回 `ErrTranscriptNotFound`，
// 界面据此显示「正文不可用」——比报错好。
func LoadInjectionBody(projectsDir, id string, row int) (InjectionBody, error) {
	if !validSessionID(id) {
		return InjectionBody{}, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return InjectionBody{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return InjectionBody{}, err
	}
	defer f.Close()
	var out InjectionBody
	found := false
	physical := 0
	err = scanLines(f, 8<<20, func(line []byte) bool {
		if physical != row {
			physical++
			return true
		}
		found = true
		var rec struct {
			Attachment struct {
				Type  string `json:"type"`
				Files []struct {
					Path string `json:"path"`
				} `json:"files"`
			} `json:"attachment"`
			Rendered     []renderedBlock `json:"rendered"`
			RenderedRole string          `json:"renderedRole"`
		}
		if json.Unmarshal(line, &rec) != nil {
			return false
		}
		var sb strings.Builder
		for _, block := range rec.Rendered {
			sb.WriteString(block.Content)
		}
		text := sb.String()
		out = InjectionBody{Row: row, Type: rec.Attachment.Type, Role: rec.RenderedRole, Text: text}
		for _, entry := range rec.Attachment.Files {
			if entry.Path != "" {
				out.Files = append(out.Files, entry.Path)
			}
		}
		if runes := []rune(text); len(runes) > maxInjectionBody {
			out.Text = string(runes[:maxInjectionBody])
			out.Truncated = true
			out.Total = len(runes)
		}
		return false // 找到了就不必再往下扫
	})
	if err != nil {
		return InjectionBody{}, err
	}
	if !found {
		return InjectionBody{}, ErrTranscriptNotFound
	}
	return out, nil
}
