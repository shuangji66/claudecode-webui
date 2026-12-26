package history

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxScanLines 是列表摘要单次扫描的行数上限（与回放上限同量级），
// maxTitleScanLines 是「取标题」只看头部多少行——标题来自 CLI 的标题行或首条用户消息，
// 而时间戳与消息数必须覆盖整份转录。
const (
	maxScanLines      = 20000
	maxTitleScanLines = 5000
)

// Session 是一条历史会话的摘要。
type Session struct {
	ID    string `json:"id"`
	Cwd   string `json:"cwd"`
	Title string `json:"title"`
	// UpdatedAt 是转录里**任意一行**的最后时间：整份 jsonl 的最后活动。
	//
	// **它不是侧栏那一行显示/排序用的时间**（那是 LastUserMessageAt）。它是
	// 「这份转录最后被写过」的事实，留给「孤儿转录按磁盘最近活动排」「收养老对话
	// 时估一个时间」这类场合。拿它当消息时间会让模型吐的每一行都推动侧栏排序。
	UpdatedAt time.Time `json:"updated_at"`
	// CreatedAt 是转录里第一行的时间（CLI 建会话那一刻）。
	//
	// 之前列表里的 created_at 是从 UpdatedAt 抄的，于是「创建时间」实际等于
	// 「最后活动时间」，`max(created_at, last_message_at)` 这类公式直接退化。
	CreatedAt time.Time `json:"created_at,omitzero"`
	// LastUserMessageAt 是**用户自己说的最后一句话**的时间：侧栏那一行显示、
	// 并且据此排序的时间。
	//
	// 口径对齐 DSH 的 `sessionListMetadata.lastPromptAt`（那边只在
	// `event.type === 'user/message' && data.source.kind === 'user'` 时推进）：
	// 助手正文、思考、工具调用与回包、子代理、CLI 注入的提醒都不推进它。
	// 判据见 `userRowText`，与标题口径是同一份。
	//
	// 一条从来没说过话的对话（只有助手行 / 只有注入行）这里是零值，由调用方回落
	// 到 `CreatedAt`——不要回落到 `UpdatedAt`，那等于把模型输出又算回来。
	LastUserMessageAt time.Time `json:"last_user_message_at,omitzero"`
	// FileModTime 是这份 jsonl 的**文件 mtime**。
	//
	// 它是**保留期倒计时的唯一依据**：claude 的清理 sweep（`cleanupPeriodDays`）
	// 按文件 mtime 判定，不看内容里的 timestamp（实测 2.1.346：内容时间戳 200 天前、
	// mtime 是现在的文件不会被删，反之会）。见 docs/pitfalls/persistence-replay 4.4.2。
	//
	// 所以它**不能**用 `UpdatedAt`（转录最后一行的内容时间）或 `CreatedAt` 顶替：
	// 两者与清理时刻都不是一回事，拿来算「还剩几天过期」会算出一个很有说服力但
	// 错误的数字。由 `listOnce` 在读文件**之前** stat 得到；磁盘摘要缓存里那份不权威，
	// 每次 List 都按当次 stat 覆盖。
	FileModTime time.Time `json:"file_mod_time,omitzero"`
	Messages    int       `json:"messages"`
	Project     string    `json:"project"`
}

// summaryEntry 是某份转录在上次扫描时的「身份 + 摘要」。
//
// 转录只会被追加，所以「路径 + mtime + size」不变就等于内容不变；命中时直接复用
// 摘要，不再把整份 jsonl 从头解一遍。
type summaryEntry struct {
	modTime time.Time
	size    int64
	// inode/ctime 见 `fileIdentity`：mtime+size 不足以识别「内容被整份换掉」。
	inode uint64
	ctime int64
	sess  Session
}

// summaryCache 按路径缓存列表摘要。列表接口（`GET /api/conversations` /
// `GET /api/history`）每次都把 projectsDir 下**每一份** jsonl 扫一遍（逐行 JSON
// 解码，单份上限 maxScanLines 行），在 NAS 上随对话数量与转录长度线性变贵——
// 实测 40 份 × 20000 行（407 MB）要 8.5s，而这条请求正是冷启动首屏的唯一耗时来源。
// 键是绝对路径，条目在一份转录消失时随 List 一起清掉（按目录前缀 + 本次是否见到）。
//
// 进程重启后由 `summary_disk.go` 从数据目录把上一份摘要灌回来（只 stat、不重扫），
// 所以「重启一次慢 10 秒」不会随历史增长而反复出现。
var summaryCache = struct {
	mu    sync.Mutex
	m     map[string]summaryEntry
	hits  int
	scans int
	// dirty 表示内存里比磁盘新（本次进程扫过或删过条目），List 结束时才回写一次。
	dirty bool
}{m: map[string]summaryEntry{}}

// cachedSummary 命中复用，未命中返回 false（调用方自己 summarize）。
func cachedSummary(path string, info os.FileInfo) (Session, bool) {
	summaryCache.mu.Lock()
	defer summaryCache.mu.Unlock()
	e, ok := summaryCache.m[path]
	if !ok || !e.modTime.Equal(info.ModTime()) || e.size != info.Size() {
		return Session{}, false
	}
	// mtime+size 相同还不够：保留 mtime 的整文件替换（rsync -a / cp -p / tar -x -p）
	// 会得到一个「看起来没变」的文件，侧栏那份标题与消息数会一直是旧的。
	if inode, ctime := fileIdentity(info); e.inode != inode || e.ctime != ctime {
		return Session{}, false
	}
	summaryCache.hits++
	return e.sess, true
}

func storeSummary(path string, info os.FileInfo, sess Session) {
	summaryCache.mu.Lock()
	defer summaryCache.mu.Unlock()
	inode, ctime := fileIdentity(info)
	summaryCache.m[path] = summaryEntry{modTime: info.ModTime(), size: info.Size(), inode: inode, ctime: ctime, sess: sess}
	summaryCache.scans++
	summaryCache.dirty = true
}

// pruneSummaryCache 清掉本次没见到的条目（转录被删 / 目录被改名）。
//
// 只清 dir 下的：同一进程里 List 可能被多个目录调用（测试、历史页），
// 按别的目录的扫描结果删本目录的缓存等于每次都重扫。
func pruneSummaryCache(dir string, seen map[string]bool) {
	prefix := filepath.Clean(dir) + string(filepath.Separator)
	summaryCache.mu.Lock()
	defer summaryCache.mu.Unlock()
	removed := false
	for p := range summaryCache.m {
		if strings.HasPrefix(p, prefix) && !seen[p] {
			delete(summaryCache.m, p)
			removed = true
		}
	}
	if removed {
		summaryCache.dirty = true
	}
}

// summaryStats 给测试用：命中与实扫次数。
func summaryStats() (hits, scans int) {
	summaryCache.mu.Lock()
	defer summaryCache.mu.Unlock()
	return summaryCache.hits, summaryCache.scans
}

// listCall 是一次进行中的列表扫描。
//
// 同一目录**同一时刻只跑一次**：启动预热（`WarmSummaryCache`）与前端请求会撞在一起
// ——前端那次必须等预热，而不是自己再扫一遍（两台设备同时打开就是两份并行扫描，
// 在 NAS 上是纯重复的读盘 + JSON 解码）。
type listCall struct {
	done chan struct{}
	out  []Session
	err  error
}

var listInflight = struct {
	mu sync.Mutex
	m  map[string]*listCall
}{m: map[string]*listCall{}}

// beginList 登记一次扫描。owner=true 表示调用方负责真正去扫并调用 finishList；
// owner=false 表示已有一次在跑，等它的结果即可。
func beginList(projectsDir string) (call *listCall, owner bool) {
	listInflight.mu.Lock()
	defer listInflight.mu.Unlock()
	if c, ok := listInflight.m[projectsDir]; ok {
		return c, false
	}
	c := &listCall{done: make(chan struct{})}
	listInflight.m[projectsDir] = c
	return c, true
}

func finishList(projectsDir string, c *listCall, out []Session, err error) {
	listInflight.mu.Lock()
	c.out, c.err = out, err
	if listInflight.m[projectsDir] == c {
		delete(listInflight.m, projectsDir)
	}
	listInflight.mu.Unlock()
	// 结果先写好再 close：等待方 `<-done` 之后读到的一定是完整结果。
	close(c.done)
}

// List 扫描 projectsDir 下所有转录，返回按更新时间倒序的会话摘要。
//
// 摘要按「路径 + mtime + size」缓存（见 summaryCache）：文件没变就不重扫。
// 同一目录的并发调用共享同一次扫描（见 listCall）。
func List(projectsDir string) ([]Session, error) {
	call, owner := beginList(projectsDir)
	if !owner {
		<-call.done
		return call.out, call.err
	}
	out, err := listOnce(projectsDir)
	finishList(projectsDir, call, out, err)
	return out, err
}

// WarmSummaryCache 在**启动时**后台跑一次列表扫描，把工作从「第一个前端请求」
// 挪到进程启动：落盘缓存会被灌回内存，需要重扫的那几份也在这里扫掉。
//
// 三条边界：
//   - **只读转录 + 写摘要缓存**，不 spawn 任何 claude 进程，与「后端没有启动预热」
//     （那条说的是会话进程）不是一回事；
//   - **同步登记、异步扫描**：先 `beginList` 占住这一次扫描，后端才开始监听，于是
//     随后到达的前端请求只会**搭车等待**这一次，不会自己再发起一遍；
//   - 失败只记一行日志：列表请求自己还会再试，功能不受影响。
func WarmSummaryCache(projectsDir string) {
	if projectsDir == "" {
		return
	}
	call, owner := beginList(projectsDir)
	if !owner {
		return
	}
	go func() {
		out, err := listOnce(projectsDir)
		finishList(projectsDir, call, out, err)
		if err != nil {
			log.Printf("history: 启动预热列表摘要失败（首个列表请求会现场重试）: %v", err)
		}
	}()
}

// listOnce 是一次真正的扫描（预热与 List 共用）。
func listOnce(projectsDir string) ([]Session, error) {
	// 先把上次进程留下的摘要灌回内存（没有就是空操作），结束时把有变化的写回去。
	// 两件事都只在这里做：扫描是摘要缓存的唯一入口。
	primeSummaryCacheFromDisk()
	defer flushSummaryDisk()

	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Session{}, nil
		}
		return nil, err
	}
	var out []Session
	seen := make(map[string]bool)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		projectDir := filepath.Join(projectsDir, e.Name())
		files, err := os.ReadDir(projectDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			path := filepath.Join(projectDir, f.Name())
			// mtime/size 要在读文件**之前**取：读的过程中文件还在长（claude 正在写），
			// 取晚一步会把这个偏新的键配上不完整的内容，之后就一直返回半截摘要。
			info, statErr := f.Info()
			var s Session
			if statErr == nil {
				seen[path] = true
				if cached, ok := cachedSummary(path, info); ok {
					s = cached
				} else {
					s = summarize(path, e.Name())
					storeSummary(path, info, s)
				}
				// mtime 与内容摘要的来源不同：缓存只按「mtime+size 没变」复用，
				// 而 mtime 本身**每次都可能是新的一个值**（touch 一下就变，内容不变）。
				// 相同时写两次也无害，所以这里无条件覆盖，不从缓存里带。
				s.FileModTime = info.ModTime()
			} else {
				// 刚被删掉 / 权限变了：照旧现读一次，读不出来就是空摘要。
				s = summarize(path, e.Name())
			}
			if s.ID == "" {
				s.ID = strings.TrimSuffix(f.Name(), ".jsonl")
			}
			out = append(out, s)
		}
	}
	pruneSummaryCache(projectsDir, seen)
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func summarize(path, project string) Session {
	s := Session{Project: project}
	f, err := os.Open(path)
	if err != nil {
		return s
	}
	defer f.Close()

	titleDone := false
	lines := 0
	// cliTitle 是转录里 CLI 自己写的名字（custom-title 优先于 ai-title）。
	// 它比首条用户消息更权威：用户在终端里 /rename 过之后，列表里就该叫那个名字。
	// 同一份转录可能出现多行，按出现顺序取最后一个。
	var cliCustom, cliAI string
	// 时间戳与消息数要看整份转录：只读头部 5000 行会让长对话的「最近活跃」
	// 停在第 5000 行那一刻，侧栏排序都会选错。
	_ = scanLines(f, 4<<20, func(_ int, line []byte) bool {
		lines++
		if lines > maxScanLines {
			return false
		}
		var l transcriptLine
		if err := json.Unmarshal(line, &l); err != nil {
			return true
		}
		if l.CustomTitle != "" {
			cliCustom = l.CustomTitle
		}
		if l.AiTitle != "" {
			cliAI = l.AiTitle
		}
		// 创建时间取**第一个带时间戳的行**，在 sidechain/meta 过滤**之前**：
		// 它是「这份转录什么时候开始」的事实，与那一行是不是主消息无关。
		// 放在过滤之后的话，一份以 `isMeta` 提醒开头的转录会把创建时间推到
		// 第二行，而 `queue-operation` 之类没有 type 的行又会被整条跳过。
		if s.CreatedAt.IsZero() {
			if ts, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
				s.CreatedAt = ts
			}
		}
		// 子代理消息与系统提醒不算主消息，也不能当标题——回放那边同样过滤。
		if l.IsSidechain || l.IsMeta {
			return true
		}
		if l.Cwd != "" && s.Cwd == "" {
			s.Cwd = l.Cwd
		}
		if l.SessionID != "" && s.ID == "" {
			s.ID = l.SessionID
		}
		if ts, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
			if ts.After(s.UpdatedAt) {
				s.UpdatedAt = ts
			}
			// 侧栏那一行的时间只认用户自己说的话（见 `userRowText`）。
			// **不能挪到下面 switch 的 user 分支里**：那里有一串提前 return，
			// 好几个分支（本地命令回显、中断标记、后台任务通知）都是 user 行，
			// 一旦挪进去，那些行的判定散落在各处、迟早漏一条。
			if _, ok := userRowText(l); ok {
				s.LastUserMessageAt = ts
			}
		}
		switch l.Type {
		case "user", "assistant":
			// `/goal <条件>` 的包装行要**还原成用户说的话**，不能按本地命令回显丢掉
			// （名单见 `userInputCommands`，与前端 `transcriptRows.USER_INPUT_COMMANDS`
			// 是同一份）。条件原文是用户写的，别处一个字都没有。
			//
			// 不还原的后果就是「刷新之后变未命名」：这份转录里唯一一条 user 行被
			// 当成回显跳过 → `s.Title` 停在空串 → 前端 `conversationTitle` 拿到
			// 「有消息、没标题」，显示「未命名」。而刷新前侧栏用的是本地消息流里
			// 首条用户气泡（`applyUser` 已经还原成 `/goal 找1篇新闻`），两边对不上。
			// 实测 2026-12-06：两条 `/goal 找1篇新闻` 的对话在侧栏一条显示原文、
			// 一条显示「未命名」，转录里各只有一行 `<command-name>/goal</command-name>`。
			if l.Type == "user" {
				// 压缩续接提示等注入行先挡掉：它们的正文偶尔也以 `<` 开头（拼接形态），
				// 不能让下面那个还原分支抢在它前面。
				if isInjectedUserRow(l.IsCompactSummary, l.IsVisibleInTranscriptOnly) {
					return true
				}
				if restored, ok := userInputCommandText(extractText(l.Message.Content)); ok {
					s.Messages++
					if !titleDone && lines <= maxTitleScanLines {
						s.Title = truncate(restored, 80)
						titleDone = true
					}
					return true
				}
			}
			// 本地斜杠命令的回显（/model 的 `<local-command-stdout>`、`<command-name>`
			// 包装）也被写成 user 行。它们既不该计数，更不能当会话标题——否则列表里
			// 会出现一条叫 "Set model to `x`" 的对话。
			if l.Type == "user" && isLocalCommandEcho(extractText(l.Message.Content)) {
				return true
			}
			// 中断标记同理：它不是用户说的话（「先中断、再发消息」的对话会被命名成
			// “[Request interrupted by user]”），也不该算一条消息。
			if l.Type == "user" && isInterruptMarker(extractText(l.Message.Content)) {
				return true
			}
			// CLI 那句「没有需要回答的东西」的合成回答（`model: "<synthetic>"` +
			// `No response requested.`，实测 2.1.346：中断 → 重启进程 → 再发消息时
			// 它会被写进转录，且**从不下发实时流**）。它不是模型说的话，前端的
			// `applyAssistant` 已经跳过它——这里不跳过的话，列表里的消息数会比
			// 界面上多一条，而且侧栏悬浮预览会把「模型回复」显示成这句英文。
			if l.Type == "assistant" && isSyntheticEmptyReply(l.Message.Model, l.Message.Content) {
				return true
			}
			// 后台任务通知（`<task-notification>`）也是 CLI 注入的 user 行：
			// 它既不是提问，也不能当标题——否则一条以「后台命令跑完了」开头的对话
			// 在列表里会叫 `<task-notification> <task-id>…`。
			if l.Type == "user" && isTaskNotification(extractText(l.Message.Content)) {
				return true
			}
			// 附图注解（`[Image: source: …]`）同样是 CLI 加的：转录里它带 isMeta，
			// 这里根本读不到（scanTranscript 已经丢了），但**同一帧到了实时流上
			// 没有 isMeta**（实测 2.1.330）。计数与标题在这条路上是转录算的，
			// 所以这一步只是双保险；真正的修复在前端 `isImageAnnotation`。
			if l.Type == "user" && isImageAnnotation(extractText(l.Message.Content)) {
				return true
			}
			// 压缩后的续接提示同理（见 isInjectedUserRow / stripContinuation）：
			// 整条是微缩摘要就直接跳过；与用户那句话拼在一起时只留用户那半句。
			// 不挡的话压缩过一轮的对话在侧栏里会叫
			// "This session is being continued from a previous conversation…"。
			//
			// **只决定「能不能当标题」，不决定「算不算一条消息」**：`tool_result` 与
			// 只有图片/PDF 的提问 `extractText` 同样是空串，按空串就跳过会把它们从
			// 消息数里一起抹掉（实测一份真实转录从 567 掉到 372）。这里只有续接提示
			// 本身不该计数，它与上面几个 `return true` 是同一类注入行。
			userText := ""
			if l.Type == "user" {
				if isInjectedUserRow(l.IsCompactSummary, l.IsVisibleInTranscriptOnly) {
					return true
				}
				userText = stripContinuation(extractText(l.Message.Content))
			}
			s.Messages++
			if l.Type == "user" && !titleDone && lines <= maxTitleScanLines {
				if txt := userText; txt != "" {
					s.Title = truncate(txt, 80)
					titleDone = true
				}
			}
		}
		return true
	})
	if cliCustom != "" {
		// CLI 自己记下的名字（终端 /rename、IDE 插件、--name）优先：
		// 它是唯一能代表「这条对话现在叫什么」的权威来源。
		s.Title = truncate(cliCustom, 80)
	} else if cliAI != "" {
		s.Title = truncate(cliAI, 80)
	}
	// 仍然没有标题就**留空**，不要拿文件名（= 会话 id）兜底。
	//
	// 这里曾经写 `s.Title = strings.TrimSuffix(filepath.Base(path), ".jsonl")`，
	// 于是 UI 里出现了两种「显示 id」：
	//   ① 只发了图片/PDF 的对话——`extractText` 是空串，没有可命名的正文，
	//      标题就永久停在 UUID 上（`maybeGenerateTitle` 对空正文也直接返回，
	//      连自动标题都不会有）；
	//   ② 新对话发出首条消息后的那个窗口——CLI 还没把首条 user 行写进 jsonl，
	//      摘要扫不到正文，`watchFirstTranscript` 恰好在此时广播列表变更，
	//      侧栏就从「新对话」闪一下 UUID 再变成标题。
	// 空串的含义是明确的（「还没有标题」），由前端决定占位文案：
	// 有内容但没有文字可命名 →「未命名」，一条消息都没有 →「新对话」。
	return s
}

// TitleMessages 返回一份转录里可用于生成标题的人类消息正文，按时间顺序。
//
// 过滤规则与 summarize 的标题口径一致：sidechain / meta、本地命令回显、中断标记、
// 后台任务通知、附图注解、压缩续接提示都不算「人说的话」。budget 是累计正文的
// 字节上限；超过时返回 truncated=true，调用方应保留旧标题（与 DSH 的
// maxInputBytes 行为一致：不截断输入）。cliTitle 是转录里 CLI 自己写的名字
// （custom-title 优先于 ai-title）；非空表示这条对话已经有权威标题，自动标题
// 不应再覆盖它。
func TitleMessages(projectsDir, id string, budget int) ([]string, string, bool, error) {
	if !validSessionID(id) {
		return nil, "", false, ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return nil, "", false, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", false, err
	}
	defer f.Close()

	var out []string
	var cliCustom, cliAI string
	total := 0
	lines := 0
	truncated := false
	err = scanLines(f, 4<<20, func(_ int, line []byte) bool {
		// 与列表摘要取标题同一个上限：长对话不会因为「正文没到 4KB」而把整份
		// 转录读一遍。标题只是尽力而为，前缀 + 当前消息已经足够。
		lines++
		if lines > maxTitleScanLines {
			return false
		}
		var l transcriptLine
		if json.Unmarshal(line, &l) != nil {
			return true
		}
		if l.CustomTitle != "" {
			cliCustom = l.CustomTitle
		}
		if l.AiTitle != "" {
			cliAI = l.AiTitle
		}
		if l.IsSidechain || l.IsMeta {
			return true
		}
		text, ok := titleEligibleUserText(l)
		if !ok {
			return true
		}
		if budget > 0 && total+len(text) > budget {
			truncated = true
			return false
		}
		out = append(out, text)
		total += len(text)
		return true
	})
	if err != nil {
		return nil, "", false, err
	}
	cliTitle := cliCustom
	if cliTitle == "" {
		cliTitle = cliAI
	}
	return out, cliTitle, truncated, nil
}

// titleEligibleUserText 取出「可以拿来当标题输入」的 user 行正文。
//
// 与 summarize 里那串过滤是同一口径（同一份转录、同一批注入行）。这里不再数
// 消息数，只关心正文，所以 tool_result / 纯图片行（extractText 为空）直接跳过。
func titleEligibleUserText(l transcriptLine) (string, bool) {
	if l.Type != "user" {
		return "", false
	}
	if isInjectedUserRow(l.IsCompactSummary, l.IsVisibleInTranscriptOnly) {
		return "", false
	}
	text := extractText(l.Message.Content)
	// `/goal <条件>` 先还原成用户敲的那句话（与 summarize 同一份名单）：不还原的话
	// every-prompt 节奏下这条对话永远拿不到条件原文当标题输入。
	if restored, ok := userInputCommandText(text); ok {
		return restored, true
	}
	if isLocalCommandEcho(text) || isInterruptMarker(text) || isTaskNotification(text) || isImageAnnotation(text) {
		return "", false
	}
	text = stripContinuation(text)
	if text == "" {
		return "", false
	}
	return text, true
}

// userRowText 判定一行是不是「用户自己说的话」，并给出它的正文（可能为空串）。
//
// **与 `titleEligibleUserText` 的区别只有一条**：只发了图片 / 附件、没有文字的那条
// 提问也算用户说的话（正文是空串）。两件事的判据本来就该分开：
//   - 标题需要正文，没文字就没法当标题 → `titleEligibleUserText` 返回 false；
//   - 时间只需要「他说了话」这个事实 → 这里返回 true，调用方照样推进时间戳。
//
// 反过来 `tool_result` 必须返回 false：它也是 user 行、`extractText` 也是空串，
// 但它是工具回包，不是人说的（实测一份真实转录里 tool_result 占 user 行的 97%，
// 按它推进时间就等于按「模型调到第几个工具」排序）。
func userRowText(l transcriptLine) (string, bool) {
	if l.Type != "user" {
		return "", false
	}
	if isInjectedUserRow(l.IsCompactSummary, l.IsVisibleInTranscriptOnly) {
		return "", false
	}
	text := extractText(l.Message.Content)
	if restored, ok := userInputCommandText(text); ok {
		return restored, true
	}
	if isLocalCommandEcho(text) || isInterruptMarker(text) || isTaskNotification(text) || isImageAnnotation(text) {
		return "", false
	}
	text = stripContinuation(text)
	if text != "" {
		return text, true
	}
	// 走到这里只有两种可能：正文抽不出文字（图片 / 附件提问），或者只有 tool_result。
	// 后者不是人说的话——按内容块类型分开，不要按「文本为空」一刀切。
	if hasToolResultOnly(l.Message.Content) {
		return "", false
	}
	return "", true
}
