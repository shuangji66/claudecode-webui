// 跨 action / 事件处理共享的模块级内存表与计数器（不进 zustand state）。

import type { ConversationInfo, SessionInfo } from "../transport/types";
import type { WireEvent } from "../transport/types";

/**
 * 「用户最近一次想打开/切换对话」的意图序号与「进程在起」计数（见坑库 scroll-streaming 规则 38）。
 * 放进对象属性而不是模块级裸变量：拆分到多个模块后仍然读写同一份单元格，语义与原先完全一致。
 */
export const runtimeCounters: { openSeq: number; startingCount: number } = { openSeq: 0, startingCount: 0 };

/** 新建 / 首屏 bootstrap / 安装轮询的在途 promise 与定时器句柄。 */
export const runtimeBoxes: { createTask: Promise<SessionInfo | null> | null; bootstrapPromise: Promise<void> | null; claudePollTimer: number | null } = {
  createTask: null,
  bootstrapPromise: null,
  claudePollTimer: null,
};

/** toast 的序号与计时器句柄。 */
export const toastBox: { seq: number; timer: number | null } = { seq: 0, timer: null };

/** 「正在编辑哪条待发送」以及「开始编辑时所在会话」（见 setEditingQueued 注释）。 */
export const queueEditBox: { queuedId: string | null; sessionId: string | null } = { queuedId: null, sessionId: null };

/** UI 一次性请求的单调递增序号。 */
export const uiSeqBox: { subagentView: number; mention: number; quote: number; scroll: number; focus: number } = { subagentView: 0, mention: 0, quote: 0, scroll: 0, focus: 0 };

/** 列表与设置请求的去重序号，以及「是否包含墓碑对话」的当前视图记忆。 */
export const listSeqBox: { conversations: number; settings: number; includeSuperseded: boolean } = { conversations: 0, settings: 0, includeSuperseded: false };

/** 新对话页档位收敛任务句柄（applyBlankChatMode 的并发去重）。 */
export const modeSyncBox: { task: Promise<void> | null } = { task: null };

/** Git 面板当前盯着的仓库绝对路径；空串 = 不盯。
 *
 *  放在模块级而不是 store state：它只描述「系统通道该订阅什么」，没有任何组件
 *  会因为它的变化重渲染。断线重连后要照这个值重新订阅（服务端订阅跟着连接走，
 *  连接一断就取消了）。 */
/**
 * 每个会话已处理到的事件序号水位（`WireEvent.seq`）。
 *
 * 断线期间后端照样在产出事件（CLI 不会因为浏览器断开就停下），而 WS 只发给当前
 * 订阅者。重连后用 `sync {since: 水位, epoch}` 把这中间的缺口补回来——没有它，
 * 「断开期间跑完的那一轮」的正文、工具结果与结束时的 result（含本轮用量与速度）
 * 全部丢失，只有整页刷新（重建 store → 整份转录回放）才恢复。
 */
export const eventSeq = new Map<string, number>();

/**
 * 每个会话记下的「会话对象身份」（`session.Session.Epoch`）。
 *
 * 进程被空闲回收 / 换档位重启后再用同一个 UUID `--resume`，后端的 seq 会从头开始。
 * 只比 seq 会把新进程的前几条当成老进程的续集拼上去，消息流彻底对不上，
 * 所以两者一起带上；对不上就整份重放转录。
 */
export const eventEpoch = new Map<string, string>();

/**
 * 已应用过的事件序号，用来去重「补发帧」与「实时广播」的重叠。
 *
 * 补发帧（`session.replay`）与实时广播是两条独立的路：从「后端生成快照 → 前端发
 * sync → 后端回 replay」之间进来的实时事件会先落地，而它们同时也在补发的那一段里。
 * 只按「水位」跳过会把补发整段丢掉（早于水位的那几条恰恰是缺口本身），
 * 不去重则同一段正文出现两遍。所以逐条按序号认。
 *
 * 只留最近一段：序号单调递增，被淘汰的序号不会再出现（补发跨度受后端缓冲上限约束）。
 */
export const appliedSeq = new Map<string, Set<number>>();

/**
 * 「这个会话的对齐窗口是被 1 秒兜底冲掉的」。
 *
 * 兜底会把压着的实时事件先应用掉，而它们可能比补发段更晚。此后迟到的补发帧
 * 再逐条追加，就会把开场白塞到结论后面（`items` 按到达顺序排，不按 seq），
 * 于是 turnSpans / replyDividerIds / 「仅最终回答」全跟着错。
 *
 * **只认兜底这一条路**：`endSyncWindow` 还会被正常补发帧、resync、reset 调用，
 * 那些情况下补发内容是新鲜的，必须照常应用。所以由兜底计时器自己置位。
 */
export const windowTimedOut = new Set<string>();

/**
 * 本次页面生命周期里已经回放过转录的会话。
 *
 * **不要用 `items[id].length > 0` 判断「要不要回放」**：用户点开一条正在跑的
 * 对话时，WS 先落地几条实时帧就足以让 items 非空——按它跳过回放，更早的历史就
 * 永久缺了（界面上只剩进入之后的内容，标题也退回「新对话」，因为标题是从 items
 * 的首条用户消息推出来的）。只有刷新整页（store 重建、这张表清空）才恢复。
 */
export const hydrated = new Map<string, number>();

/**
 * 首次连上一条**正在跑**的会话时，重新读一次转录，把「回放快照」与「订阅建立」
 * 之间的空隙补上。
 *
 * 打开对话时转录回放与 `POST /api/session` 是并行的：回放读到 t0，握手完成后才
 * connect（t1）。t0..t1 之间 CLI 产生的内容既不在那份转录快照里、也不会被补发
 * （第一次连上时本地没有水位可补）——界面上就是「少了几条思考 / 工具」。
 * 转录是磁盘上的权威版本，重读一次就能补回来。
 *
 * 值是订阅那一刻的快照序号：读完之后只放行 `seq > floor` 的实时事件，
 * `seq <= floor` 的内容已经在刚读到的转录里，再应用一遍就是重复。
 */
export const historyRefresh = new Map<string, number>();

/**
 * 已经发出 `sync`、还没收到 `session.replay` 的会话。
 *
 * 这段时间里到达的实时事件**不能立即应用**：它可能比补发的那一段还晚，先落地就会
 * 让消息流的顺序颠倒（例如 result 抢在它对应的助手正文前面）。所以先压进
 * `pendingLive`，等补发帧到了再把两边按序号合起来统一应用。
 */
export const awaitingReplay = new Set<string>();

/** 对齐窗口里暂存的实时事件（见 awaitingReplay）。 */
export const pendingLive = new Map<string, WireEvent[]>();

/** sync 发出后的兜底计时器：后端没回补发帧时也不能让消息流一直卡着。 */
export const syncTimers = new Map<string, number>();

/**
 * 正在**回放历史**的对话（`openConversation`）。同一 id 被并发打开时第二次只等它。
 *
 * **只装回放，不装起进程**：`openConversation` 现在不 spawn（见那里的注释），而
 * `startSession` 要起进程——两者混用一张表的话，「点开一条对话、趁转录还在读就发消息」
 * 会命中这条回放的 promise、拿到 true，但进程根本没起（随后 `waitForOpen` 超时，
 * 界面报「连接尚未就绪」）。见下面 `spawnPromises`。
 */
export const resumePromises = new Map<string, Promise<boolean>>();

/**
 * 正在**起进程**的对话（`startSession`）。
 *
 * 与 `resumePromises` 分开的理由见上：一张表同时表示「历史在读」与「进程在起」，
 * 调用方分不清等来的是哪一件事。这里只给 `startSession` 用。
 */
export const spawnPromises = new Map<string, Promise<boolean>>();

/** 正在重开的会话：连点两次模型菜单、或档位重开与手动重启撞在一起时只做一次。 */
export const restartPromises = new Map<string, Promise<boolean>>();

/** 正在发待发送队首的会话：结果事件与 ready 事件可能挨着到，不加锁会连发两条。 */
export const flushing = new Set<string>();

/** 因为「正在编辑」被跳过的那次自动发送，编辑结束后补上。 */
export const flushPending = new Set<string>();

/**
 * 「本轮已经收到过允许自动投递的正常 `result`」的会话集合。
 *
 * 为什么要有它：`result` 只是**授权**一次自动投递，真正发送那一刻 `states[sid]` 可能还是
 * `busy`（状态帧在补发缓冲里晚到、跨 WS 通道的 ready 还没落地）。没有这个标记的话，
 * `flushQueued` 看到 busy 直接 return，那次唯一的机会就没了。
 * 队列掏空或手动中断时清掉。
 */
export const autoFlushArmed = new Set<string>();

/** `flushQueued` 暂发不出去（忙 / 正在编辑 / 连接未就绪）时的重试定时器。 */
export const flushRetryTimers = new Map<string, number>();

export function clearFlushRetry(sid: string): void {
  autoFlushArmed.delete(sid);
  flushPending.delete(sid);
  const timer = flushRetryTimers.get(sid);
  if (timer !== undefined) {
    window.clearTimeout(timer);
    flushRetryTimers.delete(sid);
  }
}

/** 把待发送队列的投递许可与定时器搬到新会话 id（`/clear` 换 id 时用）。 */
export function moveFlushRetry(from: string, to: string): void {
  const wasArmed = autoFlushArmed.has(from);
  clearFlushRetry(from);
  if (wasArmed) autoFlushArmed.add(to);
}

/**
 * 本轮已获准自动投递、但这一刻还发不出去（busy 状态帧晚到 / 正在编辑队首 / 切走了 / 连接暂断）时，
 * 挂一个延迟重试，而不是让这次授权直接作废。
 * 重试进入 `flushQueued` 后仍要过全套闸（activeId / busy / 编辑中 / 非空队列），不会绕过限制。
 */
export function scheduleFlushRetry(sid: string, get: () => import("./appTypes").AppState, delayMs = 500): void {
  if (!sid || !autoFlushArmed.has(sid) || flushRetryTimers.has(sid)) return;
  const timer = window.setTimeout(() => {
    flushRetryTimers.delete(sid);
    if (!autoFlushArmed.has(sid)) return;
    if ((get().queued[sid] ?? []).length === 0) {
      clearFlushRetry(sid);
      return;
    }
    void get().flushQueued(sid);
  }, delayMs);
  flushRetryTimers.set(sid, timer);
}

/** 本轮收到允许自动投递的正常 `result`：记下投递许可并挂一个延迟兜底（队列发空后自动撤掉）。 */
export function armFlushRetry(sid: string, get: () => import("./appTypes").AppState): void {
  if (!sid) return;
  autoFlushArmed.add(sid);
  scheduleFlushRetry(sid, get, 1200);
}

/**
 * 每条对话最近一次「审批条数推送」到达的时刻（`session.attention`）。
 *
 * 列表刷新是整份快照，但它在 NAS 上要重扫全部转录、慢到一两秒：请求发出之后才
 * 到的推送比这份快照新，不能被它盖回旧计数（见 refreshConversations）。
 */
export const attentionAt = new Map<string, number>();

/**
 * 列表刷新在途期间到达的「单行补丁」（`conversation.state` / `conversation.title`）。
 *
 * 与 `attentionAt` 同一个问题：`GET /api/conversations` 在 NAS 上要重扫全部转录、
 * 慢到一两秒，而它在**发出那一刻**就定下了 live/state。这期间后端推来「这条开始跑了」
 * 之后，那份旧快照回来会把刚写上去的 `busy` 盖回 `ready`——侧栏转圈闪一下就不见了，
 * 而这一轮其实还在跑。对齐 DSH 的 `listMutations`（在途补丁，回包到达时叠加）。
 *
 * 请求发出时记下序号，回包落地时只应用「发出之后」到达的那些。
 */
export const conversationPatches = new Map<string, { at: number; patch: Partial<ConversationInfo> }>();

/**
 * 每条正在打开的对话「历史已经铺好」的那个 promise。
 *
 * 同一个 id 被并发打开时，第二次走的是「已经在开」的分支：它只等转录那一步，
 * 不重复发请求。历史记录页靠它先收起自己。
 */
export const historyPromises = new Map<string, Promise<void>>();

/**
 * 上一次**服务端回包**里出现过的对话 id（本地乐观插入的不算）。
 *
 * 只用来回答一个问题：「用户正看着的这条，是这次才从服务端清单里消失的，还是一直
 * 就没在清单里」。判据必须落在服务端回包上，不能用本地 `conversations`：刚新建的
 * 对话由 `upsertConversation` 先插进本地列表，而它要过一会儿才出现在回包里
 * （判据与理由见 `lib/liveReconcile.activeConversationFate`）。
 */
export const serverConversations = new Set<string>();

/**
 * 本机正在自己归档 / 删除的对话 id。
 *
 * `refreshConversations` 是「当前这条在别处没了」的唯一发现点，而用户在本机删 / 归档时
 * 走的**也是同一个列表刷新**：不挡的话，用户自己删掉一条对话会收到一句「这条对话在
 * 别处被删除了」，然后落点被选两次（`deleteConversation` 自己会挑一次，这里再挑一次）。
 * 所以本机动作在发请求期间把 id 记在这里，判「别处」时跳过。
 */
export const selfMutating = new Set<string>();

/**
 * 正在拉磁盘技能的工作区（`loadDiskSkills` 的并发去重）。
 *
 * `ChatPane` 的 effect 会随 `init` 变化重跑，`init` 到位之前连着翻几页就会各发一次
 * 同一份请求；后回来的那个只是把同样的内容再写一遍。放模块级而不是 state：它不参与
 * 渲染，进了 state 就是每次存取都触发一轮无关的重渲染。
 */
export const inflightDiskSkills = new Set<string>();

/**
 * 补丁的保留上限。
 *
 * 留着是为了「那一行还没进本机列表」（别的设备刚新建，`conversations.changed`
 * 与这条推送同时在路上）：这时它不能丢，下一次刷新落地时要叠上去。但也不能永远留着
 * ——那条对话可能已经被删掉，patch 就成了一条再也不会被消费的残项。
 */
export const CONVERSATION_PATCH_TTL_MS = 10 * 60 * 1000;

/** toast 的停留时间：够看完一句「先取消归档」，又不至于挡着下面接着点。 */
export const TOAST_MS = 4000;
