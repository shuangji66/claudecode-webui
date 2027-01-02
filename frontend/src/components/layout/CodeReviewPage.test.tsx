import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { clearReviewListCache, CodeReviewPage } from "./CodeReviewPage";
import * as forge from "../../lib/forge";
import { clearForgeIssuesCacheForTest } from "../../lib/forgeIssues";
import { clearForgeDiscussionsCacheForTest } from "../../lib/forgeDiscussions";
import { useAppStore } from "../../store/useAppStore";

vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchViewerPRList: vi.fn(),
  fetchViewerIssueList: vi.fn(),
  fetchViewerDiscussionList: vi.fn(),
  fetchPRSnapshot: vi.fn(),
  fetchPRDiff: vi.fn(),
  fetchPRComments: vi.fn(),
  fetchPRCommits: vi.fn(),
  forgePRState: vi.fn(),
  fetchIssue: vi.fn(),
  fetchIssueComments: vi.fn(),
  fetchDiscussion: vi.fn(),
  fetchDiscussionComments: vi.fn(),
}));

const pr1: forge.ViewerPR = {
  ref: { forge: "github", host: "github.com", owner: "shuangji66", repo: "claudecode-webui", number: 17, url: "https://github.com/shuangji66/claudecode-webui/pull/17" },
  title: "fix(网关): 飞牛下的子资源 401",
  state: "OPEN",
  draft: false,
  author: "SwrodKing",
};

const issue1: forge.IssueListItem = {
  ref: { forge: "github", host: "github.com", owner: "shuangji66", repo: "claudecode-webui", number: 42, url: "https://github.com/shuangji66/claudecode-webui/issues/42" },
  title: "侧栏在窄屏下被遮挡",
  state: "OPEN",
  author: "alice",
  labels: ["bug"],
};

const disc1: forge.DiscussionListItem = {
  ref: { forge: "github", host: "github.com", owner: "shuangji66", repo: "claudecode-webui", number: 5, url: "https://github.com/shuangji66/claudecode-webui/discussions/5" },
  title: "如何配置自定义运行时？",
  state: "OPEN",
  category: "Q&A",
  author: "bob",
  answered: true,
};

describe("CodeReviewPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    clearReviewListCache();
    clearForgeIssuesCacheForTest();
    clearForgeDiscussionsCacheForTest();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: false } as never,
    });
    vi.mocked(forge.fetchViewerPRList).mockResolvedValue({ pulls: [pr1] });
    vi.mocked(forge.fetchViewerIssueList).mockResolvedValue({ issues: [issue1] });
    vi.mocked(forge.fetchViewerDiscussionList).mockResolvedValue({ discussions: [disc1] });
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
    vi.mocked(forge.fetchIssue).mockResolvedValue({
      ref: issue1.ref,
      title: issue1.title,
      body: "议题描述正文",
      state: "OPEN",
      author: issue1.author,
      labels: issue1.labels,
      fetched_at: "2026-12-26T00:00:00Z",
    });
    vi.mocked(forge.fetchIssueComments).mockResolvedValue({
      comments: [{ author: "carol", body: "我也遇到了这个问题" }],
    });
    vi.mocked(forge.fetchDiscussion).mockResolvedValue({
      ref: disc1.ref,
      title: disc1.title,
      body: "讨论描述正文",
      state: "OPEN",
      category: disc1.category,
      author: disc1.author,
      answered: true,
      answer_chosen_by: "dave",
      fetched_at: "2026-12-26T00:00:00Z",
    });
    vi.mocked(forge.fetchDiscussionComments).mockResolvedValue({
      comments: [{ id: "c1", author: "dave", body: "可以在这里注册", is_answer: true }],
      total: 1,
    });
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

  it("切到「议题」页签拉取议题列表，点开显示正文与评论", async () => {
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    fireEvent.click(screen.getByRole("button", { name: "议题" }));
    await screen.findByText("侧栏在窄屏下被遮挡");
    expect(forge.fetchViewerIssueList).toHaveBeenCalledWith("github", "review-requested", false);
    expect(screen.getByRole("button", { name: "指派给我" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "我参与" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "我创建" }));
    await waitFor(() => expect(forge.fetchViewerIssueList).toHaveBeenCalledWith("github", "authored", false));

    fireEvent.click(screen.getByText("侧栏在窄屏下被遮挡"));
    await screen.findByText("议题描述正文");
    await screen.findByText("我也遇到了这个问题");
    expect(forge.fetchIssue).toHaveBeenCalledWith(issue1.ref, false);
  });

  it("切到「讨论」页签拉取 GitHub Discussions，点开显示正文与回答评论", async () => {
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    fireEvent.click(screen.getByRole("button", { name: "讨论" }));
    await screen.findByText("如何配置自定义运行时？");
    expect(forge.fetchViewerDiscussionList).toHaveBeenCalledWith("github", "review-requested", false);
    expect(screen.getByRole("button", { name: "涉及我" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "我评论过" })).toBeTruthy();

    fireEvent.click(screen.getByText("如何配置自定义运行时？"));
    await screen.findByText("讨论描述正文");
    await screen.findByText("可以在这里注册");
    expect(forge.fetchDiscussion).toHaveBeenCalledWith(disc1.ref, false);
  });

  it("GitLab 下不显示讨论页签，议题列表也不提供「我参与」筛选", async () => {
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: true } as never,
    });
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");
    fireEvent.click(screen.getByRole("button", { name: "GitLab" }));
    await waitFor(() => expect(forge.fetchViewerPRList).toHaveBeenCalledWith("gitlab", "review-requested", false));
    expect(screen.queryByRole("button", { name: "讨论" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "议题" }));
    await waitFor(() => expect(forge.fetchViewerIssueList).toHaveBeenCalledWith("gitlab", "review-requested", false));
    expect(screen.getByRole("button", { name: "指派给我" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "我创建" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "我参与" })).toBeNull();
  });

  it("PR / 议题 / 讨论详情里引用到对话后自动关闭页面", async () => {
    const onClose = vi.fn();
    render(<CodeReviewPage onClose={onClose} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");

    fireEvent.click(screen.getByText("fix(网关): 飞牛下的子资源 401"));
    await screen.findByText("PR 描述正文");
    fireEvent.click(screen.getByRole("button", { name: "引用到对话，让模型继续处理" }));
    expect(onClose).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("button", { name: "议题" }));
    await screen.findByText("侧栏在窄屏下被遮挡");
    fireEvent.click(screen.getByText("侧栏在窄屏下被遮挡"));
    await screen.findByText("议题描述正文");
    fireEvent.click(screen.getByRole("button", { name: "引用到对话，让模型继续处理" }));
    expect(onClose).toHaveBeenCalledTimes(2);

    fireEvent.click(screen.getByRole("button", { name: "讨论" }));
    await screen.findByText("如何配置自定义运行时？");
    fireEvent.click(screen.getByText("如何配置自定义运行时？"));
    await screen.findByText("讨论描述正文");
    fireEvent.click(screen.getByRole("button", { name: "引用到对话，让模型继续处理" }));
    expect(onClose).toHaveBeenCalledTimes(3);
  });

  it("粘贴议题 / 讨论 URL 可直接打开对应详情", async () => {
    render(<CodeReviewPage onClose={() => undefined} />);
    await screen.findByText("fix(网关): 飞牛下的子资源 401");

    fireEvent.click(screen.getByRole("button", { name: "URL" }));
    fireEvent.change(screen.getByPlaceholderText("https://github.com/owner/repo/pull/17"), {
      target: { value: issue1.ref.url },
    });
    fireEvent.click(screen.getByRole("button", { name: "打开" }));
    await screen.findByText("议题描述正文");
    expect(forge.fetchIssue).toHaveBeenCalledWith(expect.objectContaining({ url: issue1.ref.url }), false);

    fireEvent.click(screen.getByRole("button", { name: "URL" }));
    fireEvent.change(screen.getByPlaceholderText("https://github.com/owner/repo/issues/17"), {
      target: { value: disc1.ref.url },
    });
    fireEvent.click(screen.getByRole("button", { name: "打开" }));
    await screen.findByText("讨论描述正文");
    expect(forge.fetchDiscussion).toHaveBeenCalledWith(expect.objectContaining({ url: disc1.ref.url }), false);
  });
});
