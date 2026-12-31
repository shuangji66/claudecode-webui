// 全局 store 的类型定义（AppState 与公共返回类型），由 useAppStore.ts 汇总使用与再导出。

import type { ConnStatus, StatusDetail } from "../transport/client";
import type { Item } from "../lib/model";
import type { SessionMode } from "../lib/sessionMode";
import type { QueuedPrompt } from "../lib/queue";
import type { UsageSnapshot } from "../lib/usage";
import type { Selection, ThinkingTranslationSelection, BrowserStatus, ClaudeCheck, ClaudeStatus, CommandInfo, ConversationInfo, FsAccess, FsListing, FsPickListing, HostFile, InitPayload, LiveTask, OfficeStatus, PermissionPayload, PublicSettings, RuntimesStatus, SandboxStatus, SessionInfo, TurnOutline, WireAttachment, WireEvent, WorkspaceEntry } from "../transport/types";
export type { SessionInfo } from "../transport/types";

export interface InfoResponse {
  version: string;
  base_url: string;
  socket: string;
  claude_bin: string;
  claude_version: string;
  /** 是否有可用的托管 claude 版本（没有就弹安装引导）。 */
  claude_installed?: boolean;
  /** 当前生效的托管版本号。 */
  claude_active?: string;
  projects_root: string;
  /** 本应用在飞牛里的 appname（后端由 TRIM_APPNAME 派生）：打开授权页要带上它。 */
  trim_app?: string;
  data_dir: string;
  claude_home: string;
  settings_file: string;
  workspaces_file: string;
  conversations_file?: string;
  current_workspace: string;
  auth_required: boolean;
  /** 本次连接的鉴权方式：环境变量令牌 / TCP 访问密码 / 不需要。 */
  auth_mode?: "token" | "password" | "none";
  /**
   * 本次请求走的入口：unix socket / TCP 直连 / 调试通道。
   *
   * `debug` 是 `--debug`（或 `CCWEB_DEBUG_ADDR`）开的临时入口：只绑回环、
   * **免访问密码**。前端据此在访问设置页挂一条提醒，并让「改密码后重新登录」
   * 那条逻辑跳过它（调试通道不认密码）。
   */
  channel?: "unix" | "tcp" | "debug";
  /** 正在监听的 TCP 端口（未监听时为 0）；「设置 → 访问」用它显示真实状态。 */
  tcp_port?: number;
  tcp_listening?: boolean;
  tcp_error?: string;
  /** 调试通道的实际监听地址（`127.0.0.1:52341`）；空串 = 调试模式没开。 */
  debug_addr?: string;
  debug_listening?: boolean;
  frontend: boolean;
  max_sessions: number;
  /**
   * claude 用户级 settings 里的 `askUserQuestionTimeout`（`never` / `60s` / `5m` / `10m`），
   * 没配就是空串。提问卡片据此提示「CLI 到点会自己收尾」——我们不改用户设置，只显示。
   */
  ask_question_timeout?: string;
  /** 思考翻译单次提交的 UTF-16 上限。 */
  thinking_translation_max_chars?: number;
  started_at: string;
}

export interface ProjectEntry {
  name: string;
  path: string;
  has_git: boolean;
}

export interface ConnInfo extends StatusDetail {
  state: ConnStatus | "idle";
}

/** 设置补丁（与后端 settings.Patch 对应）。 */
export interface SettingsPatch {
  providers?: unknown;
  selected?: Selection;
  /** 内置生图选中的模型；空值表示清除（停用服务）。 */
  image_gen?: { provider: string; model: string };
  /** 思考翻译设置（整体替换）。 */
  thinking_translation?: ThinkingTranslationSelection;
  /** 时间线开关（默认关闭）；开启后定时报告也随之启用。 */
  timeline_enabled?: boolean;
  /** 持久终端开关（默认关闭）。 */
  terminal_enabled?: boolean;
  /** **沙箱开着时**新建会话的默认权限档位（设置页那一行）。 */
  permission_mode?: string;
  /** **沙箱关着时**新建会话的默认权限档位（两份各存各的，切开关不互相覆盖）。 */
  permission_mode_no_sandbox?: string;
  /** 命令沙箱开关（默认开启）；决定权限菜单给出哪一套档位。 */
  sandbox_enabled?: boolean;
  /** 「自动审查」权限档位的开关（默认关闭）；开启后权限菜单才列出 auto。 */
  auto_mode_enabled?: boolean;
  /**
   * 命中这些前缀的 Bash 命令免审批（仍受沙箱约束）。
   *
   * 传空数组表示「一条都不豁免」，与不传（不改）是两件事——后端用指针区分，
   * 这里也必须能让用户把默认值全删掉。
   */
  bash_prefixes?: string[];
  auto_compact_window?: string;
  disable_unknown_model_window?: boolean;
  /** 会话标题生成节奏：first-prompt（默认）或 every-prompt。 */
  title_cadence?: string;
  locale?: string;
  font_size?: number;
  proxy_url?: string;
  /** 注入 claude 子进程的 npm 镜像源；空串 = 跟随 npm 自己的配置。 */
  npm_mirror?: string;
  idle_minutes?: number;
  max_sessions?: number;
  subagent_max_concurrent?: number;
  subagent_spawn_depth?: number;
  /** 转录保留期（天，30–3650）；以 --settings 交给会话进程，只在启动时生效。 */
  cleanup_period_days?: number;
  /** 提交 / PR 署名开关（默认关闭）；同时写进会话 --settings 与 claude 的用户级 settings.json。 */
  commit_attribution?: boolean;
  /** 允许 CLI 非必要流量（默认拦截）；关闭时注入 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1，新会话生效。 */
  nonessential_traffic_allowed?: boolean;
  tcp_enabled?: boolean;
  tcp_port?: number;
  /** 留空表示沿用已保存的密码。 */
  tcp_password?: string;
  /** 登录会话有效期（小时，12–72）。 */
  login_ttl_hours?: number;
  github_enabled?: boolean;
  gitlab_enabled?: boolean;
  worktree_retain_on_archive?: boolean;
}

/** 一条对话的历史分页状态（见 `historyPages`）。 */
export interface HistoryPage {
  /**
   * 下一页的 `before` 游标：当前已加载部分**第一行的物理行号**。
   *
   * 0 表示已经到文件头（没有更早的了）。后端按这个值往前取，所以它是
   * 「已加载范围的左边界」，不是「下一页的第一行」。
   */
  before: number;
  /** 还有没有更早的（后端 `more_before`）。 */
  more: boolean;
  /** **整份**轮清单（与已加载的行无关）。刻度条、跳转都靠它。 */
  turns: TurnOutline[];
  /** 正在拉更早的一页（防重复点、给按钮上 loading）。 */
  loading: boolean;
}

export interface AppState {
  info: InfoResponse | null;
  settings: PublicSettings | null;
  settingsSaving: boolean;

  /** 「设置 → 部署」的状态；null 表示还没拉过。 */
  claude: ClaudeStatus | null;
  /** 部署页的局部错误（检查更新失败、安装失败），不占用全局错误条。 */
  claudeError: string | null;
  /**
   * 命令沙箱依赖（bubblewrap）的状态；null 表示还没拉过。
   *
   * 它决定「工作区那两档权限能不能用」：缺 bwrap 时后端会在启动时把沙箱关掉，
   * 而权限菜单只能给原生那几档。所以这个值要在启动时拉一次，供菜单与部署页共用。
   */
  sandbox: SandboxStatus | null;
  /** 检查沙箱依赖更新请求在途（与安装动作分开）。 */
  sandboxChecking: boolean;
  /** 沙箱依赖检查更新失败的原因（HTTP 层；后端索引错误在 sandbox.check_error 里）。 */
  sandboxCheckError: string | null;
  /**
   * 托管运行时（Node.js + Python）是否缺失。
   *
   * 只在**缺**的时候有值（null = 都好、或还没查）。对话页据此挂常驻横幅，
   * 与沙箱那条同形态：它们说的都是「环境少了一块，某个能力已经退化」。
   */
  runtimesMissing: boolean;
  /**
   * 缺失是不是因为本应用升级后钉的运行时版本变了、磁盘上只剩旧版本。
   *
   * 只在 `runtimesMissing` 为真时有意义：界面据此说「需要更新」而不是「未安装」。
   */
  runtimesOutdated: boolean;
  /**
   * 各来源的判定位（由 `useRuntimesStore` / `useBrowserStore` / `useOfficeStore`
   * 分别写入），再合成为 `runtimesMissing` / `runtimesOutdated`。
   *
   * 为什么不让各组件自己读自己的状态：顶部横幅只有一条，浏览器与 Office 的
   * 「升级后旧版本还在」也是同一类提示，必须合在一起只弹一次。
   */
  runtimeCoreMissing: boolean;
  runtimeCoreOutdated: boolean;
  runtimeBrowserOutdated: boolean;
  runtimeOfficeOutdated: boolean;
  /**
   * 磁盘上的技能，按工作区缓存：`diskSkills[cwd]`。
   *
   * **只在没有 initialize 回包时用它**（新对话页 / 刚打开的历史对话都还没有进程）。
   * 有 CLI 回包时 `visibleCommands` 一律以 CLI 为准——它才知道插件技能、MCP 提示词
   * 与 `skillOverrides` 的开关状态。
   *
   * 值里存的是已经折好的 `CommandInfo[]`（`lib/commands.diskSkillCommands`），
   * 组件拿到就能直接拼进菜单，不用再碰 `SkillEntry` 的形状。
   * 缺键表示「这个 cwd 还没拉过」，与「拉过但是空的」用 `undefined` / `[]` 区分——
   * 前者要发请求，后者不该反复发。
   */
  diskSkills: Record<string, CommandInfo[]>;

  workspaces: WorkspaceEntry[];
  workspaceRoot: string;
  currentWorkspace: string;
  workspaceBusy: boolean;
  starting: boolean;
  /**
   * 某条对话的历史正在从磁盘回放（`openConversation` 的转录请求在途）。
   *
   * 只用来**压住新对话页的居中布局**：转录还没回来时消息流是空的，`isNewChat`
   * 会把一条有内容的旧对话误判成空对话，界面先闪一下居中 hero、再「啪」地跳回
   * 贴底布局。DSH 把这一档叫 `settling`（`ConversationMainPanel` 里
   * `loading && blank && 摘要还没证明是空的`），同一个问题同一个解法。
   *
   * 与 `starting` 分开：`starting` 是「进程在起」（输入框要禁用），这里是
   * 「内容还没到」（输入框照常，只是别下结论说这是新对话）。
   */
  replayingHistory: Record<string, boolean>;
  /**
   * 历史分页的游标与轮清单：`historyPages[sid]`。
   *
   * 后端只回尾部几轮（`turns` 参数），更早的按需再要。「加载更早」要两样东西：
   *   - `before`：下一页的游标（上一页 `first_row`），没有它就会重复拉同一段；
   *   - `turns`：**整份**轮清单，刻度条与「跳到某一轮」要用它——窗口外的轮在
   *     `items` 里没有条目，只有这份清单知道它们存在。
   *
   * 与 `items` 分开存：`items` 是渲染模型（几百条 memo 化的行），这份只有几十个
   * 小对象。混在一起的话，翻页时整份 `items` 的引用会变，所有行跟着重渲染。
   */
  historyPages: Record<string, HistoryPage>;

  projects: ProjectEntry[];
  sessions: SessionInfo[];
  conversations: ConversationInfo[];
  /**
   * 只在历史记录页有意义：被 `/clear` 取代的旧历史（`superseded_by` 非空）。
   *
   * **刻意与 `conversations` 分开存**：侧栏、新对话页、断线恢复全都读上面那一份，
   * 把它们混进去就得在每个消费点各写一遍过滤（漏一个就是「清空前那条又回到侧栏」）。
   * 代价是同一份请求结果按标记拆两路——`refreshConversations` 是唯一的写入点。
   */
  supersededConversations: ConversationInfo[];
  activeId: string | null;

  items: Record<string, Item[]>;
  /**
   * 子代理的实时消息：`subagentItems[sid][agentId]`。
   *
   * 打开 --forward-subagent-text 后子代理的正文会混在同一个 stdout 里（带
   * parent_tool_use_id），必须按 agent 分流到这里，绝不能进主消息流。
   */
  subagentItems: Record<string, Record<string, Item[]>>;
  /**
   * 子代理的**实时** token 用量：`subagentTokens[sid][agentId]`。
   *
   * 为什么要单独存一份：CLI 的 `task_progress`（带 usage）只在子代理**调用过工具**之后
   * 才发，一个只思考、不调工具的子代理在结束前一条进度都不会来——列表上就只剩运行时间，
   * token 要等 `task_notification` 才出现。而 `--forward-subagent-text` 转发过来的
   * assistant 帧一直带着 usage，按 CLI 自己的口径（`prompt + output`，取最后一次请求）
   * 算出来与最终那条通知同源（`lib/usage.messageTokens`）。
   */
  subagentTokens: Record<string, Record<string, number>>;
  /**
   * 要在右侧栏打开的子代理对话。右侧栏的标签是它自己管的，这里只放一个「请求」，
   * nonce 让重复点同一张卡片也能把标签切回来。
   *
   * 请求是一次性的：右侧栏消费完必须 `clearSubagentView`（否则关掉侧栏再打开、
   * 组件重新挂载时会把上面那条请求重放一遍，用户会莫名其妙落在一个子代理标签上）。
   */
  subagentView: { agentId: string; label: string; nonce: number } | null;
  perms: Record<string, PermissionPayload[]>;
  /**
   * 每条对话挂起等用户决定的审批/提问条数：`attention[sid]`。
   *
   * 与 `perms` 分工不同：`perms` 是**这条对话的卡片**（只对打开过、连着的会话有值），
   * 这一份是**跨对话的提示**——「另一条对话卡在审批上」要能告诉没打开它的标签页。
   * 两个来源：`GET /api/conversations` 的 `pending`（整份对齐）与系统通道的
   * `session.attention`（实时改一条）。见 `BroadcastSessionAttention`。
   */
  attention: Record<string, number>;
  inits: Record<string, InitPayload>;
  states: Record<string, string>;
  /**
   * 后端记的「还没结束的后台任务」：`liveTasks[sid]`（task_id ↔ tool_use_id）。
   *
   * 列表本身仍从消息流现算（见 lib/backgroundTasks），这一份只补一个东西：
   * `task_id` 只出现在实时的 task_started 里，中途连上来的设备走转录回放拿不到它，
   * 界面上「进行中」的条目就点不了中止。随 session.snapshot 一起来。
   */
  liveTasks: Record<string, LiveTask[]>;
  /**
   * 「待发送」队列：`queued[sid]`。回合进行中主手势（Enter / 发送按钮）投递哪一档由
   * 「繁忙时的发送行为」决定（`lib/busyEnter`）：默认只入队（可编辑、可删），本轮正常
   * 结束后自动发队首；选「插话发送」才立刻写进 stdin 并进本轮。`Ctrl/⌘+Enter` 永远用
   * 另一档。见 lib/queue.ts 与 store.flushQueued。
   */
  queued: Record<string, QueuedPrompt[]>;
  conns: Record<string, ConnInfo>;
  /**
   * 起不来的对话**为什么**起不来，`blocked[sid]`。
   *
   * 目前只放一种情况：后端回「目录未授权」（会话 cwd 不在任何已授权工作区里）。
   * 这条结论在**发消息时**才会出现（`startSession` 的 403）——打开对话不发
   * `/api/session`（见 `openConversation`），所以翻历史时不会知道目录没授权。
   * 那时进程根本没起，也就没有连接，界面必须单独说清原因并给出「添加为工作区」
   * 的入口，否则用户只看到「发送失败」。
   * 存成一句已翻译好的文案：它由 `startSession` 写入，渲染时直接摆。
   */
  blocked: Record<string, { cwd: string; text: string }>;
  /**
   * 一轮跑完、但用户还没打开看过的对话。侧栏用它显示绿点；
   * 打开对话（setActive）即清除，否则绿点会一直挂着。
   */
  doneIds: Record<string, boolean>;
  /**
   * 每个会话当前生效的权限模式，只认 CLI 报上来的值（system/status 与 system/init）。
   * 界面上「记住自己点过什么」会骗人：模型自己 ExitPlanMode、回包被拒、
   * 重启后进程换了默认模式，都只有 CLI 知道。
   */
  modes: Record<string, string>;
  /**
   * 新对话页上**临时**选中的会话模式（standard / minimal）。
   *
   * **只影响这一次新建**，不写本机偏好：新对话页那枚胶囊是「这条对话怎么起」的
   * 参数，不是全局设置。`null` 表示没选过，此时用设置 → CLI 里那一档
   * （`lib/sessionMode` 的本机偏好）——存成 null 而不是把偏好抄一份，是为了让
   * 设置页改完默认档之后，正开着的新对话页立刻跟上（抄一份就会停在旧值上）。
   * 新建结束复位回 `null`。
   */
  newChatMode: SessionMode | null;
  /** 在新对话页上改这一档（只改本地，不落 localStorage）；传 null 清掉临时选择。 */
  setNewChatMode: (mode: SessionMode | null) => void;
  /**
   * 新对话页上临时选过的权限档位；`null` = 没选过，用设置里那一份默认。
   *
   * **只管这一次新建**：草稿态新对话页还没有对话 id，没有 `conversations.json`
   * 记录可写（空对话按约定不落元数据），而写进 `settings.permission_mode` 就是
   * 「以后所有新对话都按这一档」——用户在这一页上换一档不该改掉默认值（他报的
   * 正是这个）。所以先记在这里，首条消息落地时作为 `permission_mode` 带给后端。
   *
   * 与 `newChatMode` 同一条规矩：新建结束复位回 `null`；**新建对话时不再抄一份
   * 设置的默认**（那会让设置页改完之后这一页停在旧值上）。
   */
  newChatPermission: string | null;
  /** 新对话页上选定的「在独立工作树中开始」（只作用于下一次新建，落地后清空）。 */
  newChatWorktree: { branch: string; from: string } | null;
  setNewChatWorktree: (next: { branch: string; from: string } | null) => void;
  /** 在新对话页上改权限档位（只改本地，不落 localStorage、不碰设置）；传 null 清掉。 */
  setNewChatPermission: (mode: string | null) => void;
  /**
   * 「草稿态新对话页」现在开着没有（= `activeId === null` 且用户明确要新对话）。
   *
   * 为什么需要一个响应式字段，而不是让侧栏去读 localStorage：侧栏要据此插一条
   * **虚拟的「新对话」行**——否则点了「+」之后工作区里什么都没有，看起来像没反应。
   * localStorage 不是 store 的一部分，读它不会触发重渲染。
   *
   * 与 `ccweb-new-chat` 那个持久化标记**同一个事实的两份表示**：这个给本次渲染用，
   * 那个给刷新之后用；写入点只有 `openNewChatDraft` / `setActive` 两处，不会漂。
   */
  newChatDraft: boolean;
  /**
   * 每个会话的实时用量（上下文 / 缓存命中 / 输出速度）。
   * 只从 CLI 真实给出的 usage 派生，见 lib/usage 的说明。
   */
  usage: Record<string, UsageSnapshot>;

  // 「拉目录 / 单模型验证」不在这里：它与对话零耦合，只在设置弹窗里用，
  // 见 `store/useModelsStore`。

  loading: boolean;
  error: string | null;
  /**
   * 一次性轻提示（toast）：只报一句人话，几秒后自己消失。
   *
   * 与 `error` 分开：错误条要用户处理（带关闭键、不会被自动收掉），
   * 而「麻烦先取消归档」这类说明看完就过去了。`seq` 让重复点同一处也能重新计时。
   */
  /**
   * `aboveModal` 让这条 toast **压在模态之上**（`Toast` 用它抬 z-index）。
   *
   * 默认 false：弹窗里正在填表单时，一条两秒就消失的话浮在模态上面会挡住输入。
   * 只有「应用级状态提醒」才用它——目前只有附件占用（见 `lib/attachmentUsage`）：
   * 那条提醒恰恰要盖过首屏可能出现的「claude 未安装」弹窗，否则用户根本看不见。
   * 它仍然是 `pointer-events-none`，不挡任何操作。
   */
  toast: { seq: number; text: string; aboveModal?: boolean } | null;

  bootstrap: () => Promise<void>;
  loadSettings: () => Promise<void>;
  /** 重新拉 /api/info（改完 TCP 端口后刷新监听状态）。 */
  loadInfo: () => Promise<void>;
  /** 注销：吊销后端会话、清本地凭据并回到鉴权页。 */
  logout: () => Promise<void>;
  saveSettings: (patch: SettingsPatch) => Promise<boolean>;
  selectModel: (provider: string, model: string, effort?: string) => Promise<void>;
  /**
   * 保存「加速」页的代理与 npm 镜像源。
   *
   * 两者都是 claude 子进程的启动环境变量（`HTTPS_PROXY` / `npm_config_registry`），
   * 所以与命令沙箱走同一条路：保存后按原对话 id 重开所有存活会话。
   */
  applyProxy: (url: string, npmMirror?: string) => Promise<{ ok: boolean; warning?: string }>;
  /**
   * 切换命令沙箱开关。
   *
   * 沙箱配置是 claude 的**进程启动参数**（`--settings` 的 sandbox 段），CLI 没有
   * 能改它的控制请求——所以这条**不像别的设置项那样只写盘**：它会按新配置把
   * 存活的会话全部重开（与改代理同一条路，后端 `restartAllSessions`）。
   * 不重开的话，界面上写着「关闭」而正在跑的那几条照样免审批执行命令，
   * 权限菜单也已经掉回原生那套档位——屏幕和进程说的相反。
   *
   * 二次确认在调用方（`CliSettings`），因为「有几个会话会被打断」只有界面知道。
   */
  applySandbox: (enabled: boolean) => Promise<{ ok: boolean; warning?: string }>;
  /**
   * 「改进程启动参数 → 后端把存活会话全部重开」这一类的共用后半段
   * （`applyProxy` / `applySandbox` 都走它）。
   */
  applyRestartAll: (path: string, body: unknown) => Promise<{ ok: boolean; warning?: string }>;

  loadClaudeStatus: () => Promise<void>;
  /** 查询 registry 最新版本；失败只写 claudeError。 */
  checkClaudeUpdate: () => Promise<ClaudeCheck | null>;
  /** 拉一次沙箱依赖状态（启动时、运行时页打开时）。失败静默：它只影响菜单档位。 */
  loadSandboxStatus: () => Promise<void>;
  /** 查 Debian 索引里 bubblewrap 的最新版本。 */
  checkSandboxUpdates: () => Promise<void>;
  /** 把托管的 bubblewrap 更新到最近一次检查到的版本；成功返回 true。 */
  updateSandbox: () => Promise<boolean>;
  /** 查一次托管运行时（Node.js / Python / 内置浏览器 / 内置 Office）；缺失或升级后未重装时挂横幅 + 首次提示。 */
  loadRuntimesStatus: () => Promise<void>;
  /** 用一份已拿到的语言运行时状态更新横幅（设置页的 store 用）。 */
  setRuntimesMissing: (st: RuntimesStatus) => void;
  /** 用一份已拿到的内置浏览器运行时状态更新横幅（设置页的 store 用）。 */
  setBrowserRuntimeStatus: (st: BrowserStatus) => void;
  /** 用一份已拿到的内置 Office 运行时状态更新横幅（设置页的 store 用）。 */
  setOfficeRuntimeStatus: (st: OfficeStatus) => void;
  /**
   * 拉一次某个工作区的技能清单（磁盘上的 `SKILL.md`），供 `/` 菜单在**没有 CLI 进程**
   * 时兜底。
   *
   * 结果按 cwd 存在 `diskSkills` 里：同一个工作区反复开新对话页不该反复打这个接口。
   * 失败静默（菜单只剩白名单那几条内置指令，与改造前一致），不占全局错误条——它是个锦上添花
   * 的数据源，坏了不影响对话。
   *
   * `force` 跳过缓存，留给「设置 → 技能」装删之后的显式刷新；目前没有调用方传它，
   * 缓存的实际失效点是**页面重载**。
   */
  loadDiskSkills: (cwd: string, force?: boolean) => Promise<void>;
  /** 安装托管 bwrap（同步接口）；成功返回 true。 */
  installSandbox: () => Promise<boolean>;
  /** 删除本应用托管的 bwrap（系统 PATH 里那份不动）；成功返回 true。 */
  removeSandbox: () => Promise<boolean>;
  installClaude: (version: string, source?: string) => Promise<boolean>;
  /** 取消正在进行的安装；没有任务时后端幂等返回当前状态。 */
  cancelClaudeInstall: () => Promise<boolean>;
  /**
   * 清掉最近一次安装任务的记录（部署页「清除下载记录」）。
   *
   * 只清终态：任务还在跑时后端回 409，前端如实报出来——清掉那条进度等于把
   * 一次仍在进行的下载在界面上抹掉，用户既看不到进度也点不到「取消安装」。
   */
  clearClaudeJob: () => Promise<boolean>;
  /** 删除一个已安装且未生效的版本。 */
  deleteClaudeVersion: (version: string) => Promise<boolean>;
  setClaudeActive: (version: string) => Promise<boolean>;
  setClaudeSource: (source: string) => Promise<boolean>;

  refreshSessions: () => Promise<void>;
  /**
   * 重建侧栏那份对话列表（`state.conversations`）。
   *
   * `includeSuperseded` 只给历史记录页用：它要看见「被 `/clear` 取代的旧历史」，
   * 否则误触一次 `/clear` 之后旧转录就再没有任何入口（磁盘上还好好的）。
   * **显式传参 = 切视图并记住；不传 = 沿用当前视图**——推送与重连都无参调用，
   * 历史页开着的时候不能因为它们把那几行抹掉。历史页卸载时传 `false` 切回侧栏视图。
   */
  refreshConversations: (includeSuperseded?: boolean) => Promise<void>;
  refreshWorkspaces: () => Promise<void>;
  addWorkspace: (path: string, open?: boolean) => Promise<boolean>;
  removeWorkspace: (path: string) => Promise<boolean>;
  renameWorkspace: (path: string, name: string) => Promise<boolean>;
  /**
   * 在指定工作区里新建一条对话（先切当前工作区，再创建；不打开旧对话）。
   *
   * `carryDraft` 只给**新对话页的工作区胶囊**传（对齐 DSH 的 `selectWorkspace`）：
   * 站在新对话页时把当前草稿（正文+引用+附件）带到目标工作区，覆盖目标原有的
   * 正文、合并附件。侧栏「+」新建不传——那是「换一个工作区开新对话」，不搬草稿。
   */
  startConversationIn: (path: string, opts?: { carryDraft?: boolean }) => Promise<void>;
  /** 在飞牛文件管理器里显示目录；失败走全局错误条。 */
  openWorkspaceInFiles: (path: string) => Promise<void>;
  browseDirs: (path: string, hidden: boolean) => Promise<FsPickListing>;
  /**
   * 探测应用用户能否直接读写该目录。能读写就不必再申请飞牛授权，
   * 只有 writable=false（ACL 还没授予）时才走 authorizeUserFile。
   */
  probeDir: (path: string) => Promise<FsAccess>;
  /**
   * 把一个目录登记成授权工作区（不切换当前工作区，也不开会话）。
   *
   * 先探测应用用户能不能直接写（能写就不申请），写不进去才请飞牛授予 ACL——
   * 与「添加授权目录」同一条路。返回 `"added"` 表示已登记；`"denied"` 表示没登记成，
   * 其中 `shown: true` 表示原因**已经由 `addWorkspace` 写进全局错误条**，调用方不要
   * 再提示一遍；否则 `reason` 是它该显示的那句话（飞牛授权被取消 / 宿主报错）。
   *
   * **两个入口共用这一份**：历史记录页点开别的目录里的对话、对话区那条
   * 「该目录未授权」的横幅。各写一套的话，「什么时候会弹飞牛授权页」迟早两边不一致。
   */
  authorizeWorkspace: (path: string) => Promise<{ state: "added" | "denied"; reason?: string; shown?: boolean }>;

  /** 在目录选择器里新建一层文件夹，返回新目录绝对路径；失败直接抛错给弹窗展示。 */
  mkdirDir: (parent: string, name: string) => Promise<string>;
  /** 读取飞牛里挑中的图片/PDF（后端只放行这两类），用于转成对话附件。 */
  readHostFile: (path: string) => Promise<HostFile>;
  /**
   * 输入框 `@` 补全：按查询串返回工作区内的候选路径。
   *
   * 查询串原样交给后端分模式（含 `/` 就列那一层目录，否则在工作区里模糊搜索）；
   * `signal` 让下一个按键到来时取消上一次请求，避免慢盘上的迟到响应盖掉新结果。
   */
  completePaths: (cwd: string, query: string, signal?: AbortSignal) => Promise<FsListing>;
  /**
   * 右侧栏「引用到对话」的请求（带单调递增 seq）。Composer 消费一次后清空；
   * 由 `requestMention` 写入、`consumeMentionRequest` 清除。
   */
  mentionRequest: { seq: number; path: string; kind: "file" | "dir" } | null;
  /** 请 Composer 把某个工作区路径以 `@…` 的形式插进输入框（绝对路径，由 Composer 折算）。 */
  requestMention: (path: string, kind: "file" | "dir") => void;
  consumeMentionRequest: () => void;
  /**
   * 「引用选中文本」的请求（带单调递增 seq）：对话区选中正文 → 浮出的「引用文本」
   * → Composer 把那段正文挂成输入卡里的一枚引用 chip。
   *
   * 与 `mentionRequest` 同一条路（seq 去重、消费方清空），只是内容是正文而不是路径。
   * 中间的组件（`ChatPane` → `Composer`）不必再传一层 prop：它不是业务数据，
   * 是一次一次性的编辑请求。
   */
  quoteRequest: { seq: number; text: string } | null;
  /** 请 Composer 把这段正文挂成引用 chip（发送时展开成 `> ` 引用块）。 */
  requestQuote: (text: string) => void;
  consumeQuoteRequest: () => void;
  /**
   * 「把对话滚到这一条」的请求（右侧栏轨迹面板 → 对话区，带单调递增 seq）。
   *
   * 只由 `requestScrollToItem` 写入，不消费、不清空：消费方是 `MessageList`，
   * 它按 seq 去重。清空反而会出事——子代理标签里那份 `MessageList` 也是同一个
   * store 的消费者，谁先挂载谁清掉，主对话就永远收不到这次跳转（「在右侧栏打开」
   * 那次踩过同一个坑，见 AGENTS 里 `openRequest` 的说明）。
   */
  scrollRequest: { seq: number; itemId: string } | null;
  /** 请对话区滚到某一条消息（item id）。 */
  requestScrollToItem: (itemId: string) => void;
  /**
   * 「把焦点放到输入框」的请求（快捷键 `Mod+Alt+E`，带单调递增 seq）。
   *
   * 与 `scrollRequest` 同一条规矩：**消费方不清空它**，只按 seq 去重。
   * 输入框只在对话区已挂载时存在，而这个请求可能在它挂载之前发出（快捷地从
   * 设置页切回来）；清空的话那一次请求就永远丢了，焦点留在原地。
   */
  focusRequest: number;
  /** 请 Composer 把焦点放到输入框（光标移到末尾）。 */
  requestFocusComposer: () => void;
  /**
   * 打开 `cwd` 下**最近一条**对话；`createIfEmpty=false` 时连一条对话都没有就保持
   * 空态（不新建）。只给「切到一个工作区，顺手接上它上次那条」用（`addWorkspace`、
   * `removeWorkspace`）。
   *
   * **不要在「新对话页上发首条消息」时用它**：那会把话投进工作区里最近的那条旧对话
   * （用户以为在开新对话，实际在旧上下文里接着说）。发送走 `createSession`。
   */
  ensureSession: (cwd?: string, createIfEmpty?: boolean) => Promise<SessionInfo | null>;
  /**
   * 进入一张新对话页（**不 spawn、不占会话槽位**）。
   *
   * 只把界面摆到「还没开始的新对话」：`activeId` 置空、记住这个意图（刷新后仍停在这儿）、
   * 收掉别处遗留的空壳。claude 进程与对话 id 都要等首条消息（`materializeNewChat`）。
   *
   * `mode` 是会话模式（standard / minimal）：它是 `--bare` 启动参数，所以在落地那一刻
   * 才用到——这里只用来决定「要不要复用一条模式不符的空壳」。
   * 不传则用新对话页上临时选的那一档（`newChatMode`），再没有才用本机默认。
   */
  createSession: (cwd?: string, mode?: SessionMode) => Promise<void>;
  /**
   * 把「草稿态新对话页」变成一条真正的会话：**发第一条消息时**调用。
   *
   * 五个进程启动参数在这一刻才定下来（cwd / 模式取当前状态，模型 / 提供商 / 推理档位 /
   * 权限档位早已写进全局设置），所以在这之前改选择器都不需要重启进程。
   * 已经在一条会话上时直接返回它的 id（幂等）。
   */
  materializeNewChat: () => Promise<string | null>;
  /**
   * 打开一条既有对话：**只回放历史，不起进程**。
   *
   * 历史是磁盘上的 jsonl，跟子进程无关。打开一条对话是「看」不是「跑」——进来看
   * 历史不该凭空 spawn 一个 176MB 的常驻进程（切十次对话就是十个），也不该把
   * 一条在别的设备上跑着的对话在本机再拉一份。进程只在两种时机起：
   * ① 用户真的发消息（`sendPrompt` → `startSession`）；② 侧栏菜单里显式的「重开」。
   *
   * 例外是**进程已经在跑**（`sessions` 里有它，别的设备刚起过 / 本机没关过）：
   * 那时接上 WS，界面才能看到这一轮的实时流。
   *
   * `onHistory` 在「转录已经铺进消息流」时调用一次，历史记录页借此收起自己。
   */
  openConversation: (id: string, force?: boolean, onHistory?: () => void) => Promise<boolean>;
  /**
   * 往前再要一页历史（分页的「加载更早」）。
   *
   * 与 `MessageList` 原来的「就地展开更多条」不同：那个只是把已经下载好的 items
   * 多显示几十条，**一条新数据都不拉**。分页之后转录只下了尾部几轮，更早的内容
   * 根本不在浏览器里，必须回后端要。
   *
   * 返回装上几条；0 表示没有更早的了（后端回空页或者游标已经到 0）。
   */
  loadOlderPage: (id: string) => Promise<number>;
  /**
   * 按对话 id 把 claude 进程拉起来并接上 WS（**发送消息时**才调用）。
   *
   * 返回 true 表示连接可用（可以往 stdin 写）；false 表示起不来，原因已经落在
   * `blocked`（目录未授权，带入口的黄条）或全局错误条里。
   *
   * `mode` 只给「空对话首次起进程」用：新对话页上选的那一档还没落到任何地方
   * （没有进程、没有记录），必须在 spawn 这一刻带下去。已有内容的对话不传，
   * 沿用 `conv.mode`（后端也是记录优先）。
   *
   * 进程已经在跑时直接返回 true（幂等）：`openConversation` 之后紧接着发送是常态，
   * 那条路径不该再发一次 `POST /api/session`。
   */
  startSession: (id: string, mode?: SessionMode, permissionMode?: string) => Promise<boolean>;
  renameConversation: (id: string, title: string) => Promise<boolean>;
  /**
   * 归档 / 取消归档。
   *
   * `force` 只在「确认过要打断正在跑的工作」之后传：不带它时后端对一条还有活的
   * 对话回 409（`conversation/active`），这里会按 `askConfirm` 问一句再带 `force`
   * 重发。调用方（侧栏 / 历史记录页）因此不需要各自记得先确认。
   */
  archiveConversation: (id: string, archived: boolean, force?: boolean) => Promise<boolean>;
  /**
   * 给一条对话**续保留期**：把转录文件的 mtime 推到现在，倒计时按**当前保留期**
   * 从头再走一遍（180 天档就再有 180 天，不是「+30 天」）。
   *
   * 为什么动文件而不是在应用里记一个「延到某天」：claude 的清理 sweep 只认转录的
   * **文件 mtime**（见坑库 persistence-replay 4.4.2），应用侧多存一个到期时间只是
   * 一块没有执法者的牌子——sweep 该删还是删。所以续期就是 `os.Chtimes`。
   *
   * 没有转录的条目（新建的空对话 / 已被 claude 清掉的空壳）后端回 404：它们没有
   * 可续期的文件，这里返回 false，让调用方提示原因。
   */
  extendConversation: (id: string) => Promise<boolean>;
  pinConversation: (id: string, pinned: boolean) => Promise<boolean>;
  /**
   * 从一条对话复制出新会话并打开它。
   *
   * @param title 列表里显示的「原名（N）」（见 lib/forkTitle）。
   * @param atSeq 转录行号（`Item.row`）；给了就只复制到那一行（含），
   *   省略 / 0 表示复制整份。
   */
  forkConversation: (id: string, title?: string, atSeq?: number) => Promise<boolean>;
  /**
   * 删除一条对话。
   *
   * `skipRefresh` 只给批量删除用：逐条刷新会让 `/api/conversations` 被调 N 次，
   * 后端每删一份转录都要整份回写摘要缓存（400 条约 177 KB/次）。批量路径由
   * `deleteConversations` 在循环结束后统一刷一次。
   */
  deleteConversation: (id: string, opts?: { skipRefresh?: boolean }) => Promise<boolean>;
  /**
   * 批量删除（历史记录页的多选）。逐条串行走 `deleteConversation`，
   * 返回成功删除的条数；失败的留在列表里。
   */
  deleteConversations: (ids: string[]) => Promise<number>;
  closeSession: (id: string) => Promise<void>;
  /** 让切换后的推理等级对已在跑的会话生效（必要时按同一 id 重开进程）。 */
  applyEffortChange: (id: string, effort: string) => Promise<void>;
  /** 关掉进程再按同一 id `--resume` 拉起来，上下文留在转录里。 */
  restartSession: (id: string, mode?: SessionMode) => Promise<boolean>;
  setActive: (id: string | null) => void;
  /**
   * 当前打开的那条对话在**别处**被归档 / 删除了：断开、清桶、换落点、说一句话。
   *
   * 只由 `refreshConversations` 在检测到那条转移时调用（判据见
   * `lib/liveReconcile.activeConversationFate`）——它不是用户动作，不该被别处调用。
   */
  handleActiveFate: (id: string, kind: "archived" | "deleted") => void;
  /** 回到「还没开始的新对话页」（`activeId` 置空，并记住这个意图供刷新后恢复）。 */
  openNewChatDraft: () => void;
  connect: (id: string) => void;
  disconnect: (id: string) => void;

  sendPrompt: (
    text: string,
    attachments?: WireAttachment[],
    attachmentLabel?: string,
    opts?: { priority?: "now"; sessionId?: string },
  ) => Promise<boolean>;
  /**
   * 只入队，不立刻写给 claude。回合进行中按 Enter 走这里；空闲时 Enter 语义不变
   * （入队后立刻发队首）。返回 false 表示没入队（满了 / 没有活动对话）。
   */
  enqueuePrompt: (text: string, attachments?: WireAttachment[], attachmentLabel?: string) => boolean;
  /** 从待发送里删掉一条。 */
  dropQueued: (id: string) => void;
  /** 改一条待发送的正文/附件（位置不变）；正文与附件都空等于删掉它。 */
  editQueued: (id: string, text: string, attachments?: WireAttachment[]) => void;
  /**
   * 标记「正在编辑哪一条待发送」。命中的那条在队首时按住自动发送——
   * 否则用户改到一半，这一轮结束就会把**旧文本**发出去、改动一起丢了。
   */
  setEditingQueued: (id: string | null) => void;
  /** 立刻把一条待发送消息写进 stdin（回合进行中就是插话）。失败放回队首。 */
  steerQueued: (id: string) => Promise<boolean>;
  /**
   * 把队首发出去。**只由「这一轮结束」的 result 事件触发**（见 applyEvent）：
   * 切对话、重连、状态变 ready 都不自动发——那会把「被中断后暂停的队列」偷偷放出去。
   */
  loadQueued: (sid: string) => Promise<void>;
  clearQueued: (sid: string) => Promise<boolean>;
  interrupt: () => void;
  setPermissionMode: (mode: string) => void;
  /**
   * 切换权限档位并**重开当前这条会话**，让沙箱那一半跟着换。
   *
   * 为什么要重启：沙箱配置（`sandbox.filesystem.denyWrite` / `allowUnsandboxedCommands`）
   * 是 claude 的**进程启动参数**（`--settings`），CLI 没有改它的控制请求。运行中
   * `set_permission_mode` 只改得了「Write/Edit 这类工具按哪一档判」——实测以
   * acceptEdits+沙箱启动、中途切 dontAsk，工作区内 Bash 写文件照样成功。
   * 也就是说只切档不重启，界面写着「仅查看」而进程仍能写，比少一个功能更糟。
   *
   * **只重开当前这条**，不是所有在跑的会话：档位是逐对话的（`conversations.json`
   * 的 `permission_mode`），在 A 里切档不该把 B 里正在跑的一轮打断；别的对话下次
   * 被拉起时按它自己记录的档位起，本来就各是各的。
   */
  switchPermissionModeAndRestart: (mode: string) => Promise<void>;
  /** 在右侧栏打开某个子代理的对话。 */
  showSubagent: (agentId: string, label: string) => void;
  /** 右侧栏消费掉「查看子代理对话」请求后清空它（见 subagentView 注释）。 */
  clearSubagentView: () => void;
  /** 停止一个后台任务（子代理 / 后台命令）。 */
  stopTask: (taskId: string) => Promise<void>;
  replyPermission: (
    req: PermissionPayload,
    allow: boolean,
    updatedInput?: unknown,
    updatedPermissions?: unknown,
    message?: string,
  ) => void;

  applyEvent: (sid: string, ev: WireEvent) => void;
  clearError: () => void;
  /** 弹一条轻提示（覆盖上一条并重新计时）。 */
  showToast: (text: string, opts?: { aboveModal?: boolean }) => void;
  clearToast: () => void;
  /**
   * 快捷键速查面板开着没有。
   *
   * 放 store 而不是 `AppShell` 的局部 state：设置 → 通用那一行也要能打开它，
   * 而设置抽屉是懒加载的一整棵子树，把开关当成 prop 一路传下去只为叫出一个
   * 全局面板并不划算。**不落盘**（`ccweb-*` 里没有它）：这是个瞬时视图，
   * 刷新之后重新按 `Mod+/` 就够了。
   */
  shortcutsOpen: boolean;
  setShortcutsOpen: (open: boolean) => void;
}

/** zustand set 的类型（与 create<AppState>() 注入的 set 兼容）。 */
export type StoreSet = (partial: Partial<AppState> | ((state: AppState) => Partial<AppState>)) => void;
