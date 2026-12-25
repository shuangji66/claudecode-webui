// 「运行时」页的几处关键呈现。守的是「说错了比不说更糟」那几条。
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RuntimesSettings } from "./RuntimesSettings";
import { useRuntimesStore } from "../../store/useRuntimesStore";
import { useBrowserStore } from "../../store/useBrowserStore";
import { useOfficeStore } from "../../store/useOfficeStore";
import { useAppStore } from "../../store/useAppStore";
import { askConfirm } from "../common/SystemDialogs";
import type {
  BrowserStatus,
  OfficeStatus,
  RuntimeJobStatus,
  RuntimesStatus,
  SandboxStatus,
} from "../../transport/types";

vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

const idle = (): RuntimeJobStatus => ({ phase: "done", note: "", error: "", running: false });

function status(patch: Partial<RuntimesStatus> = {}): RuntimesStatus {
  return {
    root: "/data/runtime",
    supported: true,
    node: {
      version: "26.15.1",
      installed: true,
      path: "/data/runtime/node/26.15.1/bin/node",
      npm_path: "/data/runtime/node/26.15.1/bin/npm",
      version_actual: "v26.15.1",
      size_bytes: 232 << 20,
      outdated_version: "",
    },
    python: {
      uv_version: "0.13.13",
      py_version: "3.14.10",
      uv_path: "/data/runtime/python/uv/0.13.13/uv",
      installed: true,
      path: "/data/runtime/python/cpython-3.14.10-linux-x86_64-gnu/bin/python3",
      venv: "/data/runtime/python/office-venv/bin/python3",
      venv_installed: true,
      size_bytes: 400 << 20,
      venv_size_bytes: 130 << 20,
      outdated_version: "",
    },
    install: { node: idle(), python: idle(), libs: idle() },
    running: false,
    needed: false,
    ...patch,
  };
}

const BROWSER: BrowserStatus = {
  root: "/data/browser",
  playwright: "1.66.1",
  installed: true,
  node_path: "/usr/bin/node",
  node_version: "v26.15.1",
  kernels: [
    { id: "chromium", label: "Chromium 无头内核", version: "161.0.8219.4", build: "1260", installed: true, available: true },
  ],
  phase: "done",
  progress: 0,
  total: 0,
  note: "",
  error: "",
  source: "npmmirror",
  stale_versions: [],
  running: false,
  testing: false,
  size_bytes: 300 << 20,
};

function officeStatus(patch: Partial<OfficeStatus> = {}): OfficeStatus {
  return {
    root: "/data/office",
    kit_version: "0.2.5",
    engine_version: "0.2.4",
    engine_package: "@deepseek-ai/libreoffice-kit-linux-x64-glibc",
    installed: true,
    node_path: "/usr/bin/node",
    node_version: "v26.15.1",
    npm_path: "/usr/bin/npm",
    backend: "native",
    phase: "done",
    note: "",
    error: "",
    stale_versions: [],
    running: false,
    size_bytes: 260 << 20,
    python: {
      installed: true,
      version: "1",
      python: "/data/office/python/1/bin/python3",
      base_python: "/usr/bin/python3",
      packages: { "python-docx": "1.2.0", openpyxl: "3.1.5", "python-pptx": "1.0.2" },
      size_bytes: 70 << 20,
    },
    fonts: { version: "20240730+repack1-1", installed: true, running: false, size_bytes: 83 << 20 },
    ...patch,
  };
}

beforeEach(() => {
  vi.mocked(askConfirm).mockReset();
  vi.mocked(askConfirm).mockResolvedValue(true);
  useRuntimesStore.setState({
    status: null,
    error: null,
    busy: false,
    checking: false,
    load: vi.fn(),
    install: vi.fn(),
    cancel: vi.fn(),
    remove: vi.fn(),
    checkUpdates: vi.fn(),
    update: vi.fn(),
  });
  useBrowserStore.setState({
    status: null,
    error: null,
    busy: false,
    checking: false,
    load: vi.fn(),
    install: vi.fn(),
    cancel: vi.fn(),
    remove: vi.fn(),
    prune: vi.fn(),
    checkUpdates: vi.fn(),
    update: vi.fn(),
  });
  useOfficeStore.setState({
    status: null,
    error: null,
    busy: false,
    checking: false,
    fontsBusy: false,
    fontsError: null,
    load: vi.fn(),
    install: vi.fn(),
    cancel: vi.fn(),
    remove: vi.fn(),
    prune: vi.fn(),
    checkUpdates: vi.fn(),
    update: vi.fn(),
    installFonts: vi.fn(),
    cancelFonts: vi.fn(),
    removeFonts: vi.fn(),
    updateFonts: vi.fn(),
  });
  useAppStore.setState({
    sandbox: null,
    sandboxChecking: false,
    sandboxCheckError: null,
    loadSandboxStatus: vi.fn(),
    installSandbox: vi.fn().mockResolvedValue(true),
    removeSandbox: vi.fn().mockResolvedValue(true),
    checkSandboxUpdates: vi.fn(),
    updateSandbox: vi.fn().mockResolvedValue(true),
  } as never);
});

describe("RuntimesSettings", () => {
  it("三个运行时就绪时显示已安装，每行各有一个「重新安装」", () => {
    useRuntimesStore.setState({ status: status() });
    render(<RuntimesSettings />);
    expect(screen.getAllByText("已安装").length).toBe(3);
    // 三项各自一个按钮：页级不再有「安装运行时」这种「装哪个说不清」的入口。
    expect(screen.getAllByText("重新安装").length).toBe(3);
    expect(screen.queryByText("安装运行时")).toBeNull();
  });

  // 只装了 node、Python 库没装：生成文档不能用，这几行必须分开说话。
  it("Python 库缺失时单独标出来，且只有那一行的按钮是「安装」", () => {
    const s = status();
    s.python = { ...s.python, venv_installed: false };
    s.install = { node: idle(), python: idle(), libs: { phase: "", note: "", error: "", running: false } };
    useRuntimesStore.setState({ status: s });
    render(<RuntimesSettings />);
    expect(screen.getByText(/模型生成 docx \/ xlsx \/ pptx 用的/)).toBeTruthy();
    expect(screen.getAllByText("重新安装").length).toBe(2);
    expect(screen.getByText("安装").closest("button")).toBeTruthy();
    // 不再留一个空的「安装与更新」区块。
    expect(screen.queryByText("安装与更新")).toBeNull();
  });

  // **要点**：库装失败不能把已经装好的 node 也说成「未安装」，错误也只挂在库那一行。
  it("某一项失败时其余各项仍是已安装，错误只出现在自己那一行", () => {
    const s = status();
    s.python = { ...s.python, venv_installed: false };
    s.install = {
      node: idle(),
      python: idle(),
      libs: { phase: "error", note: "", error: "runtimebin: 安装 Python 库失败: 连不上镜像", running: false },
    };
    useRuntimesStore.setState({ status: s });
    render(<RuntimesSettings />);
    // node 与 python 两行仍「已安装」。
    expect(screen.getAllByText("已安装").length).toBe(2);
    expect(screen.getByText(/连不上镜像/)).toBeTruthy();
  });

  // 平台不支持时不让点安装（点了必然失败）。
  it("本平台不支持时禁用每一行的安装按钮", () => {
    useRuntimesStore.setState({ status: status({ supported: false }) });
    render(<RuntimesSettings />);
    expect(screen.getByText(/当前平台没有预编译的运行时/)).toBeTruthy();
    for (const btn of screen.getAllByText("重新安装")) {
      expect(btn.closest("button")?.hasAttribute("disabled")).toBe(true);
    }
  });

  it("某一项安装中只把那一行换成取消，其余行仍可操作", () => {
    useRuntimesStore.setState({
      status: status({
        running: true,
        install: {
          node: { phase: "downloading", note: "正在下载 Node.js 26.15.1", error: "", running: true },
          python: idle(),
          libs: idle(),
        },
      }),
    });
    render(<RuntimesSettings />);
    expect(screen.getByText("取消")).toBeTruthy();
    expect(screen.getByText(/正在下载 Node.js/)).toBeTruthy();
    // 另外两行还是「重新安装」——三项互不影响。
    expect(screen.getAllByText("重新安装").length).toBe(2);
  });

  // 装到哪个绝对路径是部署细节：界面上没人用得上，长路径在手机上还会折成两行。
  it("不显示运行时的绝对路径", () => {
    useRuntimesStore.setState({ status: status() });
    const { container } = render(<RuntimesSettings />);
    expect(container.textContent).not.toContain("/data/runtime");
  });

  // node 实测版本与钉的不一致时要露出来：那是「界面写着 26.15、实际跑别的」。
  it("node 实测版本不符时显示实情", () => {
    const s = status();
    s.node = { ...s.node, version_actual: "v20.11.0" };
    useRuntimesStore.setState({ status: s });
    render(<RuntimesSettings />);
    expect(screen.getByText(/实测 v20\.11\.0/)).toBeTruthy();
  });

  // 升级 ccweb 改了钉死的 node 版本之后，旧托管版本还在：要说「需要更新」，
  // 不能说「未安装」（用户明明装过）。按钮跟着改成「更新」。
  it("只剩旧版本时说需要更新并带出旧版本号", () => {
    const s = status();
    s.node = { ...s.node, installed: false, version_actual: "", outdated_version: "26.15.0" };
    s.needed = true;
    useRuntimesStore.setState({ status: s });
    render(<RuntimesSettings />);
    expect(screen.getByText("需要更新")).toBeTruthy();
    expect(screen.getByText(/旧版本 26\.15\.0/)).toBeTruthy();
    expect(screen.getByText("更新").closest("button")).toBeTruthy();
    // 另外两项仍是已安装 / 重新安装，不被 node 的更新状态带偏。
    expect(screen.getAllByText("已安装").length).toBe(2);
  });

  // 库装在解释器的 venv 里：没装解释器就点「安装库」必然失败，得先说清楚。
  it("Python 解释器没装时提示先装解释器", () => {
    const s = status();
    s.python = { ...s.python, installed: false, venv_installed: false };
    useRuntimesStore.setState({ status: s });
    render(<RuntimesSettings />);
    expect(screen.getByText(/先装 Python 解释器/)).toBeTruthy();
  });

  // 命令沙箱依赖（bubblewrap）也属于要托管的运行时，排在第一行。
  it("命令沙箱依赖放在列表第一行，可直接安装", async () => {
    const installSandbox = vi.fn().mockResolvedValue(true);
    const sb: SandboxStatus = {
      available: false,
      path: "",
      version: "",
      managed: false,
      dir: "/data/sandbox",
      note: "未安装 bubblewrap",
      size_bytes: 0,
    };
    useRuntimesStore.setState({ status: status() });
    useAppStore.setState({ sandbox: sb, installSandbox });
    render(<RuntimesSettings />);
    expect(screen.getByText("命令沙箱依赖（bubblewrap）")).toBeTruthy();
    expect(screen.getByText("未安装 bubblewrap")).toBeTruthy();
    // 排在 Node.js 之前。
    expect(
      screen.getByText("命令沙箱依赖（bubblewrap）").compareDocumentPosition(screen.getByText("Node.js")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    fireEvent.click(screen.getByText("安装").closest("button")!);
    await waitFor(() => expect(installSandbox).toHaveBeenCalled());
  });

  it("沙箱依赖可用时显示版本与来源（托管 / 系统），按钮变「重新安装」", () => {
    const sb: SandboxStatus = {
      available: true,
      path: "/data/sandbox/bwrap",
      version: "bubblewrap 0.8.0",
      managed: true,
      dir: "/data/sandbox",
      note: "",
      size_bytes: 47 << 10,
    };
    useAppStore.setState({ sandbox: sb });
    render(<RuntimesSettings />);
    expect(screen.getByText("0.8.0")).toBeTruthy();
    expect(screen.queryByText(/由本应用托管/)).toBeNull();
    expect(screen.getByText(/占用 47 KB/)).toBeTruthy();
    // 沙箱这一行的安装按钮变成「重新安装」（其余行还在读取中）。
    expect(screen.getAllByText("重新安装")).toHaveLength(1);
  });

  it("托管的沙箱依赖可删除（二次确认）；来自系统的那份不给删除", async () => {
    const removeSandbox = vi.fn().mockResolvedValue(true);
    const managed: SandboxStatus = {
      available: true,
      path: "/data/sandbox/bwrap",
      version: "bubblewrap 0.8.0",
      managed: true,
      dir: "/data/sandbox",
      note: "",
      size_bytes: 47 << 10,
    };
    useAppStore.setState({ sandbox: managed, removeSandbox });
    const { unmount } = render(<RuntimesSettings />);
    const row = document.querySelector('[data-runtime="sandbox"]') as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "删除" }));
    await waitFor(() => expect(removeSandbox).toHaveBeenCalledTimes(1));
    expect(vi.mocked(askConfirm)).toHaveBeenCalled();
    unmount();

    const system: SandboxStatus = { ...managed, managed: false, path: "/usr/bin/bwrap" };
    useAppStore.setState({ sandbox: system });
    render(<RuntimesSettings />);
    const sysRow = document.querySelector('[data-runtime="sandbox"]') as HTMLElement;
    expect(within(sysRow).getByText(/来自系统/)).toBeTruthy();
    expect(within(sysRow).queryByRole("button", { name: "删除" })).toBeNull();
  });

  // 每行都有同一套描述与元信息（占用 / 额外事实），加新运行时直接沿用这张行卡。
  it("每个运行时都有统一结构的描述与元信息", () => {
    const sb: SandboxStatus = {
      available: true,
      path: "/data/sandbox/bwrap",
      version: "bubblewrap 0.8.0",
      managed: true,
      dir: "/data/sandbox",
      note: "",
      size_bytes: 47 << 10,
    };
    useAppStore.setState({ sandbox: sb });
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({ status: BROWSER });
    useOfficeStore.setState({ status: officeStatus() });
    render(<RuntimesSettings />);
    const ids = ["sandbox", "node", "python", "libs", "browser", "office", "fonts"];
    for (const id of ids) {
      const row = document.querySelector(`[data-runtime="${id}"]`) as HTMLElement;
      expect(row, id).not.toBeNull();
      // 描述恒在（统一 <p> 位置），元信息统一带「占用」。
      expect(row.querySelector("p")).not.toBeNull();
      expect(within(row).getByText(/占用 /)).toBeTruthy();
    }
    // 内置浏览器 / Office 只报包名与版本，不摊内核版本 / engine 版本 / 引擎后端。
    const browserRow = document.querySelector('[data-runtime="browser"]') as HTMLElement;
    const officeRow = document.querySelector('[data-runtime="office"]') as HTMLElement;
    expect(within(browserRow).getByText("playwright 1.66.1")).toBeTruthy();
    expect(within(browserRow).queryByText(/Chromium 无头内核|161\.0\.8219\.4/)).toBeNull();
    expect(within(officeRow).getByText("libreoffice-kit 0.2.5")).toBeTruthy();
    expect(within(officeRow).queryByText(/engine 0\.2\.4|原生引擎/)).toBeNull();
  });

  // 浏览器 / Office 引擎 / 中文字体的**运行时**统一在这一页安装与管理；MCP 页只展示状态。
  it("内置浏览器、Office 引擎与中文字体与语言运行时同页管理", () => {
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({ status: BROWSER });
    useOfficeStore.setState({ status: officeStatus() });
    render(<RuntimesSettings />);
    expect(screen.getByText("内置浏览器（Playwright）")).toBeTruthy();
    expect(screen.getByText("内置 Office 引擎（LibreOffice）")).toBeTruthy();
    expect(screen.getByText("中文字体（Noto Serif / Sans CJK SC）")).toBeTruthy();
    expect(screen.getByText("playwright 1.66.1")).toBeTruthy();
    expect(screen.getByText(/libreoffice-kit 0\.2\.5/)).toBeTruthy();
    expect(screen.getByText("20240730+repack1-1")).toBeTruthy();
    // 六样都就绪：六处「已安装」、六颗「重新安装」。
    expect(screen.getAllByText("已安装").length).toBe(6);
    expect(screen.getAllByText("重新安装").length).toBe(6);
  });

  it("浏览器、Office 引擎与中文字体都可以直接在这一页安装", () => {
    const installBrowser = vi.fn();
    const installOffice = vi.fn();
    const installFonts = vi.fn();
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({ status: { ...BROWSER, installed: false, kernels: [] }, install: installBrowser });
    useOfficeStore.setState({
      status: officeStatus({
        installed: false,
        fonts: { version: "20240730+repack1-1", installed: false, running: false, size_bytes: 0 },
      }),
      install: installOffice,
      installFonts,
    });
    render(<RuntimesSettings />);
    const installs = screen.getAllByText("安装");
    expect(installs).toHaveLength(3);
    fireEvent.click(installs[0].closest("button")!);
    fireEvent.click(installs[1].closest("button")!);
    fireEvent.click(installs[2].closest("button")!);
    expect(installBrowser).toHaveBeenCalled();
    expect(installOffice).toHaveBeenCalled();
    expect(installFonts).toHaveBeenCalled();
  });

  it("中文字体有自己的下载与取消（不用跟着重下引擎）", () => {
    const cancelFonts = vi.fn();
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({ status: BROWSER });
    useOfficeStore.setState({
      status: officeStatus({
        fonts: { version: "20240730+repack1-1", installed: false, running: true, size_bytes: 0 },
      }),
      cancelFonts,
    });
    render(<RuntimesSettings />);
    expect(screen.getByText("正在下载中文字体（约 57MB）")).toBeTruthy();
    fireEvent.click(screen.getByText("取消").closest("button")!);
    expect(cancelFonts).toHaveBeenCalled();
  });

  it("浏览器与 Office 有旧版本残留时说「需要更新」，装好当前版本后可清理旧版本", () => {
    const pruneBrowser = vi.fn();
    const pruneOffice = vi.fn();
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({ status: { ...BROWSER, installed: false, stale_versions: ["1.63.0"] } });
    useOfficeStore.setState({ status: officeStatus({ installed: false, stale_versions: ["0.2.0"] }) });
    const { unmount } = render(<RuntimesSettings />);
    expect(screen.getAllByText("需要更新").length).toBe(2);
    expect(screen.getByText(/旧版本 1\.63\.0/)).toBeTruthy();
    expect(screen.getByText(/旧版本 0\.2\.0/)).toBeTruthy();
    expect(screen.getAllByText("更新").length).toBe(2);
    // 还没装好当前版本就不给清理旧版本：先装新的再清旧的。
    expect(screen.queryByRole("button", { name: /清理旧版本/ })).toBeNull();
    unmount();

    useBrowserStore.setState({ status: { ...BROWSER, stale_versions: ["1.63.0"] }, prune: pruneBrowser });
    useOfficeStore.setState({ status: officeStatus({ stale_versions: ["0.2.0"] }), prune: pruneOffice });
    render(<RuntimesSettings />);
    fireEvent.click(screen.getByRole("button", { name: /清理旧版本（1\.63\.0）/ }));
    fireEvent.click(screen.getByRole("button", { name: /清理旧版本（0\.2\.0）/ }));
    expect(pruneBrowser).toHaveBeenCalled();
    expect(pruneOffice).toHaveBeenCalled();
  });

  // 六样各自的「删除」都先二次确认，再删对应那一份（不会误删别的运行时）。
  it("删除运行时先二次确认，再删掉指到的那个运行时", async () => {
    const removeBase = vi.fn();
    const removeBrowser = vi.fn();
    const removeOffice = vi.fn();
    const removeFonts = vi.fn();
    useRuntimesStore.setState({ status: status(), remove: removeBase });
    useBrowserStore.setState({ status: BROWSER, remove: removeBrowser });
    useOfficeStore.setState({ status: officeStatus(), remove: removeOffice, removeFonts });
    render(<RuntimesSettings />);
    const deletes = screen.getAllByRole("button", { name: "删除" });
    expect(deletes).toHaveLength(6);

    fireEvent.click(deletes[0]); // Node.js
    await waitFor(() => expect(removeBase).toHaveBeenCalledWith("node"));
    fireEvent.click(deletes[3]); // 内置浏览器
    await waitFor(() => expect(removeBrowser).toHaveBeenCalled());
    fireEvent.click(deletes[4]); // 内置 Office 引擎
    await waitFor(() => expect(removeOffice).toHaveBeenCalled());
    fireEvent.click(deletes[5]); // 中文字体
    await waitFor(() => expect(removeFonts).toHaveBeenCalled());
    expect(askConfirm).toHaveBeenCalledTimes(4);
    expect(removeBase).toHaveBeenCalledTimes(1);
    // 删引擎不能顺手把字体也删了：两条接口分开。
    expect(removeOffice).toHaveBeenCalledTimes(1);
  });

  // uv 版本不再挂在 Python 行下方的元信息里（与「占用 …」挤在一行）。
  it("Python 行不在元信息里显示 uv 版本", () => {
    useRuntimesStore.setState({ status: status() });
    render(<RuntimesSettings />);
    expect(screen.getByText("3.14.10")).toBeTruthy();
    expect(screen.queryByText(/uv 0\.13\.13/)).toBeNull();
  });

  // 缺 node 时只说缺 node：不能把「测不了」伪装成「引擎起不来」，否则下载的
  // 运行时明明没问题却长期挂着红字。
  it("缺少 node 时不显示「引擎起不来」", () => {
    useRuntimesStore.setState({ status: status() });
    useOfficeStore.setState({
      status: officeStatus({ installed: true, node_path: "", backend: "unavailable" }),
    });
    render(<RuntimesSettings />);
    expect(screen.getByText(/缺少 node：内置 Office/)).toBeTruthy();
    expect(screen.queryByText(/引擎起不来/)).toBeNull();
  });

  // 页头不再写一长串能力说明（只在各行的按钮/元信息里体现）。
  it("页头只保留一句话简介，不写安装/更新说明", () => {
    render(<RuntimesSettings />);
    expect(screen.queryByText(/每一项都在这里单独安装/)).toBeNull();
    expect(screen.queryByText(/更新成功后自动删除旧版本/)).toBeNull();
  });

  // 管理动作需要的警告不能省：浏览器缺 node、Office 引擎起不来、字体没装。
  it("缺少依赖或引擎起不来时在对应行里说清楚", () => {
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({ status: { ...BROWSER, installed: false, node_path: "", kernels: [] } });
    useOfficeStore.setState({
      status: officeStatus({
        backend: "unavailable",
        fonts: { version: "20240730+repack1-1", installed: false, running: false, error: "镜像超时", size_bytes: 0 },
      }),
    });
    render(<RuntimesSettings />);
    expect(screen.getByText(/缺少 node：内置浏览器/)).toBeTruthy();
    expect(screen.getByText(/引擎起不来/)).toBeTruthy();
    expect(screen.getByText(/中文文档会整页显示成方块/)).toBeTruthy();
    expect(screen.getByText("镜像超时")).toBeTruthy();
  });

  // 「检查更新」是页级动作：六项一起查（Node/Python/沙箱/浏览器/Office 引擎/字体）。
  it("检查更新按钮触发全部通道的 checkUpdates，任一通道检查中禁用", async () => {
    const checkRuntime = vi.fn();
    const checkBrowser = vi.fn();
    const checkOffice = vi.fn();
    const checkSandbox = vi.fn();
    useRuntimesStore.setState({ status: status(), checkUpdates: checkRuntime });
    useBrowserStore.setState({ status: BROWSER, checkUpdates: checkBrowser });
    useOfficeStore.setState({ status: officeStatus(), checkUpdates: checkOffice });
    useAppStore.setState({ checkSandboxUpdates: checkSandbox } as never);
    const { unmount } = render(<RuntimesSettings />);
    fireEvent.click(screen.getByRole("button", { name: /检查更新/ }));
    await waitFor(() => {
      expect(checkRuntime).toHaveBeenCalled();
      expect(checkBrowser).toHaveBeenCalled();
      expect(checkOffice).toHaveBeenCalled();
      expect(checkSandbox).toHaveBeenCalled();
    });
    unmount();

    const checkUpdates = vi.fn();
    useRuntimesStore.setState({ status: status(), checking: true, checkUpdates });
    render(<RuntimesSettings />);
    const busyBtn = screen.getByRole("button", { name: /检查中/ });
    expect(busyBtn.hasAttribute("disabled")).toBe(true);
    fireEvent.click(busyBtn);
    expect(checkUpdates).not.toHaveBeenCalled();
  });

  // 有在线更新时：该行显示「需要更新」+「最新 X」，按钮换成「更新到 X」并走 update，
  // 不是重装当前版本（install）。
  it("Node.js / Python 有可用更新时按钮变「更新到 X」并调用 update", () => {
    const install = vi.fn();
    const update = vi.fn();
    const s = status();
    s.node = { ...s.node, latest: "26.16.0", update_available: true };
    s.python = { ...s.python, latest: "3.14.11", update_available: true };
    useRuntimesStore.setState({ status: s, install, update });
    render(<RuntimesSettings />);
    expect(screen.getAllByText("需要更新")).toHaveLength(2);
    expect(screen.getByText(/最新 26\.16\.0/)).toBeTruthy();
    expect(screen.getByText(/最新 3\.14\.11/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /更新到 26\.16\.0/ }));
    fireEvent.click(screen.getByRole("button", { name: /更新到 3\.14\.11/ }));
    expect(update).toHaveBeenNthCalledWith(1, "node");
    expect(update).toHaveBeenNthCalledWith(2, "python");
    expect(install).not.toHaveBeenCalled();
  });

  // 解绑后的沙箱 / 浏览器 / Office 引擎 / 字体同样走「检查更新 → 更新到 X」，
  // 不再只能靠重装当前版本。
  it("沙箱、浏览器、Office 引擎与字体有可用更新时走各自的 update", async () => {
    const installBrowser = vi.fn();
    const updateBrowser = vi.fn();
    const installOffice = vi.fn();
    const updateOffice = vi.fn();
    const installFonts = vi.fn();
    const updateFonts = vi.fn();
    const installSandbox = vi.fn().mockResolvedValue(true);
    const updateSandbox = vi.fn().mockResolvedValue(true);
    useRuntimesStore.setState({ status: status() });
    useBrowserStore.setState({
      status: { ...BROWSER, latest: "1.67.0", update_available: true },
      install: installBrowser,
      update: updateBrowser,
    });
    useOfficeStore.setState({
      status: officeStatus({
        latest: "0.3.0",
        update_available: true,
        fonts: {
          version: "20240730+repack1-1",
          installed: true,
          running: false,
          size_bytes: 83 << 20,
          latest: "20250718+repack1-1",
          update_available: true,
        },
      }),
      install: installOffice,
      update: updateOffice,
      installFonts,
      updateFonts,
    });
    useAppStore.setState({
      sandbox: {
        available: true,
        path: "/data/sandbox/bwrap",
        version: "bubblewrap 0.8.0",
        managed: true,
        dir: "/data/sandbox",
        note: "",
        size_bytes: 47 << 10,
        latest: "0.9.0-1",
        update_available: true,
      } satisfies SandboxStatus,
      installSandbox,
      updateSandbox,
    } as never);
    render(<RuntimesSettings />);
    expect(screen.getAllByText("需要更新")).toHaveLength(4);
    expect(screen.getByText(/最新 1\.67\.0/)).toBeTruthy();
    expect(screen.getByText(/最新 0\.3\.0/)).toBeTruthy();
    expect(screen.getByText(/最新 20250718\+repack1-1/)).toBeTruthy();
    expect(screen.getByText(/最新 0\.9\.0-1/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /更新到 1\.67\.0/ }));
    fireEvent.click(screen.getByRole("button", { name: /更新到 0\.3\.0/ }));
    fireEvent.click(screen.getByRole("button", { name: /更新到 20250718\+repack1-1/ }));
    fireEvent.click(screen.getByRole("button", { name: /更新到 0\.9\.0-1/ }));
    await waitFor(() => expect(updateSandbox).toHaveBeenCalled());
    expect(updateBrowser).toHaveBeenCalled();
    expect(updateOffice).toHaveBeenCalled();
    expect(updateFonts).toHaveBeenCalled();
    expect(installBrowser).not.toHaveBeenCalled();
    expect(installOffice).not.toHaveBeenCalled();
    expect(installFonts).not.toHaveBeenCalled();
    expect(installSandbox).not.toHaveBeenCalled();
  });

  it("检查更新失败时在对应行的警告里说清原因", () => {
    const s = status();
    s.node = { ...s.node, check_error: "连不上镜像" };
    useRuntimesStore.setState({ status: s });
    useBrowserStore.setState({ status: { ...BROWSER, check_error: "npm 超时" } });
    useOfficeStore.setState({
      status: officeStatus({
        check_error: "Office 源超时",
        fonts: {
          version: "20240730+repack1-1",
          installed: true,
          running: false,
          size_bytes: 83 << 20,
          check_error: "字体索引超时",
        },
      }),
    });
    useAppStore.setState({
      sandbox: {
        available: true,
        path: "/data/sandbox/bwrap",
        version: "bubblewrap 0.8.0",
        managed: true,
        dir: "/data/sandbox",
        note: "",
        size_bytes: 47 << 10,
        check_error: "Debian 索引超时",
      } satisfies SandboxStatus,
    } as never);
    render(<RuntimesSettings />);
    expect(screen.getByText(/检查更新失败：连不上镜像/)).toBeTruthy();
    expect(screen.getByText(/检查更新失败：npm 超时/)).toBeTruthy();
    expect(screen.getByText(/检查更新失败：Office 源超时/)).toBeTruthy();
    expect(screen.getByText(/检查更新失败：字体索引超时/)).toBeTruthy();
    expect(screen.getByText(/检查更新失败：Debian 索引超时/)).toBeTruthy();
  });

  // 状态还没回来时只说「读取中」，不要先摆一句「未安装」或一颗点了必然失败的按钮。
  it("运行时状态还没回来时不谎称未安装", () => {
    render(<RuntimesSettings />);
    expect(screen.getAllByText("读取中…").length).toBe(7);
    expect(screen.queryByText("未安装")).toBeNull();
  });
});
