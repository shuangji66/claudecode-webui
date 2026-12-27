// 「运行时」页注册制改造后的呈现：守的是「说错了比不说更糟」与「自定义区绝不给装/更新按钮」。
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { RuntimesSettings } from "./RuntimesSettings";
import { SettingsToastProvider, SettingsToastViewport } from "./settings/SettingsToast";
import { useRuntimeRegistryStore } from "../../store/useRuntimeRegistryStore";
import { useAppStore } from "../../store/useAppStore";
import { askConfirm } from "../common/SystemDialogs";
import type {
  BuiltinRuntimeId,
  BuiltinRuntimeItem,
  CustomRuntimeItem,
  RuntimeRegistrySnapshot,
} from "../../transport/types";

vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

const idle = () => ({ phase: "done", note: "", error: "", running: false });

function builtinItem(id: BuiltinRuntimeId, patch: Partial<BuiltinRuntimeItem> = {}): BuiltinRuntimeItem {
  const titles: Record<BuiltinRuntimeId, string> = {
    sandbox: "0.8.0",
    node: "26.15.1",
    python: "3.14.10",
    libs: "Python 3.14.10",
    browser: "playwright 1.66.1",
    office: "libreoffice-kit 0.2.5",
    gh: "2.108.0",
    glab: "1.141.0",
    "lark-cli": "1.0.102",
    dws: "1.0.74",
    "wecom-cli": "1.3.6",
    fonts: "20240730+repack1-1",
  };
  const base: BuiltinRuntimeItem = {
    id,
    version: titles[id],
    installed: true,
    size_bytes: id === "sandbox" ? 47 << 10 : 100 << 20,
    update_available: false,
    job: idle(),
    can_install: true,
    can_cancel: id !== "sandbox",
    can_update: id !== "libs",
    can_check: id !== "libs",
    can_prune: id === "browser" || id === "office",
    can_remove: true,
    flags: [],
    notes: [],
  };
  return { ...base, ...patch };
}

function snapshot(builtinPatch: Partial<BuiltinRuntimeItem>[] = [], custom: CustomRuntimeItem[] = [], supported = true): RuntimeRegistrySnapshot {
  const ids: BuiltinRuntimeId[] = ["sandbox", "node", "python", "libs", "browser", "office", "fonts", "gh", "glab", "lark-cli", "dws", "wecom-cli"];
  return {
    supported,
    custom,
    builtin: ids.map((id) => {
      const p = builtinPatch.find((x) => x.id === id);
      return builtinItem(id, p);
    }),
  };
}

function setSnap(s: RuntimeRegistrySnapshot) {
  useRuntimeRegistryStore.setState({ snapshot: s });
}

/** 切换页签（标签后面带数量，用前缀匹配）。 */
function openTab(label: string) {
  const tab = screen.getAllByRole("tab").find((el) => (el.textContent ?? "").startsWith(label));
  if (!tab) throw new Error(`找不到页签：${label}`);
  fireEvent.click(tab);
}

beforeEach(() => {
  vi.mocked(askConfirm).mockReset();
  vi.mocked(askConfirm).mockResolvedValue(true);
  useRuntimeRegistryStore.setState({
    snapshot: null,
    loading: false,
    checking: false,
    error: null,
    busyIds: {},
    load: vi.fn().mockResolvedValue(undefined),
    runBuiltin: vi.fn().mockResolvedValue(undefined),
    removeBuiltin: vi.fn().mockResolvedValue(undefined),
    removeCustom: vi.fn().mockResolvedValue(undefined),
    checkAll: vi.fn().mockResolvedValue(undefined),
  });
  useAppStore.setState({ sessions: [], applySandbox: vi.fn(), loadSandboxStatus: vi.fn(), showToast: vi.fn() } as never);
});

describe("RuntimesSettings 内置托管分区", () => {
  it("全部内置项就绪时显示已安装，每行各有「重新安装」（Python 库也有），且不显示绝对路径", () => {
    setSnap(snapshot());
    const { container } = render(<RuntimesSettings />);
    // 默认停在「内置托管」页签：7 项基础运行时
    expect(screen.getAllByText("已安装")).toHaveLength(7);
    expect(screen.getAllByText("重新安装")).toHaveLength(7);
    openTab("内置可选");
    expect(screen.getAllByText("已安装")).toHaveLength(5);
    expect(screen.getAllByText("重新安装")).toHaveLength(5);
    expect(container.textContent).not.toContain("/data/");
  });

  it("已安装 / 重新安装 / 删除收在同一组，窄屏换行时整组下移不拆散", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    openTab("内置可选");
    const row = document.querySelector('[data-runtime="gh"]') as HTMLElement;
    const del = Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!;
    const group = del.closest("div.flex-wrap") as HTMLElement;
    expect(group).toBeTruthy();
    expect(group.contains(screen.getAllByText("已安装").find((el) => group.contains(el))!)).toBe(true);
    expect(Array.from(group.querySelectorAll("button")).map((b) => b.textContent)).toEqual([
      "重新安装",
      "删除",
    ]);
  });

  it("Python 库缺失时单独标安装，并给出「先装解释器」提示", () => {
    setSnap(
      snapshot([
        { id: "libs", installed: false, flags: ["need_python"], job: { phase: "", note: "", error: "", running: false } },
        { id: "python", installed: false, flags: [], job: { phase: "", note: "", error: "", running: false } },
      ]),
    );
    render(<RuntimesSettings />);
    expect(screen.getAllByText("安装").length).toBeGreaterThan(0);
    expect(screen.getByText(/先装 Python 解释器/)).toBeTruthy();
  });

  it("某一项安装失败只报错在自己的那一行，其余行仍为已安装", () => {
    setSnap(
      snapshot([
        {
          id: "libs",
          installed: false,
          job: { phase: "error", note: "", error: "runtimebin: 安装 Python 库失败: 连不上镜像", running: false },
        },
      ]),
    );
    render(<RuntimesSettings />);
    expect(screen.getAllByText("已安装")).toHaveLength(6);
    expect(screen.getByText(/连不上镜像/)).toBeTruthy();
  });

  it("平台不支持时禁用内置行安装按钮并提示", () => {
    setSnap(snapshot([], [], false));
    render(<RuntimesSettings />);
    expect(screen.getByText(/当前平台没有预编译的运行时/)).toBeTruthy();
    for (const btn of screen.getAllByText("重新安装")) {
      expect(btn.closest("button")?.hasAttribute("disabled")).toBe(true);
    }
  });

  it("某一项安装中只把那一行换成取消（sandbox 不支持取消时不提供取消），其余行不受影响", () => {
    setSnap(
      snapshot([
        { id: "node", job: { phase: "downloading", note: "正在下载 Node.js 26.15.1", error: "", running: true } },
      ]),
    );
    render(<RuntimesSettings />);
    expect(screen.getByText("取消")).toBeTruthy();
    expect(screen.getByText(/正在下载 Node.js/)).toBeTruthy();
    expect(screen.getAllByText("重新安装")).toHaveLength(6);
  });

  it("sandbox 不支持取消：即使 running 也没有可点的取消（不会误调接口）", () => {
    setSnap(
      snapshot([{ id: "sandbox", can_cancel: false, job: { phase: "downloading", note: "", error: "", running: true } }]),
    );
    render(<RuntimesSettings />);
    const cancel = screen.getByText("取消").closest("button");
    expect(cancel?.hasAttribute("disabled")).toBe(true);
  });

  it("node 只剩旧版本时说「需要更新」，按钮显示「更新」", () => {
    setSnap(snapshot([{ id: "node", installed: false, outdated: "26.15.0", flags: [] }]));
    render(<RuntimesSettings />);
    expect(screen.getByText("需要更新")).toBeTruthy();
    expect(screen.getByText(/旧版本 26\.15\.0/)).toBeTruthy();
    expect(screen.getByText("更新").closest("button")).toBeTruthy();
  });

  it("有在线更新时按钮显示「更新到 X」，点击走 update 动作", async () => {
    const runBuiltin = vi.fn().mockResolvedValue(undefined);
    useRuntimeRegistryStore.setState({ runBuiltin });
    setSnap(snapshot([{ id: "node", update_available: true, latest: "26.16.0", outdated: "26.16.0" }]));
    render(<RuntimesSettings />);
    fireEvent.click(screen.getByText("更新到 26.16.0").closest("button")!);
    await waitFor(() => expect(runBuiltin).toHaveBeenCalledWith("node", "update"));
  });

  it("libs 无独立更新线（can_update=false）时不因 update_available 出错或显示更新", () => {
    setSnap(snapshot([{ id: "libs", can_update: false, can_check: false, update_available: false, latest: undefined }]));
    render(<RuntimesSettings />);
    const row = document.querySelector('[data-runtime="libs"]') as HTMLElement;
    expect(row.textContent).toContain("重新安装");
    expect(row.textContent).not.toContain("更新到");
  });

  it("Python 库排在沙箱与 Node/Python 之后，顺序与描述符注册表一致", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    const sandbox = screen.getByText("命令沙箱依赖（bubblewrap）");
    const node = screen.getByText("Node.js");
    const office = screen.getByText("内置 Office 引擎（LibreOffice）");
    const fonts = screen.getByText("中文字体（Noto Serif / Sans CJK SC）");
    expect(sandbox.compareDocumentPosition(node) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(node.compareDocumentPosition(office) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(office.compareDocumentPosition(fonts) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("中文字体在「内置托管」页签里，可选 CLI 不在这一页", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    expect(document.querySelector('[data-runtime="fonts"]')).toBeTruthy();
    expect(document.querySelector('[data-runtime="gh"]')).toBeNull();
  });

  it("gh / glab / lark-cli / dws / wecom-cli 归到「内置可选」页签，不混在基础运行时里", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    openTab("内置可选");
    for (const id of ["gh", "glab", "lark-cli", "dws", "wecom-cli"]) {
      expect(document.querySelector(`[data-runtime="${id}"]`)).toBeTruthy();
    }
    expect(document.querySelector('[data-runtime="fonts"]')).toBeNull();
    expect(document.querySelector('[data-runtime="office"]')).toBeNull();
  });

  it("三个页签都在，默认停在「内置托管」，切页签只渲染该类的行", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    const labels = screen.getAllByRole("tab").map((el) => el.textContent);
    expect(labels).toEqual(["内置托管7", "内置可选5", "自定义添加"]);
    expect(screen.getAllByRole("tab")[0].getAttribute("aria-selected")).toBe("true");
    openTab("自定义添加");
    expect(document.querySelectorAll("[data-runtime]")).toHaveLength(0);
    expect(screen.getByText(/还没有自定义运行时/)).toBeTruthy();
  });

  it("删除内置运行时先二次确认，确认后调 removeBuiltin", async () => {
    const removeBuiltin = vi.fn().mockResolvedValue(undefined);
    useRuntimeRegistryStore.setState({ removeBuiltin });
    setSnap(snapshot());
    render(<RuntimesSettings />);
    const row = document.querySelector('[data-runtime="node"]') as HTMLElement;
    fireEvent.click(Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!);
    await waitFor(() => expect(removeBuiltin).toHaveBeenCalledWith("node"));
  });

  it("有旧版本残留时提供「清理旧版本」入口并调 prune", async () => {
    const runBuiltin = vi.fn().mockResolvedValue(undefined);
    useRuntimeRegistryStore.setState({ runBuiltin });
    setSnap(snapshot([{ id: "browser", stale_versions: ["1.65.0"] }]));
    render(<RuntimesSettings />);
    fireEvent.click(screen.getByText(/清理旧版本/).closest("button")!);
    await waitFor(() => expect(runBuiltin).toHaveBeenCalledWith("browser", "prune"));
  });

  it("gh / glab 标题带（可选）标记", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    openTab("内置可选");
    expect(screen.getByText("GitHub CLI（gh）（可选）")).toBeTruthy();
    expect(screen.getByText("GitLab CLI（glab）（可选）")).toBeTruthy();
  });

  it("页级「检查更新」调用统一 check 接口", async () => {
    const checkAll = vi.fn().mockResolvedValue(undefined);
    useRuntimeRegistryStore.setState({ checkAll, snapshot: snapshot() });
    render(<RuntimesSettings />);
    fireEvent.click(screen.getByText("检查更新").closest("button")!);
    await waitFor(() => expect(checkAll).toHaveBeenCalled());
  });
});

describe("RuntimesSettings 自定义添加分区", () => {
  const ffmpeg: CustomRuntimeItem = {
    name: "ffmpeg",
    version: "7.1",
    description: "音视频转码与封装命令行工具",
    source_type: "url",
    source_ref: "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-7.1.tar.xz",
    bins: [{ name: "ffmpeg", path: "bin/ffmpeg" }, { name: "ffprobe", path: "bin/ffprobe" }],
    installed_at: "2026-12-25T10:00:00Z",
    installed: true,
    commands: ["/data/runtime/custom/bin/ffmpeg", "/data/runtime/custom/bin/ffprobe"],
    size_bytes: 80 << 20,
  };

  it("空自定义区给出引导文案", () => {
    setSnap(snapshot());
    render(<RuntimesSettings />);
    openTab("自定义添加");
    expect(screen.getByText(/还没有自定义运行时/)).toBeTruthy();
  });

  it("已注册自定义运行时按规矩展示名称/版本/说明/来源/命令/占用，且只有删除按钮（没有安装、重装或更新）", () => {
    setSnap(snapshot([], [ffmpeg]));
    render(<RuntimesSettings />);
    openTab("自定义添加");
    const row = document.querySelector('[data-runtime="custom-ffmpeg"]') as HTMLElement;
    expect(row).toBeTruthy();
    expect(row.textContent).toContain("ffmpeg");
    expect(row.textContent).toContain("7.1");
    expect(row.textContent).toContain("音视频转码与封装命令行工具");
    expect(row.textContent).toContain("URL 直链");
    expect(row.textContent).toContain("命令：ffmpeg、ffprobe");
    expect(row.textContent).toContain("占用");
    const btns = Array.from(row.querySelectorAll("button")).map((b) => b.textContent);
    expect(btns).toEqual(["删除"]);
  });

  it("npm / pypi 来源显示对应来源类型", () => {
    setSnap(snapshot([], [
      { ...ffmpeg, name: "prettier", source_type: "npm", source_ref: "prettier@3.4.2" },
      { ...ffmpeg, name: "ruff", source_type: "pypi", source_ref: "ruff==0.14.0" },
    ]));
    render(<RuntimesSettings />);
    openTab("自定义添加");
    expect(document.querySelector('[data-runtime="custom-prettier"]')?.textContent).toContain("npm 包");
    expect(document.querySelector('[data-runtime="custom-ruff"]')?.textContent).toContain("PyPI 包");
  });

  it("磁盘文件缺失时显示警告但仍允许删除清理", () => {
    setSnap(snapshot([], [{ ...ffmpeg, installed: false, missing: ["ffmpeg"] }]));
    render(<RuntimesSettings />);
    openTab("自定义添加");
    const row = document.querySelector('[data-runtime="custom-ffmpeg"]') as HTMLElement;
    expect(row.textContent).toContain("不在磁盘上");
    expect(row.querySelectorAll("button")).toHaveLength(1);
  });

  it("删除自定义运行时需二次确认，确认后调 removeCustom(name)", async () => {
    const removeCustom = vi.fn().mockResolvedValue(undefined);
    useRuntimeRegistryStore.setState({ removeCustom });
    setSnap(snapshot([], [ffmpeg]));
    render(<RuntimesSettings />);
    openTab("自定义添加");
    const row = document.querySelector('[data-runtime="custom-ffmpeg"]') as HTMLElement;
    fireEvent.click(Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!);
    await waitFor(() => expect(removeCustom).toHaveBeenCalledWith("ffmpeg"));
  });

  it("取消确认时不删除", async () => {
    vi.mocked(askConfirm).mockResolvedValueOnce(false);
    const removeCustom = vi.fn();
    useRuntimeRegistryStore.setState({ removeCustom });
    setSnap(snapshot([], [ffmpeg]));
    render(<RuntimesSettings />);
    openTab("自定义添加");
    const row = document.querySelector('[data-runtime="custom-ffmpeg"]') as HTMLElement;
    fireEvent.click(Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!);
    await waitFor(() => expect(askConfirm).toHaveBeenCalled());
    expect(removeCustom).not.toHaveBeenCalled();
  });
});

describe("RuntimesSettings 检查更新提示", () => {
  it("提示弹在设置弹窗内容区顶部（SettingsToast），不走被弹窗压住的全局 toast", async () => {
    const globalToast = vi.fn();
    useAppStore.setState({ showToast: globalToast } as never);
    setSnap(snapshot());
    render(
      <SettingsToastProvider>
        <SettingsToastViewport />
        <RuntimesSettings />
      </SettingsToastProvider>,
    );
    fireEvent.click(screen.getByText("检查更新").closest("button")!);
    await waitFor(() => expect(screen.getByText("已安装的运行时均为最新版本")).toBeTruthy());
    expect(globalToast).not.toHaveBeenCalled();
  });

  it("未安装的运行时不产生行内检查失败提示，也不挡已安装项的检查结果", async () => {
    setSnap(
      snapshot([
        { id: "gh", installed: false, check_error: "timeout" },
        { id: "glab", installed: false, check_error: "connection refused" },
      ]),
    );
    render(
      <SettingsToastProvider>
        <SettingsToastViewport />
        <RuntimesSettings />
      </SettingsToastProvider>,
    );
    expect(screen.queryByText(/检查更新失败/)).toBeNull();
    fireEvent.click(screen.getByText("检查更新").closest("button")!);
    await waitFor(() => expect(screen.getByText("已安装的运行时均为最新版本")).toBeTruthy());
  });

  it("有更新时汇总只列已安装且可更新的项（含 gh / glab 标签）", async () => {
    setSnap(
      snapshot([
        { id: "node", update_available: true, latest: "26.16.0" },
        { id: "gh", update_available: true, latest: "2.109.0" },
        { id: "glab", installed: false, update_available: true, latest: "1.142.0" },
      ]),
    );
    render(
      <SettingsToastProvider>
        <SettingsToastViewport />
        <RuntimesSettings />
      </SettingsToastProvider>,
    );
    fireEvent.click(screen.getByText("检查更新").closest("button")!);
    await waitFor(() => expect(screen.getByText("发现可用更新：Node.js 26.16.0、gh 2.109.0")).toBeTruthy());
  });

  it("没有任何已安装的运行时时不弹「已是最新」提示", async () => {
    setSnap(
      snapshot(["sandbox", "node", "python", "libs", "browser", "office", "fonts", "gh", "glab", "lark-cli", "dws", "wecom-cli"].map((id) => ({
        id: id as BuiltinRuntimeId,
        installed: false,
      }))),
    );
    render(
      <SettingsToastProvider>
        <SettingsToastViewport />
        <RuntimesSettings />
      </SettingsToastProvider>,
    );
    let finish!: () => void;
    const pending = new Promise<void>((r) => { finish = r; });
    const checkAllMock = useRuntimeRegistryStore.getState().checkAll as ReturnType<typeof vi.fn>;
    checkAllMock.mockImplementation(async () => {
      useRuntimeRegistryStore.setState({ checking: true });
      await pending;
      useRuntimeRegistryStore.setState({ checking: false });
    });
    fireEvent.click(screen.getByText("检查更新").closest("button")!);
    await waitFor(() => expect(screen.getByText("检查中…")).toBeTruthy());
    finish();
    await waitFor(() => expect(screen.getByText("检查更新")).toBeTruthy());
    expect(screen.getByRole("status").textContent).toBe("");
  });
});
