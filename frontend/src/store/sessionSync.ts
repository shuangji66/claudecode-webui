// 断线补发 / 水位对齐 / 转录重读与合批：epoch + seq 去重，先压缓冲再统一冲刷。

import type { WireEvent, TranscriptPayload } from "../transport/types";
import type { UsageSnapshot } from "../lib/usage";
import type { AppState } from "./appTypes";
import { apiFetch } from "../lib/runtime";
import { itemsFromTranscript } from "../lib/transcript";
import { mergeReplayed } from "../lib/normalize";
import { sessionRunning } from "../lib/conversations";
import { forgetSilence } from "./liveState";
import { purgeSessionBuckets, type SessionBuckets } from "../lib/sessionBuckets";
import { clients } from "./wsRegistry";
import { eventSeq, eventEpoch, appliedSeq, windowTimedOut, hydrated, historyRefresh, awaitingReplay, pendingLive, syncTimers, clearFlushRetry } from "./sessionRuntime";

import type { HistoryPage, StoreSet } from "./appTypes";

/** 由 store 入口注入的读写句柄（避免模块间循环依赖在初始化期触发）。 */
export const appStore: { getState: () => AppState; setState: StoreSet } = {
  getState: () => { throw new Error("appStore not initialized"); },
  setState: () => {},
};

export const runtimeSync: {
  applyEvent: (sid: string, ev: WireEvent) => void;
  dropStreamQueue: (sid: string) => void;
} = {
  applyEvent: () => {},
  dropStreamQueue: () => {},
};

/** 记录一条已应用的事件；返回 false 表示这条之前已经处理过（重复投递）。 */
export function markApplied(sid: string, seq: number): boolean {
  let set = appliedSeq.get(sid);
  if (!set) {
    set = new Set<number>();
    appliedSeq.set(sid, set);
  }
  if (set.has(seq)) return false;
  set.add(seq);
  if (set.size > 4096) {
    // 只做一次线性扫描：序号单调，低于「最大序号 - 2048」的不会再出现。
    let high = 0;
    for (const v of set) if (v > high) high = v;
    for (const v of set) if (v <= high - 2048) set.delete(v);
  }
  return true;
}

/**
 * 换会话对象（`epoch` 变了）时把水位与去重集合一起重置。
 *
 * 新进程的序号从 1 重新开始，而旧集合里装的是上一个进程的 1..N：不清的话新进程的
 * 前 N 条事件全部命中「已处理」被丢掉——正是「重启之后那一轮只剩后半截」。
 * 缓冲里的实时事件同理，它们属于旧 epoch 的序号空间，留着会按旧水位乱序应用。
 */
export function resetSyncWatermark(sid: string, seq: number, epoch: string): void {
  eventSeq.set(sid, seq);
  eventEpoch.set(sid, epoch);
  appliedSeq.delete(sid);
  pendingLive.delete(sid);
  // 攒着的增量属于旧 epoch：新进程的序号从 1 重新开始，它们落地时会命中新的
  // 去重集合，与「重启之后那一轮只剩后半截」是同一类问题。
  runtimeSync.dropStreamQueue(sid);
  windowTimedOut.delete(sid);
  endSyncWindow(sid);
}

/** 结束一次对齐窗口：清掉缓冲与计时器。 */
export function endSyncWindow(sid: string): void {
  awaitingReplay.delete(sid);
  const timer = syncTimers.get(sid);
  if (timer !== undefined) {
    window.clearTimeout(timer);
    syncTimers.delete(sid);
  }
}

/**
 * 重连补不齐时整份重放转录（`session.resync` 的响应）。
 *
 * 与 `openConversation` 里的回放**不是同一份**：那里还负责起会话、切工作区、
 * 处理失败；这里只做「把磁盘上的历史读回来，跟本地合并」，不碰进程。
 * 也不能复用那里的短路（本地已有 items 就直接返回）——正是因为它有一份残缺的
 * 本地列表才需要重建。
 */
/**
 * 用一次转录响应刷新某条对话的**整份轮清单**，**不动分页游标**。
 *
 * 给整份重读的两条路径用（`replayTranscript` / `refreshHistoryAfterAttach`）：它们
 * 拉的就是默认尾部窗口，「已加载到哪一行」（`before` / `more`）与本地那份可能已经
 * 不同了（用户可能翻过更早的页），覆盖游标会让「加载更早」重复拉同一段。
 * 只借它的 `turns`——那是整份的，与窗口无关，刷新它只为让底栏的轮数跟得上。
 *
 * 之前没有这一格（`historyPages[sid]` 只在 `openConversation` 第一次回放时写）：
 * 断线重连 / resync 之后轮数会退回「已加载的几轮」，与用量同一条毛病的另一面。
 */
export function withTurns(
  pages: Record<string, HistoryPage>,
  id: string,
  tr: TranscriptPayload,
): Record<string, HistoryPage> {
  const prev = pages[id];
  // **空清单不覆盖已有的**：转录刚建、第一次请求还没落盘时 `turns` 会缺席或为空，
  // 用它顶掉手里那份整份清单，底栏轮数会从 22 掉回 0。
  const turns = tr.turns && tr.turns.length > 0 ? tr.turns : prev?.turns ?? [];
  // 这两条路径（replayTranscript / refreshHistoryAfterAttach）替换的是默认尾部窗口，
  // 本地已加载的更早页会被 mergeReplayed 丢掉——分页游标必须跟着回落到这份响应，
  // 否则「加载更早」还拿着旧页的 before，会跳过中间一段或永远不再出现。
  return {
    ...pages,
    [id]: {
      before: tr.first_row ?? prev?.before ?? 0,
      more: Boolean(tr.more_before ?? prev?.more ?? false),
      turns,
      loading: false,
    },
  };
}

/**
 * host 用量投影的合并：带 `updatedAt` 时只接受不更旧的快照。
 *
 * 系统通道的 `conversation.usage` 与 HTTP 快照（transcript / 列表 / session.snapshot）
 * 是两条路，可能交错到达；旧快照回来时不能把新状态盖回去（对齐 DSH 的投影按日志
 * 顺序推进，不靠到达顺序）。
 */
export function newerUsage(prev: UsageSnapshot | undefined, next: UsageSnapshot | undefined): UsageSnapshot | undefined {
  if (!next) return prev;
  if (!prev) return next;
  const a = next.updatedAt ?? 0;
  const b = prev.updatedAt ?? 0;
  if (a !== 0 && b !== 0 && a < b) return prev;
  return next;
}

/** 会话此刻在不在跑：`states` 优先，`sessions` 列表快照兜底（与 `MessageList` 同一口径）。 */
export function runningNow(s: AppState, id: string): boolean {
  return sessionRunning(s.states[id], s.sessions.find((row) => row.id === id)?.state);
}

/**
 * 首次连上**正在跑**的会话：重读转录，补掉「回放快照 → 订阅建立」之间产生的内容。
 *
 * 只在本次打开确实回放过转录（`hydrated`）时才走这条路——没回放过的会话（例如
 * 子代理标签直接连）本地消息流就是全部，重读反而会盖掉它。
 */
/**
 * 收掉重读窗口：只放行 `seq > floor` 的实时事件（`seq <= floor` 的内容已经在快照 /
 * 转录里），正在等补发帧则交给 replay 的收尾路径按序号统一应用。
 */
export function settleBuffered(id: string, floor: number): void {
  const buffered = (pendingLive.get(id) ?? []).filter(
    (ev) => typeof ev.seq !== "number" || ev.seq > floor,
  );
  if (buffered.length > 0) pendingLive.set(id, buffered);
  else pendingLive.delete(id);
  if (!awaitingReplay.has(id)) flushLive(id);
}

export async function refreshHistoryAfterAttach(id: string, floor: number): Promise<void> {
  if (historyRefresh.has(id)) return;
  historyRefresh.set(id, floor);
  try {
    const tr = await apiFetch<TranscriptPayload>(`/api/history/transcript?id=${encodeURIComponent(id)}`);
    // 这条路径只在会话还在跑时进来（见调用处），最后一轮不盖轮末用量。
    const next = itemsFromTranscript(tr, runningNow(appStore.getState(), id));
    if (next.length > 0) {
      /**
       * **先把重读窗口里压着的实时帧落到本地，再和转录合并。**
       *
       * 顺序反过来（先合并、再把缓冲冲进 store）两边就没有交汇点：同一段内容在
       * 转录里一份、在冲进来的实时帧里又是一份，而 `applyCLI` 只按内容块重建、
       * 不跟已有历史比——界面上就是同一条回答出现两遍。压着它们的这段时间正好
       * 提供了交汇点，交给 `mergeReplayed` 在交界处按内容去重。
       *
       * 正在等补发帧时自己收窗口：那条路径会按序号统一应用，两边同时冲会把顺序
       * 打乱；此时也跳过合并之外的额外动作（补发帧之后紧跟的 resync 会整份重放）。
       */
      historyRefresh.delete(id);
      settleBuffered(id, floor);
      const usage = tr.usage;
      appStore.setState((s) => ({
        // `settle` 必须是 false：这条会话**还在跑**，此刻的流式气泡是正在进行的那条
        // 消息，不是「上一轮留下的光标」。收掉它的话，同一段正文被转录里的完整版本
        // 顶掉之前会先闪一下空白。
        items: { ...s.items, [id]: mergeReplayed(next, s.items[id] ?? []) },
        // 轮清单同上（见 `withTurns`）：不刷新的话这条路径重读完，底栏轮数会退回
        // 「已加载的几轮」。
        ...(tr.turns ? { historyPages: withTurns(s.historyPages, id, tr) } : {}),
        ...(usage ? { usage: { ...s.usage, [id]: newerUsage(s.usage[id], usage)! } } : {}),
      }));
    }
  } catch {
    // 读不到（转录还没落盘 / 被删）：保持现有消息流，别让界面空掉。
  } finally {
    historyRefresh.delete(id);
    // 走到这里还压着事件，只可能是上面没走到合并（转录读不到 / 为空）：按同一口径
    // 放行一次，别让消息流停在那里。
    settleBuffered(id, floor);
  }
}

/**
 * 收到 `session.snapshot` 之后决定要不要补拉断线期间漏掉的事件。
 *
 * 分三种情况：
 *   ① 本地没记过身份（第一次连这条会话 / 刚换进程）：把水位对齐到快照里的序号，
 *      不补——消息流刚由转录回放铺好，再补一遍会叠成两份。
 *   ② 身份变了（进程被回收/重启后用同一 UUID 又起来了，序号从头开始）：光比序号
 *      会把新进程的前几条当成老进程的续集拼上去，直接整份重放转录。
 *   ③ 身份一致、序号有缺口：发 sync 把那段补回来。
 */
export function syncMissedEvents(
  sid: string,
  epoch: string | undefined,
  seq: number | undefined,
  busy: boolean,
): void {
  if (!epoch || typeof seq !== "number") return;
  const knownEpoch = eventEpoch.get(sid);
  const knownSeq = eventSeq.get(sid);
  if (knownEpoch !== undefined && knownEpoch !== epoch) {
    // 会话对象换过了（进程被回收/重启后用同一个 UUID 又起来了）：旧 epoch 的序号
    // 没有可比性。水位对齐到新值，**去重集合也要清掉**——新进程的序号从 1 重新
    // 开始，而旧集合里全是 1..N，不清的话新进程的前 N 条事件会被当成「已经处理过」
    // 直接丢掉，界面上就是「重启之后那一轮只有后半截」。
    resetSyncWatermark(sid, seq, epoch);
    // 补不齐就整份重放转录：本地那份消息流属于上一个进程，接不上。
    void replayTranscript(sid, () => appStore.getState());
    return;
  }
  eventEpoch.set(sid, epoch);
  if (knownEpoch === undefined || knownSeq === undefined) {
    eventSeq.set(sid, seq);
    // 第一次连上、且这条会话是本次刚回放过转录的：回放读的是磁盘快照，订阅是
    // 之后才建立的，中间那段（冷启动时能有几秒）既不在快照里也没人补。
    // 只在会话还在跑时重读：空闲的会话转录已经写完了，多读一遍纯属浪费。
    const hydratedAt = hydrated.get(sid);
    // 「正在跑」一定要补；已经跑完但握手超过 300ms（冷启动 spawn + initialize 要几秒）
    // 的也要补——回放读完之后转录可能又写进去了几行。本机热打开握手只有几十毫秒，
    // 不值得为它再多解析一遍 jsonl。
    const staleAttach = hydratedAt !== undefined && Date.now() - hydratedAt > 300;
    if (hydratedAt !== undefined && (busy || staleAttach)) void refreshHistoryAfterAttach(sid, seq);
    return;
  }
  if (seq <= knownSeq) return;
  // 对齐窗口：补发帧到达前，实时事件先压着（见 awaitingReplay 的注释）。
  // 上一次窗口的计时器要先撤掉：它会看到 awaitingReplay 里还有这个 sid
  // （新窗口的），提前把缓冲冲掉。
  const previousTimer = syncTimers.get(sid);
  if (previousTimer !== undefined) window.clearTimeout(previousTimer);
  awaitingReplay.add(sid);
  // 兜底：后端没回补发帧（连接又断了 / 版本不匹配）时，1 秒后自己把缓冲的实时事件
  // 应用掉，别让界面一直卡在「已经连上但消息不动」。
  const timer = window.setTimeout(() => {
    if (!awaitingReplay.has(sid)) return;
    windowTimedOut.add(sid);
    endSyncWindow(sid);
    flushLive(sid);
  }, 1000);
  syncTimers.set(sid, timer);
  clients.get(sid)?.send({ kind: "sync", since: knownSeq, epoch });
}

/** 把缓冲住的实时事件按序号顺序应用掉（兜底路径 / 补发帧之后的余量）。 */
export function flushLive(sid: string): void {
  const buffered = pendingLive.get(sid) ?? [];
  pendingLive.delete(sid);
  // 按 seq 排序再应用：缓冲里是到达顺序，不是产生顺序（补发帧之后还可能追进来）。
  buffered.sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0));
  for (const ev of buffered) runtimeSync.applyEvent(sid, ev);
}

/**
 * 清掉某个会话在 store 里的**全部**痕迹：state 桶 + 模块级那一堆按 id 存的表。
 *
 * 删除/关闭对话后不清，这些数组（含整份 tool 结果）会一直常驻内存；模块级那些更隐蔽
 * ——水位、补发缓冲、`hydrated` 都按 id 记账，不清就随对话数量线性长，
 * 而且同一 id 被重新建出来（分叉/恢复）时会带着上一条对话的残留。
 *
 * **state 桶的清单在 `lib/sessionBuckets`**（`SessionBuckets` 类型 + 直测）；
 * 这里只负责模块级那些进不了纯函数的东西。
 */
export function purgeSession(state: SessionBuckets, id: string) {
  purgeSessionBuckets(state, id);
  forgetSilence(id);
  eventSeq.delete(id);
  eventEpoch.delete(id);
  appliedSeq.delete(id);
  pendingLive.delete(id);
  historyRefresh.delete(id);
  hydrated.delete(id);
  clearFlushRetry(id);
  // 攒着还没落地的流式增量：会话没了，它们落下去只会往一个空列表里写半句话。
  runtimeSync.dropStreamQueue(id);
  endSyncWindow(id);
}

export async function replayTranscript(id: string, get: () => AppState): Promise<void> {
  try {
    const tr = await apiFetch<TranscriptPayload>(`/api/history/transcript?id=${encodeURIComponent(id)}`);
    // 还在跑：最后一轮不盖轮末用量（见 `normalize.attachTurnUsage`）。
    const next = itemsFromTranscript(tr, runningNow(get(), id));
    // 用量投影由 host 折好随转录一起下发；带 updatedAt 的只接受不更旧的那份。
    const usage = tr.usage;
    appStore.setState((s) => ({
      items: { ...s.items, [id]: mergeReplayed(next, s.items[id] ?? [], true) },
      // **轮清单跟着一起更新**：底栏「N 轮」读它（`lib/turns.totalTurnCount`），
      // 不更新的话断线重连 / resync 之后轮数会退回「已加载的几轮」——那正是
      // 「刷新之后轮数又变了」的另一半（见 `HistoryPage` 的注释）。
      ...(tr.turns ? { historyPages: withTurns(s.historyPages, id, tr) } : {}),
      ...(usage ? { usage: { ...s.usage, [id]: newerUsage(s.usage[id], usage)! } } : {}),
    }));
  } catch {
    // 转录还没落盘（刚新建的对话）：本地那份就是全部，保持不动。
  }
}
