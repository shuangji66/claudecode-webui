// 上次进程退出时被中断的会话候选：只读拉取与忽略，不自动起进程、不发消息。

import { create } from "zustand";
import { apiFetch } from "../lib/runtime";

export interface InterruptedTurnItem {
  id: string;
  cwd: string;
  title: string;
  started_at: string;
}

interface TurnResumeState {
  items: InterruptedTurnItem[];
  loaded: boolean;
  /** 正在按批继续的会话 id（用于禁用按钮、展示进度）。 */
  continuing: string[];
  load: () => Promise<void>;
  dismiss: (ids?: string[]) => Promise<void>;
  removeLocal: (ids: string[]) => void;
  setContinuing: (ids: string[]) => void;
}

export const useTurnResumeStore = create<TurnResumeState>((set) => ({
  items: [],
  loaded: false,
  continuing: [],

  load: async () => {
    try {
      const data = await apiFetch<{ items?: InterruptedTurnItem[] }>("/api/session/interrupted");
      set({ items: Array.isArray(data.items) ? data.items : [], loaded: true });
    } catch {
      // 接口不可达（旧后端 / 未就绪）时静默隐藏卡片，不打断首屏。
      set({ items: [], loaded: true });
    }
  },

  dismiss: async (ids) => {
    // 空数组 / undefined 表示全部忽略；本地先乐观清掉，失败由后续 load 校正。
    set((s) => ({
      items: ids && ids.length > 0 ? s.items.filter((it) => !ids.includes(it.id)) : [],
    }));
    await apiFetch("/api/session/interrupted/dismiss", {
      method: "POST",
      body: JSON.stringify(ids && ids.length > 0 ? { ids } : {}),
    });
  },

  removeLocal: (ids) => {
    if (ids.length === 0) return;
    set((s) => ({ items: s.items.filter((it) => !ids.includes(it.id)) }));
  },

  setContinuing: (ids) => set({ continuing: ids }),
}));
