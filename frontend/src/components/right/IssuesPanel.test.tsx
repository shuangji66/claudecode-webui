import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { IssuesPanel } from "./IssuesPanel";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";
import { clearForgeIssuesCacheForTest } from "../../lib/forgeIssues";

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchForgeIssues: vi.fn(),
  fetchIssue: vi.fn(),
  fetchIssueComments: vi.fn(),
}));

const repo = { forge: "github", host: "github.com", owner: "o", name: "r" };
const openItem: forge.IssueListItem = {
  ref: { forge: "github", host: "github.com", owner: "o", repo: "r", number: 7, url: "https://github.com/o/r/issues/7" },
  title: "登录重试偶发失败",
  state: "OPEN",
  author: "alice",
  labels: ["bug"],
};
const closedItem: forge.IssueListItem = {
  ref: { forge: "github", host: "github.com", owner: "o", repo: "r", number: 5, url: "https://github.com/o/r/issues/5" },
  title: "已修复的问题",
  state: "CLOSED",
  author: "bob",
};
const detail: forge.IssueDetail = {
  ref: openItem.ref,
  title: openItem.title,
  body: "问题 **细节** 说明",
  state: "OPEN",
  author: "alice",
  labels: ["bug"],
  assignees: ["bob"],
  fetched_at: "2026-01-02T00:00:00Z",
};
const comments: forge.IssueCommentItem[] = [
  {
    author: "bob",
    body: "我这边也复现了",
    url: "https://github.com/o/r/issues/7#issuecomment-1",
    created_at: "2026-01-02T01:00:00Z",
  },
];

describe("IssuesPanel", () => {
  let quote: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.clearAllMocks();
    clearForgeIssuesCacheForTest();
    quote = vi.fn();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: true, gitlab_enabled: false } as never,
      requestQuote: quote as never,
      showToast: vi.fn() as never,
    });
    vi.mocked(forge.fetchForgeIssues).mockImplementation(async (_cwd, state) => {
      if (state === "closed") return { repo, issues: [closedItem], error: "" };
      return { repo, issues: [openItem], error: "" };
    });
    vi.mocked(forge.fetchIssue).mockResolvedValue(detail);
    vi.mocked(forge.fetchIssueComments).mockResolvedValue({ comments });
  });

  it("开关未开启时提示去代码托管设置开启", () => {
    useAppStore.setState({ settings: { ...(useAppStore.getState().settings as object), github_enabled: false } as never });
    render(<IssuesPanel cwd="/repo" active />);
    expect(screen.getByText("代码托管未开启")).toBeTruthy();
    expect(forge.fetchForgeIssues).not.toHaveBeenCalled();
  });

  it("展示议题列表、切换状态筛选，打开详情后渲染正文与评论并可引用", async () => {
    render(<IssuesPanel cwd="/repo" active />);
    await screen.findByText("登录重试偶发失败");
    expect(forge.fetchForgeIssues).toHaveBeenCalledWith("/repo", "open", false);

    fireEvent.click(screen.getByRole("button", { name: "已关闭" }));
    await screen.findByText("已修复的问题");
    await waitFor(() => expect(forge.fetchForgeIssues).toHaveBeenCalledWith("/repo", "closed", false));

    fireEvent.click(screen.getByRole("button", { name: "打开" }));
    await screen.findByText("登录重试偶发失败");
    fireEvent.click(screen.getByText("登录重试偶发失败"));

    await screen.findByText("细节");
    await screen.findByText("我这边也复现了");
    expect(forge.fetchIssue).toHaveBeenCalledWith(openItem.ref, false);
    expect(forge.fetchIssueComments).toHaveBeenCalledWith(openItem.ref, false);
    expect(screen.getByText("@alice")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "引用" }));
    expect(quote).toHaveBeenCalledWith(expect.stringContaining("来自议题评论"));
    expect(quote.mock.calls[0][0]).toContain("我这边也复现了");

    fireEvent.click(screen.getByRole("button", { name: "引用到对话，让模型继续处理" }));
    expect(quote).toHaveBeenCalledWith(expect.stringContaining("Issue #7"));
  });

  it("切走再切回（卸载重挂）直接展示缓存；手动刷新才强刷", async () => {
    const first = render(<IssuesPanel cwd="/repo" active />);
    await screen.findByText("登录重试偶发失败");
    fireEvent.click(screen.getByText("登录重试偶发失败"));
    await screen.findByText("我这边也复现了");
    first.unmount();

    vi.mocked(forge.fetchForgeIssues).mockClear();
    vi.mocked(forge.fetchIssue).mockClear();
    vi.mocked(forge.fetchIssueComments).mockClear();

    render(<IssuesPanel cwd="/repo" active />);
    // 详情与评论已从模块缓存恢复，列表/详情/评论都不重新请求。
    expect(screen.getByText("细节")).toBeTruthy();
    expect(screen.getByText("我这边也复现了")).toBeTruthy();
    expect(forge.fetchForgeIssues).not.toHaveBeenCalled();
    expect(forge.fetchIssue).not.toHaveBeenCalled();
    expect(forge.fetchIssueComments).not.toHaveBeenCalled();

    // 返回列表并手动刷新：列表强刷。
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    fireEvent.click(screen.getByRole("button", { name: "刷新议题" }));
    await waitFor(() => expect(forge.fetchForgeIssues).toHaveBeenCalledWith("/repo", "open", true));
  });

  it("当前平台开关未开启时展示启用提示而不是红色错误", async () => {
    vi.mocked(forge.fetchForgeIssues).mockResolvedValue({ repo, issues: [], disabled: true, error: "" });
    render(<IssuesPanel cwd="/repo" active />);
    await screen.findByText("GitHub 代码托管开关未开启");
  });

  it("切换工作区时不把旧仓库的详情带到新 scope", async () => {
    const { rerender } = render(<IssuesPanel cwd="/a" active />);
    await screen.findByText("登录重试偶发失败");
    fireEvent.click(screen.getByText("登录重试偶发失败"));
    await screen.findByText("我这边也复现了");

    vi.mocked(forge.fetchForgeIssues).mockResolvedValue({
      repo: { ...repo, name: "other" },
      issues: [],
      disabled: false,
      error: "",
    });
    rerender(<IssuesPanel cwd="/b" active />);
    await waitFor(() => expect(screen.queryByText("我这边也复现了")).toBeNull());
    expect(screen.queryByText("登录重试偶发失败")).toBeNull();
    await waitFor(() => expect(forge.fetchForgeIssues).toHaveBeenCalledWith("/b", "open", false));
  });

  it("详情页手动刷新会强制重拉详情与评论", async () => {
    render(<IssuesPanel cwd="/repo" active />);
    await screen.findByText("登录重试偶发失败");
    fireEvent.click(screen.getByText("登录重试偶发失败"));
    await screen.findByText("细节");
    vi.mocked(forge.fetchIssue).mockClear();
    vi.mocked(forge.fetchIssueComments).mockClear();
    fireEvent.click(screen.getByRole("button", { name: "刷新详情" }));
    await waitFor(() => expect(forge.fetchIssue).toHaveBeenCalledWith(openItem.ref, true));
    expect(forge.fetchIssueComments).toHaveBeenCalledWith(openItem.ref, true);
  });
});
