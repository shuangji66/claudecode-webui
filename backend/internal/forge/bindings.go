package forge

import (
	"encoding/json"
	"regexp"
	"strings"
)

// 会话工具结果里的 PR/MR 证据提取（纯函数，参考 DSH forge-session 的思路）：
//   - 不把模型正文/思考里随手提到的链接当成绑定——只认「模型真的执行了 gh pr create /
//     gh pr view / glab mr create 等命令」之后的工具结果；
//   - 优先认输出里的变更请求页面 URL；`gh pr view 123` 没打印 URL 但参数明确时用
//     会话 cwd 的远端仓库拼出 URL，交由后续 Snapshot 校验存在性；
//   - git push 结果提取被推送的分支，由后台任务去查这些分支上的开放 PR（而不是查当前分支）。

type PRBindingOrigin string

const (
	OriginCreated    PRBindingOrigin = "created"
	OriginReferenced PRBindingOrigin = "referenced"
	OriginDiscovered PRBindingOrigin = "discovered"
	OriginTracked    PRBindingOrigin = "tracked"
)

// Binding 一条绑定记录（跨 cwd 按会话或目录归集）。
type Binding struct {
	URL    string          `json:"url"`
	Origin PRBindingOrigin `json:"origin"`
}

var prPageURLRe = regexp.MustCompile(`https?://[A-Za-z0-9._:-]+/[^\s"'<>),\]]+/(?:pull/|-/merge_requests/)[0-9]+`)
var jsonURLFieldRe = regexp.MustCompile(`"url"\s*:\s*"(https?://[^"]+)"`)

// 简单命令切分：把 `a && b | c; d` 拆成单条命令，只做词法级拆分（不展开变量/引号内内容）。
func splitShellCommands(cmd string) [][]string {
	var out [][]string
	var cur []string
	var tok strings.Builder
	quote := byte(0)
	flushTok := func() {
		if tok.Len() > 0 {
			cur = append(cur, tok.String())
			tok.Reset()
		}
	}
	flushCmd := func() {
		flushTok()
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else if quote == '"' && c == '\\' && i+1 < len(cmd) {
				i++
				tok.WriteByte(cmd[i])
				continue
			} else {
				tok.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '\\':
			if i+1 < len(cmd) {
				i++
				tok.WriteByte(cmd[i])
			}
		case ' ', '\t', '\n':
			flushTok()
		case ';':
			flushCmd()
		case '&', '|':
			flushCmd()
			if i+1 < len(cmd) && cmd[i+1] == c {
				i++
			}
		default:
			tok.WriteByte(c)
		}
	}
	flushCmd()
	return out
}

// skipEnvPrefix 跳过命令开头的 `FOO=bar` 环境变量前缀与 env 命令。
func skipEnvPrefix(argv []string) []string {
	i := 0
	for i < len(argv) {
		a := argv[i]
		if a == "env" {
			i++
			continue
		}
		if eq := strings.IndexByte(a, '='); eq > 0 && !strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	return argv[i:]
}

func baseNameCmd(s string) string {
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

// cliPRCommand 从一条 Bash 命令字符串里识别「针对单个 PR/MR 的创建或引用命令」。
// 返回 cli ("gh"/"glab")、动作 ("create" | "ref") 与显式参数（编号或 URL，可空）。
type cliPRCommand struct {
	cli      string
	action   string
	explicit string
}

func parsePRCommand(cmd string) []cliPRCommand {
	var found []cliPRCommand
	for _, raw := range splitShellCommands(cmd) {
		argv := skipEnvPrefix(raw)
		if len(argv) < 2 {
			continue
		}
		bin := baseNameCmd(argv[0])
		if bin != "gh" && bin != "glab" {
			continue
		}
		// 跳过全局选项（如 --repo xxx 留给后面处理）
		sub := argv[1:]
		kind := baseNameCmd(sub[0])
		if kind != "pr" && kind != "mr" {
			continue
		}
		if len(sub) < 2 {
			continue
		}
		action := sub[1]
		isCreate := action == "create"
		isRef := action == "view" || action == "edit" || action == "checkout" || action == "ready" || action == "merge" || action == "close" || action == "reopen"
		if !isCreate && !isRef {
			continue
		}
		// 解析参数：位置参数里的纯数字或 PR URL
		explicit := ""
		for i := 2; i < len(sub); i++ {
			a := sub[i]
			if strings.HasPrefix(a, "-") {
				// 跳过带值选项的值（避免把 --title 里的数字当编号）
				switch a {
				case "-R", "--repo", "--title", "-t", "--body", "-b", "--head", "--base", "--assignee", "-a", "--label", "-l", "--milestone", "--reviewer":
					i++
				}
				continue
			}
			if _, err := ParsePRURL(a); err == nil {
				explicit = a
				break
			}
			if isAllDigits(a) {
				explicit = a
				break
			}
		}
		actionName := "ref"
		if isCreate {
			actionName = "create"
		}
		found = append(found, cliPRCommand{cli: bin, action: actionName, explicit: explicit})
	}
	return found
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parsePushBranches 从 git push 输出（stdout+stderr 合并）里提取成功更新/已最新的分支名。
// git push 的 `To <remote>` 摘要打到 stderr：形如
//
//	To https://github.com/o/r.git
//	    abc1234..def5678  feat-x -> feat-x
//	    * [new branch]      feat-y -> feat-y
//
// 或带 -v / 无分支行时的裸 ref 行。跳过拒绝（rejected）与 tag。
func parsePushBranches(out string) []string {
	lines := strings.Split(out, "\n")
	seen := map[string]bool{}
	var branches []string
	inTo := false
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "To ") && (strings.Contains(t, "://") || strings.Contains(t, "@") || strings.Contains(t, ":")) {
			inTo = true
			continue
		}
		if t == "" {
			inTo = false
			continue
		}
		if !inTo {
			continue
		}
		if strings.Contains(t, "rejected") || strings.Contains(t, "(non-fast-forward)") || strings.Contains(t, "protected branch") {
			continue
		}
		fields := strings.Fields(t)
		for i := 0; i < len(fields); i++ {
			f := fields[i]
			if f == "->" && i+1 < len(fields) {
				dst := fields[i+1]
				if strings.HasPrefix(dst, "refs/tags/") || strings.HasPrefix(dst, "refs/pull/") {
					continue
				}
				dst = strings.TrimPrefix(dst, "refs/heads/")
				if isPlausibleBranch(dst) && !seen[dst] {
					seen[dst] = true
					branches = append(branches, dst)
				}
			}
		}
	}
	return branches
}

func isPlausibleBranch(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || strings.Contains(s, " ") {
		return false
	}
	return true
}

// ExtractFromBashToolResult 分析一次 Bash 工具调用（命令 + 是否报错 + 工具结果文本），
// 返回应立即绑定的 URL（created/referenced）与待后台发现的分支推送信息。
func ExtractFromBashToolResult(command string, isError bool, resultText string) (urls []string, origins []PRBindingOrigin, pushBranches []string) {
	if command == "" {
		return nil, nil, nil
	}
	cmds := parsePRCommand(command)
	isPush := false
	for _, raw := range splitShellCommands(command) {
		argv := skipEnvPrefix(raw)
		if len(argv) >= 2 && baseNameCmd(argv[0]) == "git" {
			// 跳过 git -C dir / git -c k=v 选项
			idx := 1
			for idx < len(argv) && strings.HasPrefix(argv[idx], "-") {
				if argv[idx] == "-C" || argv[idx] == "-c" {
					idx += 2
				} else {
					idx++
				}
			}
			if idx < len(argv) && argv[idx] == "push" {
				isPush = true
			}
		}
	}

	seen := map[string]bool{}
	addURL := func(raw string, origin PRBindingOrigin) {
		ref, err := ParsePRURL(raw)
		if err != nil {
			return
		}
		if ref.Forge != "github" && ref.Forge != "gitlab" {
			return
		}
		if seen[ref.URL] {
			return
		}
		seen[ref.URL] = true
		urls = append(urls, ref.URL)
		origins = append(origins, origin)
	}

	// 1. 输出里的页面 URL（最可靠：包含 fork 上 gh pr create 报已有 PR 的场景）。
	//    只认 JSON "url" 字段、独立成行或 create 命令输出里的链接——避免 `gh pr view --json body`
	//    把正文里随手提到的别的 PR 链接误绑进来。
	if len(cmds) > 0 {
		origin := OriginReferenced
		hasCreate := false
		for _, c := range cmds {
			if c.action == "create" {
				hasCreate = true
				origin = OriginCreated
				break
			}
		}
		var candidates []string
		for _, m := range jsonURLFieldRe.FindAllStringSubmatch(resultText, -1) {
			candidates = append(candidates, m[1])
		}
		for _, line := range strings.Split(resultText, "\n") {
			t := strings.TrimSpace(line)
			if prPageURLRe.MatchString(t) {
				for _, m := range prPageURLRe.FindAllString(t, -1) {
					if strings.TrimSpace(m) == t || hasCreate {
						candidates = append(candidates, m)
					}
				}
			}
		}
		if hasCreate {
			// create 的输出（含「already exists: <url>」）里出现的就是它创建/复用的那条
			for _, m := range prPageURLRe.FindAllString(resultText, -1) {
				candidates = append(candidates, m)
			}
		}
		for _, c := range candidates {
			if ref, err := ParsePRURL(c); err == nil {
				addURL(ref.URL, origin)
			}
		}
	}

	if isPush {
		pushBranches = parsePushBranches(resultText)
		// git push 成功但摘要没带 To 行（例如 quiet push 或非标准格式）时，若命令里指定了 refspec 分支，
		// 兜底从命令参数提取分支名（排除 origin/main 这类远端前缀）。
		if len(pushBranches) == 0 && !isError {
			pushBranches = pushBranchesFromCommand(command)
		}
	}
	return urls, origins, pushBranches
}

// ExplicitNumberRefs 返回命令里显式给出的 PR 编号与动作（用于拼 URL）。
func ExplicitNumberRefs(command string) []struct {
	Number int
	Origin PRBindingOrigin
} {
	var out []struct {
		Number int
		Origin PRBindingOrigin
	}
	for _, c := range parsePRCommand(command) {
		if isAllDigits(c.explicit) {
			n := 0
			for _, ch := range c.explicit {
				n = n*10 + int(ch-'0')
			}
			if n > 0 {
				origin := OriginReferenced
				if c.action == "create" {
					origin = OriginCreated
				}
				out = append(out, struct {
					Number int
					Origin PRBindingOrigin
				}{Number: n, Origin: origin})
			}
		}
	}
	return out
}

func pushBranchesFromCommand(command string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range splitShellCommands(command) {
		argv := skipEnvPrefix(raw)
		if len(argv) < 3 || baseNameCmd(argv[0]) != "git" {
			continue
		}
		idx := 1
		for idx < len(argv) && strings.HasPrefix(argv[idx], "-") {
			if argv[idx] == "-C" || argv[idx] == "-c" {
				idx += 2
			} else {
				idx++
			}
		}
		if idx >= len(argv) || argv[idx] != "push" {
			continue
		}
		// push 后面的第一个非选项参数是远端名，其余是 refspec
		remoteSeen := false
		for i := idx + 1; i < len(argv); i++ {
			a := argv[i]
			if strings.HasPrefix(a, "-") {
				continue
			}
			if !remoteSeen {
				remoteSeen = true
				continue
			}
			if strings.HasPrefix(a, "refs/tags/") || strings.HasPrefix(a, ":") {
				continue
			}
			// src:dst 取 dst，HEAD:dst 取 dst，HEAD 取当前分支（留给远端查询）
			parts := strings.Split(a, ":")
			dst := parts[len(parts)-1]
			dst = strings.TrimPrefix(dst, "refs/heads/")
			if dst == "HEAD" || dst == "" || !isPlausibleBranch(dst) || seen[dst] {
				continue
			}
			seen[dst] = true
			out = append(out, dst)
		}
	}
	return out
}

// ToolResultEvidence 从一条 user(工具结果)帧里解析出属于 Bash 工具的证据。
// pending 是此前 assistant 帧里记录的 tool_use_id → command 映射。
type BashResultItem struct {
	ToolUseID string
	Command   string
	IsError   bool
	Text      string
}

func BashResultsFromUserFrame(raw json.RawMessage, pending map[string]string) []BashResultItem {
	var msg struct {
		Type    string `json:"type"`
		Message *struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "user" || msg.Message == nil {
		return nil
	}
	var blocks []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		IsError   bool            `json:"is_error"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(msg.Message.Content, &blocks) != nil {
		return nil
	}
	var out []BashResultItem
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		cmd, ok := pending[b.ToolUseID]
		if !ok || cmd == "" {
			continue
		}
		var text string
		var s string
		if json.Unmarshal(b.Content, &s) == nil {
			text = s
		} else {
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(b.Content, &parts) == nil {
				var sb strings.Builder
				for _, p := range parts {
					if p.Text != "" {
						sb.WriteString(p.Text)
						sb.WriteByte('\n')
					}
				}
				text = sb.String()
			}
		}
		out = append(out, BashResultItem{ToolUseID: b.ToolUseID, Command: cmd, IsError: b.IsError, Text: text})
	}
	return out
}

// BashToolUsesFromAssistantFrame 从 assistant 帧提取 Bash 工具的 tool_use id → command。
func BashToolUsesFromAssistantFrame(raw json.RawMessage) map[string]string {
	var msg struct {
		Type    string `json:"type"`
		Message *struct {
			Content []struct {
				Type  string          `json:"type"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	out := map[string]string{}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "assistant" || msg.Message == nil {
		return out
	}
	for _, b := range msg.Message.Content {
		if b.Type != "tool_use" || b.Name != "Bash" || b.ID == "" {
			continue
		}
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(b.Input, &in) == nil && in.Command != "" {
			out[b.ID] = in.Command
		}
	}
	return out
}
