// 「内置浏览器」MCP 卡片：只展示能力与状态，不在这里管理运行时。
//
// 运行时（Playwright / Chromium 内核）的下载、更新、删除统一在「设置 → 运行时」；
// 卡片上出现任何安装 / 删除 / 取消按钮都是把入口又拆回两处。
import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { BrowserSettings } from "./BrowserSettings";
import { useBrowserStore } from "../../store/useBrowserStore";
import type { BrowserStatus } from "../../transport/types";

const STATUS: BrowserStatus = {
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

beforeEach(() => {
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
});

function mount(patch: Partial<BrowserStatus> = {}) {
  useBrowserStore.setState({ status: { ...STATUS, ...patch } });
  render(<BrowserSettings />);
  return screen.getByRole("button", { name: /内置浏览器/ });
}

describe("BrowserSettings 内置浏览器卡片", () => {
  it("只展示说明与状态：展开后指向「设置 → 运行时」，没有任何运行时管理按钮", () => {
    const header = mount();
    expect(header).toHaveTextContent("已就绪");
    expect(header).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(header);
    expect(screen.getByText(/让模型用真实浏览器打开页面/)).toBeTruthy();
    expect(screen.getByText(/运行时（Playwright 与 Chromium 内核）在「设置 → 运行时」里下载/)).toBeTruthy();
    // 整张卡只有一个可点元素：折叠标题本身。安装 / 重装 / 删除 / 取消 / 清理都不在这里。
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: /安装|重新安装|删除|取消|清理旧版本/ })).toBeNull();
    // 内核版本 / 构建号这类运行时细节也归运行时页，MCP 卡不重复摊一遍。
    expect(screen.queryByText(/161\.0\.8219\.4/)).toBeNull();
    expect(screen.queryByText(/build 1260/)).toBeNull();
  });

  it("按状态给出摘要：未安装 / 需要更新 / 缺少 node / 内核起不来", () => {
    for (const [patch, want] of [
      [{ installed: false, kernels: [] }, "未安装"],
      [{ installed: false, kernels: [], stale_versions: ["1.63.0"] }, "需要更新"],
      [{ installed: false, kernels: [], node_path: "", stale_versions: ["1.63.0"] }, "缺少 node"],
      [
        {
          installed: true,
          kernels: [
            {
              id: "chromium",
              label: "Chromium 无头内核",
              version: "161.0.8219.4",
              build: "1260",
              installed: true,
              available: false,
              problem: "缺 libnss",
            },
          ],
        },
        "内核起不来",
      ],
    ] as [Partial<BrowserStatus>, string][]) {
      useBrowserStore.setState({ status: null });
      render(<BrowserSettings />);
      cleanup();
      const header = mount(patch);
      expect(header).toHaveTextContent(want);
      cleanup();
    }
  });

  it("安装中摘要显示阶段，但卡片里没有取消按钮", () => {
    const header = mount({ installed: false, kernels: [], running: true, phase: "downloading" });
    expect(header).toHaveTextContent("正在下载");
    fireEvent.click(header);
    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.queryByText("取消")).toBeNull();
  });
});
