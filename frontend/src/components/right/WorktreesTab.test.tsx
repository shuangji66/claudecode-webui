import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { WorktreesTab } from "./WorktreesTab";
import * as forge from "../../lib/forge";
import { askConfirm, askPrompt } from "../common/SystemDialogs";

vi.mock("../common/SystemDialogs", () => ({
  askConfirm: vi.fn().mockResolvedValue(true),
  askPrompt: vi.fn(),
  askWorktreeBranch: vi.fn(),
}));

import { askWorktreeBranch } from "../common/SystemDialogs";

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchGitWorktrees: vi.fn(),
  fetchGitBranchesManage: vi.fn(),
  createGitWorktree: vi.fn(),
  removeGitWorktree: vi.fn(),
  createGitBranch: vi.fn(),
  checkoutRemoteGitBranch: vi.fn(),
  checkoutGitBranch: vi.fn(),
  deleteGitBranch: vi.fn(),
  renameGitBranch: vi.fn(),
  pruneGitWorktrees: vi.fn(),
  fetchGitRemoteRefs: vi.fn(),
  deleteGitRemoteBranch: vi.fn(),
}));

const baseList: forge.WorktreeListResponse = {
  root: "/repo",
  worktree_dir: ".claude/worktrees",
  current: "main",
  bases: [{ ref: "refs/heads/main", name: "main", remote: false }],
  worktrees: [
    { path: "/repo", branch: "main", is_main: true, exists: true },
    { path: "/repo/.claude/worktrees/feat-a", branch: "feat-a", is_main: false, managed: true, exists: true },
  ],
};

const branchList: forge.BranchManageResponse = {
  current: "main",
  local: [
    { name: "main", current: true, merged: true, checked_out_at: "/repo" },
    { name: "feat-a", current: false, merged: false, checked_out_at: "/repo/.claude/worktrees/feat-a" },
    { name: "topic-a", current: false, merged: false },
  ],
  remote: [
    { ref: "refs/remotes/origin/topic-a", name: "origin/topic-a", remote: true },
    { ref: "refs/remotes/origin/feature/x", name: "origin/feature/x", remote: true },
  ],
};

describe("WorktreesTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(forge.fetchGitWorktrees).mockResolvedValue(baseList);
    vi.mocked(forge.fetchGitBranchesManage).mockResolvedValue(branchList);
    vi.mocked(askConfirm).mockResolvedValue(true);
    vi.mocked(askWorktreeBranch).mockReset();
  });

  it("列出主目录与工作树，点「查看」切换查看路径", async () => {
    const onView = vi.fn();
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={onView} />);
    await screen.findAllByText("feat-a");
    expect(screen.getByText("主目录")).toBeTruthy();
    fireEvent.click(screen.getAllByRole("button", { name: "查看" })[0]);
    expect(onView).toHaveBeenCalledWith("/repo/.claude/worktrees/feat-a");
  });

  it("创建新工作树后回调新目录路径", async () => {
    vi.mocked(forge.createGitWorktree).mockResolvedValue({
      path: "/repo/.claude/worktrees/new-b",
      branch: "new-b",
      base_commit: "abc123",
    });
    const onView = vi.fn();
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={onView} />);
    await screen.findAllByText("feat-a");
    fireEvent.change(screen.getByPlaceholderText("新分支名（留空自动生成 ccweb/…）"), { target: { value: "new-b" } });
    fireEvent.click(screen.getByRole("button", { name: "创建并查看" }));
    await waitFor(() =>
      expect(forge.createGitWorktree).toHaveBeenCalledWith(
        "/repo",
        expect.objectContaining({ branch: "new-b", from: "refs/heads/main" }),
      ),
    );
    expect(onView).toHaveBeenCalledWith("/repo/.claude/worktrees/new-b");
  });

  it("远程分支 origin/topic-a 可一键检出为本地分支并回到主目录", async () => {
    vi.mocked(forge.checkoutRemoteGitBranch).mockResolvedValue({ ok: true, branch: "topic-a" });
    const onView = vi.fn();
    render(<WorktreesTab cwd="/repo" viewCwd="/repo/.claude/worktrees/feat-a" active onViewWorktree={onView} />);
    fireEvent.click(await screen.findByRole("button", { name: "远程分支（2）" }));
    const row = (await screen.findByText("origin/topic-a")).closest("div.rounded-md")!;
    const btn = Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "检出")!;
    fireEvent.click(btn);
    await waitFor(() =>
      expect(forge.checkoutRemoteGitBranch).toHaveBeenCalledWith("/repo", "refs/remotes/origin/topic-a"),
    );
    expect(onView).toHaveBeenCalledWith("/repo");
  });

  it("远程分支可直接建独立工作树（origin/feature/x → feature/x）", async () => {
    vi.mocked(forge.createGitWorktree).mockResolvedValue({
      path: "/repo/.claude/worktrees/feature-x",
      branch: "feature/x",
      base_commit: "abc",
    });
    const onView = vi.fn();
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={onView} />);
    fireEvent.click(await screen.findByRole("button", { name: "远程分支（2）" }));
    const row = (await screen.findByText("origin/feature/x")).closest("div.rounded-md")!;
    const btn = Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "工作树")!;
    fireEvent.click(btn);
    await waitFor(() =>
      expect(forge.createGitWorktree).toHaveBeenCalledWith(
        "/repo",
        expect.objectContaining({ branch: "feature/x", from: "refs/remotes/origin/feature/x" }),
      ),
    );
    expect(onView).toHaveBeenCalledWith("/repo/.claude/worktrees/feature-x");
  });

  it("本地分支可切换到主目录、改名与删除", async () => {
    vi.mocked(forge.checkoutGitBranch).mockResolvedValue({ ok: true });
    vi.mocked(forge.renameGitBranch).mockResolvedValue({ ok: true });
    vi.mocked(forge.deleteGitBranch).mockResolvedValue({ ok: true });
    vi.mocked(askPrompt).mockResolvedValue("topic-a-renamed");
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    await screen.findByText("topic-a");

    fireEvent.click(screen.getByRole("button", { name: "切换" }));
    await waitFor(() => expect(forge.checkoutGitBranch).toHaveBeenCalledWith("/repo", "topic-a"));

    fireEvent.click(screen.getByRole("button", { name: "管理分支 topic-a" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "重命名分支" }));
    await waitFor(() => expect(forge.renameGitBranch).toHaveBeenCalledWith("/repo", "topic-a", "topic-a-renamed"));

    fireEvent.click(screen.getByRole("button", { name: "管理分支 topic-a" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "删除分支（-d 校验）" }));
    await waitFor(() => expect(forge.deleteGitBranch).toHaveBeenCalledWith("/repo", "topic-a", false));
  });

  it("已有分支模式只列出未被工作树占用的分支", async () => {
    vi.mocked(forge.createGitWorktree).mockResolvedValue({
      path: "/repo/.claude/worktrees/topic-a",
      branch: "topic-a",
      base_commit: "abc",
    });
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    await screen.findByText("topic-a");
    fireEvent.click(screen.getByRole("button", { name: "已有分支" }));
    fireEvent.click(screen.getByRole("button", { name: "创建并查看" }));
    await waitFor(() =>
      expect(forge.createGitWorktree).toHaveBeenCalledWith(
        "/repo",
        expect.objectContaining({ existingBranch: "topic-a" }),
      ),
    );
  });
});

describe("WorktreesTab 远程分支删除与清理", () => {
  it("删除远程分支走 remote-branch/delete 接口", async () => {
    vi.mocked(forge.fetchGitWorktrees).mockResolvedValue(baseList);
    vi.mocked(forge.fetchGitBranchesManage).mockResolvedValue(branchList);
    vi.mocked(forge.deleteGitRemoteBranch).mockResolvedValue({ ok: true, deleted_remote: true });
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    fireEvent.click(await screen.findByRole("button", { name: "远程分支（2）" }));
    const row = (await screen.findByText("origin/topic-a")).closest("div.rounded-md")!;
    const btn = Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!;
    fireEvent.click(btn);
    await waitFor(() =>
      expect(forge.deleteGitRemoteBranch).toHaveBeenCalledWith("/repo", { ref: "refs/remotes/origin/topic-a" }),
    );
  });

  it("清理失效按钮走 fetch --prune（pruneAll）", async () => {
    vi.mocked(forge.fetchGitWorktrees).mockResolvedValue(baseList);
    vi.mocked(forge.fetchGitBranchesManage).mockResolvedValue(branchList);
    vi.mocked(forge.deleteGitRemoteBranch).mockResolvedValue({ ok: true, pruned: true });
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    fireEvent.click(await screen.findByRole("button", { name: "远程分支（2）" }));
    fireEvent.click(screen.getByRole("button", { name: "清理失效" }));
    await waitFor(() =>
      expect(forge.deleteGitRemoteBranch).toHaveBeenCalledWith("/repo", { pruneAll: true, remote: "origin" }),
    );
  });

  it("非已配置远程前缀的引用（pr1/head）按本地引用删除，不提示远端分支", async () => {
    vi.mocked(forge.fetchGitBranchesManage).mockResolvedValue({
      ...branchList,
      remotes: ["origin"],
      remote: [
        { ref: "refs/remotes/origin/master", name: "origin/master", remote: true },
        { ref: "refs/remotes/pr1/head", name: "pr1/head", remote: true },
      ],
    });
    vi.mocked(forge.deleteGitRemoteBranch).mockResolvedValue({ ok: true, deleted_remote: false });
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    fireEvent.click(await screen.findByRole("button", { name: "远程分支（2）" }));
    const row = (await screen.findByText("pr1/head")).closest("div.rounded-md")!;
    const btn = Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!;
    fireEvent.click(btn);
    await waitFor(() =>
      expect(forge.deleteGitRemoteBranch).toHaveBeenCalledWith("/repo", { ref: "refs/remotes/pr1/head" }),
    );
    expect(vi.mocked(askConfirm).mock.calls[0]?.[0]?.title).toBe("删除本地引用「pr1/head」？");
  });

  it("取消确认时不删除远程分支、不清理失效引用", async () => {
    vi.mocked(askConfirm).mockResolvedValue(false);
    vi.mocked(forge.fetchGitBranchesManage).mockResolvedValue(branchList);
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    fireEvent.click(await screen.findByRole("button", { name: "远程分支（2）" }));
    const row = (await screen.findByText("origin/topic-a")).closest("div.rounded-md")!;
    const btn = Array.from(row.querySelectorAll("button")).find((b) => b.textContent === "删除")!;
    fireEvent.click(btn);
    fireEvent.click(screen.getByRole("button", { name: "清理失效" }));
    await waitFor(() => expect(askConfirm).toHaveBeenCalledTimes(2));
    expect(forge.deleteGitRemoteBranch).not.toHaveBeenCalled();
  });

  it("分支已存在时弹改名重试框并按新分支名重发创建", async () => {
    vi.mocked(forge.createGitWorktree)
      .mockRejectedValueOnce(Object.assign(new Error("git: 分支已存在: feat-a"), { body: { code: "branch_exists" } }))
      .mockResolvedValueOnce({ path: "/repo/.claude/worktrees/new-b", branch: "new-b", base_commit: "def" });
    vi.mocked(askWorktreeBranch).mockResolvedValueOnce("new-b");
    const onView = vi.fn();
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={onView} />);
    await screen.findAllByText("feat-a");
    fireEvent.change(screen.getByPlaceholderText("新分支名（留空自动生成 ccweb/…）"), { target: { value: "feat-a" } });
    fireEvent.click(screen.getByRole("button", { name: "创建并查看" }));
    await waitFor(() => expect(forge.createGitWorktree).toHaveBeenCalledTimes(2));
    expect(vi.mocked(askWorktreeBranch).mock.calls[0]?.[0]?.message).toContain("feat-a");
    expect(vi.mocked(forge.createGitWorktree).mock.calls[1]?.[1]).toMatchObject({ branch: "new-b" });
    expect(onView).toHaveBeenCalledWith("/repo/.claude/worktrees/new-b");
  });

  it("非法分支名在本地就拦截，不发请求", async () => {
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={vi.fn()} />);
    await screen.findAllByText("feat-a");
    fireEvent.change(screen.getByPlaceholderText("新分支名（留空自动生成 ccweb/…）"), { target: { value: "bad name" } });
    expect(screen.getByText("分支名不能包含空格")).toBeTruthy();
    expect((screen.getByRole("button", { name: "创建并查看" }) as HTMLButtonElement).disabled).toBe(true);
    expect(forge.createGitWorktree).not.toHaveBeenCalled();
  });
});
