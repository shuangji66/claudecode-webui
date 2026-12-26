# 运行时注册制与自定义运行时

> 从根 AGENTS.md「踩过的坑」拆出。这里覆盖「设置 → 运行时」两分区注册制门面与自定义运行时 MCP。

## 运行时注册制门面（内置托管 / 自定义添加）

- **统一发生在门面层，不动底层安装器**：Node/Python/库（`runtimebin`）、bubblewrap（`sandboxbin`）、
  浏览器（`browserbin`）、Office 引擎与字体（`officebin`）各有验证过的下载器与后台任务状态机，**不要合并底层 Manager**。
  统一适配在 `internal/runtimereg`（九项：`sandbox / node / python / libs / browser / office / fonts / gh / glab`），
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
