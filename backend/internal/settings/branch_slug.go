package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"
)

// 自动工作树分支的语义 slug 生成：目标格式 `ccweb/<slug>` 里的 `<slug>` 部分
// （2–4 个小写英文单词、连字符分隔、不含中文与 Markdown 标记）。
//
// 与自动标题分开请求、互不污染：标题跟随用户语言（中文会话标题多半是中文，
// 直接转写中文标题做不出合法好看的英文分支名），slug 固定要求英文 kebab-case。

const (
	branchSlugMaxWords       = 4
	branchSlugMaxLen         = 40
	branchSlugPromptTextKeep = 600
)

var (
	slugASCIIWord = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*`)
	asciiWordSeq  = regexp.MustCompile(`[A-Za-z0-9]+`)
	slugLineClean = regexp.MustCompile(`[\x{0000}-\x{001f}\x{007f}-\x{009f}` + "`" + `*_]+`)
)

// SanitizeBranchSlug 把模型输出的原始文本清洗成一个合法、紧凑的 kebab-case slug。
// 清洗后不含小写字母或为空时返回 ""（调用方据此放弃改名或走兜底）。
func SanitizeBranchSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// 兼容模型回 {"slug":"fix-login"} 或 ```json 围栏。
	var obj struct {
		Slug   string `json:"slug"`
		Branch string `json:"branch"`
	}
	if err := json.Unmarshal([]byte(raw), &obj); err == nil {
		if obj.Slug != "" {
			raw = obj.Slug
		} else if obj.Branch != "" {
			raw = obj.Branch
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(slugLineClean.ReplaceAllString(line, " "))
		line = strings.Trim(line, "\"'“”‘’` ")
		// 剥掉常见说明前缀。
		lower := strings.ToLower(line)
		for _, p := range []string{
			"slug:", "branch slug:", "branch name:", "name:",
			"feat:", "fix:", "refactor:", "docs:", "chore:", "style:", "perf:", "test:",
		} {
			if strings.HasPrefix(lower, p) {
				line = strings.TrimSpace(line[len(p):])
				break
			}
		}
		words := branchSlugWordsFromLine(line)
		if len(words) > 0 {
			return joinSlugWords(words, branchSlugMaxWords, branchSlugMaxLen)
		}
	}
	return ""
}

// FallbackBranchSlug 在模型 slug 请求失败时，从标题里抽取英文词兜底。
// 纯中文标题抽不出英文词时返回 ""，调用方保留 `ccweb/<短码>` 原名，不硬转拼音。
func FallbackBranchSlug(title string) string {
	words := branchSlugWordsFromLine(strings.ToLower(title))
	return joinSlugWords(words, 3, 36)
}

var slugStopWords = map[string]bool{
	"the": true, "a": true, "an": true, "to": true, "for": true, "of": true,
	"and": true, "or": true, "in": true, "on": true, "with": true, "please": true,
}

func branchSlugWordsFromLine(line string) []string {
	rawTokens := asciiWordSeq.FindAllString(strings.ToLower(line), -1)
	out := make([]string, 0, len(rawTokens))
	hasLetter := false
	for _, tok := range rawTokens {
		if !slugASCIIWord.MatchString(tok) {
			continue
		}
		if slugStopWords[tok] {
			continue
		}
		hasLetter = true
		out = append(out, tok)
	}
	if !hasLetter {
		return nil
	}
	return out
}

func joinSlugWords(words []string, maxWords, maxLen int) string {
	if len(words) > maxWords {
		words = words[:maxWords]
	}
	// 超长时从末尾减词，尽量保留完整单词而不是把最后一个词切一半。
	for len(words) > 1 {
		joined := strings.Join(words, "-")
		if len(joined) <= maxLen {
			return joined
		}
		words = words[:len(words)-1]
	}
	joined := strings.Join(words, "-")
	if len(joined) > maxLen {
		joined = joined[:maxLen]
	}
	return strings.Trim(joined, "-")
}

// GenerateBranchSlug 请求模型为给定标题与首条消息生成英文分支 slug。
// 最多两次尝试（先关思考小预算，失败且可重试再去掉 thinking 放大预算），
// 与 GenerateTitle 的兼容策略一致。
func GenerateBranchSlug(ctx context.Context, p Provider, model, title, promptText string) (string, error) {
	model = strings.TrimSpace(model)
	title = strings.TrimSpace(title)
	promptText = strings.TrimSpace(promptText)
	if model == "" || (title == "" && promptText == "") {
		return "", errors.New("settings: branch slug needs model and text")
	}
	if r := []rune(promptText); len(r) > branchSlugPromptTextKeep {
		promptText = string(r[:branchSlugPromptTextKeep])
	}
	inputBytes, _ := json.Marshal(map[string]string{"title": title, "message": promptText})

	slug, err := branchSlugOnce(ctx, p, model, string(inputBytes), true, 64)
	if err == nil || !titleRetryable(err) || ctx.Err() != nil {
		return slug, err
	}
	return branchSlugOnce(ctx, p, model, string(inputBytes), false, 256)
}

func branchSlugOnce(ctx context.Context, p Provider, model, input string, disableThinking bool, maxTokens int) (string, error) {
	fields := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"system": "Suggest a short git branch slug for a coding task from the given title and first user message. " +
			"Return ONLY 2 to 4 lowercase English words joined by hyphens (kebab-case, characters a-z 0-9 and hyphen only), e.g. fix-login-crash or add-dark-mode. " +
			"Always translate non-English subjects into concise English words. Never output Chinese, spaces, slashes, quotes, markdown, a feat/ prefix, or any explanation.",
		"messages": []map[string]any{{
			"role":    "user",
			"content": input,
		}},
		"stream": false,
	}
	if disableThinking {
		fields["thinking"] = map[string]any{"type": "disabled"}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}

	callCtx, cancel := context.WithTimeout(ctx, TitleTimeout)
	defer cancel()
	client := proxyClientWithTimeout(TitleTimeout)
	defer client.CloseIdleConnections()
	status, body, _, err := doAuth(callCtx, client, http.MethodPost, p.ChatBaseURL()+"/v1/messages", p, payload)
	if err != nil {
		return "", fmt.Errorf("settings: branch slug request: %w", err)
	}
	if status < 200 || status >= 300 {
		return "", &titleHTTPError{status: status, body: snippet(body)}
	}

	var resp struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("settings: branch slug response: %w", err)
	}
	if resp.StopReason == "max_tokens" {
		return "", errors.New("settings: branch slug output reached max_tokens")
	}
	var parts []string
	for _, block := range resp.Content {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	joined := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, strings.Join(parts, "\n"))
	slug := SanitizeBranchSlug(joined)
	if slug == "" {
		return "", errors.New("settings: branch slug model produced no usable slug")
	}
	return slug, nil
}
