# 架构与功能说明

> 根 `AGENTS.md` 只放摘要与不可破坏的约定，本文件展开功能总览与分层架构。

## 1. 这是什么

把本地 `claude` CLI 包装成可视化 Web 控制台：

- **单 Go 二进制**，前端产物用 `go:embed` 打进去；
- **两条入口**：unix socket（前置网关注入 baseurl 前缀反代，本机可信）与直连 TCP 端口
  （默认关闭，开启后端口 3141、根路径、不注入 baseurl，须用访问密码登录）。开关、端口、密码在
  「设置 → 访问」里配，密码只存 PBKDF2 摘要；unix socket 入口不校验该密码；
- 后端**常驻 claude 子进程**，通过 `--input-format stream-json --output-format stream-json`
  双向 NDJSON 通信；
- 主对话区**不做终端模拟**，全部结构化渲染：消息流、thinking、工具卡片、diff、审批面板。
  一轮里**最终回答前有一条主题色分隔线**（`lib/process.replyDividerIds`）：只画最后一段、
  且仅当它与前面过程（思考/工具）跨过且轮次已结束（`TurnSpan.finished`）时画；只有一段正文、
  未跨过过程、收起态只剩一段或回合未结束时都不画。展开收起与隐藏共用 `lib/process.collapsedTurns`；
- **右侧栏**（桌面停靠 / 移动端浮层）是标签页：工作区文件、Git、执行轨迹（开启时间线时还有
  「时间线」）、新建终端、浏览器，以及模型打开的持久终端、文件预览与「本轮改动」审阅。
  标签可拖动换顺序，宽度按工作区记在本机；桌面可全屏与分两栏，移动端抽屉不提供这两项。
  文件页顶部显示完整工作区路径（宽度不够从开头省略），带 300ms 防抖的文件名搜索；
  终端跑在服务端托管的 Linux PTY 上，`xterm.js` 只做渲染；
- **授权目录 = 工作区**，持久化在 `workspaces.json`；对话列表来自 claude 转录 +
  `conversations.json` 元数据，首屏只恢复 `ccweb-active-session` 里上次打开的未归档对话（打开只回放转录、不起进程）；
- **左侧栏工作区行**只有图标 + 名字（文件夹开/合两张图，悬停/键盘聚焦换方向箭头，当前组图标带
  主题色）；一个工作区的会话超过 5 条只露前 5 条，其余折成「展开其余 N 个会话」
  （`sidebarView.SESSION_GROUP_LIMIT`，搜索时全露）；
- **设置页**分「通用 / CLI / 目录 / 附件 / 加速 / 部署 / 运行时 / 访问 / 关于」：
  - **通用**：主题、语言、字号、会话标题节奏、过程展示、思考翻译、繁忙发送行为与计时行文案；
  - **CLI**：默认会话模式 → 默认权限（沙箱开关各存一份）与命令沙箱开关（相邻两行，档位集合跟沙箱走）
    → 常驻会话数（默认 8，6–12，步进 2）→ 空闲回收（分钟）→ 转录保留期 / 自动审查 / 提交署名 /
    子代理限制（并发默认 10、递归深度默认 1）→ 免审批命令前缀（沙箱关掉时整份失效，见
    [坑库 sandbox](pitfalls/sandbox.md)）。页头必须写明「默认会话模式、默认权限与子代理等只作用于新建会话」；
  - **附件**：服务端附件字节的查看与清理；**目录**：飞牛已授权目录的查看/撤销；
  - **加速**：HTTP 代理 + npm 镜像源（进程启动环境变量，保存走 `POST /api/settings/proxy` 重开全部会话）；
  - **部署**：claude 版本的下载源 / 安装 / 切换；**运行时**：注册制三分页（与插件页同形态的页签）——
    **内置托管**（基础：bubblewrap（沙箱）、Node.js、Python、Python 库、内置浏览器、Office 引擎、中文字体）、
    **内置可选**（gh / glab / lark-cli / dws / wecom-cli）、**自定义添加**（只展示并删除模型注册的
    第三方命令行工具），共十二项内置项统一走 `/api/runtimes/registry` 门面（见 [坑库 runtimes](pitfalls/runtimes.md)）；
  - **访问**：TCP 端口开关、端口、访问密码与登录有效期（12–72 小时、默认 24，会话落盘重启不掉登录）；
- **左侧栏功能区**是整页视图（模型 / 插件 / MCP / BOT / 技能中心 / 代码评审 / 自动化任务 / 用量 /
  历史记录）：打开后接管左侧栏以外的区域，再点一次回到对话；插件 / 技能中心 / 自动化任务 / 用量 /
  代码评审默认收进「更多」。图钉切换固定状态，只缓存浏览器（`ccweb-sidebar-feature-hidden`）。
  **模型页不放在设置抽屉里**，每个提供商的推理强度/图片能力/上下文窗口/最大输出/子代理模型都在模型页配；
- **侧栏底部只有「设置」**（需要时加更新提示 / 退出登录），不显示对话连接状态（进程状态由会话行的
  `StateDot` 表达），前端禁止呼吸灯 / 无限 pulse 动画；
- **会话模式（标准 / 极简 / 聊天）是进程启动参数，对话一开始就固定**：新对话页工作区选择器右侧
  的胶囊（`ModePicker`）写 `store.newChatMode`（只管这一次，新建结束复位 `null`）；设置 → CLI
  的「默认会话模式」只写本机偏好（`ccweb-session-mode`），两者互不覆盖。模式随 `POST /api/session
  {mode}` 落进 `conversations.json`；恢复 / 重启一律读 `Server.conversationMode` 的记录值。
  极简模式 = `--bare`，聊天模式只连内置联网搜索，详见 [坑库 session-modes](pitfalls/session-modes.md)。
  复用同工作区空壳时若模式不一致，收掉旧空壳按目标模式新建，不静默忽略用户所选档位；
- **输入框 `+`** 是添加菜单（本地文件/图片、从飞牛选择、`/` 指令）；输入 `@` 打开工作区文件引用
  （见 [坑库 mention-tasks](pitfalls/mention-tasks.md)），图片气泡内可点开大图。模型与推理等级是
  两级菜单（按提供商分组，档位为「默认 + 模型声明的档位」）。**模型 / 提供商 / 推理档位都是逐对话的**：
  切档位（`--effort` 无控制请求）或跨提供商切模型按同一 id 重开进程，先 `askConfirm` 确认中断当前轮，
  不做延迟重开。只改本条对话的 `conversations.json` 记录（同时顺手更新全局 `selected` 作为下一
  张新对话页默认值）；重开已有对话（resume / 空闲回收 / 改代理 / 定时投递 / 分叉）一律读记录里的
  `manager.ModelRef`，**不读全局 `selected`**（仅新建与记录里无模型的老对话用全局）。
  空对话没有转录时由后端 `StartFresh` 用同一 UUID `--session-id` 新建；后端无启动预热
  （`CCWEB_AUTO_START` 已删，重启不拉起任何对话）；
- 品牌图标统一用 `frontend/src/assets/claude-code.svg`（侧栏、TokenGate 的 `BrandMark`、
  `index.html` favicon 共用同一份）。

部署约定：**只部署 `ccweb` 本身**。`claude` 不随包分发、不回退 PATH、也不接受环境变量覆盖：
只能由「设置 → 部署」从 npm 平台包按版本下载到
`CCWEB_DATA_DIR/claude/versions/<版本>/claude`，面板里切换生效版本。

## 2. 分层架构

```
浏览器 (React)
   │  WebSocket /ws?id=<session>
   ▼
gateway（unix socket，网关前缀 baseurl；TCP 端口 3141，根路径）
   │  订阅/广播
   ▼
hub ── manager ── session ── process ── claude (NDJSON)
                                         │
                     history ← ~/.claude/projects/**/*.jsonl

右侧栏：gateway ── fsapi（文件树/预览）
                 ── gitctl（系统 git CLI）
                 ── terminal（PTY + /ws/terminal）

对话：gateway ── conversation（conversations.json）
              ── history（claude jsonl 摘要 + transcript 回放）
              ── manager.ResumeWithModel（--resume <uuid>）
                          │ 空对话没有转录时走 StartFreshWithModel（同一个 UUID）
                          ▼ 去重在 createOnce 的 "id:"+id 键上
```

分层职责（**不要跨层调用**）：

| 层 | 可以依赖 | 禁止 |
|---|---|---|
| `gateway` | manager 接口、history、project、workspace、authz、hub、fsapi、gitctl、terminal | 直接操作 `exec.Cmd`、直接读 claude 输出 |
| `fsapi` | 标准库 | HTTP / 鉴权（由 gateway 负责） |
| `gitctl` | 标准库、系统 `git`、`netproxy`（只拿代理环境变量） | shell 拼接、HTTP |
| `terminal` | 标准库、Linux PTY ioctl | HTTP / WS 帧（由 gateway 负责） |
| `conversation` | 标准库 | claude 转录解析（由 history 负责） |
| `agent/manager` | `agent/session`、`agent/process`、config、settings | 处理 HTTP / WS |
| `agent/session` | `agent/protocol` | 知道文件系统布局、知道前端协议 |
| `agent/process` | 标准库 | 启动会话、解析 NDJSON |
| `claudebin` | 标准库 | 启动 claude、决定会话参数 |
| `trimapi` | 标准库 | 知道 HTTP 路由 / 前端协议（只经飞牛 apiscope socket 出站） |
| `schedule` | 标准库 | 起会话 / 发消息 / 建对话（只算时间、存任务、调 deliver 回调） |
| `agent/protocol` | 标准库 | I/O、状态机 |

`gateway` 对 manager 只依赖 `SessionManager` 接口（见 `gateway.go`），
这样网关可以在没有 claude 二进制的机器上跑单测。

