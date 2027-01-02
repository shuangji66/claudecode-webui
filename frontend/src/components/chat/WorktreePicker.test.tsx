import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { WorktreePicker } from "./WorktreePicker";
import { useAppStore } from "../../store/useAppStore";
import { readWorktreeDraft } from "../../lib/worktreeDraft";
import * as forge from "../../lib/forge";

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchGitWorktrees: vi.fn(),
}));

const response: forge.WorktreeListResponse = {
  root: "/repo",
  worktree_dir: ".claude/worktrees",
  current: "main",
  worktrees: [],
  bases: [
    { ref: "refs/heads/main", name: "main", remote: false },
    { ref: "refs/heads/release", name: "release", remote: false },
    { ref: "refs/remotes/origin/main", name: "origin/main", remote: true, remote_name: "origin", default: true },
    { ref: "refs/remotes/origin/feature", name: "origin/feature", remote: true, remote_name: "origin" },
  ],
};

function reset(worktree: { branch: string; from: string } | null = null) {
  localStorage.clear();
  vi.clearAllMocks();
  vi.mocked(forge.fetchGitWorktrees).mockResolvedValue(response);
  useAppStore.setState({
    currentWorkspace: "/repo",
    newChatWorktree: worktree,
    starting: false,
  });
}

describe("WorktreePicker 勾选与缓存", () => {
  beforeEach(() => reset());

  it("默认未勾选、不显示分支选择器；勾选后记下默认基准并写入缓存", async () => {
    render(<WorktreePicker />);
    const checkbox = await screen.findByRole("checkbox", { name: "独立工作树" });
    expect((checkbox as HTMLInputElement).checked).toBe(false);
    expect(screen.queryByRole("button", { name: /基于/ })).toBeNull();

    fireEvent.click(checkbox);

    expect(useAppStore.getState().newChatWorktree).toEqual({ branch: "", from: "refs/heads/main" });
    expect(readWorktreeDraft("/repo")).toEqual({ branch: "", from: "refs/heads/main" });
    const trigger = screen.getByRole("button", { name: "基于 main" });
    // 开关在前、依赖它的基准分支选择器在后。
    expect(checkbox.compareDocumentPosition(trigger) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("缓存里的基准分支已不存在时回落到当前分支并更新缓存", async () => {
    reset({ branch: "feat/x", from: "refs/heads/deleted-branch" });
    render(<WorktreePicker />);

    await waitFor(() =>
      expect(useAppStore.getState().newChatWorktree).toEqual({
        branch: "feat/x",
        from: "refs/heads/main",
      }),
    );
    expect(readWorktreeDraft("/repo")).toEqual({ branch: "feat/x", from: "refs/heads/main" });
  });
});

describe("WorktreePicker 基准分支选择器", () => {
  beforeEach(() => reset({ branch: "", from: "refs/heads/main" }));

  async function openMenu() {
    render(<WorktreePicker />);
    const trigger = await screen.findByRole("button", { name: "基于 main" });
    fireEvent.click(trigger);
    const menu = await screen.findByRole("menu");
    return { trigger, menu };
  }

  it("菜单带搜索框、分支图标、当前分支/远程默认标签，底部提供自动命名入口", async () => {
    const { menu } = await openMenu();
    const search = within(menu).getByRole("searchbox", { name: "搜索分支" });
    expect(search).toBeTruthy();

    const rows = within(menu).getAllByRole("menuitemradio");
    expect(rows.map((row) => row.textContent)).toEqual([
      "main当前分支",
      "origin/main远程默认",
      "release",
      "origin/feature",
    ]);
    // 每行左侧都有分支图标；选中行还有右侧对勾。
    expect(rows.every((row) => row.querySelector("svg") !== null)).toBe(true);
    expect(rows[0]?.getAttribute("aria-checked")).toBe("true");
    expect(rows[2]?.getAttribute("aria-checked")).toBe("false");

    expect(within(menu).getByRole("group", { name: "本地分支" })).toBeTruthy();
    expect(within(menu).getByRole("group", { name: "远程 · origin" })).toBeTruthy();

    const footer = within(menu).getByRole("menuitem", { name: /指定新分支名称/ });
    expect(footer.textContent).toContain("自动命名");
  });

  it("搜索即时过滤，Enter 选中第一行；没有匹配时提示且不误选", async () => {
    const { menu } = await openMenu();
    const search = within(menu).getByRole("searchbox", { name: "搜索分支" });

    fireEvent.change(search, { target: { value: "feature" } });
    expect(within(menu).getAllByRole("menuitemradio").map((row) => row.textContent)).toEqual([
      "origin/feature",
    ]);
    fireEvent.keyDown(search, { key: "Enter" });
    expect(useAppStore.getState().newChatWorktree).toEqual({
      branch: "",
      from: "refs/remotes/origin/feature",
    });
    expect(screen.queryByRole("menu")).toBeNull();

    // 重新打开，搜不到时 Enter 不选择，并保留命名入口。
    const trigger = screen.getByRole("button", { name: "基于 origin/feature" });
    fireEvent.click(trigger);
    const again = await screen.findByRole("menu");
    const box = within(again).getByRole("searchbox", { name: "搜索分支" });
    fireEvent.change(box, { target: { value: "hotfix" } });
    expect(within(again).getByText("没有匹配的分支")).toBeTruthy();
    fireEvent.keyDown(box, { key: "Enter" });
    expect(useAppStore.getState().newChatWorktree).toEqual({
      branch: "",
      from: "refs/remotes/origin/feature",
    });
    expect(screen.getByRole("menu")).toBeTruthy();
  });

  it("点选分支会更新基准并保留已指定的新分支名", async () => {
    reset({ branch: "fix/x", from: "refs/heads/main" });
    render(<WorktreePicker />);
    const trigger = await screen.findByRole("button", { name: /fix\/x/ });
    fireEvent.click(trigger);
    const menu = await screen.findByRole("menu");
    fireEvent.click(within(menu).getByRole("menuitemradio", { name: /^origin\/main/ }));

    expect(useAppStore.getState().newChatWorktree).toEqual({
      branch: "fix/x",
      from: "refs/remotes/origin/main",
    });
    expect(readWorktreeDraft("/repo")).toEqual({ branch: "fix/x", from: "refs/remotes/origin/main" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(screen.getByRole("button", { name: /fix\/x/ }).textContent).toContain("基于 origin/main");
  });

  it("底部入口打开命名弹窗，可指定名称、也可改回自动命名", async () => {
    const { menu } = await openMenu();
    fireEvent.click(within(menu).getByRole("menuitem", { name: /指定新分支名称/ }));

    const input = await screen.findByLabelText("新分支名称");
    fireEvent.change(input, { target: { value: "feat-y" } });
    fireEvent.click(screen.getByRole("button", { name: "确定" }));
    await waitFor(() =>
      expect(useAppStore.getState().newChatWorktree).toEqual({
        branch: "ccweb/feat-y",
        from: "refs/heads/main",
      }),
    );
    expect(readWorktreeDraft("/repo")).toEqual({ branch: "ccweb/feat-y", from: "refs/heads/main" });
    const trigger = screen.getByRole("button", { name: /ccweb\/feat-y/ });
    expect(trigger.textContent).toContain("基于 main");

    // 已指定名称时菜单底部显示名称，弹窗里点「自动命名」可改回自动命名。
    fireEvent.click(trigger);
    const reopened = await screen.findByRole("menu");
    const footer = within(reopened).getByRole("menuitem", { name: /新分支名称/ });
    expect(footer.textContent).toContain("ccweb/feat-y");
    fireEvent.click(footer);
    fireEvent.click(await screen.findByRole("button", { name: "自动命名" }));
    await waitFor(() =>
      expect(useAppStore.getState().newChatWorktree).toEqual({
        branch: "",
        from: "refs/heads/main",
      }),
    );
    expect(screen.getByRole("button", { name: "基于 main" })).toBeTruthy();
  });
});
