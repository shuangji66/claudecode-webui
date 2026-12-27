package history

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// CleanUserSearchText 返回一条 user 行里供历史搜索索引的正文。
//
// 过滤口径与标题 / 回放共用同一批判据：sidechain / meta 由调用方先挡，
// 这里挡压缩续接提示、本地命令回显、中断标记、后台任务通知与附图注解；
// `/goal` 包装行按 userInputCommandText 还原成用户敲的那句话。
func CleanUserSearchText(compactSummary, transcriptOnly bool, content json.RawMessage) string {
	if isInjectedUserRow(compactSummary, transcriptOnly) {
		return ""
	}
	text := extractText(content)
	if restored, ok := userInputCommandText(text); ok {
		return restored
	}
	if isLocalCommandEcho(text) || isInterruptMarker(text) || isTaskNotification(text) || isImageAnnotation(text) {
		return ""
	}
	return stripContinuation(text)
}

// IsSyntheticAssistantMessage 判断一条 assistant 行是不是 CLI 合成的空回复
// （`No response requested.`），搜索索引不收录它。
func IsSyntheticAssistantMessage(model string, content json.RawMessage) bool {
	return isSyntheticEmptyReply(model, content)
}

// hasToolResultOnly 报告这一行的内容块是不是**只有** tool_result（工具回包）。
//
// 混排（`tool_result` + `text`）按「有文字」处理：那种形状是 CLI 把工具回包与
// 用户/系统追加的一句话写进了同一行，里面确实有要给人看的话。
func hasToolResultOnly(raw json.RawMessage) bool {
	var blocks []struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return false
	}
	if len(blocks) == 0 {
		return false
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			return false
		}
	}
	return true
}

// localCommandEchoRE 与前端 lib/normalize.ts 的规则保持一致：整条消息只由
// `<local-command-*>` / `<command-*>` 标签组成时才算本地命令回显。
var localCommandEchoRE = regexp.MustCompile(`(?s)^<(local-command-(?:stdout|stderr|caveat)|command-(?:name|message|args))[\s\S]*</(local-command-(?:stdout|stderr|caveat)|command-(?:name|message|args))>$`)

// isLocalCommandEcho 判断一条 user 文本是否是本地斜杠命令的回显。
func isLocalCommandEcho(text string) bool {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "<") {
		return false
	}
	return localCommandEchoRE.MatchString(t)
}

// commandNameRE / commandArgsRE 从斜杠命令的包装行里取出名字与参数。
//
// CLI 把**所有**斜杠命令都写成同一种 user 行：
//
//	<command-name>/goal</command-name>
//	<command-message>goal</command-message>
//	<command-args>找1篇新闻</command-args>
var (
	commandNameRE = regexp.MustCompile(`<command-name>\s*/?([^<\s]+)\s*</command-name>`)
	commandArgsRE = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
)

// userInputCommands 是「用户输入本身就是内容」的斜杠命令名单。
//
// 与前端 `lib/transcriptRows.USER_INPUT_COMMANDS` 是同一份，**两边都要改**。
// 判据是「界面上有没有等价入口」：`/model`、`/clear`、`/compact` 都有，敲的那句
// 没有信息量，继续按回显丢掉；`/goal <条件>` 没有——条件原文只有这里一份。
//
// 后端为什么也要这份：`summarize` 的标题口径是「首条 user 行的正文」，而 `/goal`
// 的包装行整条被 `isLocalCommandEcho` 跳过，于是这条对话在列表里没有标题。
// 自动标题（`maybeGenerateTitle`）失败时（实测 2.1.337 + 中转：`max_tokens`
// 截断、5 秒超时各出现过）就只剩空标题 → 前端显示「未命名」，而刷新前侧栏用的是
// 本地消息流里那条已经还原过的气泡。两份口径必须一致。
var userInputCommands = map[string]bool{"goal": true}

// userInputCommandText 把包装行还原成 `/x y`；不是名单里的命令时返回 ok=false。
//
// 与前端 `userSlashCommandText` 同一份名单、同一条还原规则（`/x` + 参数）。**但这里
// 多一道「整条消息必须就是那个包装行」**（`localCommandEchoRE` 兜住）：用户正文里
// 顺口贴了一段命令回显、后面接着自己的话时，那是一条正常提问，该原样当标题，
// 不该被还原成一条斜杠命令。前端不需要这道判定——它那边同一条消息里还有用户自己
// 的文字，`applyUser` 的正文分支本来就会把它当普通气泡显示。
func userInputCommandText(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "<") {
		return "", false
	}
	m := commandNameRE.FindStringSubmatch(t)
	if m == nil || !userInputCommands[m[1]] {
		return "", false
	}
	// 包装行必须占满整条消息（见上面的函数注释）。
	if !localCommandEchoRE.MatchString(t) {
		return "", false
	}
	name := m[1]
	if a := commandArgsRE.FindStringSubmatch(t); a != nil {
		if args := strings.TrimSpace(a[1]); args != "" {
			return "/" + name + " " + args, true
		}
	}
	return "/" + name, true
}

// interruptMarkerRE 与前端 lib/normalize.ts 的规则保持一致：回合被中断时 CLI 会往
// 转录里写一条合成的 user 行（`[Request interrupted by user]`，工具执行中是
// `[Request interrupted by user for tool use]`，进程/会话被结束时是
// `[Request interrupted: …]` / `[Agent call interrupted: …]`）。
var interruptMarkerRE = regexp.MustCompile(`^\[(?:Request interrupted|Agent call interrupted)(?: by user|:)[^\]]*\]$`)

// isInterruptMarker 判断一条 user 文本是否是 CLI 的中断标记。
//
// 它不是用户说的话：既不该计入消息数，更不能当会话标题——否则「先中断、再发消息」
// 的对话在列表里会叫 “[Request interrupted by user]”。
func isInterruptMarker(text string) bool {
	return interruptMarkerRE.MatchString(strings.TrimSpace(text))
}

// isSyntheticEmptyReply 判断一条 assistant 行是不是 CLI 那句「没有需要回答的东西」
// 的合成回答（`model: "<synthetic>"` + 正文 `No response requested.`）。
//
// 实测 2.1.346：用户中断一轮 → 进程被重启（换档位 / 空闲回收 / 手动重开）→ 再发
// 一条消息，CLI 在 resume 之后、回答之前往转录里写这一行（usage 全 0、
// `madeBy: "other"`）。它**从不下发实时流**，所以前端只会在「刷新 / 重开对话」的
// 转录回放里见到它——正是用户报的「刷新之后冒出一句 No response requested.」。
//
// 判据带 `model == "<synthetic>"`，且**整条消息只有这一个正文块**：真正的回答里
// 恰好是这句话时照常显示；带 thinking / tool_use 的合成行不是这一种。
// 前端 `lib/normalize/assistant.ts` 的 `isSyntheticEmptyReply` 是同一份规则，两边都要改。
func isSyntheticEmptyReply(model string, content json.RawMessage) bool {
	if model != "<synthetic>" || len(content) == 0 {
		return false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	// 字符串形态的 content 不是这种行（这条恒为内容块数组）。
	if err := json.Unmarshal(content, &blocks); err != nil {
		return false
	}
	if len(blocks) != 1 || blocks[0].Type != "text" {
		return false
	}
	return strings.TrimSpace(blocks[0].Text) == "No response requested."
}

// taskNotificationRE 匹配 CLI 注入的后台任务通知。
//
// 后台命令 / 子代理结束时，CLI 会往对话里写一条**普通 user 行**（`isMeta` 是
// null，不是 true，所以绕过了 sidechain/meta 过滤）：
//
//	<task-notification>
//	<task-id>…</task-id><status>killed</status><summary>…</summary>
//	…
//	</task-notification>
//
// 它既不是用户说的话，也不该算一条消息、更不能当会话标题。前端 `lib/normalize.ts`
// 的 `isTaskNotification` 是同一条规则的镜像（两边都要改）。
//
// 只认「整条消息就是这一个块」：用户正文里顺口贴了这段 XML 时前后还有自己的文字，
// 不会命中。
var taskNotificationRE = regexp.MustCompile(`(?s)^<task-notification>\s*<task-id>[\s\S]*</task-notification>$`)

// isTaskNotification 判断一条 user 文本是否是 CLI 注入的后台任务通知。
func isTaskNotification(text string) bool {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "<task-notification>") {
		return false
	}
	return taskNotificationRE.MatchString(t)
}

// imageAnnotationRE 匹配 CLI 给附图加的坐标系注解（整条消息就是注解，可能连着几个）。
//
// 用户发图 / 模型 Read 一张图时，CLI 会额外写一行
//
//	[Image: source: /tmp/…/1.png]
//	[Image: original 2748x1542, displayed at 2000x1122. Multiply coordinates by 1.37 to map to original image.]
//
// 把尺寸与换算系数告诉模型。转录里这一行带 `isMeta: true`，`scanTranscript` 已经丢掉；
// 但**实时流上的同一帧没有 isMeta**（实测 2.1.330），前端 `lib/normalize.ts` 的
// `isImageAnnotation` 是同一条规则的镜像（两边都要改）。
//
// 只认「整条消息就是这些注解」：用户自己打一句以 `[Image:` 开头的话时后面还有正事，
// 且不会恰好以注解格式收尾。
var imageAnnotationRE = regexp.MustCompile(
	`^(?:\[Image: (?:source: [^\]]+|original \d+x\d+, displayed at \d+x\d+\. Multiply coordinates by [\d.]+ to map to original image\.)\])+$`,
)

// isImageAnnotation 判断一条 user 文本是否只是 CLI 加的附图注解。
func isImageAnnotation(text string) bool {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "[Image:") {
		return false
	}
	return imageAnnotationRE.MatchString(t)
}

// isInjectedUserRow 判断一条 user 行是不是上下文压缩后 CLI 塞回上下文的续接提示。
//
// 压缩完成后 CLI 把摘要写成一条 **user 行**（`isCompactSummary: true`，转录里还多一个
// `isVisibleInTranscriptOnly: true`）：它只该出现在模型上下文里，不该当成用户说的话。
// 认不出来的后果是列表里那一行的标题变成
//
//	This session is being continued from a previous conversation that ran out of…
//
// 消息数也多一格。前端 `lib/continuation.ts` 是同一条规则的镜像（两边都要改）。
func isInjectedUserRow(compactSummary, transcriptOnly bool) bool {
	return compactSummary || transcriptOnly
}

// continuationPrefix 是续接提示的固定开头（与前端 lib/continuation.ts 一致）。
const continuationPrefix = "This session is being continued from a previous conversation"

// stripContinuation 去掉「续接提示 + 用户那句话」拼在一起时前面的摘要。
//
// 压缩正好赶上用户发消息时，CLI 把两者拼成同一条 user 行的正文，这时不能整条丢掉
// （用户的提问在末尾）。认不出结尾时按整条丢弃：宁可少显示一句提问，也不要把 16KB
// 英文摘要当气泡画出来。
func stripContinuation(text string) string {
	if !strings.HasPrefix(text, continuationPrefix) {
		return text
	}
	// 三种收尾语（见前端 CONTINUATION_TRAILERS），取最靠后的那一个。
	last := -1
	for _, tail := range []string{
		"may already have happened in them.",
		"as if the break never happened.",
		"read only in the terminal session where it was written. If you need details from the earlier conversation, ask the user.",
	} {
		if i := strings.LastIndex(text, tail); i >= 0 {
			if end := i + len(tail); end > last {
				last = end
			}
		}
	}
	if last < 0 {
		return ""
	}
	return strings.TrimSpace(text[last:])
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// 图片 / 文件路径旁注（与前端 `transcriptRows.ts` 同一份判据）：
//   - `[Original file for the image above: …]`（图片已内联，这段只是给模型看的磁盘路径）
//   - `[File "name" (12 bytes): …]`（文本/PDF 附件走路径引用）
//
// 它们都不是用户说的话——混进 `extractText` 拼出来的字符串后，侧栏标题会变成
// 「这是啥 [Original file for the image above: …]」，轮大纲预览同理。
const imageHandleTextPrefix = "[Original file for the image above:"

var fileHandleTextRE = regexp.MustCompile(`^\[File "((?:\\.|[^"\\])*)" \([0-9]+ bytes\):`)

func isImageHandleBlock(t string) bool {
	return strings.HasPrefix(strings.TrimSpace(t), imageHandleTextPrefix)
}

func fileHandleBlockName(t string) (string, bool) {
	m := fileHandleTextRE.FindStringSubmatch(strings.TrimSpace(t))
	if m == nil {
		return "", false
	}
	name, err := strconv.Unquote(`"` + m[1] + `"`)
	if err != nil {
		name = m[1]
	}
	return name, true
}
