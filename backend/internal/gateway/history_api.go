package gateway

import (
	"ccweb/backend/internal/conversation"
	"ccweb/backend/internal/history"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// handleHistoryPreview 返回会话的最近几句，供侧栏悬浮预览。
//
// 只读转录尾部，不进列表接口：列表要快，预览是按需的。
func (s *Server) handleHistoryPreview(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	preview, err := history.LoadPreview(s.d.HistoryDir, id)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			writeErr(w, err.Error(), http.StatusNotFound)
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, preview)
}

// handleHistoryExport 把一次会话的原始日志打包成 zip 下载。
//
// 内容是 claude 自己写的文件（主转录 + 子代理转录 + meta），原样打包不解析：
// 用户要的是「原始日志」，能拿去别处复盘。
func (s *Server) handleHistoryExport(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	// 先判存在再写响应头：否则 404 会变成「下载了一个坏 zip」。
	if !history.SessionLogExists(s.d.HistoryDir, id) {
		writeErr(w, history.ErrTranscriptNotFound.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "claude-session-"+id+".zip"))
	w.Header().Set("Cache-Control", "no-store")
	if err := history.WriteSessionZip(w, s.d.HistoryDir, id); err != nil {
		// 响应头已经发出去了，只能记日志；前端会拿到一个不完整的 zip。
		s.log.Printf("history: 导出会话 %s 失败: %v", id, err)
	}
}

// 一次回放默认回几轮。
//
// **为什么按轮而不是按条数 / 字节**：用户读的单位是轮。按条数切会把一轮切成两半
// （前端 `lib/turns.windowStart` 也守着同一条）；按字节切更糟，切点完全随机。
//
// 取 8：实测这台机器上一轮平均几十条 item、几十 KB，8 轮足够让最近的工作全在首屏里，
// 而 60 轮以上的老对话也不会白白多传几十倍。**这不是「取多少历史」的上限**——
// 「加载更早」每次再要 8 轮，直到文件头。
const defaultPageTurns = 8

// handleHistoryTranscript 返回一次对话的原始事件行，前端用与实时流相同的
// normalize 逻辑回放。
//
// id 只允许 UUID 字符，不能拼路径。
//
// 两个可选查询参数控制**尾部窗口**（见 history.scanOptions）：
//   - `turns`：这一页最多几轮（默认 8，上限 200）；传 0 表示整份。
//   - `before`：物理行号游标，只回它之前的行（「加载更早」用）。
//
// 响应里 `turns` 始终是**整份**轮清单，与窗口无关——前端靠它画刻度条、跳转到
// 还没加载的轮。
func (s *Server) handleHistoryTranscript(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	opts, err := pageOptions(r)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	tr, err := history.LoadTranscriptPage(s.d.HistoryDir, id, opts)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			writeErr(w, err.Error(), http.StatusNotFound)
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// 运行中的子代理（尤其是 context: fork 的技能）在磁盘上还没有 tool_use_id，
	// 用会话的实时任务表补上——否则刷新时前端会把它补成一张假的占位卡。
	tr.Subagents = s.withLiveSubagents(id, tr.Subagents)
	// 用量投影：内存 tracker 优先（含当前进程刚结算、还没写进转录的请求），
	// 否则用整份转录 fold；窗口补自对话元数据，decode 补自 session_stats。
	var persistedUsage json.RawMessage
	if s.d.Conversations != nil {
		if rec, ok := s.d.Conversations.Get(id); ok {
			persistedUsage = rec.Usage
		}
	}
	tr.Usage = s.hostUsageState(id, tr.Usage, persistedUsage)
	// session_stats 与 transcript 分开来自对话元数据：转录用的是 claude 的 jsonl，
	// 不含首字时间，decode 统计只能由后端在实时流上量并落盘。
	writeJSON(w, struct {
		history.Transcript
		SessionStats *conversation.SessionStats `json:"session_stats,omitempty"`
	}{Transcript: tr, SessionStats: s.sessionStatsOf(id)})
}

// maxPageTurns 是 `turns` 参数的上限。
//
// 不设的话一次请求能把整份大转录要走（那条路仍然有 `maxTranscriptLines` / 16 MB
// 兜底，但配额是给「真的需要」的场景留的，不是给一个随手写的查询参数）。200 轮
// 远超任何正常阅读窗口。
const maxPageTurns = 200

// pageOptions 解析 `turns` / `before` 两个查询参数。
//
// 缺省（都不给）= 分页默认值；显式 `turns=0` = 整份（导出、调试、老客户端）。
// **非法值报 400 而不是静默忽略**：把 `turns=abc` 当成默认值会让「为什么我要求
// 整份却只拿到 8 轮」变成一个查不出来的问题。
func pageOptions(r *http.Request) (history.ScanOptions, error) {
	opts := history.ScanOptions{PageTurns: defaultPageTurns}
	if raw := strings.TrimSpace(r.URL.Query().Get("turns")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > maxPageTurns {
			return opts, fmt.Errorf("turns 非法（0–%d）", maxPageTurns)
		}
		opts.PageTurns = n
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("before")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > injectionBodyRowLimit {
			return opts, fmt.Errorf("before 非法（0–%d）", injectionBodyRowLimit)
		}
		opts.Before = n
	}
	return opts, nil
}

// handleHistoryImage 返回转录里被外置的一张图片的原始字节。
//
// 为什么要这条接口：转录里的图片是 claude 内联写成 base64 的（实测全库 453 处、
// 共 103 MB），而 base64 几乎压不动——打开一条对话要传的那几 MB 里大头就是图片。
// 后端在回放时把它们落到会话旁路目录（见 history/images.go），前端 `<img>` 直接
// 指向这里，浏览器按内容地址缓存，刷新 / 重进都不再重传。
//
// 三条约束：
//   - **内容寻址**（文件名就是 sha256），所以可以 `immutable` 缓存一年：同一个 URL
//     的字节永远不会变；
//   - ref 只接受 64 位十六进制，拼路径前挡住 `../`（见 `history.ImagePath`）；
//   - 与 `/api/fs/raw` 同一条规矩：**类型白名单 + `CSP: sandbox`**，不让工作区外的
//     内容以同源页面执行脚本。这里的字节来自转录，理论上受控，但转录可能被手改。
func (s *Server) handleHistoryImage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if id == "" || ref == "" {
		writeErr(w, "missing id or ref", http.StatusBadRequest)
		return
	}
	path, err := history.ImagePath(s.d.HistoryDir, id, ref)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			writeErr(w, err.Error(), http.StatusNotFound)
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// 先按内容嗅探媒体类型，再核对白名单：文件名是 sha，没有扩展名可依据。
	head := make([]byte, 512)
	n, _ := f.Read(head)
	ctype := http.DetectContentType(head[:n])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	mediaType := strings.TrimSpace(strings.SplitN(ctype, ";", 2)[0])
	if !allowedRawTypes[mediaType] {
		writeErr(w, "该文件类型不支持内嵌预览", http.StatusUnsupportedMediaType)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	// 内容寻址 = 字节永不改变，可以放心让浏览器长期缓存。
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'")
	h.Set("Content-Disposition", "inline")
	http.ServeContent(w, r, ref, info.ModTime(), f)
}

// handleHistoryRows 把一串行身份（CLI 每行的 `uuid`）换成物理行号。
//
// 给「从这条回复分叉」用：实时跑出来的回答一开始没有行号（还没落盘），回合结束后
// 用它把行号补齐，那颗按钮就不必等用户刷新页面才出现。
//
// 用 GET + 逗号分隔的 keys 而不是 POST：这是**只读**查询、幂等，而且 key 是 uuid，
// 天然不含逗号。数量上限放在 `maxLocateKeys`——一条对话里同时在等行号的条目最多
// 就这一轮那几十条，超过说明调用方给错了。
func (s *Server) handleHistoryRows(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	raw := strings.Split(r.URL.Query().Get("keys"), ",")
	keys := make([]string, 0, len(raw))
	for _, k := range raw {
		if k = strings.TrimSpace(k); k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) > maxLocateKeys {
		writeErr(w, fmt.Sprintf("keys 过多（最多 %d 个）", maxLocateKeys), http.StatusBadRequest)
		return
	}
	rows, err := history.LocateRows(s.d.HistoryDir, id, keys)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			writeErr(w, err.Error(), http.StatusNotFound)
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"rows": rows})
}

// 一次补读最多从转录尾部读多少字节 / 返回多少条判定结果。
//
// 目标判定紧跟在最后一轮后面（实测转录里它与 `stop_hook_summary` 同毫秒），512KB 足够
// 覆盖「一轮里几十张工具卡片」的极端情况；再大就退化成了整份扫描，那正是这里要避开的。
const (
	tailGoalBytes = 512 << 10
	tailGoalLimit = 8
)

// injectionTailTurns 是一次补读回多少轮的注入清单。
//
// 一次发送顶多引出一次立即的新轮（插话交棒时 CLI 会「先把这一轮收尾、再开一轮」），
// 4 轮足够覆盖「发送 + 交棒 + 后台唤醒」；再多只是把同样的空集重复回一遍。
const injectionTailTurns = 4

// handleHistoryInjections 返回**末尾几轮**的上下文注入清单。
//
// 为什么需要这条接口（而不是只靠 `/api/history/transcript`）：注入只写在磁盘转录里
// （stream-json 不下发 attachment，实测 2.1.337），而打开对话时的整份回放发生在
// **发送之前**——用户刚发完一条消息时，这一轮新写进去的注入在界面上一片空白。
// 前端在收到第一条 `system/init` 时调它一次，那时注入已经落盘约 0.1 秒了
// （实测：init 0.50s 到、attachment 0.57s 落盘，比第一个 `stream_event` 早 2.6 秒）。
func (s *Server) handleHistoryInjections(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	sets, err := history.TailInjections(s.d.HistoryDir, id, injectionTailTurns)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			// 转录还没落盘（刚新建的对话第一轮还在跑）：不是错误，就是「暂时没有」。
			writeJSON(w, map[string]any{"sets": []any{}})
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"sets": sets})
}

// handleHistoryGoalTail 只从转录**末尾**取最近的目标判定结果（`/goal`）。
//
// 为什么需要这个接口：`/goal` 的判定结果只写在磁盘转录里——stream-json 不下发
// attachment（实测 2.1.337，判定成功与失败的会话都验过）。前端因此只能「刷新之后
// 才看到目标已达成」，而那次刷新要走整份转录回放。
//
// 前端在**回合结束**时调它一次（与 `locateRows` 同一时机），把结果接在消息流后面。
// 与 `/api/history/transcript` 的分工：那个是「打开对话」时的整份回放，这个只回答
// 「刚才那一轮有没有写下判定结果」，**不扫整份文件**（见 `history.TailGoalStatuses`）。
func (s *Server) handleHistoryGoalTail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	lines, err := history.TailGoalStatuses(s.d.HistoryDir, id, tailGoalBytes, tailGoalLimit)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			// 转录还没落盘（刚新建的对话第一轮还在跑）：这不是错误，就是「暂时没有」。
			writeJSON(w, map[string]any{"lines": []any{}})
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"lines": lines})
}

// maxLocateKeys 是一次定位请求能带的 key 上限。
//
// 一轮对话里「还没有行号的条目」最多几十条；给到 500 已经远超正常用量，
// 再大就是在拿这个只读接口当扫描器用。
const maxLocateKeys = 500

// injectionBodyRow 上限：行号是物理行号，一份转录最多 2 万行（`maxTranscriptLines`），
// 给到位是为了让越界值直接 400，而不是白扫一遍文件。
const injectionBodyRowLimit = 200_000

// handleHistoryInjectionBody 按物理行号取一条注入的正文（展开注入行时调）。
//
// 为什么要单独一条接口：正文的量很大（`instructions` 是整份 AGENTS.md，25 KB；
// `hook_additional_context` 实测最大 101 KB），随转录一起下发会让每次打开对话多传
// 几百 KB，而绝大多数展开操作都不会发生。摘要随转录走、正文按行号现取。
func (s *Server) handleHistoryInjectionBody(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	rowText := strings.TrimSpace(r.URL.Query().Get("row"))
	row, err := strconv.Atoi(rowText)
	if rowText == "" || err != nil || row < 0 || row > injectionBodyRowLimit {
		writeErr(w, "invalid row", http.StatusBadRequest)
		return
	}
	body, err := history.LoadInjectionBody(s.d.HistoryDir, id, row)
	if err != nil {
		if errors.Is(err, history.ErrTranscriptNotFound) {
			writeErr(w, err.Error(), http.StatusNotFound)
			return
		}
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, body)
}
