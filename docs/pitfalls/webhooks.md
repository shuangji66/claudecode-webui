# Webhook 出站事件推送

> 覆盖 `internal/webhook`、`gateway/webhook_events.go`、`gateway/webhooks_api.go` 与前端 `WebhookPage` / `useWebhooksStore`。
> 这是一个**基础版**实现：只订阅会话生命周期里最核心的六个事件，不照搬外部产品的 Profile / 工作流体系。

## 1. 范围与事件

- 基础事件只有六个（`internal/webhook/events.go` 的 `EventTypes`，前端 `lib/webhookEvents.ts` 是镜像，**两边要一起改**）：
  `user.message.created`（用户消息写进 stdin 成功）、`run.started`、`run.completed`、`run.failed`、`approval.requested`、`approval.resolved`。
- **没有** `Profile` / 工作区过滤：Webhook 订阅的是全局事件（所有对话、所有来源）。
- **没有** 工具三件套（`tool.started/completed/failed`）、`run.queued/updated`、任务卡片、`group.*`、`workflow.*`；这些要等后端事件源补齐或确认需求后再加。
- 页面入口在左侧栏功能区（`webhooks`），**默认收进「更多」**（`lib/sidebarFeatures.ts` 的 `DEFAULT_HIDDEN`）。

## 2. 不可破坏的约定

- **`Emit` 只做内存入队，绝不阻塞调用方**。观察者挂在 `main.go` 的 manager 事件回调上（跑在读循环 / 事件发射路径），HTTP 请求、重试等待与磁盘 fsync 都在 worker / 状态落盘协程里做。队列满直接丢弃并计入 `dropped`，不要改成阻塞等待。
- **不新增监听端口**（根 AGENTS 约定 1）。本机测试接收器是虚拟地址 `ccweb://inbox` 的进程内 sink：投递时不发网络请求，只写内存 + 落盘的测试收件箱；管理页走现有 `/api/webhooks/inbox` 接口。
- **配置与状态分两个文件**：`webhooks.json`（配置，含签名密钥）与 `webhooks-state.json`（待投递队列 + 最近投递记录 + 测试收件箱）。两者都走 `atomicfile`、0600；路径来自 `CCWEB_WEBHOOKS_FILE` / `CCWEB_WEBHOOKS_STATE_FILE`。
- **密钥只进不出**：`PublicWebhook` 只给 `secret_set` 与 `settings.Mask` 脱敏串；更新时 `secret` 留空或回传脱敏串 = 不修改，清除必须显式 `clear_secret`。列表 / 创建 / 更新接口都不得序列化 `Webhook` 本体。
- **SSRF 默认拒绝内网**：`allow_private` 默认 false，只允许公网 IP（复用 `fetch.IsPublicIP`，避免与 `internal/fetch` 两份名单漂移）；打开后允许私网 / 回环，但用户名密码地址仍被拒，**云元数据地址（169.254.169.254 / 169.254.170.2 / 100.100.100.200 / fd00:ec2::254）始终拒绝**。直连时通过自定义 `DialContext` 解析、校验并连接校验过的 IP（防 DNS rebinding）；走代理时由请求前的 `checkTarget` 校验（与 `fetch` 同一条残余风险说明）。**不跟随重定向**（3xx 按失败处理，避免把带签名的 POST 转发到别的主机）。
- **重试与顺序**：每条 Webhook 一个 FIFO 队列 + 单 worker；重试期间阻塞该 Webhook 的后续事件以保序；不同 Webhook 之间并行。重试次数 0–10（总尝试次数 = 1 + retries），退避指数增长、封顶 30s；2xx 才算成功，其余状态码与网络错误都重试。重试用同一个 `X-CCWeb-Event-Id`，时间戳 / 签名每次重算。
- **落盘要合并写入**：`saveState` 由后台 `stateLoop` 150ms 防抖触发，`Close` 时先停 worker 再落最后一次盘；`Emit` / worker 不得在持有 `Manager.mu` 时做 I/O。待投递队列只在投递最终结束（成功或重试耗尽）后才出队，所以进程被杀时重启能重新投递。
- **运行追踪在 Prompt 之前登记**：`prepareWebhookRun` 必须在 `Prompt*` 调用前执行——`session.prompt` 会先同步广播 `session.state=busy`，晚登记会被观察者当成「没有 prompt 的新运行」再补一条 `run.started`。Prompt 写失败要 `cancelWebhookRun`。插话（`priority=now`）不开启新 run；`result` 是「插话交棒」形状（`is_error` + `queued_turn_count > 0`）时不能报 `run.completed/failed`，它与 `session.resultStopped` 同一判据。
- **`/clear` 换 id 要迁移旁路状态**：`session.replaced` 到达时把 `webhookObs.runs` / `webhookObs.perms` 从旧 id 搬到新 id，否则换 id 后的 result / resolved 会找不到原来的 run 与审批元数据。
- **审批结论的 `outcome` 由 session 层补**：`permission.resolved` 原先只带 `request_id`，Webhook 需要 allowed / denied / cancelled；`ReplyPermission` / `forgetPermission` / `clearPermissions` 三处统一走 `resolvedPayload`。这是 additive 字段，旧前端只读 `request_id`。
- **隐私开关按 Webhook 裁剪**：事件对象把元数据（`Data`）与敏感内容（`UserText` / `Content`）分开存；`PayloadFor(includeContent, includeUserText)` 在投递时决定拼不拼进去。文本 / JSON 入参都要截断（16KB / 32KB / 16KB），不要把大段 base64 或巨型 `tool_result` 塞进队列与落盘状态。
- **事件目录前后端镜像**：后端 `EventTypes` 改了要同步 `frontend/src/lib/webhookEvents.ts`（含中英文标签）；前端不认识的旧事件在编辑时会原样保留，不静默删掉。
- **所有 `/api/webhooks*` 路由挂 `s.authed`**，不要因为「只是本机测试接口」漏挂鉴权；测试接收器也不要在现有两条入口之外开新端口（调试通道同样不是新入口）。

## 3. 回归路径

- 后端：`make test-backend` 里的 `internal/webhook`（存储校验 / 脱敏 / 签名向量 / 重试保序 / 失败 / SSRF / 虚拟收件箱与重启恢复）与 `internal/gateway` 的 `webhooks_test.go`（生命周期事件映射、`/clear` 迁移、API 增删改与密钥脱敏）。
- 前端：`npx tsc --noEmit`、`npx vitest run src/lib/webhookEvents.test.ts src/components/layout/WebhookPage.test.tsx src/lib/sidebarFeatures.test.ts`（以及全量 `make test-frontend`）。
- 手工：新建一条 URL 为 `ccweb://inbox` 的 Webhook → 发送一条消息 → 在「本机测试收件箱」看到 `user.message.created` / `run.started` / `run.completed`；触发一次审批 → 看到 `approval.requested` 与带 `outcome` 的 `approval.resolved`；重启服务后记录与收件箱仍在。
