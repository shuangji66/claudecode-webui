# 运行时注册制与自定义运行时

> 从根 AGENTS.md「踩过的坑」拆出。这里覆盖「设置 → 运行时」两分区注册制门面与自定义运行时 MCP。

## 运行时注册制门面（内置托管 / 自定义添加）

- **统一发生在门面层，不动底层安装器**：Node/Python/库（`runtimebin`）、bubblewrap（`sandboxbin`）、
  浏览器（`browserbin`）、Office 引擎与字体（`officebin`）各有验证过的下载器与后台任务状态机，**不要合并底层 Manager**。
  统一适配在 `internal/runtimereg`（十一项：`sandbox / node / python / libs / browser / office / fonts / gh / glab / lark-cli / dws / wecom-cli`），
  HTTP 门面在 `internal/gateway/runtimes_registry_api.go`。
- **旧接口不能删**：`/api/browser`、`/api/office`、`/api/runtimes`、`/api/sandbox` 仍被 MCP 页状态卡
  （`BrowserSettings` / `OfficeSettings` 读 kernels / backend / venv）和首屏横幅读。运行时页改走
  `/api/runtimes/registry` 与 `/api/runtimes/builtin/{action}` 后，新增内置运行时要**三处同步**：
  `runtimereg` 的 `order` + `item/Install/...` switch，以及前端 `RuntimesSettings.BUILTIN_REGISTRY` 描述符。
  能力差异靠后端 `can_cancel / can_update / can_check / can_prune / can_remove` 表达：`libs` 无独立更新线、
  `sandbox` 同步安装无取消；Office 引擎与中文字体**共用 Office 任务锁**，前端按 `job.running` 互斥。
- **删除内置运行时的收尾副作用必须保留**（旧 handler 与门面共用同一份逻辑，别抄丢）：
  - 删 Office 引擎：除 `Office.Remove()` 外还要**清 `OfficePreview` 缓存**并跑 `EnsureOfficeMCP()` 摘掉服务；
  - 删 Node / Python / Python 库：也要跑 `EnsureOfficeMCP()`（Node 没了引擎同样起不来）；
  - 删托管 bubblewrap：前端在确认删除后若沙箱开关仍开着，走 `applySandbox(false)` 关沙箱并**重开存活会话**
    （沙箱是进程启动参数，不重开的话下一条 Bash 因缺 bwrap 直接失败）。
- **页级「检查更新」只查已安装项**：后端 `CheckOne`/`CheckAll` 对未安装的内置项直接跳过（不请求网络、不写 `check_error`；
  node / python 在 `runtimebin` 里各查各的通道，不互相顺带触发）；前端行上也不展示未安装项残留的 `check_error`，
  汇总 toast 只统计 `installed && can_check` 的项，且走 `useSettingsNotice` 落在设置内容区顶部
  （全局 `showToast` 的 `z-[46]` 会被设置弹窗 `z-50` 压住）。gh / glab 标题带「（可选）」标记。
- **页面分三个页签**（形态同插件页 / MCP 页：`role="tablist"` + 底部细线）：基础运行时
  （`sandbox / node / python / libs / browser / office / fonts`）在「内置托管」，可选 CLI
  （`gh / glab / lark-cli / dws / wecom-cli`，描述符带 `optional: true`）在「内置可选」，
  自定义运行时在「自定义添加」。默认停在第一个页签；页签标签带数量。
  中文字体紧跟 Office 引擎（两者共用 Office 任务锁，摆在一起）。新增内置项时在描述符上决定
  `optional` 标记即可，不要在页面里按 id 硬编码分组。
  **「检查更新」挂在 `SettingsPage` 的 `status`（页头右端）**，不再挂在某个分区的标题上——
  它 `checkAll` 查的是全部内置项，包括可选页签里的那五项。
- 跨设备刷新走系统通道 `runtimes.changed`（只发不带载荷的通知，收到重拉 `/api/runtimes/registry`），
  前端处理在 `useAppStore.applyEvent` → `useRuntimeRegistryStore.load()`。

## 自定义运行时：模型备货 + 审批注册，面板只展示与删除

- **下载绝不放在主进程**：模型用 Bash 下载、解压、`npm install` / `uv pip install`（都在 claude 命令沙箱与权限审批里跑），
  备货到暂存目录（如 `/tmp/ccweb-rt-<name>/payload`），再调 `runtime_register` 落位。**不要给主进程加「帮模型下载」接口**。
- **`runtime_register` 绝不预放行**（不进 `gateway.ccwebAllowedTools`）：它会往数据目录写可执行文件并改变后续会话 PATH，
  必须走 `can_use_tool` 审批卡让用户看到来源、版本与 bin 名。`runtime_list` 只读，预放行。
  `EnsureCcwebMCP` 给子进程注入了 `CCWEB_ADMIN_SOCK` / `CCWEB_AUTH_TOKEN` / `CCWEB_BASEURL` 与 `CCWEB_RUNTIME_DIR`，
  内部 RPC（`/api/internal/runtimes/list|register`）**只接受 `authz.ChannelUnix`**（同时挂 `s.authed`），TCP 通道一律 403。
- **模型备货规范（写在 `runtimeRegisterHint` 里，改了要同步这两处口径）**：
  - 不要直接写 ccweb 运行时目录（Bash 沙箱里它是只读的）；npm/uv 缓存要重定向到 `/tmp`（HOME 只读）；
  - npm / pypi 用托管 Node 的 npm 与托管 uv，钉精确版本，pypi 装在**自己的 venv** 里，绝不污染 `office-venv`；
  - staging 里先验证能跑再注册。`runtime_register` 只复制 `staging_dir` 到 `custom/<name>/<version>/`，
    **绝不删除模型传来的 staging 目录**（万一模型误传工作区目录，删了就不可逆）。
- **两条结构不变量（`internal/customruntime`）**：
  - 复制后必须**重写 shebang** 中指向 staging 的旧路径（venv 的 `bin/<cmd>` 首行写死 staging python 绝对路径，不改就废）；
    跨文件系统不要直接 `os.Rename(staging, dst)`（EXDEV 且会搬走源目录），先复制到同盘 `.staging-*` 再 rename 就位。
  - 只把声明的 `bins` 软链到 `custom/bin`（整目录临时构建后原子替换软链目录），**绝不把整个目录塞进 PATH**；
    `custom/bin` 加进 `SetExtraPathDirs` 时**排在托管 node / python 之后**，且 `node/npm/python3/pip/uv/bwrap` 等底座命令名在保留黑名单里。
- **当前会话 PATH 不会热更新**：`SetExtraPathDirs` 只在 spawn 时算一次，所以 `runtime_register` 回包里必须给
  命令的绝对路径，并要求模型本轮用绝对路径执行（新会话起才直接敲命令名）。
- **面板自定义区只有「删除」按钮**：安装、重装、更新全部由模型再次调 `runtime_register` 处理（同名新版本自动切软链并清旧版本目录；
  同版本需 `force=true`）。界面必须展示 `description`（模型必填）、来源、命令名与「文件缺失」警告，别按扩展名或目录猜用途。

## runtime_list / runtime_register 的专属卡片与审批渲染

- **两张工具卡**：`RuntimeCards.tsx`（`ToolCardHost` 按全名 `mcp__ccweb__runtime_list` / `runtime_register` 注册），
  解析在 `lib/runtimeTools.ts`（纯函数）。改 `mcpruntime.go` 回包文案格式时 `parseRuntimeRegisterResult` 正则要同步，
  但它有兜底（解析失败退回原文，绝不会渲染空白）。
- **审批卡正文**：`describeToolInput` 按入参形状渲染，`runtime_register` 的 `bins` 嵌套数组默认会摊成一大块 JSON；
  已加专属分支 `describeRuntimeRegisterInput`（靠 `opts.toolName` 识别，只在确实是这个工具时启用）。
  `PermissionPanel`（审批卡）与 `GenericCard`（兜底工具卡）都要传 `toolName: item.name`，标题里 CLI 的
  `display_name`（`Runtime Register`）在 `PermissionPanel` 里用 `runtimePermissionTitle` 换成中文友好名。

## 厂商连接器 CLI（lark-cli / dws）托管与登录

- **能走 npm 就优先 npm（npmmirror）**：`lark-cli` 的原生二进制走 npmmirror 二进制镜像
  `/-/binary/lark-cli/v<ver>/<asset>` 并拿同镜像 `checksums.txt` 校验；`dws` 直接解官方 npm
  平台包 `dingtalk-workspace-cli-linux-<arch>` 内嵌的 tar.gz（核包内 `assets/checksums.txt`），
  子指南解自 npm 包 `dingtalk-workspace-cli-skills` 的 `dws-skills.zip`（`multi/` 前缀去掉落盘）。
  **绝不跑 dws 的 npm postinstall / install.js**——它会往 HOME 下几十个 Agent 目录写技能。
- **不钉死版本**：面板点「安装 / 重新安装」走 `StartInstall("")` → 后台任务现查 registry `latest`
  下载安装；下载前必须用 npm `dist.integrity`（sha512）或 `checksums.txt` 校验，只有连校验清单
  都拉不到时才回退 `defaultRelease` 里的已知摘要。不要改回「装 defaultRelease.version」。
- **登录用无头/设备流，绝不走 loopback 或 MCP DCR**：lark 关联应用 `config init --new`（stderr 抓
  `*.feishu.cn` / `*.larksuite.com` 链接）+ 登录 `auth login --json`（stdout 逐行 JSON 事件
  `device_authorization` → `verification_uri_complete`）；dws 登录 `auth login --device --no-browser`
  （链接在 stderr，域名必须 `login.dingtalk.com`）。dws 默认 `auth login` 起 `127.0.0.1` 回调，
  NAS 跨设备必挂；`auth status` 必须带 `--readonly`（否则抢锁写盘被拦会误报未登录）。
- **凭据目录三方一致 + 沙箱写白名单**：`SharedConfigEnv()` 注入会话与面板子进程同一份目录
  （`LARKSUITE_CLI_CONFIG_DIR` / `LARKSUITE_CLI_DATA_DIR`、`DWS_CONFIG_DIR` / `DWS_KEYCHAIN_DIR`，
  都在 `<data>/clitool/config/<tool>/` 下），同时通过 `manager.SetExtraSandboxWriteDirs` 把这些
  **具体子目录**（不是整个 HOME / ClaudeHome）加进「工作区内修改」沙箱的 `AllowWrite`，
  让 token 刷新能落盘。凭据存文件加密 keychain（实测 lark 落 `<DATA_DIR>/master.key` 与 `*.enc`）。
- **入口技能由 `internal/connectorcli.SyncSkills` 维护**：装在 `<ClaudeHome>/.claude/skills/lark-cli`
  与 `dws` 下，写入标记文件 `.ccweb-managed`；卸载只删带该标记的目录，绝不删用户手建的同名技能。
  lark 子指南用 `<绝对路径> skills read <name>` 读；dws 子指南目录通过 `SetAddDirs` 加 `--add-dir`。
  运行中的会话不会热更新 PATH/沙箱参数，技能里写的是**绝对路径**因此不受影响。
- **入口分工**：运行时页只管 CLI 二进制的安装/更新/删除（行内不放账号状态、不放跳转提示）；账号关联与登录授权在
  **MCP 页「官方连接器」折叠块顶部**（`ConnectorCLIAuthRow`），复用设备流/扫码授权，不依赖活跃会话。
- **托管技能只读且用稳定软链路径**：`lark-cli` / `dws` 入口 SKILL.md 带 `.ccweb-managed` 标记，通用 `skills.Save` / `skills.Delete`
  对它返回 `ErrReadOnly`（连接器后台用 `WriteManaged` / `RemoveManaged` 写删），且技能里写 `<root>/current/...`
  软链路径——**升级切版本只改 `current` 软链，已安装的旧会话技能路径绝不会因 `pruneOld` 删旧版本而失效**。
  飞书 `skills list` 由后台异步预取写入索引（不在 HTTP 请求里同步 spawn 阻塞接口）；dws 在 staging 自检时预跑一次
  只读 `auth status` 把 `.so` 相邻运行时库释放到版本目录，避免沙箱内只读目录写失败。账号状态首查异步返回 `checking`，
  前端轮询必须有 15s 上限并提供「刷新状态」按钮。

## 企业微信 CLI（wecom-cli）补充约定

- **二进制从 npm 平台包解原生 ELF，不经 node wrapper**：`@wecom/cli-linux-<arch>` 里直接有 `bin/wecom-cli`
  （Rust 单二进制），用它而不是主包的 `bin/wecom.js`（后者依赖托管 node 且多一层 spawn）。
- **凭据隔离**：`credentials.enc` 与本地兜底密钥 `.encryption_key` 都落在 `WECOM_CLI_CONFIG_DIR` 下
  （源码 `auth/store.rs` 与 `auth/crypto/keystore.rs` 均走 `default_home_dir()`），宿主无 secret-service
  keyring 时会自动降级为文件密钥，NAS 可用。`WECOM_CLI_ACCESS_TOKEN` 从继承环境里剥掉防串号。
- **扫码授权前端直接用链接画 SVG 二维码（不落盘 PNG）**：`wecom-cli auth init --noninteractive --no-browser`
  （**绝不加 `--output-qrcode`**：加的话 CLI 会调用 `wecom-fs` 写文件，放到凭据目录会被它的路径 deny 规则以
  `893006` 拒绝并在 0.02s 内秒退，错误 JSON 打在 stdout！）。不传该参数时 stdout 干净输出一行
  `https://work.weixin.qq.com/...` 链接（域名白名单只放行 `work.weixin.qq.com`），前端复用 BOT 扫码弹窗同一套
  `lib/qr.ts` 的 `qrSvg(auth_url)` 在浏览器端直接画 SVG 二维码（与 BotScanBindDialog 同源）。换机器人 = 重扫。
  **注意 `wecom-cli` 的错误 JSON（如 PermissionError 893006）打在 stdout 而非 stderr**，失败诊断解析 stdout 也要看。
- **退出登录是清本地凭据文件**：wecom-cli 没有 `auth logout`（官方也未提供服务端撤销接口），`sign_out` 只删
  `WECOM_CLI_CONFIG_DIR` 下的 `credentials.enc` / `bot.enc` / `token.enc`，并在界面明确告知服务端机器人未被删除。
- **子指南技能不在 npm 里**：官方仓库 `WecomTeam/wecom-cli` 固定 commit tarball（`codeload.github.com`）下载，
  必须核 `wecomSkillsArchiveSHA256` 并拒绝含 `..` 段的路径；`errcode 853004` 在技能里明确指引为「token 刷新写盘失败」
  而非授权失效，指引模型申请越沙箱重试而不是让用户反复重扫。

## 连接器只读 Bash 预放行与手动凭据约定

- **CLI 只读命令预放行必须同时满足三道闸**：① 沙箱总开关开启且托管 bwrap 可用；② 会话权限档位是「工作区内修改」（`workspaceEdit`）；
  ③ 该 CLI **已经安装**（未安装不生成规则）。规则只放查询类子命令（`auth show/status`、`skills read/list`、查询列表/详情等），
  绝不放 `send/create/update/delete/cancel/import` 等写命令。**沙箱一关立即返回空列表**，不留「无沙箱免审批」。
- **规则经 `--allowedTools` 下发，且格式必须是 `Bash(<绝对路径> <子命令前缀>:*)`**：Claude Code 2.1.358 实测——
  `settings.permissions.allow` 数组里的带空格 Bash 规则**不生效**（仍弹 can_use_tool），`Bash(cmd:*)`（整个二进制全放行）
  才过宽（会把 send/delete 等写子命令一起放掉）；`Bash(bin auth show:*)` 实测生效免审批，而缺冒号的 `Bash(bin auth show*)` 不生效。
  千万别写成 `Bash(<bin>:*)` 一刀切放行整个二进制（那等于把发消息/删文档也免审批了）。
- **AddDirs 同时放行软链目录与真实解析目录**：`StableSkillsDir()`（`current/skills`）与 `StableSkillsDirReal()`
  （解析软链后的 `versions/<ver>/skills`）都加进 `--add-dir`，避免 CLI 内部按 realpath 比对时只认其中一个；
  技能模板里写给模型 Read 的路径用 `StableSkillsDirReal()`。
- **企业微信子指南冲突覆盖写在入口 SKILL.md**：明确声明优先于 `wecomcli-shared` 的三条默认步骤（绝不跑 `npm install -g`、
  命令用绝对路径、授权检查用 `auth show --status`、扫码去面板），并写清 `python3` 脚本单条命令执行与第三方库不往全局 pip 装的规则。
- **Bot ID / Secret 手动导入（`/api/connector-cli/wecom/manual`）**：走 `wecom-cli auth init --bot-id ... --secret ...`（隐藏参数、
  非 tty stderr 下自动走非交互 `init_with_bot`），入参字符白名单 + 45s 超时，与扫码流程共用 `flows[ToolWeCom]` 互斥槽；
  **任何失败回包必须先把 secret 从 stderr 文本中替换掉再返回前端**，前端成功后清空 Secret 输入框。
- **`doctor` 自检（`/api/connector-cli/wecom/doctor`）**：跑 `doctor --phase env,fs,crypto,net,output --max-mb 1 --out <临时文件>`，
  只返回 `{id, group, status, detail}`，其中 PASS 固定写「正常」、非 PASS 的 detail 用正则把绝对路径脱敏为 `<路径>` 并限长 140 字。
