// 「设置 → 运行时」注册制数据层：只对接统一门面 `/api/runtimes/registry`。
//
// 为什么单独一个 store 而不是复用 useRuntimesStore / useBrowserStore / useOfficeStore：
// 那三个 store 同时服务 MCP 页卡片（读 kernels、backend、venv 等详细字段）与首屏横幅，
// 而运行时页需要的是「七个内置一行一个 + 自定义清单一组」的统一视图。
// 每次门面状态落地后顺手调 useAppStore 的横幅 setter 同步首屏提示，两个入口不会各说各话。
import { create } from "zustand";
import { apiFetch } from "../lib/runtime";
import { errText } from "../lib/errors";
import type {
  BuiltinRuntimeId,
  RuntimeRegistrySnapshot,
  RuntimesStatus,
  BrowserStatus,
  OfficeStatus,
} from "../transport/types";
import { useAppStore } from "./useAppStore";

export type BuiltinAction = "install" | "cancel" | "check" | "update" | "prune";

interface RuntimeRegistryState {
  snapshot: RuntimeRegistrySnapshot | null;
  loading: boolean;
  checking: boolean;
  error: string | null;
  /** 某一项在跑自己的 HTTP 请求（安装/删除确认后防连点）。 */
  busyIds: Record<string, boolean>;

  load: () => Promise<void>;
  runBuiltin: (id: BuiltinRuntimeId, action: BuiltinAction) => Promise<void>;
  removeBuiltin: (id: BuiltinRuntimeId) => Promise<void>;
  removeCustom: (name: string) => Promise<void>;
  checkAll: () => Promise<void>;
}

let pollTimer: ReturnType<typeof setInterval> | null = null;

function syncPolling(hasRunning: boolean) {
  if (!hasRunning) {
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
    return;
  }
  if (pollTimer) return;
  pollTimer = setInterval(() => void useRuntimeRegistryStore.getState().load(), 1500);
}

export const useRuntimeRegistryStore = create<RuntimeRegistryState>((set, get) => {
  const apply = (snapshot: RuntimeRegistrySnapshot) => {
    set({ snapshot, error: null });
    const hasRunning = snapshot.builtin.some((b) => b.job?.running);
    syncPolling(hasRunning);

    // 同步对话页顶部的「托管运行时缺失 / 需更新」横幅（复用现有判定逻辑，不重写一份）。
    const byId = Object.fromEntries(snapshot.builtin.map((b) => [b.id, b]));
    const lang = useRuntimesLegacyShape(byId);
    useAppStore.getState().setRuntimesMissing(lang);
    if (byId.browser) {
      const b = byId.browser;
      useAppStore.getState().setBrowserRuntimeStatus({
        installed: b.installed,
        playwright: b.version.replace(/^playwright\s+/, ""),
        stale_versions: b.stale_versions ?? [],
      } as BrowserStatus);
    }
    if (byId.office) {
      const o = byId.office;
      useAppStore.getState().setOfficeRuntimeStatus({
        installed: o.installed,
        kit_version: o.version.replace(/^libreoffice-kit\s+/, ""),
        stale_versions: o.stale_versions ?? [],
      } as OfficeStatus);
    }
    // 沙箱状态同步回 useAppStore（CLI 页权限档位与菜单可用性读它）。
    if (byId.sandbox) {
      void useAppStore.getState().loadSandboxStatus();
    }
  };

  const withBusy = async (key: string, fn: () => Promise<void>) => {
    set({ busyIds: { ...get().busyIds, [key]: true }, error: null });
    try {
      await fn();
    } catch (e) {
      set({ error: errText(e) });
    } finally {
      set({ busyIds: { ...get().busyIds, [key]: false } });
    }
  };

  return {
    snapshot: null,
    loading: false,
    checking: false,
    error: null,
    busyIds: {},

    load: async () => {
      try {
        const snap = await apiFetch<RuntimeRegistrySnapshot>("/api/runtimes/registry");
        apply(snap);
      } catch (e) {
        set({ error: errText(e) });
      }
    },

    runBuiltin: (id, action) =>
      withBusy(`${id}:${action}`, async () => {
        await apiFetch(`/api/runtimes/builtin/${action}`, {
          method: "POST",
          body: JSON.stringify({ id }),
        });
        await get().load();
      }),

    removeBuiltin: (id) =>
      withBusy(`${id}:remove`, async () => {
        await apiFetch(`/api/runtimes/builtin?id=${encodeURIComponent(id)}`, { method: "DELETE" });
        await get().load();
        if (id === "sandbox") {
          // 沙箱删掉后若开关仍开着，按老口径自动关闭并重开存活会话（applySandbox(false)）。
          const app = useAppStore.getState();
          if (!app.sandbox?.available && (app.settings?.sandbox_enabled ?? false)) {
            await app.applySandbox(false);
          }
        }
      }),

    removeCustom: (name) =>
      withBusy(`custom:${name}`, async () => {
        await apiFetch(`/api/runtimes/custom?name=${encodeURIComponent(name)}`, { method: "DELETE" });
        await get().load();
      }),

    checkAll: async () => {
      set({ checking: true, error: null });
      try {
        await apiFetch("/api/runtimes/builtin/check", { method: "POST", body: JSON.stringify({}) });
        await get().load();
      } catch (e) {
        set({ error: errText(e) });
      } finally {
        set({ checking: false });
      }
    },
  };
});

/** 把统一门面的内置项折回横幅判定需要的 RuntimesStatus 最小形状。 */
function useRuntimesLegacyShape(byId: Record<string, { installed: boolean; version: string; outdated?: string; latest?: string; update_available: boolean; size_bytes: number; job?: { phase: string; note: string; error: string; running: boolean }; check_error?: string }>): RuntimesStatus {
  const idle = { phase: "", note: "", error: "", running: false };
  const node = byId.node;
  const py = byId.python;
  const libs = byId.libs;
  const anyRunning = Boolean(node?.job?.running || py?.job?.running || libs?.job?.running);
  const pyInstalled = Boolean(py?.installed);
  const libsInstalled = Boolean(libs?.installed);
  return {
    root: "",
    supported: true,
    node: {
      version: node?.version ?? "",
      installed: Boolean(node?.installed),
      path: "",
      npm_path: "",
      version_actual: "",
      size_bytes: node?.size_bytes ?? 0,
      outdated_version: node?.outdated ?? "",
      latest: node?.latest,
      update_available: node?.update_available,
      check_error: node?.check_error,
    },
    python: {
      uv_version: "",
      py_version: py?.version ?? "",
      uv_path: "",
      installed: pyInstalled,
      path: "",
      venv: "",
      venv_installed: libsInstalled,
      size_bytes: py?.size_bytes ?? 0,
      venv_size_bytes: libs?.size_bytes ?? 0,
      outdated_version: py?.outdated ?? "",
      latest: py?.latest,
      update_available: py?.update_available,
      check_error: py?.check_error,
    },
    install: {
      node: node?.job ?? idle,
      python: py?.job ?? idle,
      libs: libs?.job ?? idle,
    },
    running: anyRunning,
    needed: !(Boolean(node?.installed) && pyInstalled && libsInstalled),
  };
}
