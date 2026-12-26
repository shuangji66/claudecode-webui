package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrTranscriptNotFound 表示按 id 找不到转录文件。
var ErrTranscriptNotFound = errors.New("history: 找不到该对话的转录")

// interjectionsFile 是插话记账文件的名字，与转录同目录（`<project>/<session>/`）。
const interjectionsFile = "interjections.jsonl"

// interjectionRecord 是 interjections.jsonl 的一行。
type interjectionRecord struct {
	UUID string `json:"uuid"`
	At   string `json:"at,omitempty"`
}

// AppendInterjection 往 `<project>/<id>/interjections.jsonl` 追加一条插话记录。
//
// 由网关在收到 session.KindInterjection 时调用。**只追加、不重写**：这条链路很热
// （每条插话一次），重写整份文件没必要，而且转录本身也是追加的。
//
// 失败只返回错误、不影响会话：最坏情况是这次插话在回放时被当成新一轮。
func AppendInterjection(projectsDir, id, uuid string) error {
	if !validSessionID(id) || strings.TrimSpace(uuid) == "" {
		return nil
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(path), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, interjectionsFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(interjectionRecord{UUID: uuid, At: time.Now().UTC().Format(time.RFC3339Nano)})
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

// loadInterjections 读回插话 uuid 名单；文件不存在时返回空（老会话的常态）。
func loadInterjections(projectDir, sessionID string) []string {
	f, err := os.Open(filepath.Join(projectDir, sessionID, interjectionsFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	seen := make(map[string]bool)
	_ = scanLines(f, 64<<10, func(_ int, line []byte) bool {
		var rec interjectionRecord
		if json.Unmarshal(line, &rec) != nil {
			return true
		}
		id := strings.TrimSpace(rec.UUID)
		if id == "" || seen[id] {
			return true
		}
		seen[id] = true
		out = append(out, id)
		return true
	})
	return out
}

// findTranscript 在 projectsDir/<project>/<id>.jsonl 中查找；同 id 有多份时取最新。
func findTranscript(projectsDir, id string) (string, error) {
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrTranscriptNotFound
		}
		return "", err
	}
	var best string
	var bestMod time.Time
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cand := filepath.Join(projectsDir, e.Name(), id+".jsonl")
		st, err := os.Stat(cand)
		if err != nil || st.IsDir() {
			continue
		}
		if best == "" || st.ModTime().After(bestMod) {
			best = cand
			bestMod = st.ModTime()
		}
	}
	if best == "" {
		return "", ErrTranscriptNotFound
	}
	return best, nil
}

// TranscriptPath 返回某个会话转录文件的绝对路径（同 id 有多份时取最新）。
//
// 网关 fork 之后要等新转录落盘：新文件与旧会话写在**同一个 project 目录**下
// （cwd 相同 → 目录名相同），拿到旧文件的路径就能只盯旁边那一个候选，
// 不必每 50ms 重扫整个 projects 树。
func TranscriptPath(projectsDir, id string) (string, error) {
	if !validSessionID(id) {
		return "", ErrTranscriptNotFound
	}
	return findTranscript(projectsDir, id)
}

// TranscriptExists 报告某个会话的转录文件是否已经落盘。
func TranscriptExists(projectsDir, id string) bool {
	_, err := TranscriptPath(projectsDir, id)
	return err == nil
}

// TranscriptExistsChecked 同 TranscriptExists，但把「读目录失败」如实返回。
//
// 清理类入口必须用这一版：把权限/挂载异常当成「转录不存在」，会差一点删掉
// 本不该删的对话记录。
func TranscriptExistsChecked(projectsDir, id string) (bool, error) {
	_, err := TranscriptPath(projectsDir, id)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrTranscriptNotFound) {
		return false, nil
	}
	return false, err
}

// ExtendTranscript 把某份转录的**文件 mtime** 推到 now（等于给它续一次保留期）。
//
// 为什么是 mtime：claude 的清理 sweep（`cleanupPeriodDays`）按转录文件的 mtime
// 判定，不看内容里的 timestamp（实测 2.1.346，见 docs/pitfalls/persistence-replay
// 的 4.4.2）。所以「续期」唯一正确的做法就是 `Chtimes`。
//
// **不要改成往转录里追加一行来「touch」**：那会造出一条假消息出现在用户的历史里，
// 而且打开对话框这种事本来就不该往转录里写任何东西。
//
// 同 id 有多份转录时只推最新的那份（与 `findTranscript` 同一口径）——那是 sweep
// 会先删掉的那一份，续它才有意义。
//
// 转录不存在时返回 `ErrTranscriptNotFound`（调用方据此回 404，而不是报成功）：
// 没有文件可续期的条目（空对话 / 已被清理掉的空壳）不该显示成「已续期」。
func ExtendTranscript(projectsDir, id string, now time.Time) error {
	if !validSessionID(id) {
		return ErrTranscriptNotFound
	}
	path, err := findTranscript(projectsDir, id)
	if err != nil {
		return err
	}
	if err := os.Chtimes(path, now, now); err != nil {
		if os.IsNotExist(err) {
			return ErrTranscriptNotFound
		}
		return err
	}
	return nil
}

// CloneTranscript 把 oldID 的转录复制成 newID 的转录，返回新文件的绝对路径。
//
// **为什么必须由我们复制，不能用 CLI 的 `--fork-session`**（实测 2.1.336）：
// `--resume 旧 --fork-session --session-id 新` 只有在分叉出来的会话**发出第一条
// user 消息之后**才创建新转录文件。在那之前 `/api/history/transcript?id=新` 一直是
// 404，前端打开分叉出来的对话看到的是「开始新的对话」——历史明明复制过去了，界面
// 上是空的一页（用户截图报过）。而自己先复制好、再用 `--resume 新` 起进程，历史
// 立刻可读，后续追加正常（实测 4 万行 / 5.9MB 的转录复制后 resume 无误）。
//
// 三件事一起做：
//  1. 逐行把 `sessionId`（以及别的字段里出现的旧 id）换成新 id——CLI 认的是行内的
//     `sessionId`，不是文件名。
//  2. **丢掉没有以换行结尾的最后一行**：agent 正在追加时最后一行可能是半截 JSON，
//     复制进去就是一条永久坏行（扫描时会静默跳过，但 `--resume` 读到会报错）。
//  3. 复制会话旁路目录（`<id>/` 下的 tool-results、子代理转录、插话记账）：主转录里
//     的工具结果只存了 `tool-results/xxx.txt` 这样的相对引用，不复制的话分叉出来的
//     对话点开那些卡片就是空的。
//
// atSeq > 0 时**从某条回答处分叉**：只复制前 atSeq 行（含），并补齐截断处的半截
// 工具调用（见 `closeOpenToolCalls`）。0 表示复制整份。
//
// 不修改原转录（只读），原会话完全不受影响。
func CloneTranscript(projectsDir, oldID, newID string, atSeq int) (string, error) {
	if !validSessionID(oldID) || !validSessionID(newID) {
		return "", ErrTranscriptNotFound
	}
	src, err := findTranscript(projectsDir, oldID)
	if err != nil {
		return "", err
	}
	srcDir := filepath.Dir(src)
	dst := filepath.Join(srcDir, newID+".jsonl")
	// 目标已存在就不碰：宁可让调用方看到一个「已经有人在写」的文件，也不要覆盖
	// 一份可能已经追加了新消息的转录。
	if _, err := os.Stat(dst); err == nil {
		return "", fmt.Errorf("history: 目标转录已存在: %s", filepath.Base(dst))
	}
	if err := cloneLines(src, dst, oldID, newID, atSeq); err != nil {
		return "", err
	}
	// 旁路目录按「尽力而为」复制：缺了它分叉出来的对话仍能读，只是工具结果卡片
	// 点开是空的——不该因为一次 copy 失败就把整个分叉否掉。
	if err := cloneSidecar(filepath.Join(srcDir, oldID), filepath.Join(srcDir, newID), oldID, newID); err != nil {
		return dst, nil
	}
	return dst, nil
}

// cloneLines 逐行复制并替换 id；atSeq > 0 时只复制前 atSeq 条完整行并补齐截断处。
//
// 用字节替换而不是 `json.Unmarshal` 再序列化：转录里有些字段（长数字、超深嵌套）
// 经一轮 JSON 往返会变形，而我们只想改一个 id。旧 id 是新 uuid 的一个「词」，
// 不会出现在别的字段的中间（实测同构），所以直接替换是安全的。
//
// 唯一需要解析的是「补半截工具调用」那一步（`closeOpenToolCalls`），它只在下标
// 被截断时跑一次、只读不改已复制的行。
func cloneLines(src, dst, oldID, newID string, atSeq int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// 0o600 与 claude 自己写转录的权限一致：转录里可能有凭据片段，不能给同组/其他读。
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	oldB, newB := []byte(oldID), []byte(newID)
	br := bufio.NewReaderSize(in, 1<<20)
	w := bufio.NewWriterSize(out, 1<<20)
	// copied 是**已写出的完整行**（0 基下标 → 行内容），只在按行截断时才收集：
	// 补半截工具调用要回头扫一遍已复制的那些行。
	var copied [][]byte
	limit := 0
	if atSeq > 0 {
		limit = atSeq
		// 不按 `limit` 预分配：`atSeq` 是请求里给的物理行号，一份正常转录也就
		// 几万行；传 `1e9` 时 `make([][]byte, 0, 1e9)` 会直接申请几十 GB 内存。
		// 按需 append 即可。
		copied = make([][]byte, 0, min(limit, 1024))
	}
	written := 0
	for {
		line, readErr := br.ReadBytes('\n')
		complete := len(line) > 0 && line[len(line)-1] == '\n'
		if complete {
			replaced := bytes.ReplaceAll(line, oldB, newB)
			if _, err := w.Write(replaced); err != nil {
				out.Close()
				return err
			}
			if limit > 0 {
				copied = append(copied, replaced)
				written++
				// 到达分叉点：先补齐半截工具调用，然后停止复制。
				if written >= limit {
					if err := w.Flush(); err != nil {
						out.Close()
						return err
					}
					if err := closeOpenToolCalls(w, copied, newID); err != nil {
						out.Close()
						return err
					}
					// 合成行写进了同一个 bufio：**必须再 flush 一次**，否则它留在
					// 缓冲区里、随 out.Close() 一起丢掉——文件里就是一份「工具调用
					// 没有结果」的转录，正是这个函数要修的东西。
					if err := w.Flush(); err != nil {
						out.Close()
						return err
					}
					return out.Close()
				}
			}
		}
		// 没有换行结尾的残行（以及 EOF 时那一段不完整的）整段丢弃。
		if readErr != nil {
			break
		}
	}
	if err := w.Flush(); err != nil {
		out.Close()
		return err
	}
	// 走到这里说明**没在 atSeq 处截到**（atSeq 超过总行数，或转录本来就短）：
	// 整份都复制过去了，末端没有「半截」这回事，所以也不补。
	// **不要**把它改成无条件补——那会给最后一条已经闭合的 tool_use 挂一个假的
	// 「结果未知」，而它的真实结果就在下一行里。
	return out.Close()
}

// openToolCallText 是补出来的那条合成工具结果的正文本。
//
// 内容口径照 DSH 的 `forks` 版本（`dsh-session/src/repair.ts` 的 `CLOSER_TEXT`）：
// **不假装成功**，把「结果不知道」这件事明确告诉模型，并提醒带副作用的操作不要盲重试。
// 写成「成功」会让模型基于错误前提继续；写成空串则可能被当成「工具返回了空」。
const openToolCallText = "The history inherited by this branch records this tool call starting " +
	"but does not include its result. The parent session may have completed it after the fork point. " +
	"Decide whether to retry from the tool semantics: retry only if the operation is read-only or " +
	"idempotent; if it may have side effects, first verify external state or ask the user. " +
	"Do not retry blindly."

// closeOpenToolCalls 在按行截断的分叉里补齐「有 tool_use 但没有 tool_result」的调用。
//
// 为什么必须补：截断点几乎总是落在一个回合中间，而回合里最常见的一段是
// `assistant(tool_use)` → `user(tool_result)`。只复制到前者，新转录里就留着一个
// **永远等不到结果的工具调用**——CLI `--resume` 读这份历史时，模型看到的是
// 「我调了工具但没有任何返回」，轻则上下文错乱，重则工具调用协议不匹配（API 要求
// 每个 tool_use 都有配对结果）。DSH 在 `buildForkSeed` 里也是这么做的
// （`openTurnClosers`，cause 取 `forked`）。
//
// @param w 已写完截断前缀的输出流（这些合成行直接追加在它后面）
// @param copied 已复制的完整行（0 基下标 = 行号）
// @param sessionID 新会话 id（合成行也要带正确的 sessionId，否则归属校验会挑出来）
func closeOpenToolCalls(w io.Writer, copied [][]byte, sessionID string) error {
	if len(copied) == 0 {
		return nil
	}
	// 只统计「还没被结果认领」的 tool_use；按出现顺序保留，顺序进输出。
	pending := make([]string, 0, 4)
	seen := make(map[string]bool, 4)
	for _, line := range copied {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					ToolUseID string `json:"tool_use_id"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		// content 可能是字符串（普通 user 消息），那时 Content 是空的，直接跳过。
		for _, part := range row.Message.Content {
			switch part.Type {
			case "tool_use":
				if part.ID != "" && !seen[part.ID] {
					seen[part.ID] = true
					pending = append(pending, part.ID)
				}
			case "tool_result":
				if part.ToolUseID == "" {
					continue
				}
				seen[part.ToolUseID] = true
				for i, id := range pending {
					if id == part.ToolUseID {
						pending = append(pending[:i], pending[i+1:]...)
						break
					}
				}
			}
		}
	}
	if len(pending) == 0 {
		return nil
	}
	// 一条 user 行装下所有缺结果的调用：CLI 自己也是这么写的（多个 tool_result 挤在
	// 一条 user 行的 content 数组里）。
	parts := make([]map[string]any, 0, len(pending))
	for _, id := range pending {
		parts = append(parts, map[string]any{
			"type":        "tool_result",
			"tool_use_id": id,
			"content":     openToolCallText,
			"is_error":    true,
		})
	}
	row := map[string]any{
		"type": "user",
		// 不写 uuid / parentUuid：这两者是 CLI 的消息链标识，编一个假的会与真实链路
		// 打架；缺省时 CLI 按顺序处理（实测 resume 正常）。
		"sessionId": sessionID,
		"message": map[string]any{
			"role":    "user",
			"content": parts,
		},
		// 标记这一行是我们合成的：排查时能一眼认出来，也方便将来清理。
		"isSyntheticToolResult": true,
	}
	enc, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(enc, '\n')); err != nil {
		return err
	}
	return nil
}

// cloneSidecar 复制 `<project>/<oldID>/` 这棵目录树，文本文件里的旧 id 一并换掉。
//
// 二进制文件（图片附件）原样复制：它们不含 id，走一遍字节替换只是浪费。
func cloneSidecar(srcDir, dstDir, oldID, newID string) error {
	st, err := os.Stat(srcDir)
	if err != nil || !st.IsDir() {
		// 没有旁路目录是常态（没跑过工具、没有子代理）。
		return nil
	}
	oldB, newB := []byte(oldID), []byte(newID)
	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(srcDir, path)
		if relErr != nil {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		if isTextBytes(data) {
			data = bytes.ReplaceAll(data, oldB, newB)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil
		}
		return os.WriteFile(target, data, 0o600)
	})
}

// isTextBytes 粗略判断是不是文本：含 NUL 的当二进制处理。
func isTextBytes(b []byte) bool {
	n := len(b)
	if n > 4096 {
		n = 4096
	}
	return !bytes.ContainsRune(b[:n], 0)
}

// TranscriptSize 返回某个会话在磁盘上占用的字节数：主转录（同 id 可能有多份，
// cwd 变过时会出现在多个 project 目录下）加上会话目录整棵树（子代理转录、
// 插话记账、workflows）。
//
// 只统计普通文件，软链不计（不跟随到工作区外）。读不到的条目按 0 算——
// 这是给人看的「大概多大」，不是配额，没必要为一次 stat 失败报错。
func TranscriptSize(projectsDir, id string) int64 {
	if !validSessionID(id) {
		return 0
	}
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, e.Name())
		if st, err := os.Lstat(filepath.Join(dir, id+".jsonl")); err == nil && st.Mode().IsRegular() {
			total += st.Size()
		}
		sub := filepath.Join(dir, id)
		if st, err := os.Lstat(sub); err != nil || !st.IsDir() {
			continue
		}
		_ = filepath.WalkDir(sub, func(_ string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
			return nil
		})
	}
	return total
}

// DeleteTranscript 删除某个会话在磁盘上的全部痕迹：主转录 `<project>/<id>.jsonl`
// 与会话目录 `<project>/<id>/`（子代理转录、插话记账、workflows 都在它下面）。
//
// 由「删除对话」调用，**必须等会话进程退出之后再调**：CLI 收尾时还会往转录里追加
// 最后几行，先删文件的话它会把文件重新建出来，留下一个半截的转录。
//
// 同 id 在多个 project 目录下都有转录是可能的（cwd 变过），全部删掉——
// findTranscript 只返回最新的那一份，留着其余的等于「删了还在历史里」。
//
// 顺手清掉按路径记账的两张缓存（见 prunePathCache）：文件没了，条目不会自己消失。
//
// 返回 ErrTranscriptNotFound 表示本来就没有转录（空对话），调用方按成功处理。
func DeleteTranscript(projectsDir, id string) error {
	if !validSessionID(id) {
		return ErrTranscriptNotFound
	}
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrTranscriptNotFound
		}
		return err
	}
	removed := false
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, e.Name())
		// 主转录：只删普通文件，软链一律跳过（不跟随到别处去）。
		file := filepath.Join(dir, id+".jsonl")
		if st, err := os.Lstat(file); err == nil && st.Mode().IsRegular() {
			if err := os.Remove(file); err != nil {
				keep(err)
			} else {
				removed = true
			}
		}
		sub := filepath.Join(dir, id)
		st, err := os.Lstat(sub)
		if err != nil {
			continue
		}
		// 会话目录是 claude 自己建的；万一它是软链，只删链接本身。
		if st.IsDir() {
			if err := os.RemoveAll(sub); err != nil {
				keep(err)
			} else {
				removed = true
			}
			continue
		}
		if err := os.Remove(sub); err != nil {
			keep(err)
		} else {
			removed = true
		}
	}
	// 缓存按路径记账，文件删掉之后条目还在：不顺手清的话它们会一直躺到进程重启，
	// 而删除恰恰是「这些 id 不会再被问到」最确定的时刻。
	prunePathCache(id)
	if !removed && firstErr == nil {
		return ErrTranscriptNotFound
	}
	return firstErr
}

func validSessionID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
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

// prunePathCache 清掉与某个会话 id 相关的缓存条目（删除对话时调用）。
//
// 两张缓存都按绝对路径记账：主转录摘要（`summaryCache`）与会话目录下每个子代理的
// 累计用量（`subagentUsageCache`）。文件删掉之后条目不会自己消失——它们只在
// 「同一路径再次被扫到、内容变了」时才更新，而这些 id 永远不会再出现。
// 判据按**完整路径段**匹配（`/<id>.jsonl` 或 `/<id>/…`），不用子串：两个 id 互为
// 前缀时子串匹配会误删别人的条目。
func prunePathCache(id string) {
	sep := string(filepath.Separator)
	hit := func(p string) bool {
		return strings.Contains(p, sep+id+".jsonl") || strings.Contains(p, sep+id+sep)
	}
	summaryCache.mu.Lock()
	for p := range summaryCache.m {
		if hit(p) {
			delete(summaryCache.m, p)
		}
	}
	summaryCache.mu.Unlock()

	subagentUsageCache.mu.Lock()
	for p := range subagentUsageCache.m {
		if hit(p) {
			delete(subagentUsageCache.m, p)
		}
	}
	subagentUsageCache.mu.Unlock()
}
