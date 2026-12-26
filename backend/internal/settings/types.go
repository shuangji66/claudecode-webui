package settings

import (
	"strings"
)

// 对话协议只有一种：claude CLI 只会说 Anthropic Messages。它自己拼
// `POST {ANTHROPIC_BASE_URL}/v1/messages`，没有任何开关能把它换成
// OpenAI Chat Completions 或 Gemini 的请求体。
//
// 所以「协议」不是提供商的一个可选项，而是这条链路的事实。以前设置页提供
// anthropic / openai-completions / openai-responses / google-generative-ai 四选一，
// 那三个对对话**完全不生效**：选了 openai 也只是让拉模型列表换个地址，
// 对话照旧打到 `{base}/v1/messages`（对面 404）。而预置目录里 42 条有 19 条
// 原生就不是 Anthropic Messages——挂着这个下拉就是在暗示它们能用。
//
// 现在归一：任何拿着非 Anthropic 原生 API 的服务，要接进来只能靠服务商自己
// 提供 Anthropic 兼容端点（DeepSeek / Z.AI / Kimi / Qwen / MiniMax / 小米等的
// `/anthropic` 路径），或用户自己架中转。
const ProtocolAnthropic = "anthropic-messages"

const (
	// AuthXAPIKey 是默认认证方式：密钥进 `x-api-key` 头。claude CLI 通过
	// ANTHROPIC_API_KEY 得到它。
	AuthXAPIKey = "x-api-key"
	// AuthBearer 是 Bearer 认证：密钥进 `Authorization: Bearer` 头。claude CLI
	// 通过 ANTHROPIC_AUTH_TOKEN 得到它。
	AuthBearer = "bearer"
)

// NormalizeAuth 把认证方式收敛到两个合法值。
//
// 认不出的一律按 x-api-key：旧配置没有这个字段、手改配置写出别的东西，都落在
// 默认那一侧——那是「官方端点」的行为，也是旧版对话注入的优先级。
func NormalizeAuth(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), AuthBearer) {
		return AuthBearer
	}
	return AuthXAPIKey
}

// ModelSpec 是某个模型的展示与能力元数据，按模型 ID 存在 Provider.ModelMeta 里。
// 模型 ID 列表仍是 Provider.Models，保持与旧配置 / 网关列表兼容。
type ModelSpec struct {
	// Name 是显示名，留空用模型 ID。
	Name string `json:"name,omitempty"`
	// ReasoningEfforts 是该模型支持的推理强度；为空表示不暴露强度选择。
	// 界面上还会额外给出「默认」（不声明）档，它不在这里。
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	// SupportsImage 表示模型接受图片输入（仅影响界面提示与能力标记）。
	SupportsImage bool `json:"supports_image,omitempty"`
	// ContextWindow 是模型的上下文窗口（token 数），0 表示未声明。
	// 非 0 时注入 CLAUDE_CODE_MAX_CONTEXT_TOKENS，避免 CLI 对未知模型按 200K 处理。
	ContextWindow int `json:"context_window,omitempty"`
	// MaxOutputTokens 是模型的最大输出 token 数，0 表示未声明。
	MaxOutputTokens int `json:"max_output_tokens,omitempty"`
}

func (m ModelSpec) Clone() ModelSpec {
	m.ReasoningEfforts = append([]string(nil), m.ReasoningEfforts...)
	return m
}

// Provider 是一个第三方模型提供商。
//
// 没有 protocol 字段：对话协议恒为 Anthropic Messages（见 ProtocolAnthropic）。
type Provider struct {
	// ID 是小写唯一标识，用于稳定引用（改名不影响已选模型）。
	ID string `json:"id"`
	// Name 是显示名。
	Name string `json:"name"`
	// BaseURL 是该提供商的基础地址，列表与对话都用它。
	BaseURL string `json:"base_url"`
	// APIKey 是端点签发的那把密钥。它放进哪个请求头由 Auth 决定——两个密钥
	// 字段（x-api-key 一份、Bearer 一份）在界面上只是同一把密钥的两种放法，
	// 分开填只会让人填错一边。
	APIKey string `json:"api_key"`
	// Auth 是这把密钥的发送方式，取 AuthXAPIKey（默认）或 AuthBearer。
	// 空值按 AuthXAPIKey 处理，旧配置因此不需要写迁移开关。
	Auth string `json:"auth,omitempty"`
	// LegacyAuthToken 只用于读旧配置：旧版把 Bearer 令牌单独存一份，加载时
	// 由 migrateProviders 合并进 APIKey/Auth，再写盘就不再有这个键。
	LegacyAuthToken string `json:"auth_token,omitempty"`
	// ModelsPath 覆盖模型列表路径，留空用默认的 `{root}/v1/models`。
	ModelsPath string `json:"models_path"`
	// Models 是从该提供商处选中并添加的模型 ID。
	Models []string `json:"models"`
	// ModelMeta 按模型 ID 记录显示名、推理强度与图片能力。
	ModelMeta map[string]ModelSpec `json:"model_meta,omitempty"`
	// SubagentModel 是该提供商下给子代理用的模型（必须是 Models 里的一项）。
	//
	// 它只能来自**本提供商**：子代理与主对话共用同一个 baseURL 与密钥，跨提供商的
	// 模型名在这里没有意义（请求会打到当前端点上）。空串 = 不注入
	// CLAUDE_CODE_SUBAGENT_MODEL，由 CLI 自己按继承链解析。
	SubagentModel string `json:"subagent_model,omitempty"`
}

// Clone 返回深拷贝（切片不共享底层数组）。
func (p Provider) Clone() Provider {
	cp := p
	cp.Models = append([]string(nil), p.Models...)
	cp.ModelMeta = make(map[string]ModelSpec, len(p.ModelMeta))
	for k, v := range p.ModelMeta {
		cp.ModelMeta[k] = v.Clone()
	}
	return cp
}

// Selection 是当前选中的模型，也是 CLI 的默认模型。
type Selection struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Effort 是选中的推理强度：空串 = 默认（不向 API 声明推理等级），
	// 其余必须是该模型声明的档位。
	Effort string `json:"effort,omitempty"`
}

// ImageGen 是内置生图工具使用的提供商与模型。
//
// 空值表示未选择：内置生图 MCP 服务（`ccweb-image`）默认停用、不写进 claude 的
// mcpServers；在 MCP 页选好一个已添加的模型之后，由 gateway.EnsureImageMCP 注册。
// 它和 Selected 分开：生图模型通常不能对话（选中当聊天模型会被上游 400 拒绝），
// 而且生图只在显式开启时才有工具。
type ImageGen struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// normalizeImageGen 去掉首尾空白，并清掉指向已删除提供商 / 不在已添加列表里的模型。
// 与 SubagentModel / Selected 同一条规矩：悬空引用只会让界面和子进程各说各话。
func normalizeImageGen(v Settings, g ImageGen) ImageGen {
	g.Provider = strings.TrimSpace(g.Provider)
	g.Model = strings.TrimSpace(g.Model)
	if g.Provider == "" || g.Model == "" {
		return ImageGen{}
	}
	p, ok := v.Provider(g.Provider)
	if !ok || !containsString(p.Models, g.Model) {
		return ImageGen{}
	}
	return g
}

// Settings 是全部可持久化配置。
type Settings struct {
	Providers []Provider `json:"providers"`
	Selected  Selection  `json:"selected"`
	// ImageGen 是内置生图选中的模型；零值 = 未配置（服务默认停用）。
	ImageGen ImageGen `json:"image_gen"`
	// ThinkingTranslation 是思考翻译档位与自定义模型选择；零值按 off 处理。
	ThinkingTranslation ThinkingTranslation `json:"thinking_translation"`

	// PermissionMode 是**沙箱开着时**新建会话的默认权限档位。
	//
	// 空串 = 用户从没设过，按内置默认（DefaultPermissionModeSandbox）处理。它只在
	// 设置页「默认权限」里改，**对话里切档不写它**——那一份是逐对话的
	// （conversations.json 的 permission_mode），写全局的话在 A 里切一次就把
	// 「新建对话时用哪一档」一起改了（用户报的正是这个）。
	PermissionMode string `json:"permission_mode"`
	// PermissionModeNoSandbox 是**沙箱关掉时**新建会话的默认权限档位。
	//
	// 为什么要分成两份：两套可选的档位集合不一样（见 DefaultPermissionMode 的注释），
	// 合成一份就得在切开关时收敛，用户显式选过的那一档会被回落值吃掉；而且
	// 「没设过」与「设成了默认」也分不开，全新部署的默认值不由这里说了算。
	// 空串 = 从没设过，按 DefaultPermissionModeNative 处理。
	PermissionModeNoSandbox   string `json:"permission_mode_no_sandbox,omitempty"`
	AutoCompactWindow         string `json:"auto_compact_window"`
	DisableUnknownModelWindow bool   `json:"disable_unknown_model_window"`
	// TitleCadence 是会话标题的生成节奏（first-prompt / every-prompt）。
	// 空串按默认值处理（老配置）。
	TitleCadence string `json:"title_cadence"`

	// SandboxEnabled 是命令沙箱开关（见 DefaultSandboxEnabled）。
	//
	// 用指针是为了区分「老配置里没有这个字段」与「用户显式关掉」：前者按默认值
	// （开启）处理，后者必须尊重。普通 bool 的零值会把两者混成一个，于是升级之后
	// 所有人都会发现沙箱被悄悄关了。
	SandboxEnabled *bool `json:"sandbox_enabled,omitempty"`

	// AutoModeEnabled 是「自动审查」档位（Claude Code 的 auto 权限模式）的开关。
	//
	// 默认关闭：开启后权限菜单才会列出 auto 档位（由中转服务端分类器审查工具调用；
	// 中转不支持 safeguards 时该档会拒绝需要检查的动作）。它只影响菜单里能不能选，
	// 且 auto **不能作为默认权限**（见 DefaultPermissionModeFor / Apply）。
	AutoModeEnabled bool `json:"auto_mode_enabled,omitempty"`

	// BashPrefixes 是「命中这些前缀的 Bash 命令免审批」（见 DefaultBashPrefixes）。
	//
	// 用指针是为了区分「老配置里没有这个字段」与「用户把默认值全删了」：前者要
	// 预填默认值，后者必须尊重空列表。普通切片的 nil 与空切片在 JSON 里都会变成
	// `null` / `[]`，两者分不开。
	BashPrefixes *[]string `json:"bash_prefixes,omitempty"`

	// 界面偏好（服务端持久化，所有设备共享）。主题不在这里：它只存浏览器。
	Locale   string `json:"locale"`
	FontSize int    `json:"font_size"`

	// ProxyURL 是派给 claude 子进程的 HTTP/HTTPS 代理；空表示直连。
	// 不收 SOCKS：claude 是 Bun 打包的，它的 fetch 只认 HTTP 代理（见 NormalizeProxyURL）。
	ProxyURL string `json:"proxy_url"`

	// NpmMirror 是注入 claude 子进程环境的 npm 镜像源（`npm_config_registry`）。
	//
	// 用指针区分「老配置里没有这个字段」（→ 默认阿里云镜像）与「用户显式选了
	// 不注入」（空串，跟随 npm 自己的 .npmrc / 官方源）：普通 string 的零值把两者
	// 混成一个，升级之后所有人都会发现自己的 .npmrc 被镜像盖掉了。
	//
	// 与「设置 → 部署」的下载源是两件事：那边决定 claude 二进制从哪下载，
	// 这里决定 claude 子进程里（bash 工具里的 npm / npx 拉 MCP 包之类）走哪个源。
	NpmMirror *string `json:"npm_mirror,omitempty"`

	// UsageStatsEnabled 是 token 用量统计的开关（默认关闭）。
	//
	// 打开后后台会定期扫描 claude 转录（`~/.claude/projects`）累计用量。
	// 默认关：那是一次「读遍全部转录」的动作，应当是用户明确选择的结果。
	UsageStatsEnabled bool `json:"usage_stats_enabled,omitempty"`

	// TimelineEnabled 是时间线功能的开关（默认关闭）。
	//
	// 开启后注册 `ccweb-timeline` MCP 服务、预放行 timeline_* 工具并取代
	// Todo 工具，同时启用后台定时报告；关闭时服务被摘除、右侧栏不显示
	// 时间线入口。MCP 注册与工具规则都是会话启动参数，只对新建会话生效
	// （已运行的会话需重启进程）。
	TimelineEnabled bool `json:"timeline_enabled,omitempty"`

	// TerminalEnabled 是持久终端的开关（默认关闭）。
	//
	// 开启后注册 `ccweb-terminal` MCP 服务，模型可用 terminal_* 工具操作右侧栏
	// 可见的持久终端；终端在沙箱内免审批，沙箱外逐次审批。MCP 注册与工具规则
	// 都是会话启动参数，只对新建会话生效（已运行会话需重启进程）。
	TerminalEnabled bool `json:"terminal_enabled,omitempty"`

	// GitHubEnabled 是「变更请求」里的 GitHub（PR）跟踪开关（默认关闭）。
	GitHubEnabled bool `json:"github_enabled,omitempty"`
	// GitLabEnabled 是 GitLab（MR）跟踪开关（默认关闭）。
	GitLabEnabled bool `json:"gitlab_enabled,omitempty"`
	// WorktreeRetainOnArchive 为真时，归档对话不回收它创建的干净工作树（默认回收）。
	WorktreeRetainOnArchive bool `json:"worktree_retain_on_archive,omitempty"`

	// IdleMinutes 是空闲会话的回收阈值（分钟），0 表示用默认值。
	// 由 manager 的回收循环现读，改完立刻对下一次扫描生效。
	IdleMinutes int `json:"idle_minutes"`

	// MaxSessions 是最多同时常驻的 claude 子进程数，0 表示用默认值。
	// 由 manager 的创建路径现读：改完对下一次新建会话生效，降下限不会踢掉在跑的会话。
	MaxSessions int `json:"max_sessions"`

	// 子代理规模（注入 CLI 的环境变量，只在会话启动时生效）。
	// 0 表示老配置里没这两项，Open 时补默认值。
	SubagentMaxConcurrent int `json:"subagent_max_concurrent"`
	SubagentSpawnDepth    int `json:"subagent_spawn_depth"`

	// CleanupPeriodDays 是转录保留期（天），0 表示用默认值。
	//
	// **这一个值同时管两条路**（CLI 没有别的开关，见 DefaultCleanupPeriodDays）：
	//   - 以 `--settings {"cleanupPeriodDays":N}` 交给每个会话进程，改完对下一次
	//     新建会话生效（已经跑着的那份要等它下次启动才换）；
	//   - gateway 在保存时把它写进 claude 的用户级 settings.json，管的是用户自己
	//     开终端跑的 `claude`——sweep 是全局的，两条路说同一个数才不会被 30 天那份
	//     删掉我们的转录。
	CleanupPeriodDays int `json:"cleanup_period_days"`

	// CommitAttribution 是提交 / PR 的署名开关（见 DefaultCommitAttribution）。
	//
	// 用指针是为了区分「老配置里没有这个字段」与「用户显式关掉」：老配置按默认
	// （关）处理，但显式开的必须尊重。普通 bool 的零值会把两者混成一个。
	//
	// 与保留期同一条路：它同时进会话的 `--settings` 与 claude 的用户级
	// settings.json（后者管终端裸跑的 claude），所以改完对新建会话生效。
	CommitAttribution *bool `json:"commit_attribution,omitempty"`

	// NonessentialTrafficAllowed 是「允许 CLI 非必要流量」的开关
	// （见 DefaultNonessentialTrafficAllowed）。普通 bool：它没有「老配置缺失」的
	// 语义问题——老配置按默认（关）处理，恰好就是期望值。
	NonessentialTrafficAllowed bool `json:"nonessential_traffic_allowed,omitempty"`

	// TCP 直连访问：默认关闭，端口默认 3141。开启后必须登录（访问密码，无用户名），
	// 密码只存 PBKDF2 摘要、绝不落明文；unix socket（前置网关）不校验这个密码。
	TCPEnabled      bool   `json:"tcp_enabled"`
	TCPPort         int    `json:"tcp_port"`
	TCPPasswordHash string `json:"tcp_password_hash,omitempty"`
	// LoginTTLHours 是登录会话的有效期（小时，12–72，默认 24）。守卫现读它，
	// 所以改完对已经签发的会话也立刻生效（过期时刻 = 签发时刻 + 当前值）。
	LoginTTLHours int `json:"login_ttl_hours"`

	// 内置搜索（DeepSeek Search / Fetch API）。密钥与对话用的密钥分开：
	// 搜索按次计费，不能指望用户愿意把对话密钥复用出去。
	//
	// **没有「启用」布尔**：填了密钥就是启用，清空密钥就是关掉。曾经有一个
	// `search_enabled` 与之并存，于是「有没有密钥」和「开没开」是两件事，界面上
	// 一颗开关、MCP 页一颗停用，任意组合都会留下「服务在、密钥在、工具却拒绝执行」
	// 这种只能靠翻代码才解释得清的状态。临时关掉不丢密钥仍可以走 MCP 页的「停用」
	// （把整条服务摘进暂存，那本就是 MCP 的通用语义）。
	SearchBaseURL string `json:"search_base_url"`
	SearchAPIKey  string `json:"search_api_key"`
	SearchCount   int    `json:"search_count"`
	// SearchBingMarket 是免费兜底引擎里 Bing 的市场（`mkt`），空=按界面语言自动。
	//
	// 只影响免费引擎，不影响 DeepSeek。它必须与 Accept-Language 一起发
	// （实测 mkt 与语言不匹配时 Bing 返回 0 条），所以这里存的是 market 而不是
	// 单独的「国家/语言」两个字段——一个取值决定一对参数，用户不用理解那对参数。
	SearchBingMarket string `json:"search_bing_market"`

	// LegacySearchEnabled 只用于读旧配置：旧版把「固定搜索开关」单独存一份，
	// 现在启用与否就是「有没有密钥」。读到 false 且确实填了密钥，Open 时清空密钥
	// （见 retireSearchEnabled）——语义仍然是「用户当时没启用」，只是不能再从
	// 一个开关去表达它；读到 true 则什么都不用做（有密钥即启用）。
	LegacySearchEnabled *bool `json:"search_enabled,omitempty"`

	// 以下字段已废弃，仅用于把旧配置迁移成 provider；迁移后会被清空。
	LegacyBaseURL   string `json:"base_url,omitempty"`
	LegacyAPIKey    string `json:"api_key,omitempty"`
	LegacyAuthToken string `json:"auth_token,omitempty"`
	LegacyProtocol  string `json:"api_protocol,omitempty"`
	LegacyModel     string `json:"model,omitempty"`
	LegacyOpus      string `json:"opus_model,omitempty"`
	LegacySonnet    string `json:"sonnet_model,omitempty"`
	LegacyHaiku     string `json:"haiku_model,omitempty"`
	LegacyPath      string `json:"models_path,omitempty"`
	LegacyKnown     string `json:"known_models,omitempty"`
}

// Public 是脱敏后的视图（密钥不回传）。
type Public struct {
	Providers []PublicProvider `json:"providers"`
	Selected  Selection        `json:"selected"`
	// ImageGen 是内置生图选中的提供商与模型；空值表示服务未配置（默认停用）。
	ImageGen ImageGen `json:"image_gen"`
	// ThinkingTranslation 是永远给出确定档位的思考翻译设置（默认 off）。
	ThinkingTranslation ThinkingTranslation `json:"thinking_translation"`

	// PermissionMode 是沙箱开着时新建会话的默认档位（永远给出确定的值：
	// 存过的优先，否则内置默认 workspaceEdit）。
	PermissionMode string `json:"permission_mode"`
	// PermissionModeNoSandbox 是沙箱关掉时的默认档位（默认 default）。
	//
	// 两份**各自独立保存**：切换沙箱开关不动任何一份，所以用户显式选过的档位
	// 不会被回落值吃掉，切回去还是原来那一档。前端按 `sandbox_enabled` 取一份。
	PermissionModeNoSandbox   string `json:"permission_mode_no_sandbox"`
	AutoCompactWindow         string `json:"auto_compact_window"`
	DisableUnknownModelWindow bool   `json:"disable_unknown_model_window"`
	// TitleCadence 永远给出确定的合法值。
	TitleCadence string `json:"title_cadence"`

	// SandboxEnabled 是命令沙箱开关（永远给出确定的布尔值，不是指针）。
	SandboxEnabled bool `json:"sandbox_enabled"`

	// AutoModeEnabled 是「自动审查」权限档位的开关（默认关闭）。
	AutoModeEnabled bool `json:"auto_mode_enabled"`

	// BashPrefixes 是免审批的 Bash 命令前缀（永远给出确定的列表，不是指针）。
	BashPrefixes []string `json:"bash_prefixes"`

	Locale   string `json:"locale"`
	FontSize int    `json:"font_size"`

	ProxyURL string `json:"proxy_url"`

	// NpmMirror 永远给出确定的取值（永远不是指针）：默认阿里云镜像，
	// 空串表示显式选择「不注入」。
	NpmMirror string `json:"npm_mirror"`

	// UsageStatsEnabled 是 token 用量统计的开关。
	UsageStatsEnabled bool `json:"usage_stats_enabled"`

	// TimelineEnabled 是时间线的开关（默认关闭）。
	TimelineEnabled bool `json:"timeline_enabled"`
	// TerminalEnabled 是持久终端的开关（默认关闭）。
	TerminalEnabled bool `json:"terminal_enabled"`
	// GitHubEnabled 是 GitHub PR 跟踪开关（默认关闭）。
	GitHubEnabled bool `json:"github_enabled"`
	// GitLabEnabled 是 GitLab MR 跟踪开关（默认关闭）。
	GitLabEnabled bool `json:"gitlab_enabled"`
	// WorktreeRetainOnArchive 为真时归档对话保留工作树。
	WorktreeRetainOnArchive bool `json:"worktree_retain_on_archive"`
	// TerminalActive 是**实际生效**的持久终端状态：设置开启且内置 MCP 服务未被停用。
	TerminalActive bool `json:"terminal_active"`
	// TimelineActive 是**实际生效**的时间线状态：设置开启且内置 MCP 服务没有被
	// 用户在 MCP 页停用时为真。由网关在返回设置视图时现算；settings 包本身
	// 不认识 MCP 配置。
	TimelineActive bool `json:"timeline_active"`

	// IdleMinutes 是空闲会话的回收阈值（分钟）。
	IdleMinutes int `json:"idle_minutes"`

	// MaxSessions 是常驻会话数上限（宿主自己执行，不是 CLI 环境变量）。
	MaxSessions int `json:"max_sessions"`

	// 子代理的并发上限与递归深度（CLI 环境变量，新会话生效）。
	SubagentMaxConcurrent int `json:"subagent_max_concurrent"`
	SubagentSpawnDepth    int `json:"subagent_spawn_depth"`

	// CleanupPeriodDays 是转录保留期（天，永远给出确定的合法值）。
	CleanupPeriodDays int `json:"cleanup_period_days"`

	// CommitAttribution 是提交 / PR 的署名开关（永远给出确定的布尔值，不是指针）。
	CommitAttribution bool `json:"commit_attribution"`

	// NonessentialTrafficAllowed 是「允许 CLI 非必要流量」的开关（永远给出确定的
	// 布尔值，不是指针）。
	NonessentialTrafficAllowed bool `json:"nonessential_traffic_allowed"`

	SearchBaseURL    string `json:"search_base_url"`
	SearchAPIKeySet  bool   `json:"search_api_key_set"`
	SearchAPIKeyMask string `json:"search_api_key_masked"`
	SearchCount      int    `json:"search_count"`
	// SearchBingMarket 是免费兜底引擎的地区（空=按界面语言自动）。
	SearchBingMarket string `json:"search_bing_market"`

	// TCP 直连访问。密码摘要永不回传，只回「是否已设置」。
	TCPEnabled     bool `json:"tcp_enabled"`
	TCPPort        int  `json:"tcp_port"`
	TCPPasswordSet bool `json:"tcp_password_set"`
	// LoginTTLHours 是 TCP 登录会话的有效期（小时）。
	LoginTTLHours int `json:"login_ttl_hours"`

	// Path 是配置文件路径，方便在 NAS 上备份。
	Path string `json:"path"`
}

// PublicProvider 是提供商的脱敏视图。
type PublicProvider struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	BaseURL      string `json:"base_url"`
	APIKeySet    bool   `json:"api_key_set"`
	APIKeyMasked string `json:"api_key_masked"`
	// Auth 是这把密钥的发法（AuthXAPIKey / AuthBearer）。
	Auth       string               `json:"auth"`
	ModelsPath string               `json:"models_path"`
	Models     []string             `json:"models"`
	ModelMeta  map[string]ModelSpec `json:"model_meta"`
	// SubagentModel 是该提供商给子代理用的模型；空表示不指定。
	SubagentModel string `json:"subagent_model"`
}

// ProviderPatch 是提交上来的提供商（密钥留空表示沿用已保存的）。
type ProviderPatch struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	BaseURL    string               `json:"base_url"`
	APIKey     string               `json:"api_key"`
	Auth       string               `json:"auth"`
	ClearKey   bool                 `json:"clear_key"`
	ModelsPath string               `json:"models_path"`
	Models     []string             `json:"models"`
	ModelMeta  map[string]ModelSpec `json:"model_meta"`
	// SubagentModel 必须是 Models 里的一项；不在其中时按未指定处理。
	//
	// 用指针是为了区分「没带这个字段」与「显式清空」：浏览器缓存里的旧前端包
	// 保存提供商时不会带它，按值类型处理会让一次「只改模型列表」把用户选好的
	// 子代理模型抹掉（与 Auth 空串=沿用旧值是同一类坑）。nil = 沿用，"" = 清除。
	SubagentModel *string `json:"subagent_model"`
}

// Patch 是局部更新请求。Providers 为 nil 表示不改；非 nil 则整体替换。
type Patch struct {
	Providers *[]ProviderPatch `json:"providers"`
	Selected  *Selection       `json:"selected"`
	// ImageGen 是内置生图选中的模型；nil = 不改，空值 = 清除（停用服务）。
	ImageGen *ImageGen `json:"image_gen"`
	// ThinkingTranslation 整体替换思考翻译设置；nil = 不改。
	ThinkingTranslation *ThinkingTranslation `json:"thinking_translation"`
	// PermissionMode 写的是**沙箱开着**那份默认档位；PermissionModeNoSandbox 写
	// 沙箱关着那份。两者各存各的，切开关时不互相覆盖（见 Settings 的注释）。
	PermissionMode            *string `json:"permission_mode"`
	PermissionModeNoSandbox   *string `json:"permission_mode_no_sandbox"`
	AutoCompactWindow         *string `json:"auto_compact_window"`
	DisableUnknownModelWindow *bool   `json:"disable_unknown_model_window"`
	TitleCadence              *string `json:"title_cadence"`
	// SandboxEnabled 是命令沙箱开关；nil = 不改。
	SandboxEnabled *bool `json:"sandbox_enabled"`
	// AutoModeEnabled 是「自动审查」权限档位的开关；nil = 不改。
	AutoModeEnabled *bool `json:"auto_mode_enabled"`
	// BashPrefixes 是免审批的 Bash 命令前缀；nil = 不改（空切片 = 清空）。
	BashPrefixes *[]string `json:"bash_prefixes"`
	Locale       *string   `json:"locale"`
	FontSize     *int      `json:"font_size"`
	ProxyURL     *string   `json:"proxy_url"`
	// NpmMirror 是注入 claude 子进程的 npm 镜像源；nil = 不改（空串 = 不注入）。
	NpmMirror *string `json:"npm_mirror"`
	// UsageStatsEnabled 是用量统计开关；nil = 不改。
	UsageStatsEnabled *bool `json:"usage_stats_enabled"`
	// TimelineEnabled 是时间线开关；nil = 不改（定时报告随它一起启用）。
	TimelineEnabled *bool `json:"timeline_enabled"`
	// TerminalEnabled 是持久终端开关；nil = 不改。
	TerminalEnabled         *bool `json:"terminal_enabled"`
	GitHubEnabled           *bool `json:"github_enabled"`
	GitLabEnabled           *bool `json:"gitlab_enabled"`
	WorktreeRetainOnArchive *bool `json:"worktree_retain_on_archive"`
	IdleMinutes             *int  `json:"idle_minutes"`
	MaxSessions             *int  `json:"max_sessions"`
	SubagentMaxConcurrent   *int  `json:"subagent_max_concurrent"`
	SubagentSpawnDepth      *int  `json:"subagent_spawn_depth"`
	// CleanupPeriodDays 是转录保留期（天）；nil = 不改。
	CleanupPeriodDays *int `json:"cleanup_period_days"`
	// CommitAttribution 是提交 / PR 的署名开关；nil = 不改。
	CommitAttribution *bool `json:"commit_attribution"`
	// NonessentialTrafficAllowed 是「允许 CLI 非必要流量」的开关；nil = 不改。
	NonessentialTrafficAllowed *bool `json:"nonessential_traffic_allowed"`

	TCPEnabled  *bool   `json:"tcp_enabled"`
	TCPPort     *int    `json:"tcp_port"`
	TCPPassword *string `json:"tcp_password"`
	// LoginTTLHours 空表示不改。
	LoginTTLHours *int `json:"login_ttl_hours"`

	SearchBaseURL  *string `json:"search_base_url"`
	SearchAPIKey   *string `json:"search_api_key"`
	SearchClearKey *bool   `json:"search_clear_key"`
	SearchCount    *int    `json:"search_count"`
	// SearchBingMarket 空串是合法值（「按界面语言自动」），所以这里是**指针**：
	// nil 表示「这次不改」，空串表示「改回自动」。与密钥的空串语义不同——
	// 密钥的空串是「沿用旧值」，因为它有「已保存」这个状态要保护。
	SearchBingMarket *string `json:"search_bing_market"`
}

// Mask 把密钥脱敏成「前缀…后缀」。
func Mask(secret string) string {
	if secret == "" {
		return ""
	}
	r := []rune(secret)
	switch {
	case len(r) <= 8:
		return strings.Repeat("•", len(r))
	case len(r) <= 16:
		return string(r[:2]) + strings.Repeat("•", 6) + string(r[len(r)-2:])
	default:
		return string(r[:6]) + strings.Repeat("•", 6) + string(r[len(r)-4:])
	}
}
