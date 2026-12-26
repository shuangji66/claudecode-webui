import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { clearReviewListCache, CodeReviewPage } from "./CodeReviewPage";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";

vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchViewerPRList: vi.fn(),
  fetchPRSnapshot: vi.fn(),
  fetchPRDiff: vi.fn(),
  fetchPRComments: vi.fn(),
  fetchPRCommits: vi.fn(),
  forgePRState: vi.fn(),
}));

const pr1: forge.ViewerPR = {
  ref: { forge: "github", host: "github.com", owner: "shuangji66", repo: "claudecode-webui", number: 17, url: "https://github.com/shuangji66/claudecode-webui/pull/17" },
  title: "fix(网关): 飞牛下的子资源 401",
  state: "OPEN",
  draft: false,
  author: "SwrodKing",
};

describe("CodeReviewPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    clearReviewListCache();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: false } as never,
    });
    vi.mocked(forge.fetchViewerPRList).mockResolvedValue({ pulls: [pr1] });
    vi.mocked(forge.fetchPRSnapshot).mockResolvedValue({
      ...pr1,
      body: "PR 描述正文",
      head_branch: "pr/06-gateway-fnos",
      base_branch: "master",
      head_sha: "abcdef123456",
      additions: 1,
      deletions: 0,
      checks_state: "success",
      can_merge: true,
      can_ready: false,
      fetched_at: "2026-12-26T00:00:00Z",
      ref: pr1.ref,
    } as forge.PRSnapshot);
    vi.mocked(forge.forgePRState).mockResolvedValue({ ok: true });
  });

  it("默认拉取「请我评审」列表，点条目打开详情", async () => {
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    expect(forge.fetchViewerPRList).toHaveBeenCalledWith("github", "review-requested", false);
    fireEvent.click(screen.getByText("fix(网关): 飞牛下的子资源 401"));
    await screen.findByText("PR 描述正文");
  });

  it("粘贴 URL 可直接打开任意 PR 并执行状态操作（带确认）", async () => {
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    fireEvent.click(screen.getByRole("button", { name: "URL" }));
    const input = screen.getByPlaceholderText("https://github.com/owner/repo/pull/17");
    fireEvent.change(input, { target: { value: pr1.ref.url } });
    fireEvent.click(screen.getByRole("button", { name: "打开" }));
    await screen.findByText("PR 描述正文");
    expect(forge.fetchPRSnapshot).toHaveBeenCalledWith(expect.objectContaining({ url: pr1.ref.url }));

    fireEvent.click(screen.getByRole("button", { name: "关闭 PR #17" }));
    await waitFor(() => expect(forge.forgePRState).toHaveBeenCalledWith(pr1.ref, "close"));
  });

  it("未开启平台开关时提示去开启", () => {
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: false, gitlab_enabled: false } as never,
    });
    render(<CodeReviewPage onClose={() => undefined} />);
    expect(screen.getByText("尚未启用 GitHub 或 GitLab")).toBeTruthy();
  });

  it("桌面宽度下不显示返回列表按钮", async () => {
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    fireEvent.click(screen.getByText("fix(网关): 飞牛下的子资源 401"));
    await screen.findByText("PR 描述正文");
    expect(screen.queryByRole("button", { name: "返回列表" })).toBeNull();
  });

  it("60s 内重进或切换再切回同一筛选复用列表缓存，点刷新强制重拉", async () => {
    const first = render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    first.unmount();

    const second = render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    expect(forge.fetchViewerPRList).toHaveBeenCalledTimes(1);
    second.unmount();

    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    fireEvent.click(screen.getByRole("button", { name: "我创建" }));
    await waitFor(() => expect(forge.fetchViewerPRList).toHaveBeenCalledWith("github", "authored", false));
    fireEvent.click(screen.getByRole("button", { name: "请我评审" }));
    await waitFor(() => expect(forge.fetchViewerPRList).toHaveBeenCalledTimes(2));

    fireEvent.click(screen.getByRole("button", { name: "刷新列表" }));
    await waitFor(() =>
      expect(forge.fetchViewerPRList).toHaveBeenLastCalledWith("github", "review-requested", true),
    );
  });
});
