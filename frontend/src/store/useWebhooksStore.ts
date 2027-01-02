// Webhook 页的数据层：/api/webhooks 的读写与投递记录 / 本机测试收件箱都收敛在这里。
//
// 与 useBotsStore 同一条分层规矩：组件不直接 fetch，页面只消费这里的状态。
import { create } from "zustand";
import { apiFetch } from "../lib/runtime";
import { errText } from "../lib/errors";
import type {
  WebhookDelivery,
  WebhookInboxItem,
  WebhookInfo,
  WebhookInput,
  WebhooksPayload,
} from "../transport/types";

const EMPTY: WebhooksPayload = { webhooks: [], events: [], test_inbox_url: "ccweb://inbox" };

/** 后端保证返回数组，异常响应也不能把界面打白。 */
export function normalizeWebhooks(p: WebhooksPayload | null): WebhooksPayload {
  if (!p) return EMPTY;
  return {
    webhooks: Array.isArray(p.webhooks)
      ? p.webhooks.map((w) => ({
          ...w,
          events: Array.isArray(w.events) ? w.events : [],
          status: {
            pending: 0,
            delivered: 0,
            failed: 0,
            dropped: 0,
            ...(w.status ?? {}),
          },
        }))
      : [],
    events: Array.isArray(p.events) ? p.events : [],
    test_inbox_url: p.test_inbox_url || "ccweb://inbox",
  };
}

function normalizeDeliveries(list: WebhookDelivery[] | null | undefined): WebhookDelivery[] {
  return Array.isArray(list) ? list : [];
}

function normalizeInbox(items: WebhookInboxItem[] | null | undefined): WebhookInboxItem[] {
  return Array.isArray(items) ? items : [];
}

interface WebhooksState {
  data: WebhooksPayload;
  deliveries: WebhookDelivery[];
  inbox: WebhookInboxItem[];
  error: string | null;
  busy: boolean;

  load: () => Promise<void>;
  /** 静默刷新列表：不清掉操作留下的错误提示（轮询用）；失败仍写 error。 */
  refresh: () => Promise<void>;
  create: (input: WebhookInput) => Promise<boolean>;
  update: (id: string, input: WebhookInput) => Promise<boolean>;
  remove: (id: string) => Promise<boolean>;
  sendTest: (id: string) => Promise<boolean>;
  loadDeliveries: () => Promise<void>;
  loadInbox: () => Promise<void>;
  clearInbox: () => Promise<boolean>;
  setError: (msg: string | null) => void;
}

export const useWebhooksStore = create<WebhooksState>((set, get) => ({
  data: EMPTY,
  deliveries: [],
  inbox: [],
  error: null,
  busy: false,

  load: async () => {
    try {
      const p = await apiFetch<WebhooksPayload>("/api/webhooks");
      set({ data: normalizeWebhooks(p), error: null });
    } catch (e) {
      set({ error: errText(e) });
    }
  },

  refresh: async () => {
    try {
      const p = await apiFetch<WebhooksPayload>("/api/webhooks");
      set({ data: normalizeWebhooks(p) });
    } catch (e) {
      set({ error: errText(e) });
    }
  },

  create: async (input) => {
    set({ busy: true, error: null });
    try {
      await apiFetch<WebhookInfo>("/api/webhooks", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(input),
      });
      await get().refresh();
      return true;
    } catch (e) {
      set({ error: errText(e) });
      return false;
    } finally {
      set({ busy: false });
    }
  },

  update: async (id, input) => {
    set({ busy: true, error: null });
    try {
      await apiFetch<WebhookInfo>(`/api/webhooks?id=${encodeURIComponent(id)}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(input),
      });
      await get().refresh();
      return true;
    } catch (e) {
      set({ error: errText(e) });
      return false;
    } finally {
      set({ busy: false });
    }
  },

  remove: async (id) => {
    set({ busy: true, error: null });
    try {
      await apiFetch(`/api/webhooks?id=${encodeURIComponent(id)}`, { method: "DELETE" });
      await get().refresh();
      return true;
    } catch (e) {
      set({ error: errText(e) });
      return false;
    } finally {
      set({ busy: false });
    }
  },

  sendTest: async (id) => {
    set({ error: null });
    try {
      await apiFetch(`/api/webhooks/test?id=${encodeURIComponent(id)}`, { method: "POST" });
      await get().refresh();
      return true;
    } catch (e) {
      set({ error: errText(e) });
      return false;
    }
  },

  loadDeliveries: async () => {
    try {
      const p = await apiFetch<{ deliveries?: WebhookDelivery[] }>("/api/webhooks/deliveries?limit=50");
      set({ deliveries: normalizeDeliveries(p?.deliveries) });
    } catch (e) {
      set({ error: errText(e) });
    }
  },

  loadInbox: async () => {
    try {
      const p = await apiFetch<{ items?: WebhookInboxItem[] }>("/api/webhooks/inbox");
      set({ inbox: normalizeInbox(p?.items) });
    } catch (e) {
      set({ error: errText(e) });
    }
  },

  clearInbox: async () => {
    set({ error: null });
    try {
      await apiFetch("/api/webhooks/inbox", { method: "DELETE" });
      set({ inbox: [] });
      return true;
    } catch (e) {
      set({ error: errText(e) });
      return false;
    }
  },

  setError: (msg) => set({ error: msg }),
}));
