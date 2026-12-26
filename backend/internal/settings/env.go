package settings

import (
	"strconv"
	"strings"
)

// Env 返回注入 claude 子进程的环境变量。
//
// 关键点：把选中模型写进 ANTHROPIC_MODEL，CLI 因此「固定使用默认模型」；
// 选中提供商的地址与密钥决定请求打到哪。
func (v Settings) Env() []string {
	var out []string
	p, model, ok := v.Active()
	if ok {
		// 用 ChatBaseURL 而不是原始 base：OpenAI/Gemini 协议的地址带 /v1，
		// 直接喂给 CLI 会拼成 /v1/v1/messages。
		if base := p.ChatBaseURL(); base != "" {
			out = append(out, "ANTHROPIC_BASE_URL="+base)
		}
		// 对话始终走 Anthropic Messages，密钥放进哪个环境变量由认证方式决定：
		// CLI 只认这两个变量，各自绑一个请求头（x-api-key / Authorization）。
		//
		// **只注入二选一的那一个**（见 backend/AGENTS.md 5.1：AUTH_TOKEN 压过
		// API_KEY，两个都写会让认证头变成不确定的那一个）。
		//
		// 「用户配了自建端点、故意不填密钥」这一档不在这里处理：那时一个都不写，
		// 但继承来的宿主机 `ANTHROPIC_API_KEY` 会被 `process.CleanEnv` 剔除掉
		// （见 strippedEnvKeys）——否则官方 key 会被发给那个第三方端点。
		if p.APIKey != "" {
			if NormalizeAuth(p.Auth) == AuthBearer {
				out = append(out, "ANTHROPIC_AUTH_TOKEN="+p.APIKey)
			} else {
				out = append(out, "ANTHROPIC_API_KEY="+p.APIKey)
			}
		}
		out = append(out, "ANTHROPIC_MODEL="+model)
		// 子代理模型：只对「没有在定义里写死 model」的子代理生效。
		// 解析优先级（CLI v2.1.251 起）是 调用参数 > 定义里的 model > 本变量 >
		// 主对话模型，所以它是默认值而不是强制值；要强制得再加
		// CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1，那会连用户定义里的 model 一起盖掉。
		// 内置 Explore / Plan 也不受它影响，fork 永远用父对话的模型。
		if sub := strings.TrimSpace(p.SubagentModel); sub != "" {
			out = append(out, "CLAUDE_CODE_SUBAGENT_MODEL="+sub)
		}
		// 关掉 CLI 内置的模型别名解析，避免它把网关模型名当成内置别名处理。
		out = append(out, "ANTHROPIC_DEFAULT_OPUS_MODEL="+model)
		out = append(out, "ANTHROPIC_DEFAULT_SONNET_MODEL="+model)
		out = append(out, "ANTHROPIC_DEFAULT_HAIKU_MODEL="+model)
	}
	// 模型声明的上下文窗口要告诉 CLI：对不认识的模型，CLI 会按内置的保守
	// 窗口（200K）处理，并提示 set CLAUDE_CODE_MAX_CONTEXT_TOKENS to its real
	// window。压缩窗口是另一个独立的全局设置，两者可以同时存在。
	_, _, spec, modelOK := v.ActiveModel()
	if modelOK && spec.ContextWindow > 0 {
		out = append(out, "CLAUDE_CODE_MAX_CONTEXT_TOKENS="+strconv.Itoa(spec.ContextWindow))
	}
	if v.AutoCompactWindow != "" {
		out = append(out, "CLAUDE_CODE_AUTO_COMPACT_WINDOW="+v.AutoCompactWindow)
	}
	if modelOK && spec.MaxOutputTokens > 0 {
		out = append(out, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(spec.MaxOutputTokens))
	}
	// 交互式会话要快速失败：CLI 默认对 429/529 重试 10 次（约 2.5 分钟），
	// 额度/频率限制不会在几秒内恢复，等待只会让用户以为卡死。
	// 保留 2 次重试应对瞬时抖动，同时给单次等待封顶 5 秒。
	out = append(out,
		"CLAUDE_CODE_MAX_RETRIES=2",
		"CLAUDE_CODE_OVERLOADED_RETRY_MAX_WAIT_MS=5000",
		"CLAUDE_CODE_NONSTREAMING_TIMEOUT_RETRIES=0",
	)
	// 上游「一个字节都不回」的判定阈值（默认 5 分钟，实测 2.1.329）。
	//
	// 必须用 CLAUDE_BYTE_STREAM_IDLE_TIMEOUT_MS，**不是** CLAUDE_STREAM_IDLE_TIMEOUT_MS：
	// 后者的取值会被 `Math.max(v, 300000)` 抬到 5 分钟下限，设成 60s 反而把它从
	// 「firstParty 默认 180s」改成「5 分钟」，越设越慢（实测）。
	// 前者直接生效：实测设 20000 时 20s 就报 `stream idle: no bytes for 20000ms`。
	//
	// 本项目的典型上游是自建中转：它把响应攒完才下发、或者冷启动慢的时候，
	// 5 分钟才判失败会让人以为会话卡死（用户侧唯一能看到的反馈只有计时器在走）。
	// 60 秒覆盖得住正常的中转首包延迟，也不再让人干等五分钟。
	out = append(out, "CLAUDE_BYTE_STREAM_IDLE_TIMEOUT_MS=60000")
	if v.DisableUnknownModelWindow {
		out = append(out, "CLAUDE_CODE_DISABLE_UNKNOWN_MODEL_WINDOW_ENFORCEMENT=1")
	}
	// 模型回退一律关掉。CLI 会在好几条路径上悄悄把请求换到另一个模型上：
	// 可用性回退链（主模型不可达时换 tier 默认值）、积分 consent gate 的替换、
	// 以及**拒答回退**（换个模型绕过 stop_reason=refusal）。ccweb 的模型由设置页
	// 显式选择，界面上「当前模型」必须就是真实在跑的那个——真要换就让用户自己改。
	//
	// 这和「所有 ANTHROPIC_DEFAULT_* 都指向同一个模型」是两件事：后者只是让回退
	// 链恰好被过滤空（CLI 不允许回退到模型自身），一旦用户配了第二个模型就会
	// 重新长出回退。这个变量是承诺，不是巧合。
	//
	// 旧版本不认它，忽略即可。副作用只有一个：上下文压缩本来会换模型生成摘要，
	// 现在压缩失败会明确报「model substitution is disabled」，而不是静默换模型。
	out = append(out, "CLAUDE_CODE_NO_MODEL_FALLBACK=1")
	// 「非必要流量」默认拦截：注入 DISABLE_NONESSENTIAL_TRAFFIC，CLI 关掉除模型
	// 请求外的全部联网（自动更新、遥测、官方插件目录 CDN 下载、文件上传等）。
	// 用户在「设置 → CLI」显式「允许」后才不注入。代价与收益见
	// DefaultNonessentialTrafficAllowed 的注释。
	if !v.NonessentialTrafficAllowedValue() {
		out = append(out, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	}
	// 子代理规模：两个变量分别管「同时跑几个」与「能嵌套几层」。
	// 永远显式注入，不依赖 CLI 的原生默认（20 并发 / 3 层）——那个默认值随版本
	// 漂移过（2.1.172–2.1.216 是 5 层且不可改，2.1.217–2.1.218 是 1 层），
	// 界面上写着 10 就必须真的是 10。旧版本不认这两个变量，忽略即可。
	out = append(out,
		"CLAUDE_CODE_MAX_CONCURRENT_SUBAGENTS="+strconv.Itoa(v.SubagentMaxConcurrentValue()),
		"CLAUDE_CODE_MAX_SUBAGENT_SPAWN_DEPTH="+strconv.Itoa(v.SubagentSpawnDepthValue()),
	)
	if proxy := strings.TrimSpace(v.ProxyURL); proxy != "" {
		// 大小写都写：Node / curl / 各家 CLI 读的变量名不完全一致。
		// 只写 HTTP 代理相关的那几个——设置层已经把 SOCKS 挡在门外（见
		// NormalizeProxyURL），留一份 SOCKS_PROXY 只会让人以为这里支持 SOCKS。
		for _, key := range []string{
			"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY",
			"https_proxy", "http_proxy", "all_proxy",
		} {
			out = append(out, key+"="+proxy)
		}
		// 本地中继（ANTHROPIC_BASE_URL=127.0.0.1）不能绕到外部代理。
		out = append(out, "NO_PROXY=localhost,127.0.0.1,::1")
		out = append(out, "no_proxy=localhost,127.0.0.1,::1")
		// Node 内置 fetch 默认不读 *_PROXY，要显式打开。
		out = append(out, "NODE_USE_ENV_PROXY=1")
	}
	// npm 镜像源：让 claude 子进程里的 npm / npx 走国内镜像。
	//
	// 注入的是 `npm_config_registry`（npm 认的环境变量名，大小写不敏感，pnpm 与
	// 老版 yarn 也读它）。**空串一个变量都不写**：那是用户显式选了「跟随 npm
	// 自己的配置」，这时不该把继承来的同名变量也剔掉——宿主机上配的私有 registry
	// 正是他要的那一个。
	//
	// 只在进程启动时生效（与代理同理），改完要重开会话。
	//
	// 大小写都写：环境变量名在 Linux 上区分大小写，而不同 npm 版本见过两种写法。
	// 不注入时**一个变量都不碰**（上面的 if 就是那个分支），宿主机或 `.npmrc`
	// 里配好的源照旧生效——那正是「不注入」这一档的语义。
	if mirror := v.NpmMirrorValue(); mirror != "" {
		out = append(out, "npm_config_registry="+mirror, "NPM_CONFIG_REGISTRY="+mirror)
	}
	return out
}

// DefaultModel 返回当前选中模型（空表示未选，CLI 用自己的默认）。
func (v Settings) DefaultModel() string {
	_, model, ok := v.Active()
	if !ok {
		return ""
	}
	return model
}
