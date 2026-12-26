// 「本机以为在跑、后端其实没了」的 HTTP 核对与收尾（坑库 conversation-flow 规则 17/28）。

import { apiFetch } from "../lib/runtime";
import { settleStreaming } from "../lib/normalize";
import { reconcileLiveStates, type LiveStateFix } from "../lib/liveReconcile";
import { clients } from "./wsRegistry";
import { spawnPromises, restartPromises } from "./sessionRuntime";
import { dropAskDrafts } from "./sessionMisc";
import { appStore } from "./sessionSync";

import type { AppState } from "./appTypes";

import type { SessionInfo } from "../transport/types";

/** 正在核对；同一时刻只跑一份（三个触发点常常一起到）。 */
let reconciling = false;

/**
 * 把「后端已经没有这个进程了」这个事实落到界面上。
 *
 * 这是「锁屏回来计时器还在走」那一类症状的收口点，所以它必须**同一次同步段**做完
 * 四件事（分几次 set 的话中间会露出一帧「已经关了但还在转」的界面）：
 *
 *   ① `states[sid]` → `closed`。计时器（`ChatPane` 的 `busy`）、输入框禁用与否、
 *      侧栏那一行的绿点全都读它，这一条落地界面上就不再假装在跑。
 *   ② 悬着的流式气泡收尾（`settleStreaming`）：进程没了，不会再有 result，
 *      留着就是一个永远在闪的光标。
 *   ③ 挂起的审批清空：进程已退出，那张卡片再也批准不了，点下去只会得到一条失效回包。
 *   ④ 断掉那条永远握不上手的 WS——**不然它会一直按退避重连**，并且每次 open 都
 *      再触发一轮 `refreshSessions`。
 *
 * **只动 `gone` 的那些**：`gone: false`（后端报 `ready`，本地还以为在跑）只改状态，
 * 收尾动作交给那条连接自己的 `session.state` 帧——它还在，流式气泡可能真的在写。
 *
 * **不重读转录**：`replayTranscript` 会整份覆盖消息流并重新走一遍 `mergeReplayed`，
 * 而这条路可能是「空闲回收回收了一条空闲会话」（本地那份历史本来就是全的）。
 * 真正需要补尾巴的情形由 `session.snapshot` 的 epoch/seq 判定负责，那是另一条路。
 */
export function applyLiveFixes(get: () => AppState, fixes: LiveStateFix[]): void {
  const gone = fixes.filter((f) => f.gone);
  if (fixes.length === 0) return;
  for (const f of gone) {
    // 先关连接：它的 `onStatus("closed")` 会写一次 conns，但那只是展示用的状态。
    const client = clients.get(f.id);
    if (client) {
      client.close();
      clients.delete(f.id);
    }
    dropAskDrafts(get().perms[f.id]);
  }
  appStore.setState((s) => {
    const next: Partial<AppState> = {};
    const states = { ...s.states };
    for (const f of fixes) states[f.id] = f.state;
    next.states = states;
    const goneIds = new Set(gone.map((f) => f.id));
    if (goneIds.size > 0) {
      const conns = { ...s.conns };
      const items = { ...s.items };
      const perms = { ...s.perms };
      const conversations = s.conversations.map((c) =>
        goneIds.has(c.id) ? { ...c, live: false, state: "closed" } : c,
      );
      for (const id of goneIds) {
        conns[id] = { state: "closed" };
        const cur = items[id];
        if (cur) items[id] = settleStreaming(cur);
        perms[id] = [];
      }
      next.conns = conns;
      next.items = items;
      next.perms = perms;
      next.conversations = conversations;
    }
    return next;
  });
}

/**
 * 当前打开的那条对话在**后端有进程、本机却没接实时流**时，把 WS 接上。
 *
 * 为什么需要它：`openConversation` 决定「要不要 connect」曾经只读本地 `sessions`
 * 快照，而这条对话的进程完全可能是**在那份快照之后**才起来的——别的设备发消息
 * （`POST /api/session`）、IM 机器人（`DeliverBotChat`）、自动化任务
 * （`DeliverScheduledTask`）都不经过本机。本机那份 `sessions` 里没有它，于是
 * 打开这条对话时一条 WS 都没连：
 *
 *   - 转录回放是磁盘上那一刻的样子，**之后**模型吐的正文、那条 `result`、
 *     以及后端广播的 `prompt.echo`（别处发的那句话）一条都收不到；
 *   - `states` 停在会话列表带来的 `busy`，计时器自己往上走，界面上就是
 *     「只有计时器，多少秒没有响应」，要刷新整页（重建 store → 重放转录）才看见。
 *
 * 判据用 `alive` 而不是 `ready`：半开的连接（锁屏 / 切网之后 `readyState` 还是
 * OPEN、一个字节都不过）在这里等于没连——`clients.has` 会把它当成「已经连上了」，
 * 而它收不到任何东西。关掉再重连是唯一能自救的动作。
 *
 * **只处理 `activeId`**：别的对话等用户打开时再连（`openConversation` 自己会判），
 * 否则每个后台任务都会挂一条 WS。
 */
export function adoptLiveSession(get: () => AppState): void {
  const id = get().activeId;
  if (!id) return;
  if (!get().sessions.some((s) => s.id === id)) return;
  ensureLiveConnection(get, id);
}

/**
 * 给一条**确认有进程**的对话接上实时流（幂等）。
 *
 * 调用方负责证明进程存在（`sessions` 里有它，或系统通道的 `conversation.state`
 * 报 `live: true`）。**不能无条件调用**：给一条没有进程的对话连 WS，后端回
 * 404，`ClaudeClient` 会按退避无限重连下去。
 *
 * 三种情形分开处理，**不要一律「关掉重连」**：
 *
 *   - **健康连接**（open 且最近有过呼吸）：什么都不做。这条路径每轮状态迁移都会
 *     走一次（busy → ready → busy），无条件重连等于每轮把实时流打断两次。
 *   - **正在连 / 正在重连**：也不动它。`ClaudeClient` 自己会接上，这里插一脚只是
 *     把退避计数清零、把刚发出去的那次握手扔掉。
 *   - **半开 / 已关闭 / 已放弃**：摘掉重连。半开（`readyState` 还是 OPEN、一个字节
 *     都不过，锁屏与切网之后最常见）是最阴的一种——`clients.has` 会把它当成
 *     「已经连上了」，于是**永远没人再连**，界面就那么停着。
 */
export function ensureLiveConnection(get: () => AppState, id: string): void {
  const client = clients.get(id);
  if (client) {
    if (client.alive) return;
    // 正在连的那次自己会接上；`failed` / `closed` / 半开的才需要摘掉。
    if (client.status === "connecting" || client.status === "reconnecting") return;
    client.close();
    clients.delete(id);
  }
  get().connect(id);
}

/**
 * 问一次后端：这条对话此刻有没有常驻进程。顺手把 `sessions` 对齐成最新那份。
 *
 * 与 `reconcileLive` 的分工：那边是「整份核对 + 收陈旧状态」，代价是一次
 * `GET /api/sessions` 与全量状态比较；这里只回答「打开这条要不要连 WS」，
 * 而且结果顺手写回 `sessions`（它就是同一个接口的同一份数据，不写回反而让
 * 下一处判断又回到旧快照上）。
 *
 * 失败按「没进程」处理：连一条 404 的 WS 只会让客户端按退避无限重连，
 * 比「这一轮看不到实时流、刷新一下就有」更糟。
 */
// 用于给 /api/sessions 请求配序号：后发出的请求获胜，晚回来的旧请求不覆盖新 sessions。
let sessionsSeq = 0;
/** 请求超时包装：防半开网络下 fetch 永远 pending 导致调用方卡死。 */
export function withTimeout<T>(p: Promise<T>, ms: number, label: string): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(label + " 超时（" + ms + "ms）")), ms);
    p.then(
      (v) => { clearTimeout(timer); resolve(v); },
      (e) => { clearTimeout(timer); reject(e); },
    );
  });
}

export async function sessionLiveOnServer(id: string): Promise<boolean> {
  try {
    const seq = ++sessionsSeq;
    const r = await withTimeout(apiFetch<{ sessions: SessionInfo[] }>("/api/sessions"), 15_000, "读取会话状态");
    const list = r.sessions ?? [];
    if (seq === sessionsSeq) appStore.setState({ sessions: list });
    return list.some((s) => s.id === id);
  } catch {
    return false;
  }
}

/**
 * 核对一遍「本机以为在跑的那些，后端还认不认」。
 *
 * 三个触发点，缺一不可：
 *   - **WS 重连成功后**（`connect` 的 `onStatus("open")`）：最常见的修复路径；
 *   - **页面重新可见 / 网络恢复**（`bindLiveReconcile`）：锁屏回来往往连
 *     `session.snapshot` 都还没到，而用户第一眼看到的就是那个走了几分钟的计时器；
 *   - **`conversations.changed` 推送**：别的设备归档/删除之后，列表刷新会走这条。
 *
 * `connected` / `pending` 两个豁免在这里算出来：WS 刚 open 的那条是权威（它的
 * 快照就是后端此刻的状态，`states` 由快照写），正在起的那几条 `POST /api/session`
 * 还没把进程登记进 manager——把它们算进来就是「刚发消息就被判成进程没了」。
 */
export async function reconcileLive(get: () => AppState): Promise<void> {
  if (reconciling) return;
  reconciling = true;
  try {
    const seq = ++sessionsSeq;
    const r = await withTimeout(apiFetch<{ sessions: SessionInfo[] }>("/api/sessions"), 15_000, "核对会话状态");
    const list = r.sessions ?? [];
    const live = list.map((s) => ({ id: s.id, state: s.state ?? "" }));
    // **用 `alive` 而不是 `status === "open"`**：半开的连接（`readyState` 还是 OPEN，
    // 但锁屏之后一个字节都不过）不能算「有权威快照」——而它恰恰是这条报障里最常见的
    // 形态，按 `open` 豁免就等于把要修的那个症状豁免掉了。
    const connected = [...clients.values()].filter((c) => c.alive).map((c) => c.id);
    const pending = [...spawnPromises.keys(), ...restartPromises.keys()];
    const fixes = reconcileLiveStates({
      states: get().states,
      live,
      connected,
      pending,
    });
    // 后端已经没有这条会话的进程，但本机还留着一条 WS 客户端（典型：锁屏期间后端
    // 重启/回收，旧连接对 /ws 一直 404 无限重连）。不收掉的话 sendPrompt 看到
    // `clients.get(id)` 存在就跳过 startSession，永远发不出消息。这里统一收口：
    // 关连接、删表，并按 gone 走一次状态收尾。
    const fixed = new Set(fixes.map((f) => f.id));
    const liveIDs = new Set(live.map((s) => s.id));
    for (const [id, client] of [...clients.entries()]) {
      if (liveIDs.has(id) || pending.includes(id) || fixed.has(id)) continue;
      client.close();
      clients.delete(id);
      fixes.push({ id, state: "closed", gone: true });
      fixed.add(id);
    }
    // 会话列表整份对齐：它同时是侧栏 live/state 的回落来源（`sessionRunning`）。
    if (seq === sessionsSeq) appStore.setState({ sessions: list });
    adoptLiveSession(get);
    applyLiveFixes(get, fixes);
  } catch {
    // 网络没恢复：WS 那边会继续按退避重试，下一轮 `open` 会再核对一次。
  } finally {
    reconciling = false;
  }
}

/**
 * 仅用于测试：直接触发一次核对（真实触发点是 WS open / 页面重新可见 / 系统通道推送，
 * 单测里都不跑完整的事件循环）。
 */
export async function __reconcileLiveForTest(): Promise<void> {
  await reconcileLive(() => appStore.getState());
}

/** 可见性 / 在线状态的监听挂没挂（进程内只挂一次）。 */
let reconcileBound = false;

/** 已挂上的监听本身：拆的时候要用同一个函数引用，否则 `removeEventListener` 空转。 */
let reconcileRun: (() => void) | null = null;

/**
 * 把「页面重新可见 / 网络恢复 → 核对 + 催一次 WS」挂上（幂等，进程内常驻）。
 *
 * **不能只靠 `ClaudeClient` 内部那两条监听**：它只处理自己那条 socket，而这里要做的
 * 是「拿 HTTP 问一句后端这条对话还在不在」。两者是两件事：WS 的 `retryNow` 负责
 * 「把实时流接回来」，这条负责「把界面上那个谎收掉」——即使 socket 半开、握手还
 * 没失败，`/api/sessions` 一样能立刻给出真相。
 */
export function bindLiveReconcile(get: () => AppState): void {
  if (reconcileBound || typeof document === "undefined") return;
  reconcileBound = true;
  const run = (): void => {
    if (document.visibilityState !== "visible") return;
    void reconcileLive(get);
    for (const client of clients.values()) client.retryNow();
  };
  reconcileRun = run;
  document.addEventListener("visibilitychange", run);
  if (typeof window !== "undefined") window.addEventListener("online", run);
}

/**
 * 仅用于测试：拆掉上面的监听并清掉在途标记。
 *
 * **必须真的 `removeEventListener`**：只把 `reconcileBound` 置回 false 的话，下一个
 * 用例再 `bindLiveReconcile` 会挂上**第二个**监听，而 `get` 闭包指向的是上一个用例
 * 的 store 快照——表现为「跑单个文件通过、整个 suite 一起跑就乱」。
 */
export function __resetLiveReconcile(): void {
  if (reconcileRun) {
    if (typeof document !== "undefined") document.removeEventListener("visibilitychange", reconcileRun);
    if (typeof window !== "undefined") window.removeEventListener("online", reconcileRun);
    reconcileRun = null;
  }
  reconcileBound = false;
  reconciling = false;
}
