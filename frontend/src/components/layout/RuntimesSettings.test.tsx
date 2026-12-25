// 「运行时」页的几处关键呈现。守的是「说错了比不说更糟」那几条。
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { RuntimesSettings } from "./RuntimesSettings";
import { useRuntimesStore } from "../../store/useRuntimesStore";
import { useBrowserStore } from "../../store/useBrowserStore";
import { useOfficeStore } from "../../store/useOfficeStore";
import { askConfirm } from "../common/SystemDialogs";
import type {
  BrowserStatus,
  OfficeStatus,
  RuntimeJobStatus,
  RuntimesStatus,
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
    load: vi.fn(),
    install: vi.fn(),
    cancel: vi.fn(),
    remove: vi.fn(),
  });
  useBrowserStore.setState({
    status: null,
    error: null,
    busy: false,
    load: vi.fn(),
    install: vi.fn(),
    cancel: vi.fn(),
    remove: vi.fn(),
    prune: vi.fn(),
  });
  useOfficeStore.setState({
    status: null,
    error: null,
    busy: false,
    fontsBusy: false,
    fontsError: null,
    load: vi.fn(),
    install: vi.fn(),
    cancel: vi.fn(),
    remove: vi.fn(),
    prune: vi.fn(),
    installFonts: vi.fn(),
    cancelFonts: vi.fn(),
    removeFonts: vi.fn(),
  });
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
    expect(screen.getByText(/模型生成文档需要它/)).toBeTruthy();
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

  // 状态还没回来时只说「读取中」，不要先摆一句「未安装」或一颗点了必然失败的按钮。
  it("运行时状态还没回来时不谎称未安装", () => {
    render(<RuntimesSettings />);
    expect(screen.getAllByText("读取中…").length).toBe(6);
    expect(screen.queryByText("未安装")).toBeNull();
  });
});
