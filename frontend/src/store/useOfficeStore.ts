// 「设置 → 运行时」里内置 Office 引擎与中文字体两项运行时的数据层。
//
// 内置 Office = 本二进制的 `mcp-office` 子命令（渲染 / 转格式 / 重算公式）+
// 托管下载的 libreoffice-kit 运行时与预编译引擎；中文字体是同一份状态里的
// `fonts` 字段，但有自己的下载 / 取消 / 删除接口（字体 57MB，补字体不该重下引擎）。
//
// 与内置浏览器那一套的**唯一区别**在注册时机：浏览器启动即注册（没装时工具会
// 报一句去装），Office 装好之后才注册（没装时它根本不出现在 MCP 列表里）——
// 因为它的运行时 260MB，无条件注册等于给每个没装的用户每次新开会话多一次
// 握手超时。所以这里的 `enable` 与 `install` 是两件事，但界面上合成一个动作。
import { create } from "zustand";
import { apiFetch } from "../lib/runtime";
import { errText } from "../lib/errors";
import { useAppStore } from "./useAppStore";
import type { OfficeStatus } from "../transport/types";

interface OfficeState {
  status: OfficeStatus | null;
  error: string | null;
  busy: boolean;
  /** 检查更新请求在途（引擎与字体一起查）。 */
  checking: boolean;
  /** 字体安装 / 删除请求在途（与引擎的 busy 分开，两颗按钮互不连坐）。 */
  fontsBusy: boolean;
  /** 字体接口自身的失败（HTTP 层；安装任务失败在 status.fonts.error 里）。 */
  fontsError: string | null;

  load: () => Promise<void>;
  install: () => Promise<void>;
  cancel: () => Promise<void>;
  remove: () => Promise<void>;
  /** 清掉升级后留下的旧版本运行时（当前版本保留）。 */
  prune: () => Promise<void>;
  /** 检查 npm 源上的 libreoffice-kit 最新版与 Debian 索引里的字体最新版。 */
  checkUpdates: () => Promise<void>;
  /** 按最近一次检查结果更新引擎；成功后后端自动删旧版本目录。 */
  update: () => Promise<void>;
  installFonts: () => Promise<void>;
  cancelFonts: () => Promise<void>;
  removeFonts: () => Promise<void>;
  /** 按最近一次检查结果更新字体；成功后后端自动删旧字体目录。 */
  updateFonts: () => Promise<void>;
  setError: (msg: string | null) => void;
}

export const useOfficeStore = create<OfficeState>((set) => {
  /** 落状态并同步对话页顶部的运行时横幅（与浏览器、语言运行时合为一条）。 */
  const apply = (status: OfficeStatus) => {
    set({ status });
    useAppStore.getState().setOfficeRuntimeStatus(status);
  };

  return {
    status: null,
    error: null,
    busy: false,
    checking: false,
    fontsBusy: false,
    fontsError: null,

    load: async () => {
      try {
        // 轮询路径：不要把 busy 拉起来（那会让「下载」按钮在每一轮闪烁）。
        apply(await apiFetch<OfficeStatus>("/api/office"));
      } catch (e) {
        set({ error: errText(e) });
      }
    },

    install: async () => {
      set({ busy: true, error: null });
      try {
        // 不收下载源：源固定为阿里。
        const status = await apiFetch<OfficeStatus>("/api/office/install", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    cancel: async () => {
      set({ busy: true });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/cancel", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    remove: async () => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office", { method: "DELETE" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    prune: async () => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/prune", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    // 引擎与字体共用同一份 OfficeStatus：顺序发两个检查请求，否则两个响应
    // 乱序回来时先到的（不含另一项最新结果）会把后到的覆盖掉。
    checkUpdates: async () => {
      set({ checking: true, error: null, fontsError: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/check", { method: "POST" });
        apply(status);
      } catch (e) {
        set({ error: errText(e) });
      }
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/fonts/check", { method: "POST" });
        apply(status);
      } catch (e) {
        set({ fontsError: errText(e) });
      }
      set({ checking: false });
    },

    update: async () => {
      set({ busy: true, error: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/update", { method: "POST" });
        set({ busy: false });
        apply(status);
      } catch (e) {
        set({ error: errText(e), busy: false });
      }
    },

    // 字体三个动作都只更新 status（字体状态在 status.fonts 里），失败落 fontsError：
    // 与引擎的 error 分开，补字体失败不能把整块 Office 引擎说成不可用。
    installFonts: async () => {
      set({ fontsBusy: true, fontsError: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/fonts/install", { method: "POST" });
        set({ fontsBusy: false });
        apply(status);
      } catch (e) {
        set({ fontsError: errText(e), fontsBusy: false });
      }
    },

    cancelFonts: async () => {
      set({ fontsBusy: true });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/fonts/cancel", { method: "POST" });
        set({ fontsBusy: false });
        apply(status);
      } catch (e) {
        set({ fontsError: errText(e), fontsBusy: false });
      }
    },

    removeFonts: async () => {
      set({ fontsBusy: true, fontsError: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/fonts", { method: "DELETE" });
        set({ fontsBusy: false });
        apply(status);
      } catch (e) {
        set({ fontsError: errText(e), fontsBusy: false });
      }
    },

    updateFonts: async () => {
      set({ fontsBusy: true, fontsError: null });
      try {
        const status = await apiFetch<OfficeStatus>("/api/office/fonts/update", { method: "POST" });
        set({ fontsBusy: false });
        apply(status);
      } catch (e) {
        set({ fontsError: errText(e), fontsBusy: false });
      }
    },

    setError: (msg) => set({ error: msg }),
  };
});
