// 只在磁盘转录里的内容补读：子代理用量、实时条目行号、/goal 尾行、启动注入。

import { apiFetch } from "../lib/runtime";
import { flattenInjectionSets, tailAbsorbedItems, tailGoalItems } from "../lib/transcript";
import { nextId } from "../lib/normalize/raw";
import { LOCATE_BATCH, applyRows, pendingRowKeys } from "./rowLocate";
import { settleSubagents } from "../lib/normalize";
import type { InjectItem } from "../lib/model";
import type { InjectionSet, InjectionSummary, SubagentState } from "../transport/types";
import { appStore } from "./sessionSync";

/**
 * 把子代理的**身份、累计消耗与收尾状态**从后端补齐。
 *
 * 两个调用时机，缺一个就是一类用户可见的症状：
 *
 * ① **回合结束时**（`isTurnResult`）：实时流里 CLI 只给「最后一次请求的上下文有多大」，
 *    累计值只能扫子代理转录。前端跑着的时候按 `tool_uses` 的增长估算，但**没有工具
 *    调用的纯思考请求不发进度帧**，那些 token 估算数不到（实测 236K vs 转录真值 252K）。
 * ② **打开对话 / 重进前端时**（`openConversation` 回放之后）：运行中的子代理在转录里
 *    **还没有 `tool_result`**，所以回放出来的 Agent 卡片上什么都没有——页头的
 *    「子智能体 N」、卡片上的「查看对话」与「停止」、累计用量全都读 `subagent`，
 *    于是一起重进之后就整块消失，直到子代理吐出下一帧才出现（用户截图报过）。
 *    这一趟把后端已经知道的身份与累计量补上去，界面不用等下一帧。
 *
 * 只走 `/api/history/subagent-usage`（只扫 `subagents/` 目录，带 mtime 缓存），
 * **不重读整份主转录**——那要几 MB / 两万行，为几个 token 数不值得。
 *
 * 失败静默：估算值仍在界面上，只是没那么准；下次回合结束 / 打开对话会再试一次。
 */
export async function refreshSubagentUsage(id: string): Promise<void> {
  let states: SubagentState[] | undefined;
  try {
    const res = await apiFetch<{ subagents?: SubagentState[] }>(
      `/api/history/subagent-usage?id=${encodeURIComponent(id)}`,
    );
    states = res.subagents;
  } catch {
    return;
  }
  if (!states || states.length === 0) return;
  appStore.setState((s) => {
    const cur = s.items[id];
    if (!cur) return {};
    const next = settleSubagents(cur, states);
    return next === cur ? {} : { items: { ...s.items, [id]: next } };
  });
}

/**
 * 把「这一轮实时跑出来的条目」的转录行号补齐（`at_seq` 只能走行号）。
 *
 * 为什么非补不可：回答刚输出完时那颗「从这条回复分叉」按钮不出现，要刷新页面才出现
 * （用户报的原话）。原因是行号只有转录回放才知道，而实时造出来的条目那时还没落盘。
 *
 * 只查缺行号的那几个 key（`pendingRowKeys`），拿到就按 `rowKey` 折回去。**不重读整份
 * 转录**：那要重排顺序 / 时间戳 / 用量，是这套代码最容易出错的地方，而这里只需要
 * 几个整数。
 *
 * 失败静默：下一轮结束或重开对话时会再试；界面只是少一颗按钮，没有别的损失。
 */
export async function locateRows(id: string): Promise<void> {
  const cur = appStore.getState().items[id];
  if (!cur || cur.length === 0) return;
  const keys = pendingRowKeys(cur);
  if (keys.length === 0) return;
  let rows: Record<string, number> = {};
  try {
    for (let i = 0; i < keys.length; i += LOCATE_BATCH) {
      const batch = keys.slice(i, i + LOCATE_BATCH);
      const res = await apiFetch<{ rows?: Record<string, number> }>(
        `/api/history/rows?id=${encodeURIComponent(id)}&keys=${encodeURIComponent(batch.join(","))}`,
      );
      if (res?.rows) rows = { ...rows, ...res.rows };
    }
  } catch {
    return;
  }
  if (Object.keys(rows).length === 0) return;
  appStore.setState((s) => {
    const live = s.items[id];
    if (!live) return {};
    const next = applyRows(live, rows);
    return next === live ? {} : { items: { ...s.items, [id]: next } };
  });
}

/**
 * 回合结束时补读一次磁盘转录，把**刚写下的**「只在磁盘上」的那几行接进消息流。
 *
 * 为什么需要它：`/goal` 的判定横幅与「停止检查失败」**刷新之后才出现**，不刷新永远
 * 看不到（实测截图报的就是这两个）。根源是 stream-json 根本不下发 `goal_status`
 * 与 `stop_hook_summary`（判定成功与失败的会话都实测过，带 `--include-hook-events`
 * 也一样），那份数据只在磁盘转录里。它们又恰好写在回合彻底结束的那一刻，所以这是
 * 唯一能拿到它们的时机。
 *
 * 与 `locateRows` 一样只读、只补，**不重读整份转录**：整份重放要重排顺序 / 时间戳 /
 * 用量，是这套代码最容易出错的地方。这里只取末尾的判定结果，接在本地流后面。
 *
 * 失败静默：下一轮结束或重开对话时会再试；界面只是少一条横幅，没有别的损失。
 */
export async function attachTailGoal(id: string): Promise<void> {
  const cur = appStore.getState().items[id];
  if (!cur || cur.length === 0) return;
  let lines: unknown[];
  try {
    const res = await apiFetch<{ lines?: unknown[] }>(
      `/api/history/goal-tail?id=${encodeURIComponent(id)}`,
    );
    lines = res?.lines ?? [];
  } catch {
    return;
  }
  if (lines.length === 0) return;
  appStore.setState((s) => {
    const live = s.items[id];
    if (!live) return {};
    const afterAbsorbed = tailAbsorbedItems(lines, live);
    const add = tailGoalItems(lines, afterAbsorbed);
    if (afterAbsorbed.length === live.length && add.length === 0) return {};
    // 正在跑下一轮时别把横幅插到它中间：只在「本地流末尾」追加，seq 接着排。
    // 这段很短的窗口里用户已经发了下一条消息的话，横幅会落在那条消息之后——
    // 那是它的真实时刻，不该硬挪到前面。
    let seq = afterAbsorbed.reduce((max, it) => Math.max(max, it.seq ?? 0), 0) + 1;
    return { items: { ...s.items, [id]: [...afterAbsorbed, ...add.map((it) => ({ ...it, seq: seq++ }))] } };
  });
}

/**
 * 一轮开始时**轮询**磁盘转录，把这一轮刚写下的上下文注入接进消息流。
 *
 * **必须轮询，不能读一次**（实测 2.1.337，这是第一版踩的坑）：`system/init` 到达的
 * 那一瞬间（0.483s）转录里 **attachment 是 0 条**，10 条注入要到 0.574s 才落盘——
 * init 比它们早约 90ms。读一次必然读到空，然后永久放弃，于是「刷新之后才看得见」。
 *
 * 时间线（同一份转录实测）：
 *
 *	0.483s  system/init 到达      ← 此刻读：只有 api-request-route 一行
 *	0.574s  10 条 attachment 落盘  ← 这里才有东西
 *	3.19s   第一个 stream_event    ← 模型开始吐字
 *
 * 所以注入仍然比正文早 2.6 秒，只要等到它落盘就能立刻显示。
 *
 * 轮询策略：50ms 一次、最多 3 秒（60 次），**一拿到非空结果就停**。60 次是因为
 * 首轮注入要等 CLI 拼完整个 system prompt（实测 0.57s），压缩后重建会慢一点；
 * 3 秒之后还没等到就当这一轮没有——那通常是真的没有（60% 的后续轮复用上一轮）。
 *
 * 为什么不能只靠 init 帧的内容：init 里只有能力清单（22 个技能**名字**、38 个工具名），
 * 而注入是「这次真塞了什么」——`instructions`（AGENTS.md 全文）、`sandbox_instructions`
 * 在 init 里一个字都没有。
 */
export async function attachInjections(id: string): Promise<void> {
  // 同一轮里 init 可能来两次（插话交棒），别开两条轮询抢着往同一个列表里塞。
  if (injectPolls.has(id)) return;
  injectPolls.add(id);
  try {
    const started = Date.now();
    while (Date.now() - started < INJECT_POLL_TIMEOUT_MS) {
      if (!appStore.getState().items[id]) return; // 会话已被关掉
      const added = await fetchInjectionAdded(id);
      if (added.length > 0) {
        applyInjections(id, added);
        return;
      }
      await sleep(INJECT_POLL_INTERVAL_MS);
    }
  } finally {
    injectPolls.delete(id);
  }
}

/** 一次补读最多等多久（毫秒）。 */
const INJECT_POLL_TIMEOUT_MS = 3_000;

/** 轮询间隔（毫秒）：注入在 init 之后约 90ms 落盘，50ms 够它在第一次或第二次命中。 */
const INJECT_POLL_INTERVAL_MS = 50;

/** 正在轮询的会话 id，防同一轮里重复起轮询。 */
export const injectPolls = new Set<string>();

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => window.setTimeout(resolve, ms));
}

export async function fetchInjectionAdded(id: string): Promise<InjectionSummary[]> {
  try {
    const res = await apiFetch<{ sets?: InjectionSet[] }>(
      `/api/history/injections?id=${encodeURIComponent(id)}`,
    );
    return flattenInjectionSets(res?.sets ?? []);
  } catch {
    return [];
  }
}

/** 把补读到的注入接进消息流（已经有的行号跳过）。 */
export function applyInjections(id: string, added: InjectionSummary[]): void {
  appStore.setState((s) => {
    const live = s.items[id];
    if (!live) return {};
    // 已经有的行号不重复插：轮询命中的那一批里可能包含上一轮的就绪状态。
    const known = new Set(live.filter((it): it is InjectItem => it.kind === "inject").map((it) => it.row));
    const fresh = added.filter((inj) => !known.has(inj.row));
    if (fresh.length === 0) return {};
    // 插在**消息流末尾**而不是按 row 归位：实时流里这一轮的 user 气泡刚由本地乐观
    // 插入，而注入的 row 是磁盘行号、比本地条目的行号大得多，按 row 插会一路插到最后
    // ——结果一样，但中间那条判断会让人以为要归位。这里直接追加更直白。
    let seq = live.reduce((max, it) => Math.max(max, it.seq ?? 0), 0) + 1;
    const items: InjectItem[] = fresh.map((inj) => ({
      id: nextId(),
      seq: seq++,
      ts: Date.now(),
      kind: "inject",
      row: inj.row,
      injectType: inj.type,
      role: inj.role,
      size: inj.size,
      names: inj.names,
    }));
    return { items: { ...s.items, [id]: [...live, ...items] } };
  });
}

/** 仅供测试：直接触发一次注入补读（原 useAppStore.__attachInjectionsForTest）。 */
export async function __attachInjectionsForTest(id: string): Promise<void> {
  await attachInjections(id);
}
