package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
	"ccweb/backend/internal/gitctl"
)

// 轮末改动卡的 git 侧数据源。
//
// 卡片原来只从工具入参推导（前端的 lib/turnChanges），于是 Bash / 格式化器 /
// 子代理 / MCP 写出来的文件全都看不见，用户看到「已编辑 N 个文件」比 git 里
// 少一截。这里在每轮 prompt 发出前拍一份仓库快照，轮末前端按 session id 来问
// 「相对这份基线现在改了什么」——git 看得见的改动都算，包括途中提交掉的。
//
// 会话 cwd 不一定就是仓库：常见部署把会话开在工作区根，仓库在子目录里（Git 面板
// 也是按「工作区里的多个仓库」列的）。所以基线按仓库拍成一组——cwd 在仓库里时
// 只跟那一个，cwd 不在仓库里时像 Git 面板一样向下找工作区里的顶层仓库。
//
// git 看不见的路径（仓库内被 `.gitignore` 忽略的文件、仓库外文件、非仓库目录）
// 由文件工具执行前的内容捕获兜底（turn_capture.go）；每个列出文件的轮初 / 轮末
// 内容源一起保存，供逐文件 diff（turn_diff.go）。
//
// 结果（以及每个文件的内容源）随每条会话落盘到 `<DataDir>/turn-changes/<会话 id>.json`
// （blob 在 `blobs/<会话 id>/`）：以前只在内存里，进程重启或会话进程被空闲回收
// 之后就没有了，界面退回工具推导——模型用 Bash / 子代理改的文件全部消失（用户
// 截图报过：一轮改了 20 个文件，重启后卡片只剩 2 个新建的）。落盘之后刷新页面、
// 多设备、重启、重开历史对话都能拿到同一份答案；读不到 / 版本不认识时仍退回工具
// 推导（`available:false`）。
//
// **落盘的只有「轮末冻结的结果」**：轮初基线不落盘，重启后也不拿它现算。基线是
// 那一轮开头的磁盘状态，等用户几天后打开这条老对话再拿它对现在的磁盘算，算出来
// 的是「这段时间里所有人的累计改动」（用户报过：老对话的轮末卡片显示 529 个文件
// / +81663 −18956，那是从 12-18 到 12-28 的 87 个提交）。所以结果在会话回到 ready
// 的那一刻就异步算好并冻结（freezeTurnResult），之后只读这份冻结结果。

// turnGitTimeout 是捕获/对比基线的 git 调用上限：轮末卡片不能无限等。
const turnGitTimeout = 8 * time.Second

// turnGitDirName 是轮末改动基线在数据目录下的子目录名。
//
// 独立子目录而不是塞进 conversations.json：基线是轮初仓库工作区的完整脏文件
// 清单（每仓库最多 2000 条，带每条的大小/mtime），放进对话记录会让每次
// touch / 用量写入都把整份 conversations.json 连带重写一遍。
const turnGitDirName = "turn-changes"

// turnGitFileVersion 是落盘格式的版本；认不出的版本按「没有基线」处理。
//
// **格式没变，不要为「丢掉老文件」升它**：拦住那些被算成累计改动的老文件靠的是
// `loadTurnGit` 里的 `payload.Result == nil`（只落盘了轮初基线、没有冻结结果的
// 条目一律不认），不是版本号。带 result 的老文件结果仍然有效，升版本只会把它们
// 一起作废。
const turnGitFileVersion = 2

type turnGitEntry struct {
	// id 是这条条目当前挂在内存表里的会话 id（`/clear` 换 id 时由 moveTurnGit 改，
	// 被新一轮顶掉 / 对话删除时清空表示丢弃）。落盘以它为准，不能用调用方手里那份
	// 可能已经过期的 id：异步冻结晚回来时旧 id 已经不属于它了。由 turnGitMu 保护。
	id    string
	cwd   string
	bases []gitctl.TurnSnapshot

	// computeMu 串行化结果计算（git 子进程可能跑好几秒）。**不要拿 entry.mu 串行化
	// 它**：entry.mu 保护的是短临界区状态，而捕获回调跑在会话读循环上——计算期间
	// 持有 entry.mu 会让下一帧的捕获卡在读循环里，连审批回包都跟着停住。
	computeMu sync.Mutex

	// budget 是本轮文件工具改前捕获的 blob 预算（基线副本与轮末内容源各有自己的预算）。
	budget turnBudget

	mu   sync.Mutex
	done bool
	// ended 表示这一轮已经结束（会话回到 ready）。只有结束后才允许计算并冻结结果：
	// 同一条会话在「刚发出 prompt、session.state=busy 还没到」的窗口里也可能收到
	// 查询（前端把新轮误判成已结束），要是在那时把轮初的空结果算出来并落盘，整轮
	// 结束后的卡片拿着它会把本轮改动全部丢掉（闪现后消失）。
	ended     bool
	result    gitctl.TurnResult
	sources   []turnFileSource
	baseFiles map[string]turnContentRef
	captures  map[string]turnContentRef
}

// turnGitFile 是一条会话落盘的「最近一轮已冻结的结果」。
//
// **只存结果与内容源，不存基线**：基线是那一轮开头的磁盘状态，落盘之后等几天再
// 拿它对现在的磁盘现算，算出来的就是「这段时间里的全部累计改动」（用户报过：
// 老对话的轮末卡片显示 529 个文件 / +81663 −18956，那是 87 个提交的累计）。结果
// 在会话回到 ready 那一刻就由 freezeTurnResult 算好并冻结写回，之后重开 / 重启
// 只读这份冻结结果；读不到就退回工具推导（`available:false`），不再有「现算」。
type turnGitFile struct {
	Version int                `json:"version"`
	Cwd     string             `json:"cwd"`
	Result  *gitctl.TurnResult `json:"result"`
	Sources []turnFileSource   `json:"sources,omitempty"`
}

// turnGitValidID 判定会话 id 能不能直接当文件名用。
//
// 与 history 的会话 id 白名单一致（字母数字与 `-`/`_`）：id 来自会话 UUID /
// `/clear` 后 CLI 给的新 id，但拼进路径前仍要挡一道，不能带路径分隔符。
func turnGitValidID(id string) bool {
	if id == "" || len(id) > 64 {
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

// turnGitPath 返回一条会话的落盘路径；没有数据目录或 id 不安全时返回空串
// （持久化关闭，行为退回只放内存）。
func (s *Server) turnGitPath(id string) string {
	dir := s.d.Cfg.DataDir
	if dir == "" || !turnGitValidID(id) {
		return ""
	}
	return filepath.Join(dir, turnGitDirName, id+".json")
}

// persistTurnGit 把一条会话已冻结的轮末结果（含内容源）落盘。
//
// 只写 `entry.done` 的条目：轮初（还没算完）的基线**不落盘**——它是那一轮开头的
// 磁盘状态，落盘之后在几天后重启 / 重开时拿来对现在的磁盘算，得到的是「这段
// 时间里所有人的累计改动」。没冻结之前重启就退回工具推导，宁可少一张卡也不报
// 别人的改动。
//
// 写到 `entry.id`（当前挂着的会话 id，`/clear` 换 id 时由 moveTurnGit 改）而不是
// 调用方手里那份：轮末冻结是异步的，晚回来时旧 id 可能已经不属于它了。
// `entry.id` 为空（被新一轮顶掉 / 对话已删除）时不写。
func (s *Server) persistTurnGit(entry *turnGitEntry) {
	if entry == nil {
		return
	}
	s.turnGitMu.Lock()
	id := entry.id
	cur := s.turnGit[id]
	s.turnGitMu.Unlock()
	if id == "" {
		return
	}
	// 内存表里已经有**另一份**条目（用户发起了下一轮）：这一份是上一轮的迟到
	// 结果，不能把新结果盖掉。内存表为空（会话关闭回收过）时仍允许写：轮末那一刻
	// 算好的结果对这条对话仍然有效。
	if cur != nil && cur != entry {
		return
	}
	path := s.turnGitPath(id)
	if path == "" {
		return
	}
	entry.mu.Lock()
	if !entry.done {
		entry.mu.Unlock()
		return
	}
	res := entry.result
	payload := turnGitFile{
		Version: turnGitFileVersion,
		Cwd:     entry.cwd,
		Result:  &res,
	}
	if len(entry.sources) > 0 {
		payload.Sources = append([]turnFileSource(nil), entry.sources...)
	}
	entry.mu.Unlock()
	if err := atomicfile.WriteJSON(path, payload, atomicfile.Options{
		MkdirPerm: 0o700,
		Perm:      0o600,
		Prefix:    ".turn-changes-",
	}); err != nil {
		// 落盘失败只降级成「重启后退回工具推导」，不影响这一轮正在看的卡片。
		s.log.Printf("写入轮末 git 结果 %s 失败: %v", id, err)
	}
}

func (s *Server) removeTurnGitFile(id, path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Printf("清理轮末 git 基线 %s 失败: %v", id, err)
	}
}

// loadTurnGit 从磁盘恢复一条会话已冻结的轮末结果（进程重启或会话进程回收之后
// 内存表是空的）。读不到 / 解析失败 / 版本不认识 / 没有冻结结果一律按「没有」
// 处理——**不会**拿磁盘上的东西去对现在的磁盘现算。
func (s *Server) loadTurnGit(id string) *turnGitEntry {
	path := s.turnGitPath(id)
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var payload turnGitFile
	if err := json.Unmarshal(b, &payload); err != nil {
		return nil
	}
	if payload.Version != turnGitFileVersion || payload.Cwd == "" || payload.Result == nil {
		return nil
	}
	entry := &turnGitEntry{
		id:      id,
		cwd:     payload.Cwd,
		done:    true,
		ended:   true,
		result:  *payload.Result,
		sources: payload.Sources,
		budget:  turnBudget{left: turnCaptureMaxTotalBytes},
	}
	return entry
}

// lookupTurnGit 取一条会话的轮末 git 条目：先看内存，没有再读磁盘。
//
// 磁盘上的条目**不塞回内存表**：它只在这次请求里用，内存表仍只跟本进程拍过基线
// 的会话走（会话关闭时回收）。打开多少条历史对话都不会把它撑大。
func (s *Server) lookupTurnGit(id string) *turnGitEntry {
	s.turnGitMu.Lock()
	entry := s.turnGit[id]
	s.turnGitMu.Unlock()
	if entry != nil {
		return entry
	}
	return s.loadTurnGit(id)
}

// turnRepoBases 拍下会话 cwd 对应的一组仓库基线。
//
// 两种形态：
//   - cwd 落在仓库里（仓库根或子目录）：只跟 EnclosingRepo 那一个仓库；
//   - cwd 不在任何仓库里、而是装着仓库的工作区根：按 Git 面板同一口径从授权
//     工作区向下找顶层仓库，每个仓库各拍一份。以前这里只对 cwd 跑一次
//     ReadStatus，工作区根会话被当成「不是仓库」，整轮退回工具推导，Bash /
//     子代理改的文件又全漏掉。
//
// 嵌套仓库不在这里拍：外层仓库的 status 会对它报一条目录级条目，再拍一份会把
// 同一个改动报两遍；会话真开在嵌套仓库里时 EnclosingRepo 会直接命中它。
func (s *Server) turnRepoBases(cwd string) []gitctl.TurnSnapshot {
	if err := s.ensureCwdAuthorizedReal(cwd); err != nil {
		return nil
	}
	if err := s.gitRootAllowed(cwd); err != nil {
		return nil
	}
	var roots []string
	if root := gitctl.EnclosingRepo(cwd); root != "" {
		roots = append(roots, root)
	} else {
		scanRoot := cwd
		if s.d.Workspaces != nil {
			if root := s.d.Workspaces.Containing(cwd); root != "" {
				scanRoot = root
			}
		}
		repos, err := gitctl.FindRepos(scanRoot, 0)
		if err != nil {
			return nil
		}
		for _, r := range repos {
			if r.Nested {
				continue
			}
			if err := s.ensureCwdAuthorizedReal(r.Root); err != nil {
				continue
			}
			roots = append(roots, r.Root)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), turnGitTimeout)
	defer cancel()
	// 多个仓库并发拍，共享同一个超时；最多 4 个 git 进程同时跑。
	bases := make([]gitctl.TurnSnapshot, len(roots))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, root := range roots {
		wg.Add(1)
		go func(i int, root string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			snap, err := gitctl.CaptureTurnSnapshot(ctx, root)
			if err == nil && snap.IsRepo {
				bases[i] = snap
			}
		}(i, root)
	}
	wg.Wait()
	out := make([]gitctl.TurnSnapshot, 0, len(bases))
	for _, b := range bases {
		if b.IsRepo {
			out = append(out, b)
		}
	}
	return out
}

// NoteTurnStart 在一条用户消息即将写进 stdin 之前拍下仓库基线。
//
// 必须**同步**拍：写进 stdin 之后模型随时可能开始改文件，晚一步基线就包含
// 了本轮自己的改动。非仓库 / git 失败时存一份不可用基线，前端自动退回工具推导。
//
// 基线**只在内存里**：不落盘，也不允许重启后拿它现算（见文件头）。
func (s *Server) NoteTurnStart(id, cwd string) {
	if id == "" || cwd == "" {
		return
	}
	bases := s.turnRepoBases(cwd)
	// 若当前 cwd 是托管工作树（.claude/worktrees/<name>），模型也可能同时改主仓目录下的文件，
	// 把主仓根也拍一份基线（roots 去重）。

	entry := &turnGitEntry{
		id:        id,
		cwd:       cwd,
		bases:     bases,
		baseFiles: make(map[string]turnContentRef),
		captures:  make(map[string]turnContentRef),
		// 新的一轮刚开始：会话回到 ready（NoteSessionState）之前不准算结果。
		ended:  false,
		budget: turnBudget{left: turnCaptureMaxTotalBytes},
	}
	// 每会话只保留最近一轮：上一轮的 blob 目录先清掉，上一轮落盘的结果也删掉
	// （新一轮还没冻结，这段时间里这条对话不该还报着上一轮的文件）。
	s.removeTurnBlobs(id)
	s.removeTurnGitFile(id, s.turnGitPath(id))
	// 基线里已经脏 / 未跟踪的文件：轮初内容不在 HEAD 里，先各存一份副本，供轮末
	// diff 的「改前」侧使用。用独立预算：脏工作区再多也不能吃掉本轮捕获 / 对比的额度。
	baseBudget := &turnBudget{left: turnBaseMaxTotalBytes}
	for _, b := range bases {
		for _, e := range b.Entries {
			abs := canonicalTurnPath(filepath.Join(b.Root, filepath.FromSlash(e.Path)))
			if _, dup := entry.baseFiles[abs]; dup {
				continue
			}
			entry.baseFiles[abs] = s.captureTurnContent(id, abs, baseBudget)
		}
	}
	s.turnGitMu.Lock()
	if s.turnGit == nil {
		s.turnGit = make(map[string]*turnGitEntry)
	}
	// 上一轮还没冻结完就被这一轮顶掉：把它的 id 清掉，让迟到的冻结不再写盘
	// （否则会把上一轮的结果写到这一轮名下）。
	if prev := s.turnGit[id]; prev != nil {
		prev.id = ""
	}
	s.turnGit[id] = entry
	s.turnGitMu.Unlock()
}

// noteTurnEnded 标记这条会话当前这一轮是否已经结束（会话回到 ready 为结束，
// busy / starting 为进行中）。
//
// 回到 ready 时**立刻把结果算好并冻结落盘**（见 freezeTurnResult）：落盘只存
// 结果，不存基线，所以这一刻不算，重启 / 重开之后就没有答案了。
func (s *Server) noteTurnEnded(id string, ended bool) {
	if id == "" {
		return
	}
	s.turnGitMu.Lock()
	entry := s.turnGit[id]
	s.turnGitMu.Unlock()
	if entry == nil {
		return
	}
	entry.mu.Lock()
	entry.ended = ended
	entry.mu.Unlock()
	if ended {
		// 异步算：轮末那一刻这条会话的读循环 / 事件回调不能被 git 子进程挡住
		// （CaptureTurnSnapshot 可能跑好几秒）。turnGitResult 里的 computeMu 会
		// 串行化，前端来问时等着同一把锁即可。
		go s.freezeTurnResult(entry)
	}
}

// freezeTurnResult 在轮末（会话回到 ready）把这一轮的结果算出来并冻结。
//
// 一定要在轮末就算：落盘的只有结果，这一刻不算就永远没有答案（重启 / 重开之后
// 只能退回工具推导）。算不出来（git 失败）就什么都不落盘，让界面退回工具推导。
func (s *Server) freezeTurnResult(entry *turnGitEntry) {
	if entry == nil {
		return
	}
	// turnGitResult 成功时自己会落盘（含「这一轮零改动」的结果，那是合法答案）。
	if _, ok := s.turnGitResult(entry); ok {
		return
	}
	entry.mu.Lock()
	// 已经在算了 / 又被新一轮顶掉：什么都不做。
	if entry.done || !entry.ended {
		entry.mu.Unlock()
		return
	}
	bases, captures := len(entry.bases), len(entry.captures)
	entry.mu.Unlock()
	if bases == 0 && captures == 0 {
		// 非仓库且没有任何捕获（git 不可用）：删掉上一轮留下的结果，不落盘。
		s.turnGitMu.Lock()
		id := entry.id
		s.turnGitMu.Unlock()
		if id != "" {
			s.removeTurnGitFile(id, s.turnGitPath(id))
		}
	}
	// bases > 0 却没算出结果 = git 调用失败：不冻结、不落盘，界面退回工具推导。
}

// turnGitResult 取（并缓存）这条会话最近一轮的 git 改动。
//
// 结果在会话回到 ready 时就由 freezeTurnResult 算好并冻结（见 noteTurnEnded），
// 这里多数时候只是读那份冻结结果；轮末那次异步还没跑完时这里等着同一把
// computeMu，不会算两遍。算完立即写回落盘文件，进程重启后直接沿用这份结果。
func (s *Server) turnGitResult(entry *turnGitEntry) (*gitctl.TurnResult, bool) {
	if entry == nil {
		return nil, false
	}
	entry.mu.Lock()
	if entry.done {
		res := entry.result
		entry.mu.Unlock()
		return &res, true
	}
	if !entry.ended {
		entry.mu.Unlock()
		return nil, false
	}
	entry.mu.Unlock()

	entry.computeMu.Lock()
	defer entry.computeMu.Unlock()
	entry.mu.Lock()
	if entry.done {
		res := entry.result
		entry.mu.Unlock()
		return &res, true
	}
	if !entry.ended {
		entry.mu.Unlock()
		return nil, false
	}
	entry.mu.Unlock()
	// blob 目录按会话 id 定位（读改前副本 / 存改后内容）：这里现读一次，别用调用方
	// 手里那份——`/clear` 换 id 之后旧 id 的目录已经不在了。
	s.turnGitMu.Lock()
	id := entry.id
	s.turnGitMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), turnGitTimeout)
	results := make([]gitctl.TurnResult, 0, len(entry.bases))
	for _, base := range entry.bases {
		// 每个快照按它自己的 Root 计算（会话一轮中途通过 EnterWorktree 切到工作树时，
		// 基线包含主仓 + 工作树两份，各自对自己的根算差值才不会漏）。
		res, err := gitctl.TurnChangesSince(ctx, base, entry.cwd)
		if err != nil {
			continue
		}
		results = append(results, res)
	}
	// 捕获与基线副本在算 git 期间可能还有新条目（比如最后一个工具刚回包）：到这里
	// 再取一次快照；之后不再接受新的捕获（下面置 done）。
	entry.mu.Lock()
	captures := cloneTurnRefs(entry.captures)
	baseFiles := cloneTurnRefs(entry.baseFiles)
	entry.mu.Unlock()
	if len(results) == 0 && len(captures) == 0 {
		cancel()
		return nil, false
	}
	merged := mergeTurnResults(entry.cwd, results)
	// 轮末内容源（改前 blob 读取 / 改后磁盘快照）用独立预算，不挤占改前捕获的额度。
	sourceBudget := &turnBudget{left: turnSourceMaxTotalBytes}
	// 捕获兜底：文件工具改过、git 没覆盖的路径（仓库内被忽略的文件、仓库外、
	// 非仓库目录），用「改前 / 改后」两份内容对比计入。
	s.addCapturedFiles(id, &merged, captures, sourceBudget)
	// 为每个列出的文件保存内容源（轮初 / 轮末），并据内容判定 binary / oversized。
	sources := s.buildTurnSources(ctx, id, entry.bases, baseFiles, captures, &merged, sourceBudget)
	cancel()

	entry.mu.Lock()
	entry.result = merged
	entry.sources = sources
	entry.done = true
	res := entry.result
	entry.mu.Unlock()
	s.persistTurnGit(entry)
	return &res, true
}

// mergeTurnResults 把多个仓库的轮末改动合成前端要的一份 TurnResult。
//
// 路径已经由 TurnChangesSince 按会话 cwd 折好；这里只做去重（同一路径以先到的
// 仓库为准）、排序与汇总重算。Roots 只记成功算出结果的仓库——前端据此判断
// 「仓库内的工具推导是否已被 git 覆盖」，失败的仓库仍允许工具推导兜底。
func mergeTurnResults(cwd string, results []gitctl.TurnResult) gitctl.TurnResult {
	out := gitctl.TurnResult{Cwd: cwd, Files: []gitctl.TurnFile{}, Roots: []string{}}
	seen := make(map[string]bool)
	for _, r := range results {
		if r.Root != "" {
			out.Roots = append(out.Roots, r.Root)
		}
		for _, f := range r.Files {
			key := f.Path
			if key == "" {
				key = f.Display
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out.Files = append(out.Files, f)
		}
	}
	sortTurnFiles(out.Files)
	recomputeTurnTotals(&out)
	if len(out.Roots) == 1 {
		out.Root = out.Roots[0]
	}
	return out
}

// handleSessionTurnChanges 返回某条会话最新一轮的 git 改动。
//
// 返回 `{available:false}` 表示「没有可用基线 / 不是仓库 / git 失败」，前端
// 会退回只看工具调用（不是错误，不弹提示）。
func (s *Server) handleSessionTurnChanges(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, "缺少 id", http.StatusBadRequest)
		return
	}
	entry := s.lookupTurnGit(id)
	if entry == nil {
		writeJSON(w, map[string]any{"available": false})
		return
	}
	if err := s.ensureCwdAuthorizedReal(entry.cwd); err != nil {
		s.writeCwdError(w, err)
		return
	}
	if err := s.gitRootAllowed(entry.cwd); err != nil {
		writeErr(w, "该目录属于一个更大的 Git 仓库，而它在授权工作区之外", http.StatusForbidden)
		return
	}
	res, ok := s.turnGitResult(entry)
	if !ok {
		writeJSON(w, map[string]any{"available": false})
		return
	}
	writeJSON(w, map[string]any{
		"available": true,
		"root":      res.Root,
		"roots":     res.Roots,
		"changes":   res,
	})
}

// evictTurnGit 在会话进程关闭（空闲回收 / 崩溃）时只清内存表，不动落盘文件：
// 重开这条对话 / 重启服务之后轮末改动卡还要用它；内存表也不因历史会话越攒越大
// （下次请求按需从磁盘读回来）。
//
// **不清 `entry.id`**：轮末刚 ready、异步冻结还没跑完就关闭进程（用户点停止、
// 崩溃）时，那份冻结的结果仍然该落盘——落盘的只有结果，这一刻不写就永远没了。
func (s *Server) evictTurnGit(id string) {
	if id == "" {
		return
	}
	s.turnGitMu.Lock()
	delete(s.turnGit, id)
	s.turnGitMu.Unlock()
}

// dropTurnGit 删掉一条会话的轮末 git 结果/内容 blob（内存 + 落盘）。
//
// 只在对话被删除 / 清理残骸时调用；会话进程关闭走 evictTurnGit
// （落盘文件要留着，否则重启或空闲回收后卡片又退回工具推导）。
func (s *Server) dropTurnGit(id string) {
	if id == "" {
		return
	}
	s.turnGitMu.Lock()
	if entry := s.turnGit[id]; entry != nil {
		entry.id = ""
	}
	delete(s.turnGit, id)
	s.turnGitMu.Unlock()
	if path := s.turnGitPath(id); path != "" {
		s.removeTurnGitFile(id, path)
	}
	s.removeTurnBlobs(id)
}

// moveTurnGit 在 `/clear` 换 id 时把结果/内容 blob 一起搬过去（内存 + 落盘）。
func (s *Server) moveTurnGit(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	s.turnGitMu.Lock()
	entry, ok := s.turnGit[from]
	_, taken := s.turnGit[to]
	moved := false
	if ok {
		delete(s.turnGit, from)
		if !taken {
			entry.id = to
			s.turnGit[to] = entry
			moved = true
		} else {
			entry.id = ""
		}
	}
	s.turnGitMu.Unlock()

	fromPath, toPath := s.turnGitPath(from), s.turnGitPath(to)
	if fromPath == "" || toPath == "" {
		return
	}
	if taken {
		// 目标 id 已经有自己的一份：与内存分支同一口径，不覆盖目标、丢掉来源。
		s.removeTurnGitFile(from, fromPath)
		s.removeTurnBlobs(from)
		return
	}
	// 内存里没有来源（已回收 / 重启之后）时，落盘也按「目标已有就不覆盖」同一口径；
	// 内存刚搬过去的那一份则是新的，直接覆盖可能残留的目标文件。
	if !moved {
		if _, err := os.Stat(toPath); err == nil {
			s.removeTurnGitFile(from, fromPath)
			s.removeTurnBlobs(from)
			return
		}
	}
	if err := os.Rename(fromPath, toPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Printf("迁移轮末 git 基线 %s → %s 失败: %v", from, to, err)
	}
	s.moveTurnBlobs(from, to)
}
