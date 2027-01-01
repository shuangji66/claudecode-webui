// Package claudeid 给面板自己发出的模型 / 搜索请求补上 Claude Code 身份头。
//
// 为什么需要：自动标题、分支名、思考翻译、时间线报告、模型探测、内置搜索与生图
// 都不经过 claude 子进程，而是面板直接向提供商 / 中转发 HTTP 请求。网关常按
// User-Agent / x-app / anthropic-beta 识别 Claude Code 流量；缺这些头时它们会把
// 面板请求当成陌生客户端（拒绝、不路由或统计不到），表现为「对话正常，标题 /
// 搜索失败」。这里统一按 claude CLI 自己的请求头补全，版本号取当前生效的托管
// claude 版本，与子进程保持一致。
package claudeid

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// fallbackVersion 是还没装托管 claude 时用的版本号。选一个合法的 2.1.x，
// 网关的版本解析与最低版本检查都能过。
const fallbackVersion = "2.1.0"

// claudeCodeBeta 是 Claude Code 请求一直带的 beta 标识（官方 API 与各中转据此
// 识别 Claude Code 客户端）。只带这一个：其余 beta 对应本面板请求没用到的功能，
// 带多了反而可能被严格校验的端点拒绝。
const claudeCodeBeta = "claude-code-20250219"

// versionRE 与 claudebin 的版本号规则一致，防止 state.json 被手改后把换行之类
// 的非法字符带进请求头。
var versionRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

var (
	mu            sync.RWMutex
	versionSource func() string
)

// SetVersionSource 接上「当前生效 claude 版本」的取值函数（装配层接 claudebin）。
// 传 nil 取消。每次拼请求头时现取，设置页切版本后新请求立刻跟上。
func SetVersionSource(f func() string) {
	mu.Lock()
	versionSource = f
	mu.Unlock()
}

// Version 返回当前生效的 claude 版本号；取不到或格式异常时返回空串。
func Version() string {
	mu.RLock()
	f := versionSource
	mu.RUnlock()
	if f == nil {
		return ""
	}
	v := strings.TrimSpace(f())
	if !versionRE.MatchString(v) {
		return ""
	}
	return v
}

// UserAgent 返回与 claude CLI 子进程一致的 User-Agent。
//
// 实测 2.1.358 在 stream-json 模式下发的是
// `claude-cli/2.1.358 (external, sdk-cli)`，面板的会话正是这个模式，
// 所以面板请求也用同一串，网关那边才认成同一个客户端。
func UserAgent() string {
	v := Version()
	if v == "" {
		v = fallbackVersion
	}
	return "claude-cli/" + v + " (external, sdk-cli)"
}

// Apply 给发往模型 / 中转网关的请求补上 Claude Code 身份头。
//
// 覆盖调用方自己的 UA（Go 默认是 Go-http-client/1.1），并补 x-app /
// anthropic-beta / x-claude-code-session-id（随机 UUID，每次请求一个；面板的
// 辅助请求不属于某个 claude 会话）。鉴权头（x-api-key / Authorization）由调用方
// 按提供商配置单独设置，这里不碰。
func Apply(req *http.Request) {
	if req == nil {
		return
	}
	req.Header.Set("User-Agent", UserAgent())
	req.Header.Set("x-app", "cli")
	req.Header.Set("anthropic-beta", claudeCodeBeta)
	if id := newSessionID(); id != "" {
		req.Header.Set("x-claude-code-session-id", id)
	}
}

// newSessionID 生成一个 UUID v4；随机源失败时返回空串（调用方省略该头）。
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
