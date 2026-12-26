package settings

import (
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"time"
)

// 界面偏好的默认值与允许范围。语言与字号落在服务端；
// **主题不持久化**：它只缓存在浏览器（localStorage），换设备各自决定。
const (
	DefaultLocale   = "zh"
	DefaultFontSize = 15
	MinFontSize     = 12
	MaxFontSize     = 20
)

// 内置搜索（DeepSeek Search / Fetch API）的默认值与边界。
//
// 基地址默认指向官方；用户可改成自建网关的完整前缀（含 /v1/tools，不含 /search）。
// 这里刻意不 import internal/search：settings 只管持久化与校验，不依赖 HTTP 客户端。
const (
	// DefaultSearchBaseURL 是 DeepSeek 官方 Search / Fetch API 的基地址。
	DefaultSearchBaseURL = "https://api.deepseek.com/v1/tools"
	// DefaultSearchCount 是默认返回条数。
	DefaultSearchCount = 10
	// SearchMinCount / SearchMaxCount 与 API 的限制一致（1..50）。
	SearchMinCount = 1
	SearchMaxCount = 50
)

// SupportedSearchMarkets 是内置搜索「地区」下拉的取值，空串表示「按界面语言自动」。
//
// 这不是给 DeepSeek 用的：DeepSeek 的 Search API 自己没有地区参数，它的结果与出口
// 地址无关。这个值只影响**免费兜底引擎**（Bing 的 `mkt`）——而 Bing 的 mkt 必须与
// Accept-Language 一致，所以界面上「选地区」实际是选「市场 + 语言」一对，见
// `internal/search.MarketAcceptLanguage`。
//
// 白名单放在这里而不是 search 包里：search 不 import settings（它连配置都不读），
// 而校验发生在保存这一步。两份名单迟早会漂移。
var SupportedSearchMarkets = []string{"", "zh-CN", "en-US", "ja-JP", "ko-KR", "ru-RU", "de-DE", "fr-FR", "es-ES", "pt-BR"}

// TCP 直连访问的默认端口。设置页可改，保存后立即换监听；
// unix socket 仍由前置网关反代，两条入口并存。
const DefaultTCPPort = 3141

// TCP 端口范围。下限取 1025：1024 及以下是特权端口，普通应用用户绑不上，
// 让用户填了再报「permission denied」没有意义。
const (
	MinTCPPort = 1025
	MaxTCPPort = 65535
)

// TCP 登录会话的有效期（小时）。
//
// 访问密码登录后换来的令牌能活多久：面板常驻在浏览器标签里，太短会天天重输密码；
// 而会话表是落盘的（`authz.Guard` 写 CCWEB_DATA_DIR，重启进程不再踢人），
// 所以有效期是它唯一的时间边界，必须让用户自己定。
// 12–72、步进 12（12/24/36/48/60/72），默认 24：一天一换，够用又不会长期有效。
// 步进只约束界面：手改配置文件写 30 小时仍然有效。
const (
	DefaultLoginTTLHours = 24
	MinLoginTTLHours     = 12
	MaxLoginTTLHours     = 72
	StepLoginTTLHours    = 12
)

// ValidLoginTTLHours 判断登录有效期是否在可设范围内。
func ValidLoginTTLHours(h int) bool { return h >= MinLoginTTLHours && h <= MaxLoginTTLHours }

// 空闲会话回收阈值（分钟）。超过这个时间没有任何读写的会话会被结束，释放常驻进程。
//
// 单位是分钟而不是 time.Duration：这是给界面用的数值设置（±/输入框），存整数最省事；
// 换算成 time.Duration 只在 manager 里做一次。范围 5–60：小于 5 分钟会让「去倒杯水
// 回来」的对话被回收（重新打开要 --resume，虽然不丢上下文但要多等一次握手），
// 大于 60 分钟等于让 NAS 白养一堆进程。
const (
	DefaultIdleMinutes = 10
	MinIdleMinutes     = 5
	MaxIdleMinutes     = 60
	// StepIdleMinutes 是界面上 ± 按钮的步进。它只约束**界面**能产生哪些值，
	// 不做后端校验：手改配置文件写 7 分钟仍然有效（回收循环本来就按分钟算），
	// 界面下一次按键会把它归到最近的档位上。
	StepIdleMinutes = 5
)

// ValidIdleMinutes 判断空闲回收阈值是否在可设范围内。
func ValidIdleMinutes(m int) bool { return m >= MinIdleMinutes && m <= MaxIdleMinutes }

// CommitAttribution 是「提交 / PR 署名」的开关（默认关闭）。
//
// 它映射成 claude 的 `attribution` 设置项（v2.0.62 起取代了废弃的
// `includeCoAuthoredBy`）：
//   - 开 = 用 CLI 的默认署名：提交带 `Co-Authored-By: Claude Code <noreply@anthropic.com>`，
//     PR 描述带 `Generated with Claude Code`；
//   - 关 = `{"commit":"","pr":"","sessionUrl":false}`。
//
// **默认关**：这是单人本地开发（AGENTS.md 约定 18），提交信息是给人看的工作记录，
// 多一行机器署名只是噪音。而且界面上一颗开关同时管两处，说「关」就该两处都不出现。
//
// **写对象形态、不写 `attribution: false`**：标量形式要到 2.1.281 才被接受，更早的
// CLI 会把**整份** settings.json 判成坏文件跳过——连带 `cleanupPeriodDays` 一起失效，
// 那意味着转录被按 CLI 默认的 30 天清掉。
//
// 与保留期同一条规矩，它管**两条路**：会话进程的 `--settings`（我们起的对话）与
// claude 的用户级 settings.json（用户在终端里裸跑的 claude）。
//
// **它只影响 git 提交与 PR 文案，管不到文档里的徽章**：那类「Generated with …」
// 是模型自己写进正文的，CLI 没有对应开关，只能靠 CLAUDE.md / 提示词约束。
const DefaultCommitAttribution = false

// NonessentialTrafficAllowed 是「允许 CLI 非必要流量」的开关（默认关闭 = 拦截）。
//
// 关（默认）= 注入 `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`，CLI 关掉除模型请求
// 外的全部联网：自动更新、遥测上报、官方插件目录（claude.ai CDN）下载、文件上传等。
// 对本项目的部署几乎无代价——自动更新本来就不归 CLI 管（版本由「设置 → 部署」托管），
// 遥测在非 first-party 端点上本来发不出去；**唯一的代价是官方目录一键装插件**
// （走 claude.ai CDN 的压缩包被拒），git 源市场与 `plugin list --available` 实测不受影响。
//
// 默认关（拦截）：NAS 部署下这些请求本来就一个都发不出去、或发的都是没用的，
// 拦掉是更合理的默认；想装官方目录插件的用户再显式打开。
const DefaultNonessentialTrafficAllowed = false

// 转录保留期（天）：claude 自己的 `cleanupPeriodDays`，由它按转录文件的 mtime
// 清理旧对话。
//
// 我们**不自己删转录**，只把天数以 `--settings {"cleanupPeriodDays":N}` 传给会话进程
// （见 process.Options.CleanupPeriodDays）——那是 CLI 唯一的保留期开关，且只认
// 设置来源，没有命令行参数、没有环境变量。实测（2.1.346）：
//   - 判定依据是 jsonl 的 **mtime**，不是内容里的 timestamp；每条消息追加都会 touch
//     它，所以「最后一次发消息的时间」才是倒计时起点；
//   - sweep 每进程每天最多跑一次（哨兵 `~/.claude/.last-cleanup`），所以调大后
//     立即生效、调小时也要等下一次 sweep 才会真删；
//   - `--settings` 里的值**优先于用户 settings.json**（同一台机器上多份来源，
//     CLI 按「命令行覆盖文件」合并），所以这里设 180 就真的是 180；
//   - `0` 会被 CLI 拒绝并让进程起不来（「Number must be greater than 0」），
//     所以这里必须夹住下限。
//
// 默认 180 而不是 CLI 的 30：NAS 上这些转录就是用户的对话历史，30 天太短；
// 上限 3650（十年）是 CLI 文档自己举的例子。
//
// **下限取 30（CLI 自己的默认值）而不是 1**：这个设置只增不减才有意义——调小
// 等于「立刻删掉一批还能用的历史」，而且 CLI 的 sweep 每进程每天只跑一次，
// 调到 1 天时用户看到的不是「1 天后删」，而是「下一次什么进程启动时，一次删掉
// 几乎全部转录」。实测代价：一次 5 天窗口扫掉过 567 条真实对话
// （见坑库 persistence-replay 4.4.2）。要腾空间请用逐条删除，不要用这个旋钮。
const (
	DefaultCleanupPeriodDays = 180
	MinCleanupPeriodDays     = 30
	MaxCleanupPeriodDays     = 3650
)

// ValidCleanupPeriodDays 判断转录保留期是否在可设范围内。
func ValidCleanupPeriodDays(d int) bool {
	return d >= MinCleanupPeriodDays && d <= MaxCleanupPeriodDays
}

// npm 镜像源：注入 claude 子进程的 `npm_config_registry`。
//
// 与「设置 → 部署」的下载源是**两件事**：那边决定 claude 二进制从哪个 npm 镜像取，
// 这里决定 claude 子进程里 npm / npx 的默认源（bash 工具里装包、MCP 服务器用
// `npx -y …` 拉起时都会用到）。后端因此只存**地址**、也只认一个默认值：
// claudebin 与 browserbin 已经各自维护了一份「标识 → 地址」的表，再抄第三份过来
// 只会三处慢慢漂移；下拉里的其它预置项归前端（`lib/npmMirror.ts`），
// 后端对任何合法 http(s) 地址一视同仁——用户也可以填自建私有 registry。
const (
	// DefaultNpmMirror 是默认镜像：阿里云（npmmirror），国内实测最快，
	// 也是老配置里没有这个字段时的取值。
	DefaultNpmMirror = "https://registry.npmmirror.com"
)

// NormalizeNpmMirror 校验并归一化 npm 镜像源地址；空串表示不注入。
//
// 只接受 http/https：`npm_config_registry` 只认 HTTP 系地址，填 `file:` / `git:`
// 之类会变成一条每次 npm 调用都报错的坏配置（而它藏在子进程环境里，界面上看不出来）。
func NormalizeNpmMirror(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := neturl.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("settings: npm 镜像源无法解析: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("settings: 不支持的 npm 镜像协议 %q（支持 http/https）", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("settings: npm 镜像源缺少主机，例如 " + DefaultNpmMirror)
	}
	// 去尾斜杠：`…/npm/` 与 `…/npm` 对 npm 等价，但界面上两个值应当显示成同一个。
	return strings.TrimRight(raw, "/"), nil
}

// NpmMirrorValue 返回要注入子进程的镜像源（空串 = 不注入）。
func (v Settings) NpmMirrorValue() string {
	if v.NpmMirror == nil {
		return DefaultNpmMirror
	}
	return strings.TrimSpace(*v.NpmMirror)
}

// SandboxEnabled 是「命令沙箱」的开关（默认开启）。
//
// 它决定 claude 子进程要不要带 `sandbox` 设置启动，也就是「工作区内的命令
// 免审批、越界只读」这一档能不能用。关掉之后退回逐条审批的旧行为。
//
// **为什么需要它**：claude 的权限模式是按「命令种类」判的，`acceptEdits` 只放行
// 文件类操作，Bash 仍然逐条审批；只有沙箱的 `autoAllowBashIfSandboxed` 才是
// 「在工作区里跑就不问」。而沙箱依赖 bubblewrap，且会在工作区根挂一批只读哨兵
// 文件（`.bashrc` / `.gitconfig` / `.mcp.json` …），导致沙箱内 `git add -A` 失败
// ——这条关不掉，所以必须留一个「我自己承担，关掉它」的出口。
//
// 与 IdleMinutes 同一条规矩：0 是「老配置没这个字段」，按默认值（开启）处理。
const DefaultSandboxEnabled = true

// 新建会话的默认权限档位：**沙箱开一份、关一份**。
//
// 两套可选的档位集合不一样（沙箱那套是 readOnly / workspaceEdit /
// bypassPermissions，关掉之后只剩 CLI 原生的 default / acceptEdits / dontAsk /
// bypassPermissions，见前端 lib/permissionModes）。合成一份就必须在每次切开关时
// 猜「用户原来那一档还能不能用」：落在另一套里的要换掉，否则下拉会拿到一个列表
// 里没有的值、新建会话按一个「工作区内修改却没有沙箱」的怪档起。
//
// 以前就是合一并收敛的（manager.ResolveDefaultPermissionMode），代价是**用户的选择
// 会被吃掉**：关一次沙箱再打开，除两套共有的那两档之外全变成回落值。而且「没设过」
// 与「设成了回落值」分不开，全新部署的默认值也就不由这里说了算（实际落在 CLI 的
// default，每条命令都问）。
//
// 分成两份之后各管一边：切开关不动任何一份，谁也丢不了；空串 = 用户从没设过，
// 按那一套的内置默认起（DefaultPermissionMode）。
const (
	// DefaultPermissionModeSandbox 是沙箱开着时的内置默认档：「工作区内修改」。
	//
	// 这正是加沙箱的用意——工作区内的命令与改动别问人，越界由内核拦下再问。
	// 不能取「列表第一项」：那是最严的「仅查看」，新对话一开就不能写文件。
	DefaultPermissionModeSandbox = "workspaceEdit"
	// DefaultPermissionModeNative 是沙箱关掉时的内置默认档：CLI 原生的「默认模式」
	// （每步都问）。关掉沙箱就没有任何东西替用户兜底了，默认必须是最保守的那一档。
	DefaultPermissionModeNative = "default"
)

// IsValidPermissionMode 报告一个档位值是否是本项目或 CLI 认识的取值。
//
// 权限档位会落进 settings.json / conversations.json，并在拉起进程时决定
// `--permission-mode` 与沙箱配置；拼错的值必须拒在写入那一刻。
func IsValidPermissionMode(mode string) bool {
	switch mode {
	case "default", "acceptEdits", "auto", "bypassPermissions", "dontAsk", "plan",
		"workspaceEdit", "readOnly":
		return true
	}
	return false
}

// AutoPermissionMode 是 Claude Code 原生的 auto 权限档位（界面上的「自动审查」）。
//
// 它只允许作为**会话级**选择：中转服务端分类器等条件由用户每次在权限菜单里
// 显式开关控制，不能当成新建会话的默认权限。
const AutoPermissionMode = "auto"

// IsValidDefaultPermissionMode 报告一个档位值能否作为新建会话的默认权限。
//
// `auto` 被明确排除：它依赖中转支持 safeguards 且会额外消耗 token，只应由
// 用户在会话里选择；设置页的默认权限菜单也不显示它。
func IsValidDefaultPermissionMode(mode string) bool {
	// 空串 = 清除默认值（回落内置默认），是合法写入。
	return mode == "" || (mode != AutoPermissionMode && IsValidPermissionMode(mode))
}

// DefaultPermissionMode 返回某一套档位的内置默认值（用户从没设过时用它）。
func DefaultPermissionMode(sandboxEnabled bool) string {
	if sandboxEnabled {
		return DefaultPermissionModeSandbox
	}
	return DefaultPermissionModeNative
}

// StoredDefaultPermissionMode 返回该套档位里**存过**的默认值；空串 = 从没设过。
//
// 保留「空」这个取值是刻意的：调用方还要在它后面垫环境变量（`CCWEB_PERMISSION_MODE`）
// 与内置默认，只剩最后一级时才该用 DefaultPermissionMode。
func (v Settings) StoredDefaultPermissionMode(sandboxEnabled bool) string {
	var mode string
	if sandboxEnabled {
		mode = strings.TrimSpace(v.PermissionMode)
	} else {
		mode = strings.TrimSpace(v.PermissionModeNoSandbox)
	}
	// 手改配置/迁移残留的 auto 不能成为默认权限：按「从没设过」处理，回落
	// 该套的内置默认。否则新会话会悄悄按 auto 起，而设置页的默认权限菜单里
	// 根本没有这一项。
	if mode == AutoPermissionMode {
		return ""
	}
	return mode
}

// DefaultPermissionModeFor 返回新建会话该用的那一档（存过的优先，否则内置默认）。
//
// 界面读的就是它：`Public` 把两份槽位各自解析成确定的值，前端按沙箱开关取一份。
func (v Settings) DefaultPermissionModeFor(sandboxEnabled bool) string {
	if mode := v.StoredDefaultPermissionMode(sandboxEnabled); mode != "" {
		return mode
	}
	return DefaultPermissionMode(sandboxEnabled)
}

// Bash 前缀豁免：命中这些前缀的命令免审批（仍受沙箱约束）。
//
// **为什么需要它**：沙箱的 `autoAllowBashIfSandboxed` 只放行「静态分析得动」的命令。
// 分析器遇到 heredoc、`$(...)`、复杂展开时返回 `too-complex`，那是**硬编码的
// `{behavior:"ask"}` 出口**，没有任何设置能关掉它（实测 2.1.335：`--help`、1009 个
// `CLAUDE_CODE_*` 环境变量、settings schema 里都没有这个开关）。于是模型写
// `python3 <<'PY' … PY` 跑一次性脚本时必然弹审批——这是「工作区内修改」档位下
// 最常见的误报来源。
//
// 真正的绕过口是 allow 规则：CLI 的判定顺序是「deny → ask → allow → AST 分析」，
// 命中 allow 规则就**根本进不到 too-complex 分支**（实测：无沙箱 + acceptEdits 下，
// heredoc 弹审批；加 `Bash(python3:*)` 后免审批）。规则只影响「问不问人」，
// 不影响「能不能做」：命令仍在沙箱里跑，越界写照样得到 `Read-only file system`。
//
// **它换不来「免审批地跑在工作区外」**：带 `dangerouslyDisableSandbox` 的调用
// 永远不自动放行（CLI 的 `xr()` 第一行就 `return false`），那一步永远要人点头。
//
// 代价要说清：命令因沙箱失败后，模型有合法的换路手段（写进工作区再跑），那条路
// 是零审批的。所以这份豁免降低的不只是审批次数，还有「用户能看见这次执行」的概率。
const (
	// MaxBashPrefixes 是前缀条数上限。它只防「把整份 PATH 都粘进来」那种手滑，
	// 不是安全边界。
	MaxBashPrefixes = 64
	// MaxBashPrefixLen 是单条前缀的长度上限。
	MaxBashPrefixLen = 64
)

// DefaultBashPrefixes 是「老配置里还没有这个字段」时预填的几条。
//
// **只放「写脚本 / 跑构建」这一类**，也就是真正会被 too-complex 误伤、而沙箱又能
// 兜住的命令。两条刻意不在名单里：
//   - `sed`：`Bash(sed:*)` 会盖掉 CLI 自带的 `sed -i` 危险检查（实测：
//     `sed -i 's/a/b/' f.txt` 无规则时正常、加规则后同样放行，那条
//     `sed command requires approval (contains potentially dangerous operations)`
//     的 ask 分支被 allow 规则跳过了）。它在工作区里能改文件，不该静默。
//   - `bash` / `sh`：它们在沙箱内的能力与 `python3` 完全一样（都是任意代码执行），
//     单独封掉是自欺欺人；但作为**预填**默认值仍然不合适——默认值应该是最小可用集，
//     想放开的人自己加。
var DefaultBashPrefixes = []string{
	"python3",
	"python",
	"node",
	"npm",
	"npx",
	"go",
	"make",
}

// NormalizeBashPrefixes 清洗提交上来的前缀列表。
//
// 规则：逐条 TrimSpace、丢掉空行、去重（保序）、挡住会拼出畸形规则的字符。
// 挡 `:` `(` `)` `,` `*` 是因为它们会改变规则语义——`Bash(a:b:*)` 与
// `Bash(a,*)` 都不是用户想表达的东西，`*` 更是通配。空列表是合法的
// （用户把默认值全删了，那就是「一条都不豁免」）。
//
// **空白同样要挡**（`git status` 这种写法最自然，也最容易踩）：`--allowedTools`
// 是**逗号拼接的单个参数**（见 process.Args），规则串里再出现空格，CLI 那边会把它
// 当成两条规则切开，结果**两条都失效**——界面上显示「已保存」，实际一条都没生效，
// 用户只会以为 CLI 不认。
func NormalizeBashPrefixes(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if len(v) > MaxBashPrefixLen {
			return nil, fmt.Errorf("settings: 命令前缀 %q 超过 %d 个字符", v, MaxBashPrefixLen)
		}
		if strings.ContainsAny(v, " \t\n\r(),:*\"'\\") {
			return nil, fmt.Errorf("settings: 命令前缀 %q 含有不支持的字符（只写程序名，不要带空格、括号、冒号、星号或引号）", v)
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) > MaxBashPrefixes {
		return nil, fmt.Errorf("settings: 命令前缀最多 %d 条", MaxBashPrefixes)
	}
	return out, nil
}

// BashToolRules 把前缀列表折成 claude 的 allow 规则（`Bash(<前缀>:*)`）。
//
// 单独一个函数是为了让「设置里的字符串」到「CLI 认的规则语法」这一步只有一处，
// 并且能被测试直接钉住。返回 nil 表示一条都不加。
//
// **调用方必须先确认沙箱开着**（见 BashToolRulesFor）。这里不看开关，是因为它只负责
// 拼规则；把「什么时候该拼」混进来会让两件事都测不清。
func BashToolRules(prefixes []string) []string {
	if len(prefixes) == 0 {
		return nil
	}
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, "Bash("+p+":*)")
	}
	return out
}

// BashToolRulesFor 是「该不该加、加哪些」的唯一判定口。
//
// **沙箱关掉时一条都不加**，这条约束是实测出来的：没有沙箱时一份 allow 规则
// 就是「免审批 + 无隔离」。沙箱关 + `default` 档下带 `Bash(python3:*)` 的命令
// 免审批执行，并且真的写穿了工作区外（`open("/tmp/x","w")` 成功落盘）；
// 无规则时同一条命令弹审批。这份豁免的全部正当性来自「命令仍在沙箱里跑」，
// 所以开关一关它就该整份失效——而不是留着半条命。
func BashToolRulesFor(sandboxEnabled bool, prefixes []string) []string {
	if !sandboxEnabled {
		return nil
	}
	return BashToolRules(prefixes)
}

// 常驻会话数的默认值与边界。
//
// 它决定同一时刻最多有几个 claude 子进程活着（manager 创建会话时的上限判定）。
// 与子代理那两项不同：**不是**交给 CLI 的环境变量，而是宿主自己执行的约束，
// 所以改完下一次新建会话就用新值；已经在跑的会话不会被踢掉（降到上限以下只是
// 新建会拿到「已达上限」）。
//
// 单会话约 176 MB：低于 6 时多开几个对话就会撞上限，高于 12 在 NAS 上就是几 GB
// 内存，所以夹在 6–12、按 2 递增。步进只约束界面，手改配置文件写 7 仍然有效。
const (
	DefaultMaxSessions = 8
	MinMaxSessions     = 6
	MaxMaxSessions     = 12
	// StepMaxSessions 是界面上 ± 按钮的步进，不做后端校验。
	StepMaxSessions = 2
)

// ValidMaxSessions 判断常驻会话数是否在可设范围内。
func ValidMaxSessions(n int) bool { return n >= MinMaxSessions && n <= MaxMaxSessions }

// 子代理规模的默认值与边界。
//
// 两项都只能通过**环境变量**交给 CLI（CLAUDE_CODE_MAX_CONCURRENT_SUBAGENTS /
// CLAUDE_CODE_MAX_SUBAGENT_SPAWN_DEPTH）：没有控制请求，也没有命令行参数，
// 所以只在进程启动时生效，改完对新建会话有效。
//
// 默认值刻意比 CLI 原生的小：CLI 是 20 并发、3 层嵌套，而三层各开五个就是 155 个
// 子代理，一次误判就够把中转账号的并发打到天花板。深度默认 1 = 关闭嵌套，
// 真要嵌套由用户在设置页显式打开。
const (
	DefaultSubagentMaxConcurrent = 10
	MinSubagentMaxConcurrent     = 1
	// 上限 50：每个并发子代理都是一次真实的 API 请求，再高只是排队等 429。
	MaxSubagentMaxConcurrent = 50

	DefaultSubagentSpawnDepth = 1
	MinSubagentSpawnDepth     = 1
	// 上限 5：CLI 在 2.1.172–2.1.216 时期的默认就是 5 层，再深只烧 token。
	MaxSubagentSpawnDepth = 5
)

// ValidSubagentMaxConcurrent 判断并发子代理上限是否在可设范围内。
func ValidSubagentMaxConcurrent(n int) bool {
	return n >= MinSubagentMaxConcurrent && n <= MaxSubagentMaxConcurrent
}

// ValidSubagentSpawnDepth 判断子代理递归深度是否在可设范围内。
func ValidSubagentSpawnDepth(n int) bool {
	return n >= MinSubagentSpawnDepth && n <= MaxSubagentSpawnDepth
}

// ValidTCPPort 判断端口是否在可监听范围内。
func ValidTCPPort(port int) bool { return port >= MinTCPPort && port <= MaxTCPPort }

// 会话标题的生成节奏。标题由后端直接请求对话模型生成，不经过 CLI：
//
//   - first-prompt（默认）：只在首条用户消息后生成一次；
//   - every-prompt：每条用户消息后重新评估，只有主话题实质变化时才改标题。
//
// 没有「关闭」档：标题生成是列表可读性的一部分，关掉只会退回「首条消息截断」。
const (
	TitleCadenceFirstPrompt = "first-prompt"
	TitleCadenceEveryPrompt = "every-prompt"
	DefaultTitleCadence     = TitleCadenceFirstPrompt
)

// 标题请求的预算，对齐 DSH 的 first-prompt/all-prompts 配置：
// 5 个英文词 / 10 个 CJK 字、4KB 输入、32 个输出 token、5 秒超时。
//
// **两次尝试**（见 `GenerateTitle`）：第一次带 `thinking: {type: "disabled"}`，
// 让推理模型把整个 32 token 预算留给标题本身；被拒（4xx）或输出仍被思考吃光时
// 去掉该参数、把预算放大到 `TitleRetryOutputTokens` 再试一次。
//
// 为什么不「只带 disabled」：实测 2026-12（4 个提供商 6 个模型，每个变体各 3 次）
// `cn:hy4flash-free` **忽略**这个参数、照样吐 thinking，于是 32 token 全被吃光——
// 不带参数时 3/3 成功，带了反而 0/3。不退回就等于把一个能用的模型改坏。
//
// 为什么不「只放大 token」：`deepseek/deepseek-flash` 不带参数时 1/3 成功
// （out=57 全是思考），带 disabled 3/3、输出 3 个 token。放大到 256 能救，
// 但每次白烧 50 倍 token，而这个请求是每条新对话都要发一次的。
//
// 不用 `output_config.effort`：实测在 wb2api 上 5 秒超时、在 deepseek 上照旧
// 先吐 thinking 再被 max_tokens 截断，两个端点都不认这个降级开关。
const (
	TitleTargetWords         = 5
	TitleTargetCJKCharacters = 10
	TitleMaxInputBytes       = 4096
	TitleMaxOutputTokens     = 32
	// TitleRetryOutputTokens 是退回「不带 thinking」时的输出预算：模型会把思考与
	// 标题一起挤进这个数（实测 thinking 常在 50–280 token），32 不够。
	TitleRetryOutputTokens = 256
	// TitleMaxBytes 是自动标题的**硬上限，按 UTF-8 字节算**（80 字节 ≈ 26 个 CJK 字）。
	// 对齐 DSH 的 `maxTitleBytes: 80`（`@deepseek-ai/dsh-session-title` 的默认配置）。
	//
	// 为什么必须有这道上限：提示词里写着「目标 10 个 CJK 字」，但模型并不总听。
	// 实测 2026-12 的三种真实形态（都在本库里）——
	//   - 44 字，**把用户那句首条消息原样抄回来**（那句本身就是一句像标题的话）；
	//   - 62 字，模型把自己的改名理由写进标题（「原标题只覆盖了第一条消息；新标题把
	//     三项改动…都纳入」）；
	//   - 89 字，模型把对输入的**分析**当标题输出（「这个 JSON 里没有任何『如何生成
	//     标题』的规则——currentTitle 是结果…」）。
	// 三者都通过了 `titleFromOutput` 的清洗（首行、无标记、长度在旧的 120 字以内），
	// 于是被当成有效标题存了下来——用户看到的是一条「没变」或「像解释」的标题。
	//
	// 按**字节**而不是字符：CJK 一个字 3 字节，按字符算的上限对中文宽了 3 倍。
	// DSH 也是按字节（`truncateTitleUtf8`），这里跟它一致，两边口径才对得上。
	TitleMaxBytes = 80
	// TitleTimeout 是**单次尝试**的上限，两次尝试合计最多 2×TitleTimeout。
	TitleTimeout = 5 * time.Second
)

// ValidTitleCadence 判断标题节奏是否合法。
func ValidTitleCadence(v string) bool {
	return v == TitleCadenceFirstPrompt || v == TitleCadenceEveryPrompt
}

// SupportedLocales / SupportedEfforts 是配置校验白名单。
var (
	SupportedLocales = []string{"zh", "en"}
	SupportedEfforts = []string{"low", "medium", "high", "xhigh", "max"}
)
