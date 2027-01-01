import { describe, expect, it } from "vitest";
import { groupWorktreeBases, remoteBranchParts } from "./worktreeBases";
import type { WorktreeBase } from "./forge";

const bases: WorktreeBase[] = [
  { ref: "refs/heads/release", name: "release", remote: false },
  { ref: "refs/heads/main", name: "main", remote: false },
  { ref: "refs/remotes/origin/HEAD", name: "origin/HEAD", remote: true, remote_name: "origin" },
  { ref: "refs/remotes/origin/main", name: "origin/main", remote: true, remote_name: "origin", default: true },
  { ref: "refs/remotes/origin/feature", name: "origin/feature", remote: true, remote_name: "origin" },
  { ref: "refs/remotes/team/fork/idea", name: "team/fork/idea", remote: true, remote_name: "team/fork", default: true },
  { ref: "refs/remotes/team/fork/other", name: "team/fork/other", remote: true, remote_name: "team/fork" },
  { ref: "refs/remotes/upstream/dev", name: "upstream/dev", remote: true, remote_name: "upstream" },
];

describe("groupWorktreeBases", () => {
  it("置顶当前分支与远程默认，其余本地分支和远程分组各归各处", () => {
    const g = groupWorktreeBases(bases.filter((b) => !b.name.endsWith("/HEAD")), "main", "");
    expect(g.pinned.map((r) => [r.base.name, r.tag])).toEqual([
      ["main", "current"],
      ["origin/main", "default"],
      ["team/fork/idea", "default"],
    ]);
    expect(g.local.map((b) => b.name)).toEqual(["release"]);
    expect(g.remotes.map((r) => r.name)).toEqual(["origin", "team/fork", "upstream"]);
    expect(g.remotes.find((r) => r.name === "origin")?.branches.map((b) => b.name)).toEqual([
      "origin/feature",
    ]);
    expect(g.remotes.find((r) => r.name === "team/fork")?.branches.map((b) => b.name)).toEqual([
      "team/fork/other",
    ]);
  });

  it("origin 排在其他远程前面，远程名含 `/` 时按 remote_name 分组", () => {
    const g = groupWorktreeBases(
      [
        { ref: "refs/remotes/upstream/dev", name: "upstream/dev", remote: true, remote_name: "upstream" },
        { ref: "refs/remotes/origin/feature", name: "origin/feature", remote: true, remote_name: "origin" },
        { ref: "refs/remotes/team/fork/topic", name: "team/fork/topic", remote: true, remote_name: "team/fork" },
      ],
      "main",
      "",
    );
    expect(g.remotes.map((r) => r.name)).toEqual(["origin", "upstream", "team/fork"]);
    expect(g.remotes.find((r) => r.name === "team/fork")?.branches.map((b) => b.name)).toEqual([
      "team/fork/topic",
    ]);
  });

  it("搜索按名称忽略大小写过滤，空结果返回全空分组", () => {
    const hit = groupWorktreeBases(bases.filter((b) => !b.name.endsWith("/HEAD")), "main", "IDEA");
    expect(hit.pinned.map((r) => r.base.name)).toEqual(["team/fork/idea"]);
    expect(hit.local).toEqual([]);
    expect(hit.remotes).toEqual([]);

    const none = groupWorktreeBases(bases, "main", "hotfix");
    expect(none).toEqual({ pinned: [], local: [], remotes: [] });
  });

  it("当前分支不匹配搜索时不置顶，但其他匹配的本地分支照常列出", () => {
    const g = groupWorktreeBases(bases, "main", "rel");
    expect(g.pinned).toEqual([]);
    expect(g.local.map((b) => b.name)).toEqual(["release"]);
  });

  it("旧接口没有 remote_name 时退回按首个斜杠分组", () => {
    const old: WorktreeBase[] = [
      { ref: "refs/remotes/origin/feat/x", name: "origin/feat/x", remote: true },
      { ref: "refs/remotes/up/topic", name: "up/topic", remote: true },
    ];
    const g = groupWorktreeBases(old, "main", "");
    expect(g.remotes.map((r) => r.name)).toEqual(["origin", "up"]);
    expect(g.remotes[0]?.branches[0]?.name).toBe("origin/feat/x");
  });
});

describe("remoteBranchParts", () => {
  it("远程分支拆出暗色前缀，本地分支前缀为空", () => {
    expect(remoteBranchParts(bases[3]!)).toEqual({ prefix: "origin/", rest: "main" });
    expect(remoteBranchParts(bases[5]!)).toEqual({ prefix: "team/fork/", rest: "idea" });
    expect(remoteBranchParts(bases[1]!)).toEqual({ prefix: "", rest: "main" });
  });
});
