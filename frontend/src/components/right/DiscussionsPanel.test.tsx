import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DiscussionsPanel } from "./DiscussionsPanel";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";
import { clearForgeDiscussionsCacheForTest } from "../../lib/forgeDiscussions";

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchForgeDiscussions: vi.fn(),
  fetchDiscussion: vi.fn(),
  fetchDiscussionComments: vi.fn(),
}));

const repo = { forge: "github", host: "github.com", owner: "o", name: "r" };
const openItem: forge.DiscussionListItem = {
  ref: { forge: "github", host: "github.com", owner: "o", repo: "r", number: 9, url: "https://github.com/o/r/discussions/9" },
  title: "怎么配置重试",
  state: "OPEN",
  category: "Q&A",
  author: "alice",
  answered: true,
  labels: ["question"],
};
const closedItem: forge.DiscussionListItem = {
  ref: { forge: "github", host: "github.com", owner: "o", repo: "r", number: 8, url: "https://github.com/o/r/discussions/8" },
  title: "已关闭的讨论",
  state: "CLOSED",
  category: "General",
  author: "bob",
};
const detail: forge.DiscussionDetail = {
  ref: openItem.ref,
  title: openItem.title,
  body: "讨论 **正文** 内容",
  state: "OPEN",
  category: "Q&A",
  author: "alice",
  labels: ["question"],
  answered: true,
  answer_chosen_by: "dave",
  fetched_at: "2026-01-02T00:00:00Z",
};
const comments: forge.DiscussionCommentItem[] = [
  {
    id: "DC_1",
    author: "bob",
    body: "顶级评论",
    url: "https://github.com/o/r/discussions/9#discussioncomment-1",
    is_answer: false,
    replies: [
      {
        id: "DC_2",
        author: "dave",
        body: "这是回答",
        url: "https://github.com/o/r/discussions/9#discussioncomment-2",
        is_answer: true,
      },
    ],
  },
];

describe("DiscussionsPanel", () => {
  let quote: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.clearAllMocks();
    clearForgeDiscussionsCacheForTest();
    quote = vi.fn();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: false } as never,
      requestQuote: quote as never,
      showToast: vi.fn() as never,
    });
    vi.mocked(forge.fetchForgeDiscussions).mockImplementation(async (_cwd, state) => {
      if (state === "closed") return { repo, discussions: [closedItem], disabled: false, error: "" };
      return { repo, discussions: [openItem], disabled: false, error: "" };
    });
    vi.mocked(forge.fetchDiscussion).mockResolvedValue(detail);
    vi.mocked(forge.fetchDiscussionComments).mockResolvedValue({ comments });
  });

  it("GitHub 开关未开启时提示去代码托管设置开启", () => {
    useAppStore.setState({ settings: { ...(useAppStore.getState().settings as object), github_enabled: false } as never });
    render(<DiscussionsPanel cwd="/repo" active />);
    expect(screen.getByText("GitHub 代码托管未开启")).toBeTruthy();
    expect(forge.fetchForgeDiscussions).not.toHaveBeenCalled();
  });

  it("展示讨论列表、切换筛选，详情渲染正文与嵌套回复并可引用", async () => {
    render(<DiscussionsPanel cwd="/repo" active />);
    await screen.findByText("怎么配置重试");
    expect(forge.fetchForgeDiscussions).toHaveBeenCalledWith("/repo", "open", false);
    expect(screen.getByText("已解决")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "已关闭" }));
    await screen.findByText("已关闭的讨论");
    await waitFor(() => expect(forge.fetchForgeDiscussions).toHaveBeenCalledWith("/repo", "closed", false));

    fireEvent.click(screen.getByRole("button", { name: "打开" }));
    await screen.findByText("怎么配置重试");
    fireEvent.click(screen.getByText("怎么配置重试"));

    await screen.findByText("正文");
    await screen.findByText("顶级评论");
    await screen.findByText("这是回答");
    expect(forge.fetchDiscussion).toHaveBeenCalledWith(openItem.ref, false);
    expect(forge.fetchDiscussionComments).toHaveBeenCalledWith(openItem.ref, false);
    expect(screen.getByText("回答")).toBeTruthy();

    const quoteButtons = screen.getAllByRole("button", { name: "引用" });
    fireEvent.click(quoteButtons[quoteButtons.length - 1]);
    expect(quote).toHaveBeenCalledWith(expect.stringContaining("来自讨论评论"));
    expect(quote.mock.calls[0][0]).toContain("这是回答");

    fireEvent.click(screen.getByRole("button", { name: "引用到对话，让模型继续处理" }));
    expect(quote).toHaveBeenCalledWith(expect.stringContaining("GitHub Discussion #9"));
  });

  it("切走再切回（卸载重挂）直接展示缓存；手动刷新才强刷", async () => {
    const first = render(<DiscussionsPanel cwd="/repo" active />);
    await screen.findByText("怎么配置重试");
    fireEvent.click(screen.getByText("怎么配置重试"));
    await screen.findByText("这是回答");
    first.unmount();

    vi.mocked(forge.fetchForgeDiscussions).mockClear();
    vi.mocked(forge.fetchDiscussion).mockClear();
    vi.mocked(forge.fetchDiscussionComments).mockClear();

    render(<DiscussionsPanel cwd="/repo" active />);
    expect(screen.getByText("正文")).toBeTruthy();
    expect(screen.getByText("这是回答")).toBeTruthy();
    expect(forge.fetchForgeDiscussions).not.toHaveBeenCalled();
    expect(forge.fetchDiscussion).not.toHaveBeenCalled();
    expect(forge.fetchDiscussionComments).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    fireEvent.click(screen.getByRole("button", { name: "刷新讨论" }));
    await waitFor(() => expect(forge.fetchForgeDiscussions).toHaveBeenCalledWith("/repo", "open", true));
  });

  it("详情页手动刷新会强制重拉详情与评论", async () => {
    render(<DiscussionsPanel cwd="/repo" active />);
    await screen.findByText("怎么配置重试");
    fireEvent.click(screen.getByText("怎么配置重试"));
    await screen.findByText("正文");
    vi.mocked(forge.fetchDiscussion).mockClear();
    vi.mocked(forge.fetchDiscussionComments).mockClear();
    fireEvent.click(screen.getByRole("button", { name: "刷新详情" }));
    await waitFor(() => expect(forge.fetchDiscussion).toHaveBeenCalledWith(openItem.ref, true));
    expect(forge.fetchDiscussionComments).toHaveBeenCalledWith(openItem.ref, true);
  });

  it("评论/回复超出 gh 返回上限时提示到 GitHub 查看", async () => {
    vi.mocked(forge.fetchDiscussionComments).mockResolvedValue({
      comments: [{ ...comments[0], replies: [comments[0].replies![0]], replies_total_count: 5 }],
      total: 8,
    });
    render(<DiscussionsPanel cwd="/repo" active />);
    await screen.findByText("怎么配置重试");
    fireEvent.click(screen.getByText("怎么配置重试"));
    await screen.findByText(/已解决 · @dave/);
    await screen.findByText("还有 4 条回复未显示，在 GitHub 查看");
    expect(screen.getByText("共 8 条评论，仅显示前 1 条，在 GitHub 查看全部")).toBeTruthy();
  });

  it("GitLab 仓库展示无 Discussions 的说明，仓库未开启 Discussions 时展示开启提示", async () => {
    vi.mocked(forge.fetchForgeDiscussions).mockResolvedValue({
      repo: { forge: "gitlab", host: "gitlab.com", owner: "g", name: "p" },
      discussions: [],
      disabled: false,
      error: "",
    });
    const first = render(<DiscussionsPanel cwd="/gitrepo" active />);
    await screen.findByText("GitLab 没有 GitHub Discussions 对应的独立讨论区");
    first.unmount();

    vi.mocked(forge.fetchForgeDiscussions).mockResolvedValue({ repo, discussions: [], disabled: true, error: "" });
    render(<DiscussionsPanel cwd="/disabled" active />);
    await screen.findByText("该仓库未开启 GitHub Discussions");
  });
});
