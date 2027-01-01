import { beforeEach, describe, expect, it } from "vitest";
import { readWorktreeDraft, writeWorktreeDraft } from "./worktreeDraft";

describe("worktreeDraft", () => {
  beforeEach(() => localStorage.clear());

  it("按工作区读写并清除", () => {
    expect(readWorktreeDraft("/repo")).toBeNull();
    writeWorktreeDraft("/repo", { branch: "feat/x", from: "refs/heads/main" });
    expect(readWorktreeDraft("/repo")).toEqual({ branch: "feat/x", from: "refs/heads/main" });
    expect(readWorktreeDraft("/other")).toBeNull();

    writeWorktreeDraft("/repo", null);
    expect(readWorktreeDraft("/repo")).toBeNull();
    expect(localStorage.getItem("ccweb-worktree-drafts")).toBeNull();
  });

  it("空工作区与空基准分支不落盘", () => {
    writeWorktreeDraft("", { branch: "", from: "refs/heads/main" });
    writeWorktreeDraft("/repo", { branch: "x", from: "   " });
    expect(localStorage.getItem("ccweb-worktree-drafts")).toBeNull();
  });

  it("坏 JSON / 非对象 / 坏条目按没有缓存处理，不影响其它合法条目", () => {
    localStorage.setItem("ccweb-worktree-drafts", "{不是 json");
    expect(readWorktreeDraft("/repo")).toBeNull();

    localStorage.setItem("ccweb-worktree-drafts", JSON.stringify({ a: "x", b: { from: 1 }, c: { branch: 2, from: "refs/heads/main" } }));
    expect(readWorktreeDraft("a")).toBeNull();
    expect(readWorktreeDraft("b")).toBeNull();
    expect(readWorktreeDraft("c")).toEqual({ branch: "", from: "refs/heads/main" });
  });

  it("写一个工作区不丢其它工作区的缓存", () => {
    writeWorktreeDraft("/a", { branch: "", from: "refs/heads/main" });
    writeWorktreeDraft("/b", { branch: "b", from: "refs/heads/trunk" });
    writeWorktreeDraft("/a", null);
    expect(readWorktreeDraft("/a")).toBeNull();
    expect(readWorktreeDraft("/b")).toEqual({ branch: "b", from: "refs/heads/trunk" });
  });
});
