import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { WorktreesTab } from "./WorktreesTab";
import * as forge from "../../lib/forge";

vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchGitWorktrees: vi.fn(),
  createGitWorktree: vi.fn(),
  removeGitWorktree: vi.fn(),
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

describe("WorktreesTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(forge.fetchGitWorktrees).mockResolvedValue(baseList);
  });

  it("列出主目录与工作树，点「查看」切换查看路径", async () => {
    const onView = vi.fn();
    render(<WorktreesTab cwd="/repo" viewCwd="/repo" active onViewWorktree={onView} />);
    await screen.findByText("feat-a");
    expect(screen.getByText("主目录")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "查看" }));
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
    await screen.findByText("feat-a");
    fireEvent.change(screen.getByPlaceholderText("新分支名（留空自动生成）"), { target: { value: "new-b" } });
    fireEvent.click(screen.getByRole("button", { name: "创建并查看" }));
    await waitFor(() =>
      expect(forge.createGitWorktree).toHaveBeenCalledWith(
        "/repo",
        expect.objectContaining({ branch: "new-b", from: "refs/heads/main" }),
      ),
    );
    expect(onView).toHaveBeenCalledWith("/repo/.claude/worktrees/new-b");
  });
});
