package manager

import (
	"ccweb/backend/internal/agent/process"
	"ccweb/backend/internal/settings"
	"slices"
	"strings"
)

// 会话模式（对齐 DSH 的「预设」里我们真正要的那两档）。
//
// 它是**进程启动时**的形态，中途改不了：`--bare` 只在 spawn 时生效，CLI 没有能改
// 它的控制请求（与模型 / 推理强度同一条规矩，见根 AGENTS.md）。所以前端只在
// 「新对话页」给这个选择，对话一开始就固定下来；想换模式就新建一条对话。
const (
	// ModeStandard 是全量工具面（默认）。
	ModeStandard = "standard"
	// ModeMinimal 是 claude 的极简模式（`--bare`）：只有 Bash / Edit / Read，
	// 不加载 CLAUDE.md / 技能 / 插件 / hook，不连接任何 MCP 服务。
	ModeMinimal = "minimal"
	// ModeChat 是聊天模式（对齐 DSH 的 chat preset）：一个本地工具都没有，只连
	// 内置搜索这一个 MCP。
	//
	// 启动参数是 `--bare --tools "" --append-system-prompt <说明>`，再加一份只含
	// `ccweb-web` 的 `--mcp-config` 与 `--strict-mcp-config`（见 process.Options.Chat）。
	// `--mcp-config` 那份由装配层给（manager.SetChatMCPConfig）：内置搜索被用户
	// 「停用」时不给它，聊天模式就退化成「零工具」的纯对话。
	//
	// 与极简模式的取舍见根 AGENTS.md 坑库 docs/pitfalls/session-modes.md（4.24）。
	ModeChat = "chat"
)

// NormalizeMode 把外部传入的模式折成已知三档之一。
//
// 空串（老客户端、自动化任务、内部调用）一律按标准模式——这是加入模式之前的行为，
// 也是绝大多数调用方要的。不认识的值同样折回标准，而不是报错：模式是个纯 UI 选择，
// 为一个拼错的值让整个会话起不来不值得。
func NormalizeMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case ModeMinimal:
		return ModeMinimal
	case ModeChat:
		return ModeChat
	}
	return ModeStandard
}

// 权限模式里本项目自己新增的两档（其余是 claude 原生值）。
//
// claude 原生的 default / acceptEdits 在 Bash 上都要逐条审批（实测：acceptEdits
// 只放行文件类操作，`git add` / `npm` / `curl` 照样弹审批），而用户要的是
// 「在工作区里跑就别问」。真正的开关是沙箱的 autoAllowBashIfSandboxed，所以这两档
// 不是 claude 的模式，而是**本项目的组合**：
//
//	ModeWorkspaceEdit = 沙箱 + acceptEdits  → 工作区内 Bash 免审批、越界弹审批
//	ModeReadOnly      = 沙箱 + dontAsk + 只读工作区 → 只能看，写一律失败
//
// 完全权限（bypassPermissions）相反：它要**跳出沙箱**，否则工作区外仍然只读
// （实测 bypass + 沙箱时写工作区外得到 Read-only file system）。
const (
	// ModeDefault 是 CLI 原生的「每步都问」档，也是沙箱关掉之后的回落档。
	//
	// 单列一个常量是为了让「沙箱开关 ⇄ 默认权限」这对耦合在 Go 侧也有一处可读的
	// 名字（见 gateway.handleApplySandbox）：前端 `defaultPermissionMode` 是它的镜像，
	// 两边算出来的必须是同一对值。
	ModeDefault = "default"
	// ModeWorkspaceEdit 是「工作区内修改」：沙箱内 Bash 免审批，越界由用户决定。
	ModeWorkspaceEdit = "workspaceEdit"
	// ModeReadOnly 是「仅查看」：沙箱内只读，写操作一律失败。
	ModeReadOnly = "readOnly"
)

// sandboxFor 按权限模式推导沙箱配置；返回 nil 表示这一档不要沙箱。
//
// workspaceRoot 是会话工作区（只读档要把它的写权限挡掉）。enabled 是设置里的
// 沙箱开关：关掉之后所有档位都不带沙箱，退回逐条审批的旧行为。
//
// 三条口径（都来自实测，见 process.Sandbox 的注释）：
//   - 沙箱的自动放行**只管 Bash**，Write/Edit 仍由权限模式判定 —— 所以只读档
//     必须同时用 dontAsk（它会拒掉 Write），可写档必须用 acceptEdits；
//   - bypassPermissions 不进沙箱：它的语义就是「跳出」，套上沙箱等于让它名不副实；
//   - plan / dontAsk / default 这些原生档保持原样，不注入沙箱 —— 用户选它们
//     要的就是它们本来的语义。
//
// **plan 这一条是它的短板，不是它的优点**：CLI 对 plan 的只读只写在系统提示词里
// （`Plan mode is active … you MUST NOT make any edits`），没有系统调用层的拦截，
// 模型不照做就没人拦。所以界面上**不再提供这一档**（见 lib/permissionModes 的
// PLAN_PERMISSION_MODE）：菜单留着它就是承诺一件进程做不到的事。这里仍然返回 nil，
// 因为「模型自己 EnterPlanMode」这条路径还在，而给 plan 套上 workspaceEdit 那套
// （autoAllowBashIfSandboxed）反而会让只读阶段免审批跑命令。
func sandboxFor(permissionMode, workspaceRoot string, enabled bool) *process.Sandbox {
	if !enabled {
		return nil
	}
	switch permissionMode {
	case ModeWorkspaceEdit:
		return &process.Sandbox{
			AutoAllowBash: true,
			// 越界时允许模型申请 dangerouslyDisableSandbox，那时才弹审批卡。
			// 实测：关掉它模型连申请都发不出去，跨目录的临时命令只能靠切档。
			AllowUnsandboxed: true,
			// 出站默认也要审批（SandboxNetworkAccess）；放开域名是因为
			// 一个「工作区内随便跑」的档位如果连 curl 都问，等于没解决问题。
			AllowedDomains: []string{"*"},
			// 工作区之外再放开临时区。对齐 dsh 的 `workspace-write`：它允许
			// 「工作区根 + 受支持的额外目录 + 后端承诺的临时区域」。
			//
			// 不放开的话，模型写 `/tmp/xxx.sh` 跑一次性脚本会被沙箱拦下、再走
			// 「申请跳出沙箱」的审批——而那类写入本来就不该问人。实测中这是
			// 误报的主要来源（写临时探针、go build 缓存、导出一份中间产物）。
			//
			// 只放这两个：`/tmp` 与 `/dev/shm` 是 Linux 上所有程序的公共临时区，
			// 不含任何用户数据；**不放进 HOME 下的缓存目录**（`~/.cache` / `~/.npm`），
			// 那等于把 claude 自己的状态目录也开放写入，收益不值这个面。
			// 也**不做成设置项**：多一个「额外可写目录」列表就多一处要校验的
			// 路径输入，而真正跨目录的活该用「完全权限」。
			AllowWrite: []string{"/tmp", "/dev/shm"},
			// bwrap 缺失时退回逐条审批，而不是让整个会话起不来。
			FailIfUnavailable: false,
		}
	case ModeReadOnly:
		sb := &process.Sandbox{
			AutoAllowBash:     true,
			AllowUnsandboxed:  false,
			AllowedDomains:    []string{"*"},
			FailIfUnavailable: false,
		}
		if workspaceRoot != "" {
			sb.DenyWrite = []string{workspaceRoot}
		}
		return sb
	}
	return nil
}

// SetExtraSandboxWriteDirs 接上「沙箱内额外允许写入的凭据目录」（厂商连接器 CLI 刷新 token 用）。
// 只在「工作区内修改」沙箱档生效；每次新建会话现取，已装连接器后新开会话即生效。
func (m *Manager) SetExtraSandboxWriteDirs(fn func() []string) {
	m.extraSandboxWrite = fn
}

func (m *Manager) sandboxForSession(permissionMode, workspaceRoot string, enabled bool) *process.Sandbox {
	sb := sandboxFor(permissionMode, workspaceRoot, enabled)
	if sb != nil && permissionMode == ModeWorkspaceEdit && m.extraSandboxWrite != nil {
		extra := m.extraSandboxWrite()
		if len(extra) > 0 {
			sb.AllowWrite = append(append([]string{}, sb.AllowWrite...), extra...)
		}
	}
	return sb
}

// nativePermissionModes 是 claude CLI 认识的权限模式（`--permission-mode` 的取值）。
//
// 与 session.ClaudePermissionMode 的折算表配套：那边负责把本项目的两个组合档翻成
// 这里的值，这边负责挡掉谁都不认识的值（拼错的档位会让 CLI 直接起不来）。
var nativePermissionModes = map[string]bool{
	"default":           true,
	"acceptEdits":       true,
	"auto":              true,
	"bypassPermissions": true,
	"dontAsk":           true,
	"plan":              true,
}

// normalizePermissionMode 把档位折成「能交给 CLI 的值」。
//
// 三条口径：
//   - 本项目的两个组合档（workspaceEdit / readOnly）**原样保留**——它们不是 CLI 的
//     值，但要在 Info / 元数据里如实记着，折算发生在发往 CLI 的那一层；
//   - 空串折成 `default`（与加沙箱之前的行为一致）；
//   - 其余不认识的（手改配置文件、旧版本留下的别名）一律回落 `default`：权限档位是
//     界面上的选择，为一个拼错的值让会话起不来不值得，而 CLI 对未知取值的反应正是
//     启动失败。
func normalizePermissionMode(mode string) string {
	mode = strings.TrimSpace(mode)
	switch mode {
	case ModeWorkspaceEdit, ModeReadOnly:
		return mode
	case "":
		return "default"
	}
	if nativePermissionModes[mode] {
		return mode
	}
	return "default"
}

// IsValidPermissionMode 报告一个档位值是否是我们或 CLI 认识的。
//
// 网关的 PATCH /api/conversations 用它挡掉拼错的值：档位会落进 conversations.json，
// 而那段记录在下一次拉起进程时直接决定 `--permission-mode` 与沙箱配置——一个
// 认不出的值要么被静默折成 default（用户以为自己选了「仅查看」），要么让会话
// 起不来。挡在写入那一刻，界面还能收到 400 而不是等下一次重开才发现。
func IsValidPermissionMode(mode string) bool {
	return settings.IsValidPermissionMode(mode)
}

// ResolveDefaultPermissionMode 把**某一套集合里**的档位收敛成能用的值。
//
// 规则就是前端 `lib/permissionModes.resolvePermissionMode` 那一条的镜像：
// **当前值在目标那一套集合里就保留，否则回落那一套的默认档**
// （开 → workspaceEdit，关 → default）。判定必须按集合来，不能按「开关一变就换
// 默认值」：两套共有的 `plan` / `bypassPermissions` 是用户显式选过的，切一下沙箱
// 就被换掉等于把他的选择吃掉了（截图报过）。
//
// 反过来，落在另一套里的档位必须换掉：沙箱关掉之后还留着 `workspaceEdit`，就是
// 「工作区内修改却没有沙箱」的怪档——它不在原生那套里，权限菜单只能显示一个回落值，
// 而下次新建会话仍按它起。
//
// **切换沙箱开关时不再调它来改设置**：两份默认现在各存各的（见
// settings.DefaultPermissionMode*），切开关不动任何一份，用户的选择不会被吃掉。
// 它只在读到一份「不属于这一套」的值时才用得上——迁移后的老配置、手改的配置文件。
func ResolveDefaultPermissionMode(current string, sandboxEnabled bool) string {
	mode := normalizePermissionMode(current)
	if sandboxEnabled {
		switch mode {
		case ModeReadOnly, ModeWorkspaceEdit, "plan", "bypassPermissions":
			return mode
		}
		return ModeWorkspaceEdit
	}
	switch mode {
	case "default", "acceptEdits", "plan", "dontAsk", "bypassPermissions":
		return mode
	}
	return ModeDefault
}

// taskToolNames 是 CLI 自带的任务清单工具（见下面 sessionToolRules 的说明）。
//
// 名字与 claude 的 Tasks API 一致；老版本没有这些工具时，--allowedTools 里多列几个
// 不存在的名字没有副作用。
var taskToolNames = []string{"TaskCreate", "TaskGet", "TaskList", "TaskUpdate"}

// builtinTaskToolNames 是整套 CLI 内置任务清单工具（含旧的 TodoWrite）。
// 用 ccweb MCP 的 todo_write 替代它们时，这些名字要进 --disallowedTools，
// 避免「整份快照」与「增量任务」两套清单同时被模型使用。
var builtinTaskToolNames = []string{"TodoWrite", "TaskCreate", "TaskGet", "TaskList", "TaskUpdate"}

// mcpTodoWriteTool 是内置增强 MCP（`ccweb`）为任务清单提供的 alwaysLoad 工具。
// 只在网关侧 ccweb 服务真的处于启用状态时才会出现在 allow 里。
const mcpTodoWriteTool = "mcp__ccweb__todo_write"

// sessionToolRules 合并装配层的 allow / deny，并决定本会话的任务清单走哪一套：
//
//  1. 时间线已接管（装配层 deny 了 Todo / Tasks）：原样返回，不碰任务清单工具。
//  2. 时间线未接管、且 ccweb MCP 的 todo_write 在 allow 里：由它替代 CLI 内置任务
//     工具——内置那一套是 deferred 的，模型基本不会用，所以把它们加进 deny。
//     第三个返回值 mcpTodo=true，调用方据此注入 CCWEB_TODO_WRITE。
//  3. ccweb MCP 不在（被用户停用 / 注册失败）：回退旧行为，放行 CLI 内置任务工具。
//
// 返回的切片都是新分配的，不改写 rules() 交回来的底层数组。
func sessionToolRules(rules func(permissionMode string) (allow, deny []string), permissionMode string) (allow, deny []string, mcpTodo bool) {
	if rules != nil {
		allow, deny = rules(permissionMode)
	}
	blocked := taskToolsBlocked(deny)
	outAllow := make([]string, 0, len(allow)+len(taskToolNames))
	outAllow = append(outAllow, allow...)
	outDeny := make([]string, 0, len(deny)+len(builtinTaskToolNames))
	outDeny = append(outDeny, deny...)
	if blocked {
		return outAllow, outDeny, false
	}
	if slices.Contains(allow, mcpTodoWriteTool) {
		outDeny = append(outDeny, builtinTaskToolNames...)
		return outAllow, outDeny, true
	}
	outAllow = append(outAllow, taskToolNames...)
	return outAllow, outDeny, false
}

// taskToolsBlocked 报告装配层是否要求禁掉内置任务清单工具。
func taskToolsBlocked(deny []string) bool {
	for _, name := range deny {
		if name == "TodoWrite" {
			return true
		}
		for _, task := range taskToolNames {
			if name == task {
				return true
			}
		}
	}
	return false
}

// SetToolRules 接上「本会话的工具规则」取值函数。
//
// 规则只在会话启动时生效（--allowedTools / --disallowedTools 是命令行参数），
// 所以它在装配层按「内置搜索已启用且已注册」现算，而不在这里缓存。
// 只在装配阶段调用一次，之后不再改动（否则与 create 里的读取构成竞争）。
func (m *Manager) SetToolRules(fn func(permissionMode string) (allow, deny []string)) {
	m.toolRules = fn
}

// SetExtraPathDirs 接上「要插到子进程 PATH 最前面」的目录（托管 bwrap 用）。
//
// 为什么必须走 PATH：claude 的 `sandbox.bwrapPath` 只认 managed settings
// （用户级 settings 与 `--settings` 都不生效，实测 2.1.325），而托管目录是我们
// 自己的，改不了系统的 managed settings。实测把目录放进子进程 PATH 就够了。
//
// 每次建会话现调：用户可能在设置页刚装完 bwrap，那时已经在跑的会话不需要重启，
// 但下一条新建的会话应该立刻用上。
func (m *Manager) SetExtraPathDirs(fn func() []string) {
	m.extraPathDirs = fn
}

// SetWatcher 接上「这条会话此刻有没有页面连着」的判定（装配层按 hub 的订阅数回答）。
//
// 空闲回收只认 I/O 时间，看不出「有人正盯着这一页」：用户停在一条对话上、一句话
// 都没发，`LastActive` 就停在打开那一刻，到点把进程收掉，他回来只会看到「连接已
// 关闭」。判定交给订阅——WS 断开会退订（上行的 ping 停了，`readIdleTimeout` 两分钟
// 内连接就结束），所以「没人看」是即时且可信的，空对话不必为此永久豁免。
//
// 与 SetToolRules 一样只在装配阶段调用一次，之后不再改动。
func (m *Manager) SetWatcher(fn func(id string) bool) {
	m.watched = fn
}

// SetAddDirs 接上「要额外授权给模型的目录」（`--add-dir`）。
//
// 目前只有一处：**附件目录**。文本类附件不再内联进消息，改成给模型一条路径让它
// 自己 `Read`（对齐 dsh 的 `fileHandleText`），而那条路径在会话 cwd 之外——不
// `--add-dir` 的话模型要么读不到（沙箱拦下），要么每读一次弹一张审批卡。
//
// 每次建会话现调（与 SetExtraPathDirs 同一个理由：设置页改完不必重启进程）。
func (m *Manager) SetAddDirs(fn func() []string) {
	m.addDirs = fn
}

// SetChatMCPConfig 接上聊天模式的内联 `--mcp-config` JSON（只含内置搜索那一条）。
//
// 为什么由装配层给、而不是 manager 自己拼：内联的那份要与用户级配置里那条服务
// 逐字段一致（command / args / env 跟当前可执行文件与设置路径，见
// gateway.EnsureSearchMCP），而且**用户停用搜索时不该给**——那么聊天模式就是
// 零工具的纯对话。判定收在 `gateway.SessionToolRules` 同一套口径里（停用暂存
// 不算数）。
//
// 每次建会话现调：设置页改完、停用/启用之后，下一次新建就生效（与 SetToolRules
// 同一理由，都只在装配阶段调用一次）。
func (m *Manager) SetChatMCPConfig(fn func() string) {
	m.chatMCPConfig = fn
}

// SetEnvExtra 接上额外环境变量来源（装配层按对话 id 返回 KEY=VALUE 列表）。
func (m *Manager) SetEnvExtra(fn func(sessionID string) []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.envExtra = fn
}

// SetSessionEnv 预置某个会话下一次 spawn 才注入的环境变量（spawn 时消费一次）。
// 用于新会话：绑定还没写回时按对话 id 反查不到，必须由调用方直接把值交过来。
func (m *Manager) SetSessionEnv(id string, env []string) {
	if id == "" || len(env) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessionEnv == nil {
		m.sessionEnv = make(map[string][]string)
	}
	m.sessionEnv[id] = append([]string(nil), env...)
}

func (m *Manager) takeSessionEnv(id string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	env := m.sessionEnv[id]
	delete(m.sessionEnv, id)
	return env
}

// chatMCP 返回本次建会话要内联的 MCP 配置（空串 = 不给，聊天模式零工具）。
func (m *Manager) chatMCP() string {
	if m.chatMCPConfig == nil {
		return ""
	}
	return strings.TrimSpace(m.chatMCPConfig())
}

// extraDirs 返回本次建会话要追加的目录。
func (m *Manager) extraDirs() []string {
	if m.addDirs == nil {
		return nil
	}
	return m.addDirs()
}

// isWatched 报告某条会话此刻有没有页面连着。没接 watcher（单测装配）时按「没人看」。
func (m *Manager) isWatched(id string) bool {
	if m.watched == nil {
		return false
	}
	return m.watched(id)
}
