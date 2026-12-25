// 「内置 Office」MCP 卡片：只展示能力与状态，不管理运行时。
//
// LibreOffice 引擎 / 中文字体 / Python 库的下载、更新、删除统一在「设置 → 运行时」；
// 卡片上任何安装 / 删除 / 取消按钮都会把入口拆回两处。
import { describe, expect, it, vi, beforeEach } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { OfficeSettings } from "./OfficeSettings";
import { useOfficeStore } from "../../store/useOfficeStore";
import { useRuntimesStore } from "../../store/useRuntimesStore";
import type { OfficeStatus, RuntimesStatus } from "../../transport/types";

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

function runtimesStatus(pyReady = true): RuntimesStatus {
  return {
    root: "/data/runtime",
    supported: true,
    node: { version: "26.15.1", installed: pyReady, path: "", npm_path: "", version_actual: "", size_bytes: 0, outdated_version: "" },
    python: {
      uv_version: "0.13.13",
      py_version: "3.14.10",
      uv_path: "",
      installed: pyReady,
      path: "",
      venv: "/data/runtime/python/office-venv/bin/python3",
      venv_installed: pyReady,
      size_bytes: 0,
      outdated_version: "",
    },
    install: {
      node: { phase: "done", note: "", error: "", running: false },
      python: { phase: "done", note: "", error: "", running: false },
      libs: { phase: "done", note: "", error: "", running: false },
    },
    running: false,
    needed: !pyReady,
  };
}

beforeEach(() => {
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
  useRuntimesStore.setState({ status: runtimesStatus(), error: null, busy: false, load: vi.fn() });
});

function mount(patch: Partial<OfficeStatus> = {}, pyReady = true) {
  useOfficeStore.setState({ status: officeStatus(patch) });
  useRuntimesStore.setState({ status: runtimesStatus(pyReady) });
  render(<OfficeSettings />);
  return screen.getByRole("button", { name: /内置 Office/ });
}

describe("OfficeSettings 内置 Office 卡片", () => {
  it("只展示说明与状态：展开后指向「设置 → 运行时」，没有任何运行时管理按钮", () => {
    const header = mount();
    expect(header).toHaveTextContent("已就绪");
    expect(header).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(header);
    expect(screen.getByText(/让模型生成 docx \/ xlsx \/ pptx/)).toBeTruthy();
    expect(
      screen.getByText(/运行时（LibreOffice 引擎与中文字体）和生成文档用的 Python 库，都在「设置 → 运行时」里下载/),
    ).toBeTruthy();
    // 整张卡只有折叠标题一个按钮；安装 / 下载 / 删除 / 取消 / 清理都不在这里。
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: /安装|重新安装|下载并启用|删除|取消|清理旧版本/ })).toBeNull();
    // 运行时明细（版本号 / 字体版本 / Python 版本）不在 MCP 卡里重复摊开。
    expect(screen.queryByText(/0\.2\.5/)).toBeNull();
    expect(screen.queryByText(/20240730\+repack1-1/)).toBeNull();
    expect(screen.queryByText(/3\.14\.10/)).toBeNull();
  });

  it("摘要覆盖未装 / 缺依赖 / 引擎起不来 / 缺库 / 缺字体", () => {
    const cases: [Partial<OfficeStatus>, boolean, string][] = [
      [{ installed: false, stale_versions: [] }, true, "未安装"],
      [{ installed: false, stale_versions: ["0.2.0"] }, true, "需要更新"],
      [{ installed: false, engine_package: "" }, true, "本平台不支持"],
      [{ installed: false, node_path: "" }, true, "缺少 node"],
      [{ installed: false, npm_path: "" }, true, "缺少 npm"],
      [{ installed: true, backend: "unavailable" }, true, "引擎起不来"],
      [{ installed: true }, false, "能看不能生成"],
      [{ installed: true, fonts: { version: "x", installed: false, running: false, size_bytes: 0 } }, true, "缺少中文字体"],
    ];
    for (const [patch, pyReady, want] of cases) {
      useOfficeStore.setState({ status: null });
      useOfficeStore.setState({ status: null });
      render(<OfficeSettings />);
      cleanup();
      const header = mount(patch, pyReady);
      expect(header).toHaveTextContent(want);
      cleanup();
    }
  });

  it("安装中摘要显示阶段，但卡片里没有取消按钮", () => {
    const header = mount({ installed: false, running: true, phase: "downloading" });
    expect(header).toHaveTextContent("正在下载");
    fireEvent.click(header);
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByText("取消")).toBeNull();
  });
});
