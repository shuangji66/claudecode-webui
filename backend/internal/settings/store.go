// Package settings 是「第三方模型接入」的持久化配置。
//
// 设计（对齐 DSH 的模型页）：
//   - 用户添加若干「提供商」：每个提供商有自己的 API 地址、密钥、
//     以及从它那里选中并添加的模型列表。对话协议恒为 Anthropic Messages
//     （见 ProtocolAnthropic），不是可选项。
//   - 全局只有一个**当前选中模型**（provider + model）。它就是 claude CLI 的
//     「默认模型」——注入 ANTHROPIC_MODEL，CLI 始终以它为默认启动。
//   - 不再有 opus/sonnet/haiku 之类的别名槽位：别名映射那套已废弃。
//
// 所有持久化文件统一落在 CCWEB_DATA_DIR 下。
package settings

import (
	"ccweb/backend/internal/atomicfile"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Store 是带锁的内存态 + 磁盘持久化。
type Store struct {
	mu   sync.RWMutex
	path string
	cur  Settings
	// writeMu 串行化「合并 → 写盘 → 提交」这一段，保证并发 Apply 不互相覆盖。
	// mu 只在合并与提交时短暂持有：写盘（CreateTemp/Write/Sync/Rename）不能占着
	// 读锁，否则拉模型列表、读设置这些路径会被一次 fsync 挡住。
	writeMu sync.Mutex
}

// Open 读取配置文件；文件不存在时返回空配置（不是错误）。
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.cur); err != nil {
			return nil, fmt.Errorf("settings: 解析 %s: %w", path, err)
		}
		migrateLegacy(&s.cur)
		migrateProviders(&s.cur)
		migratePermissionModes(&s.cur)
	case errors.Is(err, os.ErrNotExist):
		// 首次启动，保持空 provider；界面偏好仍要给默认值
	default:
		return nil, fmt.Errorf("settings: 读取 %s: %w", path, err)
	}
	normalizePreferences(&s.cur)
	return s, nil
}

// retireSearchEnabled 收掉已废弃的 `search_enabled` 开关。
//
// 现在「启用内置搜索」就是「填了搜索密钥」，没有第二个维度。老配置里那个布尔有两种
// 残留，各自的意思不一样：
//   - `true`：本来就在用 → 有密钥即启用，什么都不用做；
//   - `false` 且填着密钥：用户明确关掉过（比如嫌按次计费）。合并成「有密钥即启用」
//     会把它**悄悄打开并开始花钱**，所以这里清空密钥——语义保持「没启用」，代价是
//     用户想再开时得重新填一次。
//
// 残键只在内存态里清掉；文件里的那一行要等下一次 Apply 落盘才消失（Open 自己不写盘）。
// 这没关系：迁移是幂等的，重启多少次都得到同一个结果。
func retireSearchEnabled(v *Settings) {
	flag := v.LegacySearchEnabled
	v.LegacySearchEnabled = nil
	if flag != nil && !*flag {
		v.SearchAPIKey = ""
	}
}

// normalizePreferences 给老配置补上界面偏好默认值。
func normalizePreferences(v *Settings) {
	v.ThinkingTranslation = NormalizeThinkingTranslation(v.ThinkingTranslation)
	if !ValidTitleCadence(v.TitleCadence) {
		v.TitleCadence = DefaultTitleCadence
	}
	// auto 不能作为默认权限：老配置或手改配置文件里留下的值按未设置处理。
	if strings.TrimSpace(v.PermissionMode) == AutoPermissionMode {
		v.PermissionMode = ""
	}
	if strings.TrimSpace(v.PermissionModeNoSandbox) == AutoPermissionMode {
		v.PermissionModeNoSandbox = ""
	}
	if !containsString(SupportedLocales, v.Locale) {
		v.Locale = DefaultLocale
	}
	if v.FontSize < MinFontSize || v.FontSize > MaxFontSize {
		v.FontSize = DefaultFontSize
	}
	// 空闲回收：0 是「老配置里没这个字段」，补默认值；越界的写下不进去
	// （Apply 会挡），但配置文件被手改过也要能起来。
	if v.IdleMinutes == 0 {
		v.IdleMinutes = DefaultIdleMinutes
	}
	if !ValidIdleMinutes(v.IdleMinutes) {
		v.IdleMinutes = DefaultIdleMinutes
	}
	// 常驻会话数：同样是「0 = 老配置没这个字段」。越界值（手改配置文件写 0 或 99）
	// 回落默认值——0 会让一个会话都起不来，那是最难排查的静默故障。
	if v.MaxSessions == 0 {
		v.MaxSessions = DefaultMaxSessions
	}
	if !ValidMaxSessions(v.MaxSessions) {
		v.MaxSessions = DefaultMaxSessions
	}
	// 子代理规模：同样是「0 = 老配置没这个字段」。越界值（手改配置文件写 999）
	// 回落默认值——注入 0 会让 CLI 一个子代理都派不出来，那是另一种静默故障。
	if v.SubagentMaxConcurrent == 0 {
		v.SubagentMaxConcurrent = DefaultSubagentMaxConcurrent
	}
	if !ValidSubagentMaxConcurrent(v.SubagentMaxConcurrent) {
		v.SubagentMaxConcurrent = DefaultSubagentMaxConcurrent
	}
	if v.SubagentSpawnDepth == 0 {
		v.SubagentSpawnDepth = DefaultSubagentSpawnDepth
	}
	if !ValidSubagentSpawnDepth(v.SubagentSpawnDepth) {
		v.SubagentSpawnDepth = DefaultSubagentSpawnDepth
	}
	// 转录保留期：同样「0 = 老配置没这个字段」。越界（含负值）回落默认值——
	// 0 传给 CLI 会让它直接拒绝启动（Number must be greater than 0），
	// 那是「所有会话都起不来」的静默故障。
	if v.CleanupPeriodDays == 0 {
		v.CleanupPeriodDays = DefaultCleanupPeriodDays
	}
	if !ValidCleanupPeriodDays(v.CleanupPeriodDays) {
		v.CleanupPeriodDays = DefaultCleanupPeriodDays
	}
	// Bash 前缀豁免：与 sandbox_enabled 同一条规矩——**nil 表示「老配置没这个字段」**，
	// 读取口折成 DefaultBashPrefixes，这里**不写回**。写回的话「用户清空了列表」
	// 与「从没设置过」就分不开了，下次启动又会把默认值塞回去。
	//
	// 但手改配置文件留下的脏值要在这里清掉：带括号/冒号的前缀会拼出畸形规则
	// （`Bash(a(b:*))`），而 CLI 对畸形规则是**静默忽略**——用户会以为豁免生效了。
	// 清洗失败就整份回落默认值，比让一批规则半死不活好。
	if v.BashPrefixes != nil {
		clean, err := NormalizeBashPrefixes(*v.BashPrefixes)
		if err != nil {
			clean = copyStrings(DefaultBashPrefixes)
		}
		v.BashPrefixes = &clean
	}
	// 手改配置可能留下已经不在列表里的子代理模型：Public 与 Env 都会照着用，
	// CLI 会拿一个这个端点上不存在的模型去派子代理。Open 时清掉，界面才自洽。
	for i := range v.Providers {
		p := &v.Providers[i]
		p.SubagentModel = strings.TrimSpace(p.SubagentModel)
		if p.SubagentModel != "" && !containsString(p.Models, p.SubagentModel) {
			p.SubagentModel = ""
		}
	}
	// 生图模型同理：提供商/模型被删掉之后留下悬空引用，MCP 子进程只会报找不到。
	v.ImageGen = normalizeImageGen(*v, v.ImageGen)
	// 搜索：老配置里没有这两个字段，补默认值而不是留空
	// （空基地址会让「测试连接」直接报错，用户也看不出该填什么）。
	if strings.TrimSpace(v.SearchBaseURL) == "" {
		v.SearchBaseURL = DefaultSearchBaseURL
	}
	if v.SearchCount < SearchMinCount || v.SearchCount > SearchMaxCount {
		v.SearchCount = DefaultSearchCount
	}
	// 手改配置留下的未知 market 清成「自动」：它会被拼进给 Bing 的 mkt 参数，
	// 一个拼错的值（`zh-CN,zh` 之类）会让免费引擎稳定返回 0 条。
	if !containsString(SupportedSearchMarkets, v.SearchBingMarket) {
		v.SearchBingMarket = ""
	}
	retireSearchEnabled(v)
	if v.ProxyURL != "" {
		// 校验不过一律丢弃：手改配置留下的 `socks5://…` 会让 claude 每一轮都报
		// `UnsupportedProxyProtocol`（见 NormalizeProxyURL），比直连更糟。
		proxy, err := NormalizeProxyURL(v.ProxyURL)
		if err != nil {
			v.ProxyURL = ""
		} else {
			v.ProxyURL = proxy
		}
	}
	// npm 镜像源：与 BashPrefixes 同一条规矩——**nil 表示「老配置没这个字段」**，
	// 读取口（NpmMirrorValue）折成默认镜像，这里**不写回**：写回的话「用户显式选了
	// 默认镜像」与「从没设置过」就分不开了。
	//
	// 手改配置留下的脏值（`file:` 协议、空主机）清成 nil，回落默认镜像：
	// 它会被注入每个 claude 子进程，一条坏地址就是每次 npm 调用都失败。
	if v.NpmMirror != nil {
		if mirror, err := NormalizeNpmMirror(*v.NpmMirror); err != nil {
			v.NpmMirror = nil
		} else {
			v.NpmMirror = &mirror
		}
	}
	// TCP 访问：端口补默认 3141。「开启但没有密码摘要」是坏配置
	// （会把所有人永远挡在登录页），一律回落成关闭。
	if !ValidTCPPort(v.TCPPort) {
		v.TCPPort = DefaultTCPPort
	}
	// 登录有效期：0 是「老配置里没这个字段」，补默认值（老版本硬编码 7 天，
	// 那个值不在可设范围里，手改配置留下 168 也回落成默认）。
	if v.LoginTTLHours == 0 {
		v.LoginTTLHours = DefaultLoginTTLHours
	}
	if !ValidLoginTTLHours(v.LoginTTLHours) {
		v.LoginTTLHours = DefaultLoginTTLHours
	}
	if v.TCPPasswordHash == "" {
		v.TCPEnabled = false
	}
}

// NormalizeProxyURL 校验并归一化代理地址；空串表示直连。
//
// **只接受 http/https**。claude 二进制是 Bun 打包的，它的 fetch 只认 HTTP 代理：
// 拿到 `socks5://` 时既不握手也不直连，而是把整个请求判成
// `API Error: Unable to connect to API (UnsupportedProxyProtocol)`，会话一个字都跑不出来。
// 所以 SOCKS 在这里就挡掉，让用户去填代理客户端提供的 HTTP 端口——那个端口同样能出去。
func NormalizeProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := neturl.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("settings: 代理地址无法解析: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	case "socks5", "socks5h", "socks", "socks4", "socks4a":
		return "", fmt.Errorf("settings: 不支持 SOCKS 代理（%q）：claude 只认 HTTP 代理，"+
			"请改用代理客户端提供的 HTTP 端口，例如 http://127.0.0.1:7890", u.Scheme)
	default:
		return "", fmt.Errorf("settings: 不支持的代理协议 %q（支持 http/https）", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("settings: 代理地址缺少主机")
	}
	return raw, nil
}

// Path 返回配置文件路径。
func (s *Store) Path() string { return s.path }

// Get 返回当前配置的副本。
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneSettings(s.cur)
}

func cloneSettings(v Settings) Settings {
	out := v
	out.Providers = make([]Provider, len(v.Providers))
	for i, p := range v.Providers {
		out.Providers[i] = p.Clone()
	}
	// 指针里的切片也要复制：调用方可能对它排序或 append，直接共享底层数组
	// 会把设置里的值改掉（`rules()` 那类读取口在会话启动时反复调用）。
	if v.BashPrefixes != nil {
		prefixes := copyStrings(*v.BashPrefixes)
		out.BashPrefixes = &prefixes
	}
	// 镜像源也一样：指针指向的那份字符串不能与 store 里的共享。
	if v.NpmMirror != nil {
		mirror := *v.NpmMirror
		out.NpmMirror = &mirror
	}
	return out
}

// TCPAccess 返回「端口访问是否开启」与访问密码摘要。
//
// 单独给一个不做深拷贝的读取口：鉴权在每个 HTTP 请求与 WS 握手上都要查，
// 走 Get() 会顺带复制整份提供商/模型配置，纯属浪费。
func (s *Store) TCPAccess() (enabled bool, passwordHash string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur.TCPEnabled, s.cur.TCPPasswordHash
}

// LoginTTL 返回当前登录会话的有效期。
//
// 鉴权守卫在签发与校验会话时都现读它（同样不做深拷贝），所以设置页改完
// 对已经登录的设备也立刻生效。越界值在 Open/Apply 已经挡过，这里再夹一次
// 是为了防手改的配置文件：0 会让令牌一签发就过期。
func (s *Store) LoginTTL() time.Duration {
	s.mu.RLock()
	hours := s.cur.LoginTTLHours
	s.mu.RUnlock()
	if !ValidLoginTTLHours(hours) {
		hours = DefaultLoginTTLHours
	}
	return time.Duration(hours) * time.Hour
}

// IdleMinutes 返回当前的空闲会话回收阈值（分钟），永远落在合法区间内。
//
// 与其他读取口同理不做深拷贝：manager 每分钟的回收扫描都要读一次。
// 越界值在 Open/Apply 就已经被挡掉了，这里再夹一次是为了防手改的配置文件。
func (s *Store) IdleMinutes() int {
	s.mu.RLock()
	n := s.cur.IdleMinutes
	s.mu.RUnlock()
	if !ValidIdleMinutes(n) {
		return DefaultIdleMinutes
	}
	return n
}

// SandboxEnabled 返回命令沙箱是否开启。
//
// 与 IdleMinutes 同一条规矩：nil（老配置没这个字段）按默认值处理，越界值不可能
// 出现（它是 bool），所以这里只需要一层 nil 判断。
func (s *Store) SandboxEnabled() bool {
	s.mu.RLock()
	v := s.cur.SandboxEnabled
	s.mu.RUnlock()
	return SandboxEnabledValue(v)
}

// SandboxEnabledValue 把指针形态的开关折成确定的布尔值（nil = 默认开启）。
func SandboxEnabledValue(v *bool) bool {
	if v == nil {
		return DefaultSandboxEnabled
	}
	return *v
}

// BashPrefixes 返回免审批的 Bash 命令前缀（永远非 nil）。
//
// 与其他读取口同一条规矩不做深拷贝：manager 每次新建会话都要读一次。
// nil（老配置没这个字段）折成 DefaultBashPrefixes 的副本——直接把 DefaultBashPrefixes
// 交出去，调用方 append 就会写进那个包级变量，所有会话跟着变。
func (s *Store) BashPrefixes() []string {
	s.mu.RLock()
	v := s.cur.BashPrefixes
	s.mu.RUnlock()
	if v == nil {
		return copyStrings(DefaultBashPrefixes)
	}
	return copyStrings(*v)
}

// BashPrefixesValue 把指针形态的前缀列表折成确定的列表（nil = 默认值）。
func BashPrefixesValue(v *[]string) []string {
	if v == nil {
		return copyStrings(DefaultBashPrefixes)
	}
	return copyStrings(*v)
}

// copyStrings 复制一份，且**保证非 nil**。
//
// `append([]string(nil), 空...)` 返回 nil，JSON 会序列化成 `null`——前端对
// `bash_prefixes.map(...)` 会直接抛 TypeError 整页白屏。这与 Public() 里
// 「models 必须是非 nil 空切片」是同一条坑。
func copyStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// MaxSessions 返回当前允许的常驻会话数，永远落在合法区间内。
//
// 与 IdleMinutes 同理不做深拷贝：manager 每次新建会话都要读一次。
// Open/Apply 已经挡过，这里再夹一次是为了防手改的配置文件。
func (s *Store) MaxSessions() int {
	s.mu.RLock()
	n := s.cur.MaxSessions
	s.mu.RUnlock()
	if !ValidMaxSessions(n) {
		return DefaultMaxSessions
	}
	return n
}

// SubagentMaxConcurrentValue 返回注入 CLI 的并发子代理上限。
//
// 与 IdleMinutes 同理：Open/Apply 已经挡过，这里再夹一次是为了防手改的配置文件。
// 返回 0 不行——CLI 只接受正整数，0 会让所有子代理派生都失败。
func (v Settings) SubagentMaxConcurrentValue() int {
	if !ValidSubagentMaxConcurrent(v.SubagentMaxConcurrent) {
		return DefaultSubagentMaxConcurrent
	}
	return v.SubagentMaxConcurrent
}

// SubagentSpawnDepthValue 返回注入 CLI 的子代理递归深度（1 = 关闭嵌套）。
func (v Settings) SubagentSpawnDepthValue() int {
	if !ValidSubagentSpawnDepth(v.SubagentSpawnDepth) {
		return DefaultSubagentSpawnDepth
	}
	return v.SubagentSpawnDepth
}

// CleanupPeriodDays 返回当前的转录保留期（天），永远落在合法区间内。
//
// 与 IdleMinutes 同理不做深拷贝：manager 每次新建会话都要读一次。
// Open/Apply 已经挡过，这里再夹一次是为了防手改的配置文件。
func (s *Store) CleanupPeriodDays() int {
	s.mu.RLock()
	n := s.cur.CleanupPeriodDays
	s.mu.RUnlock()
	if !ValidCleanupPeriodDays(n) {
		return DefaultCleanupPeriodDays
	}
	return n
}

// CleanupPeriodDaysValue 返回转录保留期；手改配置留下的非法值回落默认档。
func (v Settings) CleanupPeriodDaysValue() int {
	if !ValidCleanupPeriodDays(v.CleanupPeriodDays) {
		return DefaultCleanupPeriodDays
	}
	return v.CleanupPeriodDays
}

// CommitAttribution 返回提交 / PR 的署名开关（nil = 老配置，按默认关闭处理）。
//
// 与沙箱那条同一条规矩：读取口折成确定的布尔值，调用方不必各自判 nil。
func (s *Store) CommitAttribution() bool {
	s.mu.RLock()
	v := s.cur.CommitAttribution
	s.mu.RUnlock()
	return AttributionEnabled(v)
}

// CommitAttributionValue 是 Public 用的版本（Settings 上直接取值，不加锁）。
func (v Settings) CommitAttributionValue() bool {
	return AttributionEnabled(v.CommitAttribution)
}

// AttributionEnabled 把指针形态的署名开关折成确定的布尔值（nil = 默认关闭）。
func AttributionEnabled(v *bool) bool {
	if v == nil {
		return DefaultCommitAttribution
	}
	return *v
}

// NonessentialTrafficAllowedValue 返回「允许 CLI 非必要流量」开关的当前值。
// 普通 bool，没有指针形态需要折叠。
func (v Settings) NonessentialTrafficAllowedValue() bool {
	return v.NonessentialTrafficAllowed
}

// TitleCadenceValue 返回标题生成节奏；手改配置留下的非法值回落默认档。
func (v Settings) TitleCadenceValue() string {
	if !ValidTitleCadence(v.TitleCadence) {
		return DefaultTitleCadence
	}
	return v.TitleCadence
}

// Provider 按 id 查找提供商。
func (v Settings) Provider(id string) (Provider, bool) {
	for _, p := range v.Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// Active 返回当前选中的提供商与模型 ID；未选中或提供商不存在时 ok=false。
func (v Settings) Active() (Provider, string, bool) {
	p, model, _, ok := v.ActiveModel()
	return p, model, ok
}

// ActiveModel 返回当前选中的提供商、模型 ID 与元数据。
// 模型被从列表移除时仍视为有效（模型 ID 可以直接发），元数据用空默认值。
func (v Settings) ActiveModel() (Provider, string, ModelSpec, bool) {
	if v.Selected.Provider == "" || v.Selected.Model == "" {
		return Provider{}, "", ModelSpec{}, false
	}
	p, ok := v.Provider(v.Selected.Provider)
	if !ok {
		return Provider{}, "", ModelSpec{}, false
	}
	spec := p.ModelMeta[v.Selected.Model].Clone()
	if spec.Name == "" {
		spec.Name = v.Selected.Model
	}
	return p, v.Selected.Model, spec, true
}

// ImageGenModel 返回内置生图选中的提供商与模型；未配置或引用已失效时 ok=false。
func (v Settings) ImageGenModel() (Provider, string, bool) {
	if v.ImageGen.Provider == "" || v.ImageGen.Model == "" {
		return Provider{}, "", false
	}
	p, ok := v.Provider(v.ImageGen.Provider)
	if !ok {
		return Provider{}, "", false
	}
	if !containsString(p.Models, v.ImageGen.Model) {
		return Provider{}, "", false
	}
	return p, v.ImageGen.Model, true
}

// WithSelection 返回把「选中模型」换成指定一份的设置副本，后续 Env() /
// DefaultEffort() 都按它算。
//
// 它只给「按某条对话自己的提供商 / 模型 / 推理强度起进程」用：全局的 Selected
// 是**新建会话的默认值**，不能拿来重开已有对话——那会让用户在新对话里换的模型
// 悄悄改掉列表里每一条对话（踩过：列表里所有对话的模型都跟着换了）。
//
// provider 为空、模型为空或提供商已不存在时返回原值（调用方自己决定回落）。
// effort 的空串是**有效值**（默认档），这里照原样写进去，不能再从全局那份补。
func (v Settings) WithSelection(provider, model, effort string) Settings {
	if provider == "" || model == "" {
		return v
	}
	if _, ok := v.Provider(provider); !ok {
		return v
	}
	next := v
	next.Selected = Selection{Provider: provider, Model: model, Effort: effort}
	return next
}

// DefaultEffort 返回新建会话应使用的推理强度。
//
// 空串 = 默认档：不传 `--effort`，由 API 自己决定推理等级（与 DSH 的 Default 一致），
// 也是没有任何显式选择时的取值。模型未声明推理等级时同样是空串（没有档位可选）。
func (v Settings) DefaultEffort() string {
	_, _, spec, ok := v.ActiveModel()
	if !ok || len(spec.ReasoningEfforts) == 0 {
		return ""
	}
	if containsString(spec.ReasoningEfforts, v.Selected.Effort) {
		return v.Selected.Effort
	}
	return ""
}

// Public 返回脱敏视图。
func (s *Store) Public() Public {
	cur := s.Get()
	pub := Public{
		Providers:           make([]PublicProvider, 0, len(cur.Providers)),
		Selected:            cur.Selected,
		ImageGen:            cur.ImageGen,
		ThinkingTranslation: cur.ThinkingTranslationValue(),
		// 两份槽位各给出确定的值（存过的优先，否则那一套的内置默认）。前端按
		// `sandbox_enabled` 取一份显示，所以「从没设过」在这里就已经落到具体档位上了。
		PermissionMode:             cur.DefaultPermissionModeFor(true),
		PermissionModeNoSandbox:    cur.DefaultPermissionModeFor(false),
		SandboxEnabled:             SandboxEnabledValue(cur.SandboxEnabled),
		AutoModeEnabled:            cur.AutoModeEnabled,
		BashPrefixes:               BashPrefixesValue(cur.BashPrefixes),
		AutoCompactWindow:          cur.AutoCompactWindow,
		DisableUnknownModelWindow:  cur.DisableUnknownModelWindow,
		TitleCadence:               cur.TitleCadenceValue(),
		Locale:                     cur.Locale,
		FontSize:                   cur.FontSize,
		ProxyURL:                   cur.ProxyURL,
		NpmMirror:                  cur.NpmMirrorValue(),
		UsageStatsEnabled:          cur.UsageStatsEnabled,
		TimelineEnabled:            cur.TimelineEnabled,
		TerminalEnabled:            cur.TerminalEnabled,
		GitHubEnabled:              cur.GitHubEnabled,
		GitLabEnabled:              cur.GitLabEnabled,
		WorktreeRetainOnArchive:    cur.WorktreeRetainOnArchive,
		IdleMinutes:                cur.IdleMinutes,
		MaxSessions:                cur.MaxSessions,
		SubagentMaxConcurrent:      cur.SubagentMaxConcurrent,
		SubagentSpawnDepth:         cur.SubagentSpawnDepth,
		CleanupPeriodDays:          cur.CleanupPeriodDaysValue(),
		CommitAttribution:          cur.CommitAttributionValue(),
		NonessentialTrafficAllowed: cur.NonessentialTrafficAllowedValue(),
		TCPEnabled:                 cur.TCPEnabled,
		TCPPort:                    cur.TCPPort,
		TCPPasswordSet:             cur.TCPPasswordHash != "",
		LoginTTLHours:              cur.LoginTTLHours,
		SearchBaseURL:              cur.SearchBaseURL,
		SearchAPIKeySet:            cur.SearchAPIKey != "",
		SearchAPIKeyMask:           Mask(cur.SearchAPIKey),
		SearchCount:                cur.SearchCount,
		SearchBingMarket:           cur.SearchBingMarket,
		Path:                       s.path,
	}
	for _, p := range cur.Providers {
		// 注意：append([]string(nil), 空切片...) 返回 nil，JSON 会序列化成 null，
		// 前端 p.models.map 会直接抛 TypeError 导致整页白屏。这里必须用非 nil 空切片。
		models := make([]string, 0, len(p.Models))
		models = append(models, p.Models...)
		meta := make(map[string]ModelSpec, len(p.ModelMeta))
		for k, v := range p.ModelMeta {
			meta[k] = v.Clone()
		}
		pub.Providers = append(pub.Providers, PublicProvider{
			ID:            p.ID,
			Name:          p.Name,
			BaseURL:       p.BaseURL,
			APIKeySet:     p.APIKey != "",
			APIKeyMasked:  Mask(p.APIKey),
			Auth:          NormalizeAuth(p.Auth),
			ModelsPath:    p.ModelsPath,
			Models:        models,
			ModelMeta:     meta,
			SubagentModel: p.SubagentModel,
		})
	}
	return pub
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// writeFile 原子替换设置文件：目录 0700、文件 0600（里面有密钥）。
//
// 落盘细节（临时文件 + fsync + rename + 目录 fsync）全部交给 atomicfile，
// 这里只说明本文件的取值。
func writeFile(path string, v Settings) error {
	if err := atomicfile.WriteJSON(path, v, atomicfile.Options{
		MkdirPerm: 0o700,
		Perm:      0o600,
		Prefix:    ".settings-",
	}); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	return nil
}
