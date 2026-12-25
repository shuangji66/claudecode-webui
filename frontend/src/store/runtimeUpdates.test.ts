// 各运行时 store 的检查更新 / 更新接口：守的是「按钮打到正确的路由、状态落回 store」。
// 特别是 Office 的引擎与字体共用一份状态，两个检查必须顺序发、避免响应乱序互相覆盖。
import { beforeEach, describe, expect, it, vi } from "vitest";

const apiFetch = vi.fn(async (_path: string, _init?: RequestInit): Promise<unknown> => ({}));

vi.mock("../lib/runtime", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/runtime")>();
  return { ...actual, apiFetch };
});

const { useRuntimesStore } = await import("./useRuntimesStore");
const { useBrowserStore } = await import("./useBrowserStore");
const { useOfficeStore } = await import("./useOfficeStore");
const { useAppStore } = await import("./useAppStore");

const fontsBase = { version: "20240730+repack1-1", installed: true, running: false, size_bytes: 1 };

function office(patch: Record<string, unknown> = {}) {
  return {
    root: "/data/office",
    kit_version: "0.2.5",
    engine_version: "0.2.4",
    engine_package: "@pkg",
    installed: true,
    node_path: "/usr/bin/node",
    node_version: "v26",
    npm_path: "/usr/bin/npm",
    backend: "native",
    phase: "done",
    note: "",
    error: "",
    stale_versions: [],
    running: false,
    size_bytes: 1,
    python: { installed: true, version: "1", python: "", base_python: "", packages: {}, size_bytes: 1 },
    fonts: { ...fontsBase },
    ...patch,
  };
}

function sandbox(patch: Record<string, unknown> = {}) {
  return {
    available: true,
    path: "/data/sandbox/bwrap",
    version: "bubblewrap 0.8.0",
    managed: true,
    dir: "/data/sandbox",
    note: "",
    size_bytes: 1,
    ...patch,
  };
}

beforeEach(() => {
  apiFetch.mockReset();
  useRuntimesStore.setState({ status: null, error: null, busy: false, checking: false });
  useBrowserStore.setState({ status: null, error: null, busy: false, checking: false });
  useOfficeStore.setState({ status: null, error: null, busy: false, checking: false, fontsBusy: false, fontsError: null });
  useAppStore.setState({
    sandbox: null,
    sandboxChecking: false,
    settings: { locale: "zh" } as never,
    runtimesMissing: false,
    runtimesOutdated: false,
    runtimeCoreMissing: false,
    runtimeCoreOutdated: false,
    runtimeBrowserOutdated: false,
    runtimeOfficeOutdated: false,
  });
});

describe("运行时在线检查与更新 store", () => {
  it("Office 引擎与字体检查顺序请求，最终状态同时保留两项结果", async () => {
    const calls: string[] = [];
    apiFetch.mockImplementation(async (path: string) => {
      calls.push(path);
      if (path === "/api/office/check") {
        return office({ latest: "0.3.0", update_available: true });
      }
      if (path === "/api/office/fonts/check") {
        return office({
          latest: "0.3.0",
          update_available: true,
          fonts: { ...fontsBase, latest: "20250718+repack1-1", update_available: true },
        });
      }
      throw new Error("unexpected " + path);
    });
    await useOfficeStore.getState().checkUpdates();
    expect(calls).toEqual(["/api/office/check", "/api/office/fonts/check"]);
    const st = useOfficeStore.getState().status!;
    expect(st.latest).toBe("0.3.0");
    expect(st.fonts?.latest).toBe("20250718+repack1-1");
    expect(useOfficeStore.getState().checking).toBe(false);
  });

  it("浏览器检查 / 更新打到对应接口并清掉请求中标志", async () => {
    const browser = {
      root: "/data/browser",
      playwright: "1.66.1",
      installed: true,
      node_path: "/usr/bin/node",
      node_version: "v26",
      kernels: [],
      phase: "done",
      progress: 0,
      total: 0,
      note: "",
      error: "",
      source: "npmmirror",
      stale_versions: [],
      running: false,
      testing: false,
    };
    apiFetch
      .mockResolvedValueOnce({ ...browser, latest: "1.67.0", update_available: true })
      .mockResolvedValueOnce({ ...browser, running: true, phase: "downloading" });
    await useBrowserStore.getState().checkUpdates();
    expect(apiFetch).toHaveBeenNthCalledWith(1, "/api/browser/check", { method: "POST" });
    expect(useBrowserStore.getState().status?.latest).toBe("1.67.0");
    expect(useBrowserStore.getState().checking).toBe(false);

    await useBrowserStore.getState().update();
    expect(apiFetch).toHaveBeenNthCalledWith(2, "/api/browser/update", { method: "POST" });
    expect(useBrowserStore.getState().status?.running).toBe(true);
    expect(useBrowserStore.getState().busy).toBe(false);
  });

  it("沙箱检查 / 更新打到对应接口并回写 sandbox 状态", async () => {
    apiFetch
      .mockResolvedValueOnce(sandbox({ latest: "0.9.0-1", update_available: true }))
      .mockResolvedValueOnce(sandbox({ version: "bubblewrap 0.9.0" }));
    await useAppStore.getState().checkSandboxUpdates();
    expect(apiFetch).toHaveBeenNthCalledWith(1, "/api/sandbox/check", { method: "POST" });
    expect(useAppStore.getState().sandbox?.latest).toBe("0.9.0-1");
    expect(useAppStore.getState().sandboxChecking).toBe(false);

    const ok = await useAppStore.getState().updateSandbox();
    expect(apiFetch).toHaveBeenNthCalledWith(2, "/api/sandbox/update", { method: "POST" });
    expect(ok).toBe(true);
    expect(useAppStore.getState().sandbox?.version).toBe("bubblewrap 0.9.0");
  });
});
