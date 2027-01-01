// UI 一次性请求（@ 引用 / 选中引用 / 滚动定位 / 聚焦输入框 / 子代理视图）与轻提示 action。
import type { AppState, StoreSet } from "../appTypes";

import { applyBlankChatMode } from "../newChatModeSync";
import { TOAST_MS, toastBox, uiSeqBox } from "../sessionRuntime";

import { normalizeSessionMode } from "../../lib/sessionMode";
import { writeWorktreeDraft } from "../../lib/worktreeDraft";

export function createUiActions(set: StoreSet, get: () => AppState): Pick<AppState, "setNewChatWorktree" | "setNewChatMode" | "setNewChatPermission" | "clearError" | "showToast" | "clearToast" | "setShortcutsOpen" | "requestMention" | "consumeMentionRequest" | "requestQuote" | "consumeQuoteRequest" | "requestScrollToItem" | "requestFocusComposer" | "showSubagent" | "clearSubagentView"> {
  return {
    setNewChatWorktree: (next) => {
      set({ newChatWorktree: next });
      // 按工作区缓存草稿页的勾选 / 基准分支 / 新分支名：切去别的对话或工作区
      // 草稿再回来、刷新页面都还在（见 lib/worktreeDraft）。
      writeWorktreeDraft(get().currentWorkspace, next);
    },

    /**
     * 在新对话页上改这一档（只改本地，不落 localStorage）。
     *
     * 除了记下选择，还要**立刻**把它落到已经站着的那条空壳上（见
     * `applyBlankChatMode`）：不落下去的话，界面写着极简、进程却还是按标准起的，
     * 要等到发第一条消息才被发现。重开是异步的，但界面不用等它——`restartSession`
     * 自己会把状态摆成「正在启动」，输入框照旧禁用。
     */
    setNewChatMode: (mode) => {
      const next = mode === null ? null : normalizeSessionMode(mode);
      set({ newChatMode: next });
      if (next !== null) void applyBlankChatMode(get);
    },

    setNewChatPermission: (mode) => set({ newChatPermission: mode || null }),

    clearError: () => set({ error: null }),

    showToast: (text, opts) => {
      const seq = ++toastBox.seq;
      set({ toast: { seq, text, ...(opts?.aboveModal ? { aboveModal: true } : {}) } });
      if (toastBox.timer !== null) window.clearTimeout(toastBox.timer);
      toastBox.timer = window.setTimeout(() => {
        toastBox.timer = null;
        // 期间又弹了一条就不收：那条有自己的计时器。
        if (get().toast?.seq === seq) set({ toast: null });
      }, TOAST_MS);
    },

    clearToast: () => {
      if (toastBox.timer !== null) {
        window.clearTimeout(toastBox.timer);
        toastBox.timer = null;
      }
      set({ toast: null });
    },

    setShortcutsOpen: (open) => set({ shortcutsOpen: open }),

    requestMention: (path, kind) => {
      uiSeqBox.mention += 1;
      set({ mentionRequest: { seq: uiSeqBox.mention, path, kind } });
    },

    consumeMentionRequest: () => set({ mentionRequest: null }),

    requestQuote: (text) => {
      // 空白选区没有可引的内容：调用方（`SelectionQuote`）已经挡过一道，这里再挡一次
      // 是因为它是公共入口，别让一条空请求在输入卡上顶出一枚空 chip。
      if (text.trim() === "") return;
      uiSeqBox.quote += 1;
      set({ quoteRequest: { seq: uiSeqBox.quote, text } });
    },

    consumeQuoteRequest: () => set({ quoteRequest: null }),

    requestScrollToItem: (itemId) => {
      if (!itemId) return;
      uiSeqBox.scroll += 1;
      set({ scrollRequest: { seq: uiSeqBox.scroll, itemId } });
    },

    requestFocusComposer: () => {
      uiSeqBox.focus += 1;
      set({ focusRequest: uiSeqBox.focus });
    },

    showSubagent: (agentId, label) => {
      if (!agentId) return;
      // 序号走模块级计数器：请求被消费后 subagentView 会置空，从 0 重新数的话
      // 同一个子代理点第二次会拿到和上次相同的 nonce，被右侧栏当成重复请求丢掉。
      uiSeqBox.subagentView += 1;
      set({ subagentView: { agentId, label: label || "subagent", nonce: uiSeqBox.subagentView } });
    },

    clearSubagentView: () => set({ subagentView: null }),

  };
}
