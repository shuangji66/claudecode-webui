// 会话列表 / 审批计数 / 在途单行补丁的小工具。

import type { ConversationInfo } from "../transport/types";
import { clearAskProgress } from "../lib/askDrafts";
import { conversationPatches } from "./sessionRuntime";

import { CONVERSATION_PATCH_TTL_MS } from "./sessionRuntime";
import { appStore } from "./sessionSync";

import { tr } from "../lib/i18n";

/**
 * 模型提问卡片的草稿跟着请求走：请求有结论（本机提交 / 别的设备答掉 / CLI 自己收尾 /
 * 进程结束 / 中断）就把它清掉，否则下次同 id 的卡片会带着一份过期答案回填。
 */
export function dropAskDrafts(perms: readonly { request_id: string }[] | undefined) {
  for (const p of perms ?? []) clearAskProgress(p.request_id);
}

/** 从对话列表里抽出「哪几条在等用户处理」（`pending > 0`，其余不占键）。 */
export function seedAttention(list: readonly ConversationInfo[]): Record<string, number> {
  const out: Record<string, number> = {};
  for (const c of list) {
    const n = Math.max(0, c.pending ?? 0);
    if (n > 0) out[c.id] = n;
  }
  return out;
}

/** 记一条「列表快照发出之后到达的单行事实」，回包落地时叠加。 */
export function noteConversationPatch(id: string, patch: Partial<ConversationInfo>) {
  const cur = conversationPatches.get(id);
  conversationPatches.set(id, { at: Date.now(), patch: { ...cur?.patch, ...patch } });
}

/** 丢掉过期的补丁（每次列表落地时顺手做一次）。 */
export function pruneConversationPatches(now: number) {
  for (const [id, pushed] of [...conversationPatches]) {
    if (now - pushed.at > CONVERSATION_PATCH_TTL_MS) conversationPatches.delete(id);
  }
}

/**
 * 归档时丢掉这条对话的待发送队列。
 *
 * 后端归档会结束进程，队列里那几条**再也不会被发出去**：自动发送只由「本轮正常
 * 结束的 result」触发，而这个进程已经没有下一轮了。留着它们的话，用户取消归档
 * 重开对话时会看见一屏从没发出去的旧消息，点箭头也只会发到一条刚起的会话里——
 * 那是另一条时间线。清掉并在有内容时提一句，别让它静默消失。
 */
export function dropArchiveQueue(id: string) {
  const state = appStore.getState();
  const pending = state.queued[id] ?? [];
  if (pending.length === 0) return;
  appStore.setState((s) => ({ queued: { ...s.queued, [id]: [] } }));
  state.showToast(
    tr(
      state.settings?.locale,
      `归档时丢弃了 ${pending.length} 条待发送消息`,
      `Dropped ${pending.length} queued message(s) when archiving`,
    ),
  );
}

/**
 * 把一条对话**就地**写进列表（不在就插到最前）。列表那一行必须在刷新回来之前
 * 就已经存在，否则侧栏会空一拍——`materializeNewChat` 用它接住「草稿行撤掉、
 * 真实行还没到」的那个窗口（理由写在那里）。
 *
 * **不走 `listSeqBox.conversations`**：这不是一次列表快照，只是一行的即时投影。后续
 * `refreshConversations` 会整份覆盖它（那时标题、消息数才准）。
 *
 * 已存在时只补空字段、不覆盖：`conversations.changed` 推送与刷新可能同时在路上，
 * 谁也不该把更全的那份盖成「标题为空、消息数为 0」。
 */
export function upsertConversation(id: string, row: ConversationInfo) {
  appStore.setState((s) => {
    const at = s.conversations.findIndex((c) => c.id === id);
    if (at < 0) return { conversations: [row, ...s.conversations] };
    const cur = s.conversations[at];
    const merged: ConversationInfo = {
      ...cur,
      title: cur.title || row.title,
      messages: Math.max(cur.messages ?? 0, row.messages ?? 0),
      live: row.live ?? cur.live,
      state: row.state ?? cur.state,
      cwd: cur.cwd || row.cwd,
      provider: cur.provider ?? row.provider,
      model: cur.model ?? row.model,
      effort: cur.effort ?? row.effort,
      mode: cur.mode ?? row.mode,
      permission_mode: cur.permission_mode ?? row.permission_mode,
    };
    const next = [...s.conversations];
    next[at] = merged;
    return { conversations: next };
  });
}
