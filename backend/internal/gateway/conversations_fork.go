package gateway

import (
	"ccweb/backend/internal/agent/manager"
	"ccweb/backend/internal/conversation"
	"ccweb/backend/internal/history"
	"ccweb/backend/internal/timeline"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type forkConversationReq struct {
	ID string `json:"id"`
	// Title 是新会话的标题；**空表示沿用原对话的标题**（分叉出来的两条同名，
	// 靠列表里的 `forked_from` + 前端加的编号后缀区分）。
	//
	// 为什么不在这里自己拼「原名（1）」：编号要避开列表里已有的标题，而列表是前端
	// 组装的（含回落到首条消息的那些标题，后端只认得自定义标题）。规则在
	// `frontend/src/lib/forkTitle.ts`，一份，别在后端再写一份。
	Title string `json:"title,omitempty"`
	// AtSeq 是「从某条回答处分叉」的截断点：只复制原转录的前 AtSeq 条行（含）。
	//
	// **0 表示复制整份**（侧栏菜单的「分叉会话」）。前端从「这条消息下面是第几行」
	// 算出它——不是 item id：前端那套 `it-N` 是纯自增，刷新一次就重排，与转录行号
	// 无关（见 `lib/normalize/raw.ts` 的 `nextId`）。行号由 `list`/`transcript`
	// 接口带出来（`Item.row`）。
	//
	// 越界（比转录总行数大）时按「复制整份」处理，不报错：转录可能正在追加，
	// 前端算出的行号与后端读到的略有出入，那种情况下「多复制一点」远好过「失败」。
	AtSeq int `json:"at_seq,omitempty"`
}

// forkTranscriptWait 是 fork 之后确认转录已就绪的等待上限。
//
// 转录现在由 manager 在起进程之前就复制好（见 `manager.ForkWithModel`），所以正常
// 情况下这里第一次 stat 就命中；留着这段等待只是为了兜住「复制到了别的 project
// 目录」这类边角情况。测试会调小/置零。
var forkTranscriptWait = 1500 * time.Millisecond

// waitForkTranscript 确认 fork 出来的转录已经可读：前端拿到 id 后立刻会回放它。
//
// 只盯旧转录旁边那一个文件名：fork 的 cwd 与原会话相同，复制出来的文件就在同一个
// project 目录下；整树重扫（每个 project 一次 stat）在这台 NAS 上等于给一个 HTTP
// 请求陪跑几十次目录遍历。
//
// 等不到也照常返回：调用方随后起进程，CLI 自己也会写这个文件。
func (s *Server) waitForkTranscript(oldID, newID string) {
	old, err := history.TranscriptPath(s.d.HistoryDir, oldID)
	if err != nil {
		return
	}
	dest := filepath.Join(filepath.Dir(old), newID+".jsonl")
	deadline := time.Now().Add(forkTranscriptWait)
	for {
		if st, err := os.Stat(dest); err == nil && !st.IsDir() {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// handleForkConversation 从一条对话复制出一个新会话（对齐 DSH 的「分叉会话」）。
//
// 落点必须是**我们生成的新 UUID**：转录文件名、conversations.json、前端 activeId
// 同源，不需要「收养 CLI 自造 id」那一层。原会话完全不受影响；fork 出去的是独立进程，
// session 级授权不会继承（用户重新审批）。fork 读的是原转录的当前内容，
// 原会话正在跑时结尾可能少最新一两条。
//
// **转录由 manager 自己复制、不用 CLI 的 `--fork-session`**（原因见
// `manager.ForkWithModel` 的注释）：带那个 flag 的进程在分叉会话发出第一条 user
// 消息之前不写转录文件，前端打开就是「开始新的对话」——历史其实复制了，界面却是空的。
func (s *Server) handleForkConversation(w http.ResponseWriter, r *http.Request) {
	if s.d.Conversations == nil {
		writeErr(w, "对话存储未启用", http.StatusServiceUnavailable)
		return
	}
	var req forkConversationReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	// 标题先校验再动手：fork 之后才发现超长，就只剩两种坏选择——回 400 骗人
	// （新对话其实已经建好并起了进程），或者把超长标题写进元数据。
	title := ""
	if strings.TrimSpace(req.Title) != "" {
		var err error
		if title, err = normalizeTitle(req.Title); err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	// 负数没有意义（前端算错 / 有人手写请求）：按「复制整份」处理，别让它变成
	// 「复制 0 行」造出一份空转录。
	atSeq := req.AtSeq
	if atSeq < 0 {
		atSeq = 0
	}
	rec, ok := s.ensureConversation(req.ID)
	if !ok {
		writeErr(w, "对话不存在", http.StatusNotFound)
		return
	}
	if rec.Deleted {
		writeErr(w, "该对话已删除，无法分叉", http.StatusConflict)
		return
	}
	if rec.Cwd == "" {
		writeErr(w, "这条对话没有工作目录，无法分叉", http.StatusBadRequest)
		return
	}
	// 没有转录就没有可复制的东西：`--resume` 找不到会话时 CLI 会直接退出，
	// 而我们那时已经落下一条永远 resume 不了的元数据（AGENTS 里的「幽灵对话」）。
	// 挡在起进程之前，错误信息也才说得清。
	if !history.TranscriptExists(s.d.HistoryDir, req.ID) {
		writeErr(w, "这条对话还没有任何消息，无法分叉", http.StatusBadRequest)
		return
	}
	// 工作区可能已经被移除：fork 会在这里真起一个 claude 进程，必须和新建会话走同一道门
	// （含软链解析，否则软链目录能绕过 `/api/session` 的围栏）。
	if err := s.ensureCwdAuthorizedReal(rec.Cwd); err != nil {
		writeErr(w, err.Error(), http.StatusForbidden)
		return
	}
	// 分叉沿用原对话的模式：用户选的是「这条对话用极简跑」，复制出来的历史当然也按极简跑。
	// 权限档位同理，而且它带着沙箱配置进来（「仅查看」分叉出来的也应当只读）。
	// 模型同理：分叉出来的对话就是原对话的延续，不能按全局默认另起一家。
	permMode := s.conversationPermissionMode(req.ID, "")
	ref := s.conversationModelRef(req.ID, manager.ModelRef{
		Provider: rec.Provider,
		Model:    rec.Model,
		Effort:   rec.Effort,
		Set:      rec.Model != "",
	})
	info, err := s.d.Manager.ForkWithModel(req.ID, rec.Cwd, ref, permMode, rec.Mode, atSeq)
	if err != nil {
		// 版本太旧不认识 --fork-session：这是用户可修的事（去部署页升级），别报 500。
		if errors.Is(err, manager.ErrForkUnsupported) {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return
		}
		// 和 POST /api/session 一样：会话上限、进程起不来都是「当前状态冲突」，
		// 不是内部错误——报 500 只会让前端弹「服务器内部错误」，看不出该关几个空闲会话。
		writeErr(w, err.Error(), http.StatusConflict)
		return
	}
	// 先落元数据再等转录：列表接口靠它让新对话立刻出现（转录可能还没写完）。
	_ = s.d.Conversations.Touch(info.ID, rec.Cwd)
	_ = s.d.Conversations.UpdateMetaMode(info.ID, info.Provider, info.Model, info.Effort, info.Mode)
	// 权限档位也记到新对话上：不记的话它下次被拉起（空闲回收 / 重启）就退回全局
	// 默认档位——分叉出来的一条「仅查看」对话会悄悄变成能写文件的。
	if info.PermissionMode != "" {
		_ = s.d.Conversations.SetPermissionMode(info.ID, info.PermissionMode)
	}
	// 记下来源：转录里查不到这层关系（复制的 jsonl 与普通转录同构），不记就永久丢了。
	// 原对话后来被归档 / 删除 / `/clear` 换 id 都不影响这个字符串本身——它只是展示用的。
	_ = s.d.Conversations.SetForkedFrom(info.ID, req.ID)
	// 时间线任务树跟着分叉：DSH 的分叉会保留分叉点的计划，重开新对话时
	// 右侧栏还能看到原来的任务树与进度。
	if err := timeline.Copy(s.d.Cfg.DataDir, req.ID, info.ID); err != nil {
		s.log.Printf("复制对话 %s 的时间线数据到 %s 失败: %v", req.ID, info.ID, err)
	}
	if title != "" {
		_ = s.d.Conversations.Rename(info.ID, title)
	}
	s.waitForkTranscript(req.ID, info.ID)
	// 新对话已经能列出来了：别的设备也要看到这一行（它此刻还没有转录，
	// 靠 Touch 落下的元数据 + live 会话进列表）。
	s.BroadcastConversationsChanged()
	writeJSON(w, map[string]any{"ok": true, "id": info.ID, "cwd": rec.Cwd})
}

// lostTranscriptEntry 是一条「记录还在、转录已被删掉」的对话。
//
// 它和 `orphanEntry` 是**相反**的两件事，别混：
//   - orphan：墓碑在（用户删过），转录还在磁盘上 → 要删的是**文件**；
//   - lost：记录在，转录已经没了 → 要删的是**记录**。
//
// 后者是 claude 自己的保留期清理（`cleanupPeriodDays`）造成的：CLI 按转录文件的
// mtime 删旧 jsonl，而 `conversations.json` 不归它管，于是留下成批「点开是空页」
// 的记录——实测一次清理留下 567 条。
//
// **两类来源都要收**（第一版做窄了，实测 410 条记录里漏掉 294 条）：
//   - 普通记录：转录被清理掉，记录原样留着（有标题的和没标题的都算）；
//   - `deleted` 墓碑：用户当年删过、转录也早没了。`orphanConversations` 要求
//     「转录还在」才列（它要删文件），所以这些**一条都不在那儿出现**，只能靠这里。
//     墓碑的唯一职责是「挡住列表重新扫出这条」，可它已经没有转录可扫了。
type lostTranscriptEntry struct {
	ID string `json:"id"`
	// Cwd / Title 取自记录本身；标题为空的那一类在侧栏显示成「新对话」。
	Cwd        string    `json:"cwd,omitempty"`
	Title      string    `json:"title,omitempty"`
	LastActive time.Time `json:"last_active"`
	Archived   bool      `json:"archived,omitempty"`
	// Deleted 表示这是「已删除墓碑 + 转录也没了」的那一类：清掉它不会丢任何内容
	// （文件早就不在了），只是把 conversations.json 里一行永远用不到的东西删掉。
	Deleted bool `json:"deleted,omitempty"`
}

// lostTranscriptConversations 扫出「有记录、但转录已经不在」的对话。
//
// 只有两条排除项，各有一条明确理由：
//   - **进程还活着**：新建的空对话就是这个状态（转录还没写出来），不是残骸；
//   - **`superseded_by` 非空**：`/clear` 换 id 时留下的旧 id 墓碑。它挡住
//     「清空前那条重新回到侧栏」，是**还在起作用**的记录，删了会让两条并列出现。
//
// 其余一律列出——**包括有标题的与已删除墓碑**。第一版把「有标题」排除了，理由是
// 「用户认得出是它，显示成一条打不开的历史比凭空消失好」；但那是**侧栏**的取舍。
// 这一页是清理页，且界面上标明「转录已被清理」：留着这些记录只会让侧栏与历史页
// 塞满点不开的行（实测 160 条有标题的空壳 + 134 条已删除墓碑）。
// 「想看到名字」在这里就能看到——不必靠一条点不开的侧栏行。
func (s *Server) lostTranscriptConversations() ([]lostTranscriptEntry, error) {
	if s.d.Conversations == nil {
		return nil, nil
	}
	haveTranscript := make(map[string]bool)
	// 读转录列表失败时必须把错误交出去：当成「一份转录都没有」会把全部记录
	// 列成残骸，用户点一次「全部清理」就批量删掉元数据。临时目录权限/挂载异常
	// 是这条路径最可能撞到的真实故障。
	hist, err := history.List(s.d.HistoryDir)
	if err != nil {
		return nil, err
	}
	for _, h := range hist {
		haveTranscript[h.ID] = true
	}
	var out []lostTranscriptEntry
	for _, rec := range s.d.Conversations.List() {
		// superseded 的墓碑要留着：它挡住「/clear 之前那条重新回到侧栏」。
		if rec.SupersededBy != "" {
			continue
		}
		if haveTranscript[rec.ID] {
			continue
		}
		// 进程还活着：转录只是还没写出来（新建的空对话就是这个状态），不是残骸。
		if _, live := s.d.Manager.Get(rec.ID); live {
			continue
		}
		e := lostTranscriptEntry{
			ID:       rec.ID,
			Cwd:      rec.Cwd,
			Title:    rec.Title,
			Archived: rec.Archived,
			Deleted:  rec.Deleted,
		}
		e.LastActive = rec.LastActive
		if e.LastActive.IsZero() {
			e.LastActive = rec.CreatedAt
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastActive.Equal(out[j].LastActive) {
			return out[i].LastActive.After(out[j].LastActive)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// handleListLostConversations 列出「记录在、转录已被清理掉」的空壳记录。
func (s *Server) handleListLostConversations(w http.ResponseWriter, r *http.Request) {
	lost, err := s.lostTranscriptConversations()
	if err != nil {
		writeErr(w, "读取转录列表失败，暂时无法判断哪些记录丢失: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"lost": lost})
}

type purgeLostReq struct {
	// IDs 为空表示「全部清掉」（前端在用户确认「全部清理」时这么发）。
	IDs []string `json:"ids,omitempty"`
}

// handlePurgeLostConversations 丢掉这些空壳记录（只删元数据，磁盘上本来就没有转录）。
//
// **与 orphan 的清理方向相反**：那边删文件、删完再丢墓碑；这里只删
// `conversations.json` 里的记录，**绝不碰磁盘上的转录**——判据就是「转录不存在」，
// 万一判断错了（比如别的设备刚把它写出来），删记录造成的后果也只是「列表里少一行」，
// 而删文件是不可撤销的。所以这里连 `history.DeleteTranscript` 都不调。
//
// 已删除墓碑（`deleted`）也走这里清：它的转录早就不在，文件没有可删的，
// 剩下的那一行墓碑只在挡一个已经不存在的转录。
//
// 判据在落地的这一刻**再查一遍**：用户点确认到请求到达之间，可能有别的设备
// 刚打开了这条对话、或它刚被 --resume 起进程写回转录。拿着旧列表盲删等于
// 把一条刚开始运行的对话从列表里抹掉。
func (s *Server) handlePurgeLostConversations(w http.ResponseWriter, r *http.Request) {
	if s.d.Conversations == nil {
		writeErr(w, "对话存储未启用", http.StatusServiceUnavailable)
		return
	}
	var req purgeLostReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	// 现算一遍当时的残骸清单，请求里给的 ids 只是「在这份里挑哪些」。
	current, err := s.lostTranscriptConversations()
	if err != nil {
		writeErr(w, "读取转录列表失败，已拒绝清理: "+err.Error(), http.StatusInternalServerError)
		return
	}
	byID := make(map[string]lostTranscriptEntry, len(current))
	for _, e := range current {
		byID[e.ID] = e
	}
	targets := req.IDs
	if len(targets) == 0 {
		for _, e := range current {
			targets = append(targets, e.ID)
		}
	}
	var purged []string
	var failed []map[string]string
	for _, id := range targets {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := byID[id]; !ok {
			// 已经不在残骸里（转录回来了 / 起了进程 / 已被别处清掉）：什么都不做。
			// 前端可能拿着一份稍旧的列表点进来，那种情况下「跳过」是对的。
			continue
		}
		rec, ok := s.d.Conversations.Get(id)
		if !ok {
			continue
		}
		// 进程可能刚被别的设备 --resume / StartFresh 拉起来（转录还在写、磁盘上
		// 暂时没有文件）：活着的进程说明这条记录不是残骸，跳过。
		if _, live := s.d.Manager.Get(id); live {
			failed = append(failed, map[string]string{"id": id, "error": "这条对话的进程正在运行，已跳过"})
			continue
		}
		// **先确认磁盘上真的没有转录**，再删记录。这是本入口全部的免责条件：
		// 列表算完到这一行之间，别的设备仍可能刚把它写出来（`history.List` 有
		// mtime 缓存，一次请求内的两次读也可能隔着一轮 --resume）。
		// 读目录出错时按「不能确认」处理（拒绝删除），不能当成「不存在」。
		has, checkErr := history.TranscriptExistsChecked(s.d.HistoryDir, id)
		if checkErr != nil {
			failed = append(failed, map[string]string{"id": id, "error": "无法确认转录状态，已跳过: " + checkErr.Error()})
			continue
		}
		if has {
			failed = append(failed, map[string]string{"id": id, "error": "转录文件又出现了，已跳过"})
			continue
		}
		// 不再用 Delete：它会写墓碑。这里要的是**记录彻底消失**——墓碑的职责是
		// 「挡住列表重新扫出这条」，而这条本来就没有转录可扫，留个墓碑只会在
		// conversations.json 里越攒越多（正是这次要清掉的东西）。
		if err := s.d.Conversations.Purge(id); err != nil && !errors.Is(err, conversation.ErrNotFound) {
			s.log.Printf("清理无转录记录 %s 失败: %v", rec.ID, err)
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		// 对话没了，它的轮末改动基线也一起清掉（否则数据目录里留下孤儿文件）。
		s.dropTurnGit(id)
		if s.translation != nil {
			s.translation.Purge(id)
		}
		purged = append(purged, id)
	}
	if len(purged) > 0 {
		s.BroadcastConversationsChanged()
	}
	writeJSON(w, map[string]any{"ok": true, "purged": purged, "failed": failed})
}

// orphanEntry 是一条「老版本软删除留下的残骸」：有 `deleted` 墓碑，但磁盘上的
// 转录还在（旧版本的删除只写墓碑、不删 jsonl）。
type orphanEntry struct {
	ID string `json:"id"`
	// Cwd / Title 取自墓碑记录；转录里可能更全，但这里只需要「认得出来是哪条」。
	Cwd        string    `json:"cwd,omitempty"`
	Title      string    `json:"title,omitempty"`
	LastActive time.Time `json:"last_active"`
	// Size 是它在磁盘上占的字节（主转录 + 会话目录），前端用来显示「能腾出多少」。
	Size int64 `json:"size"`
	// Messages 是转录里数出来的消息数；读不出来就是 0（不冒充「空对话」）。
	Messages int `json:"messages,omitempty"`
}

// orphanConversations 扫出「墓碑在、转录也还在」的对话。
//
// 这是**给老版本兜底**用的：删除曾经是软删除（只写 `deleted` 墓碑，转录原样留着），
// 现在删除会真删文件。升级之后，那些旧残骸既不在侧栏里（被墓碑挡着），
// 也没有任何入口能清掉它们——磁盘上会一直躺着几百 KB 到几 MB 的历史。
// 历史记录页底部把它们列出来，让用户自己决定删不删。
//
// 只认**已删除的墓碑**：归档（archived）的对话还在列表里，不能混进来。
func (s *Server) orphanConversations() []orphanEntry {
	if s.d.Conversations == nil {
		return nil
	}
	// 转录摘要按 id 索引一次：List 内部有 mtime 缓存，命中时几乎零成本。
	summaries := make(map[string]history.Session)
	if hist, err := history.List(s.d.HistoryDir); err == nil {
		for _, h := range hist {
			summaries[h.ID] = h
		}
	}
	var out []orphanEntry
	for _, rec := range s.d.Conversations.List() {
		if !rec.Deleted {
			continue
		}
		h, hasTranscript := summaries[rec.ID]
		if !hasTranscript {
			continue // 墓碑对应的转录已经没了：这是正常删除之后的常态，不列
		}
		e := orphanEntry{ID: rec.ID, Cwd: rec.Cwd, Title: rec.Title, LastActive: rec.LastActive}
		if e.Cwd == "" {
			e.Cwd = h.Cwd
		}
		if e.Title == "" {
			e.Title = h.Title
		}
		if h.UpdatedAt.After(e.LastActive) {
			e.LastActive = h.UpdatedAt
		}
		e.Messages = h.Messages
		e.Size = history.TranscriptSize(s.d.HistoryDir, rec.ID)
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastActive.Equal(out[j].LastActive) {
			return out[i].LastActive.After(out[j].LastActive)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// handleListOrphanConversations 列出老版本软删除残留的转录（历史记录页底部）。
func (s *Server) handleListOrphanConversations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"orphans": s.orphanConversations()})
}

type purgeOrphansReq struct {
	// IDs 为空表示「全部清掉」（前端在用户确认「全部清理」时这么发）。
	IDs []string `json:"ids,omitempty"`
}

// handlePurgeOrphanConversations 删掉这些残骸：转录文件 + 墓碑记录本身。
//
// **只处理已删除的墓碑**：传进来的 id 若没有墓碑（或没有删除标记），直接跳过而不是
// 报错——前端可能拿着一个刚被别处恢复的列表点进来，那种情况下「什么都不做」是对的。
// 逐条独立处理，单条失败不影响别的（磁盘上一个删不掉的文件不该挡住其余 20 条）。
func (s *Server) handlePurgeOrphanConversations(w http.ResponseWriter, r *http.Request) {
	if s.d.Conversations == nil {
		writeErr(w, "对话存储未启用", http.StatusServiceUnavailable)
		return
	}
	var req purgeOrphansReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	targets := req.IDs
	if len(targets) == 0 {
		for _, rec := range s.d.Conversations.List() {
			if rec.Deleted {
				targets = append(targets, rec.ID)
			}
		}
	}
	var purged []string
	var failed []map[string]string
	for _, id := range targets {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		rec, ok := s.d.Conversations.Get(id)
		if !ok || !rec.Deleted {
			continue
		}
		// 进程还活着就不动：它的转录可能正在被写，删了会被重新建出来。
		// 正常情况下墓碑意味着进程早就结束了，这一道只是兜底。
		if _, live := s.d.Manager.Get(id); live {
			failed = append(failed, map[string]string{"id": id, "error": "该对话的进程仍在运行"})
			continue
		}
		if err := history.DeleteTranscript(s.d.HistoryDir, id); err != nil && !errors.Is(err, history.ErrTranscriptNotFound) {
			s.log.Printf("清理残留转录 %s 失败: %v", id, err)
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		// 转录删掉了，墓碑也一起丢掉：它唯一的职责是挡住列表重新扫出这条，
		// 而磁盘上已经没有可扫的东西了。留着只会在 conversations.json 里越攒越多。
		if err := s.d.Conversations.Purge(id); err != nil && !errors.Is(err, conversation.ErrNotFound) {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		// 墓碑与转录都没了，轮末改动基线也一起清掉。
		s.dropTurnGit(id)
		if s.translation != nil {
			s.translation.Purge(id)
		}
		purged = append(purged, id)
	}
	// 磁盘上少了几份转录，别的设备的历史记录页也该跟着刷新。
	if len(purged) > 0 {
		s.BroadcastConversationsChanged()
	}
	writeJSON(w, map[string]any{"ok": true, "purged": purged, "failed": failed})
}

// handleDeleteConversation 删除对话：结束进程、删掉磁盘上的转录，再写墓碑。
//
// **转录是真删**（主 jsonl + 会话目录下的子代理 / 插话记账）：用户点「删除」要的是
// 「这段对话不存在了」，只藏起来的话磁盘上还会一直躺着一份几百 KB 的历史，
// 而且它仍会出现在 `history.List` 里（侧栏之外的地方还能翻到）。
//
// 顺序不能换：`Manager.Close` 会等 claude 进程真正退出（CLI 收尾时还在往转录里追加
// 最后几行），先删文件的话它会把文件重新建出来，留下一个半截转录。
// 删除失败时**不写墓碑**并回 500：记录留着用户才能重试，写下去就只剩一条点不开的条目。
func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	if s.d.Conversations == nil {
		writeErr(w, "对话存储未启用", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	if _, ok := s.ensureConversation(id); !ok {
		writeErr(w, "对话不存在", http.StatusNotFound)
		return
	}
	_ = s.d.Manager.Close(id)
	// 这条对话拥有的终端也一起结束（终端按对话归属，删除后不该留下无主 shell）。
	s.terminals.CloseConversation(id)
	if rec, ok := s.d.Conversations.Get(id); ok {
		s.cleanupWorktreeOnArchive(id, rec)
	}
	// 没有转录（空对话）不是错误：那种对话本来就只有一条元数据。
	if err := history.DeleteTranscript(s.d.HistoryDir, id); err != nil && !errors.Is(err, history.ErrTranscriptNotFound) {
		s.log.Printf("删除对话 %s 的转录失败: %v", id, err)
		writeErr(w, "删除转录文件失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.dropQueueForSession(id)
	if err := s.d.Conversations.Delete(id); err != nil {
		writeErr(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// 对话删了，落盘的轮末改动基线与时间线数据也一起删（不然数据目录里留下无主文件）。
	s.dropTurnGit(id)
	s.forgetTimelineActivity(id)
	if s.translation != nil {
		s.translation.Purge(id)
	}
	if err := timeline.Remove(s.d.Cfg.DataDir, id); err != nil {
		s.log.Printf("删除对话 %s 的时间线数据失败: %v", id, err)
	}
	// 列表里那一行必须立刻消失（别的设备不知道用户刚删了它）。
	s.BroadcastConversationsChanged()
	writeJSON(w, map[string]any{"ok": true})
}
