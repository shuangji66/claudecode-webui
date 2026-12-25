import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { PullRequestsPanel } from "./PullRequestsPanel";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";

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
