// 「设置 → 运行时 → 内置浏览器」的数据层。
//
// 内置浏览器 = 本二进制的 `mcp-browser` 子命令（内置 MCP 服务）+ 托管下载的
// playwright 运行时与 Chromium/Firefox 内核。这里只管三件事：读状态、触发安装、卸载。
// 安装是后台任务：接口立即返回，进度靠轮询 status（和 claude 版本下载同一套形态）。
import { create } from "zustand";
import { apiFetch } from "../lib/runtime";
import { errText } from "../lib/errors";
import { useAppStore } from "./useAppStore";
import type { BrowserStatus } from "../transport/types";

interface BrowserState {
  status: BrowserStatus | null;
  error: string | null;
  busy: boolean;
  /** 检查更新请求在途（与安装的 busy 分开）。 */
  checking: boolean;

  load: () => Promise<void>;
  install: (source?: string) => Promise<void>;
  cancel: () => Promise<void>;
  remove: () => Promise<void>;
  /** 清掉升级后留下的旧版本运行时（当前版本保留）。 */
  prune: () => Promise<void>;
  /** 检查 npm 源上 playwright 的最新版。 */
  checkUpdates: () => Promise<void>;
  /** 按最近一次检查结果更新 playwright；成功后后端自动删旧版本目录。 */
  update: () => Promise<void>;
  setError: (msg: string | null) => void;
}

export const useBrowserStore = create<BrowserState>((set) => {
  /**
   * 落状态并同步对话页顶部的运行时横幅。
   *
   * 升级后旧版本还占着磁盘时，这条横幅与 Node.js/Python 的合并成同一条；
   * 装完新版本必须立刻把它清掉，不能等刷新页面。
   */
  const apply = (status: BrowserStatus) => {
    set({ status });
    useAppStore.getState().setBrowserRuntimeStatus(status);
  };

  return {
    status: null,
    error: null,
    busy: false,
    checking: false,

    load: async () => {
      try {
        // 轮询路径：不要把 busy 拉起来（那会让「安装」按钮在每一轮闪烁）。
        apply(await apiFetch<BrowserStatus>("/api/browser"));
      } catch (e) {
        set({ error: errText(e) });
      }
    },

    install: async (source) => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<BrowserStatus>("/api/browser/install", {
          method: "POST",
          body: JSON.stringify(source ? { source } : {}),
        });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    cancel: async () => {
      set({ busy: true });
      try {
        const status = await apiFetch<BrowserStatus>("/api/browser/cancel", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    remove: async () => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<BrowserStatus>("/api/browser", { method: "DELETE" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    prune: async () => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<BrowserStatus>("/api/browser/prune", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    checkUpdates: async () => {
      set({ checking: true, error: null });
      try {
        const status = await apiFetch<BrowserStatus>("/api/browser/check", { method: "POST" });
        set({ checking: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), checking: false });
      }
    },

    update: async () => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<BrowserStatus>("/api/browser/update", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    setError: (msg) => set({ error: msg }),
  };
});
