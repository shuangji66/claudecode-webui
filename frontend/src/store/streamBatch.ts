// 流式增量按帧合并队列：只合并 content_block_delta，其余帧先 flush 再同步处理。

import type { WireEvent } from "../transport/types";

export const streamBox: { flushing: boolean } = { flushing: false };
/** 由 store 入口注入 applyEvent，避免 flushStreamQueue 反向 import useAppStore。 */
export const streamDeps: { applyEvent: (sid: string, ev: WireEvent) => void } = {
  applyEvent: () => {
    throw new Error("streamDeps.applyEvent 尚未绑定（useAppStore 未完成初始化）");
  },
};

/**
 * 流式增量的按帧合并队列（消费方是 `applyEvent` 的入队分支与 `flushStreamQueue`）。
 *
 * `--include-partial-messages` 下每个 token 都是一帧，而浏览器一帧只画一次——
 * 中间那些渲染纯属白算。这里把**同一会话**的 `content_block_delta` 攒到下一次
 * `requestAnimationFrame`，一次 `set` 全部落地。
 *
 * **只有 `content_block_delta` 能进这个队列**：
 *   - `assistant` 到达时 `applyAssistant` 会「摘掉所有流式气泡再按内容块重建」，
 *     它抢在一批增量之前落地的话，那些增量会被补到错误的位置；
 *   - `result` 要立刻 `settleStreaming` 收光标；
 *   - `can_use_tool`（审批）晚一帧都能让用户觉得「点了没反应」；
 *   - `system/task_*` 参与轮次切分与收尾判定。
 * 所以其余帧在 `applyEvent` 里**先把队列 flush 掉**再同步应用。
 *
 * 队列里存的是**原始帧**而不是合并后的文本：`applyCLI` 的增量分支只认
 * `event.delta.{type,text|thinking}`，攒成一批逐条应用与逐帧应用结果完全等价
 * （每帧只是往末尾那条气泡上追加），所以不需要另写一套合并逻辑。
 */
export const streamQueue = new Map<string, WireEvent[]>();

/** 该会话的 flush 是否已经排进下一帧（避免一帧里重复排）。 */
export const streamQueued = new Set<string>();

/**
 * 一帧最多应用多少条增量。
 *
 * 正常 60fps 下一帧只攒得下几条；但后台标签页的 rAF 会被浏览器降频到 1Hz 甚至
 * 完全暂停，回来时可能一次攒几百条。逐条 `applyCLI` 是 O(1) 的（只改末尾一条），
 * 几百条也不至于卡，这个上限只是兜底：超了就先落一批，剩下的排下一帧，
 * 免得一次 `set` 里跑几千次。
 */
export const STREAM_BATCH_MAX = 600;

/** 这一帧是不是流式增量（唯一允许进合并队列的帧）。 */
export function isStreamDelta(ev: WireEvent): boolean {
  if (ev.kind !== "cli") return false;
  const data = ev.data as { type?: unknown; event?: unknown } | undefined;
  if (!data || data.type !== "stream_event") return false;
  const event = data.event as { type?: unknown } | undefined;
  return event?.type === "content_block_delta";
}

/** 排一次 flush；同一会话一帧只排一次。 */
export function scheduleStreamFlush(sid: string): void {
  if (streamQueued.has(sid)) return;
  streamQueued.add(sid);
  // `requestAnimationFrame` 在后台标签页里会被降频/暂停，`setTimeout` 兜底：
  // 两条路都排着，谁先到谁 flush（`flushStreamQueue` 自己会清标记，重复调用无害）。
  const run = () => {
    if (!streamQueued.has(sid)) return;
    flushStreamQueue(sid);
  };
  if (typeof requestAnimationFrame === "function") requestAnimationFrame(run);
  window.setTimeout(run, 32);
}

/** 丢弃某个会话攒着的增量（会话被删 / 进程结束 / 换 epoch）。 */
export function dropStreamQueue(sid: string): void {
  streamQueue.delete(sid);
  streamQueued.delete(sid);
}

/**
 * 把某个会话攒下的增量一次性应用掉。
 *
 * **去重与水位必须逐条登记**（`markApplied`）：只登记最后一条的话，重连补发会把
 * 整批当成「已处理」跳过，断线期间那一段就永久缺了。
 */
export function flushStreamQueue(sid: string): void {
  const queued = streamQueue.get(sid);
  streamQueue.delete(sid);
  streamQueued.delete(sid);
  if (!queued || queued.length === 0) return;
  const apply = streamDeps.applyEvent;
  // 置位期间 `applyEvent` 不再把这些帧重新入队（否则自己排自己，永远落不了地）。
  streamBox.flushing = true;
  try {
    for (const ev of queued) apply(sid, ev);
  } finally {
    streamBox.flushing = false;
  }
}
