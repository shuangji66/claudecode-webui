package connectorcli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 登录失败诊断解析：把 CLI 输出的可读原因提炼出来给用户看，
// **绝不把原始整段输出回给浏览器**（里面可能含设备授权会话参数或调试信息）。

var (
	// dws 的多行缩进 JSON 错误块：`{\n  "error": {\n ...`
	indentErrJSONRE = regexp.MustCompile(`(?s)\{\s*"error"\s*:\s*\{[^{}]*(?:\{[^{}]*\}[^{}]*)*\}\s*\}`)
	// 明文的 access token / refresh token / app secret 形式做兜底脱敏
	tokenScrubRE = regexp.MustCompile(`(?i)((?:access_?token|refresh_?token|app_?secret|authorization)\s*["':=]+\s*["']?)[A-Za-z0-9._\-]{8,}`)
)

type cliErrorPayload struct {
	Error *struct {
		Message string `json:"message"`
		Hint    string `json:"hint"`
	} `json:"error"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
	Ok      bool   `json:"ok"`
}

// parseSingleLineJSONError 解析单行 JSON 错误（lark auth login --json 的失败事件）。
func parseSingleLineJSONError(line string) (msg, hint string) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "{") {
		return "", ""
	}
	var p cliErrorPayload
	if err := json.Unmarshal([]byte(line), &p); err != nil {
		return "", ""
	}
	if p.Error != nil {
		return scrubSecrets(p.Error.Message), scrubSecrets(p.Error.Hint)
	}
	// lark 未配置等场景可能直接给顶层 message/error
	if strings.Contains(line, `"error"`) && p.Message != "" {
		return scrubSecrets(p.Message), scrubSecrets(p.Hint)
	}
	return "", ""
}

// parseIndentedJSONError 从累积的 stderr 里找最后一个多行 `{"error":{...}}` JSON 块。
func parseIndentedJSONError(buf string) (msg, hint string) {
	matches := indentErrJSONRE.FindAllString(buf, -1)
	if len(matches) == 0 {
		return "", ""
	}
	for i := len(matches) - 1; i >= 0; i-- {
		var p cliErrorPayload
		if err := json.Unmarshal([]byte(matches[i]), &p); err == nil && p.Error != nil {
			return scrubSecrets(p.Error.Message), scrubSecrets(p.Error.Hint)
		}
	}
	return "", ""
}

// pickDiagnosticLines 从文本流（stderr）挑出有诊断价值的行：
//   - 带 ⚠️ 或 ❌ 的告警/失败原因行；
//   - 紧邻告警下方的补充说明（去掉 Step 标题、进度轮询行与二维码块）。
func pickDiagnosticLines(lines []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		// 过滤无意义的进度/装饰行
		if strings.Contains(s, "轮询中") || strings.Contains(s, "● Step") || strings.Contains(s, "等待配置") ||
			strings.Contains(s, "授权码将在") || strings.Contains(s, "正在获取") || strings.HasPrefix(s, "█") ||
			strings.HasPrefix(s, "▀") || strings.HasPrefix(s, "▄") || s == "..." || s == "{" || s == "}" {
			return
		}
		seen[s] = true
		out = append(out, scrubSecrets(s))
	}
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.Contains(line, "⚠") || strings.Contains(line, "❌") || strings.Contains(line, "失败") {
			// 跳过把整段错误 JSON 打印出来的行（交给 parseIndentedJSONError 处理）
			if strings.HasPrefix(line, "{") {
				continue
			}
			add(line)
			// 告警后的缩进说明（如「当前组织未授权您…」「组织主管理员：xxx」）一并带上，但跳过纯链接列表
			for j := i + 1; j < len(lines) && j <= i+4; j++ {
				n := strings.TrimSpace(lines[j])
				if n == "" || strings.HasPrefix(n, "{") || strings.Contains(n, "Step ") || strings.Contains(n, "http") {
					continue
				}
				add(n)
			}
		}
	}
	return out
}

// extractFlowFailure 汇总一次失败登录的具体原因。
func extractFlowFailure(tool string, stderrTail string, stderrLines []string) (msg string) {
	jmsg, jhint := parseIndentedJSONError(stderrTail)
	if jmsg == "" {
		// 兜底：直接从 stderr/stdout 尾部找 "message": "..."（如 wecom-cli 的 PermissionError JSON 含嵌套 actions）
		if mm := errMessageFieldRE.FindStringSubmatch(stderrTail); len(mm) == 2 {
			if unq, err := strconv.Unquote(`"` + mm[1] + `"`); err == nil {
				jmsg = scrubSecrets(unq)
			} else {
				jmsg = scrubSecrets(mm[1])
			}
		}
	}
	if tool == ToolLark {
		// lark 的 JSON 错误一般在 stderr 的多行块里，单行兜底
		for i := len(stderrLines) - 1; i >= 0; i-- {
			m, h := parseSingleLineJSONError(stderrLines[i])
			if m != "" {
				jmsg, jhint = m, h
				break
			}
		}
		if strings.Contains(stderrTail, `"subtype": "not_configured"`) || strings.Contains(stderrTail, `"subtype":"not_configured"`) {
			jmsg = "尚未关联飞书应用：请先点击上方「关联应用」，完成后再点「登录」"
			jhint = ""
		} else if jhint != "" {
			// lark 的 hint 常是英文 CLI 命令提示，不是给终端用户看的说明，优先不展示
			jhint = ""
		}
	}
	parts := make([]string, 0, 4)
	diag := pickDiagnosticLines(stderrLines)
	// 优先把 JSON error.message 作为结论（去掉冗长的 "device authorization failed: " 前缀也可以保留，
	// 但用户更能看懂后半句中文，所以截掉纯英文前缀）
	if jmsg != "" {
		jmsg = cleanAuthErrPrefix(jmsg)
		parts = append(parts, jmsg)
	}
	for _, d := range diag {
		if jmsg != "" && strings.Contains(jmsg, d) {
			continue
		}
		if len(parts) >= 3 {
			break
		}
		parts = append(parts, d)
	}
	if jhint != "" {
		parts = append(parts, "建议："+jhint)
	}
	if len(parts) == 0 {
		return ""
	}
	out := strings.Join(parts, "；")
	runes := []rune(out)
	if len(runes) > 500 {
		out = string(runes[:500]) + "…"
	}
	return out
}

func cleanAuthErrPrefix(s string) string {
	for _, p := range []string{"device authorization failed: ", "dingtalk login failed: ", "device authorization failed："} {
		if strings.HasPrefix(s, p) {
			return strings.TrimSpace(strings.TrimPrefix(s, p))
		}
	}
	return s
}

func scrubSecrets(s string) string {
	return tokenScrubRE.ReplaceAllString(s, "${1}[已隐藏]")
}

// extractAdminURL 从 stderr 里提取 dws 给出的「管理员操作入口」URL（仅限 open-dev.dingtalk.com 域名）。
var devAdminURLRE = regexp.MustCompile(`https://open-dev\.dingtalk\.com/[^\s"'，,】\]]*`)

func extractAdminURL(stderrLines []string) string {
	for i := len(stderrLines) - 1; i >= 0; i-- {
		if !strings.Contains(stderrLines[i], "管理员") {
			continue
		}
		if u := devAdminURLRE.FindString(stderrLines[i]); u != "" {
			return u
		}
	}
	return ""
}

// parseLarkSkillIndexLines 把 `lark-cli skills list` 的 JSON 解析成
// `- \`<name>\`：<截断后的说明>` 列表（用于直接写进入口 SKILL.md，减少模型首轮再查一次 skills list）。
func parseLarkSkillIndexLines(raw []byte) []string {
	var doc struct {
		Skills []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	out := make([]string, 0, len(doc.Skills))
	for _, s := range doc.Skills {
		if !larkSkillNameValid(s.Name) {
			continue
		}
		d := strings.Join(strings.Fields(s.Description), " ")
		r := []rune(d)
		if len(r) > 60 {
			d = string(r[:60]) + "…"
		}
		if d != "" {
			out = append(out, fmt.Sprintf("- `%s`：%s", s.Name, d))
		} else {
			out = append(out, fmt.Sprintf("- `%s`", s.Name))
		}
	}
	return out
}

func larkSkillNameValid(name string) bool {
	return larkGuideRE.MatchString(name)
}

var larkGuideRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

var errMessageFieldRE = regexp.MustCompile(`"message"\s*:\s*"((?:[^"\\]|\\.)*)"`)
