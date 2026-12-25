import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { PullRequestsPanel } from "./PullRequestsPanel";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";
import { clearForgePullsCacheForTest } from "../../lib/forgePulls";

vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchForgePulls: vi.fn(),
  fetchPRDiff: vi.fn(),
  fetchPRComments: vi.fn(),
  forgePRMerge: vi.fn(),
  forgePRReady: vi.fn(),
  trackForgePR: vi.fn(),
  dismissForgePR: vi.fn(),
}));

const snap: forge.PRSnapshot = {
  ref: { forge: "github", host: "github.com", owner: "cli", repo: "demo", number: 7, url: "https://github.com/cli/demo/pull/7" },
  title: "修复登录重试",
  state: "OPEN",
  draft: false,
  head_branch: "feat-login",
  base_branch: "main",
  head_sha: "abcdef1234567890",
  additions: 10,
  deletions: 2,
  checks_state: "success",
  can_merge: true,
  can_ready: false,
  merge_methods: ["squash", "merge"],
  fetched_at: "2026-12-25T00:00:00Z",
};

describe("PullRequestsPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    clearForgePullsCacheForTest();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: false } as never,
    });
    vi.mocked(forge.fetchForgePulls).mockResolvedValue({ repo: null, pulls: [snap], discovery_error: "" });
    vi.mocked(forge.forgePRMerge).mockResolvedValue({ ok: true });
  });

  it("开关未开启时提示去代码托管设置开启", () => {
    useAppStore.setState({ settings: { ...(useAppStore.getState().settings as object), github_enabled: false } as never });
    render(<PullRequestsPanel cwd="/repo" active />);
    expect(screen.getByText("变更请求跟踪未开启")).toBeTruthy();
  });

  it("展示 PR 卡片，进详情确认后发起带 head_sha 的合并", async () => {
    render(<PullRequestsPanel cwd="/repo" active />);
    await screen.findByText("修复登录重试");
    fireEvent.click(screen.getByText("修复登录重试"));
    await screen.findByRole("button", { name: "合并到目标分支…" });
    fireEvent.click(screen.getByRole("button", { name: "合并到目标分支…" }));
    await waitFor(() =>
      expect(forge.forgePRMerge).toHaveBeenCalledWith(
        snap.ref,
        expect.objectContaining({ headSha: "abcdef1234567890", method: "squash" }),
      ),
    );
  });
});

describe("PullRequestsPanel 缓存", () => {
  it("切走再切回（卸载重挂）不重新请求列表，直接展示缓存；手动刷新才强刷", async () => {
    vi.mocked(forge.fetchForgePulls).mockResolvedValue({ repo: null, pulls: [snap], discovery_error: "" });
    vi.mocked(forge.fetchPRDiff).mockResolvedValue({ diff: "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old-line\n+new-line\n" });

    const first = render(<PullRequestsPanel cwd="/repo" active />);
    await screen.findByText("修复登录重试");
    // 点开 diff 拉一次 diff
    fireEvent.click(screen.getByText("修复登录重试"));
    fireEvent.click(screen.getByRole("button", { name: "代码差异" }));
    await screen.findByText("new-line");
    first.unmount();

    vi.mocked(forge.fetchForgePulls).mockClear();
    vi.mocked(forge.fetchPRDiff).mockClear();

    const second = render(<PullRequestsPanel cwd="/repo" active />);
    // 重挂瞬间已恢复的详情页（#7）和缓存的 diff 内容就已经在屏幕上，无需等待请求
    expect(screen.getByRole("button", { name: "返回列表" })).toBeTruthy();
    expect(screen.getByText("new-line")).toBeTruthy();
    expect(forge.fetchForgePulls).not.toHaveBeenCalled();
    expect(forge.fetchPRDiff).not.toHaveBeenCalled();

    // 手动点刷新按钮强制拉最新
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    fireEvent.click(screen.getByRole("button", { name: "刷新变更请求" }));
    await waitFor(() => expect(forge.fetchForgePulls).toHaveBeenCalledWith("/repo", true));
    second.unmount();
  });
});

describe("PullRequestsPanel 正文与会话绑定", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    clearForgePullsCacheForTest();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: false } as never,
    });
    vi.mocked(forge.fetchForgePulls).mockResolvedValue({ repo: null, pulls: [snap], discovery_error: "" });
  });

  it("概览渲染 PR Markdown 正文，diff 页按文件分组显示", async () => {
    vi.mocked(forge.fetchForgePulls).mockResolvedValue({
      repo: null,
      pulls: [{ ...snap, body: "修复 **重试逻辑** 的边界条件" }],
      discovery_error: "",
    });
    vi.mocked(forge.fetchPRDiff).mockResolvedValue({
      diff: "diff --git a/src/a.ts b/src/a.ts\n--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1 +1 @@\n-old\n+new\n",
    });
    render(<PullRequestsPanel cwd="/repo" sessionId="sess-1" active />);
    await screen.findByText("修复登录重试");
    expect(forge.fetchForgePulls).toHaveBeenCalledWith("/repo", false, "sess-1");
    fireEvent.click(screen.getByText("修复登录重试"));
    // Markdown 加粗渲染成 <strong>
    await screen.findByText("重试逻辑");
    fireEvent.click(screen.getByRole("button", { name: "代码差异" }));
    await screen.findByText("src/a.ts");
    expect(screen.getByText("new")).toBeTruthy();
  });
});
