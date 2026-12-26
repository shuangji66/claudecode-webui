import { beforeEach, describe, expect, it } from "vitest";
import {
  branchNameProblem,
  branchNameProblemText,
  getWorktreePrefixChoice,
  setWorktreePrefixChoice,
  worktreeNameErrorCode,
} from "./branchName";

describe("branchNameProblem", () => {
  it("接受合法分支名", () => {
    expect(branchNameProblem("feat/login")).toBeNull();
    expect(branchNameProblem("ccweb/fix-login-retry")).toBeNull();
    expect(branchNameProblem("a")).toBeNull();
    expect(branchNameProblem("123-topic")).toBeNull();
  });

  it("拒绝非法或危险分支名", () => {
    expect(branchNameProblem("")).toBe("empty");
    expect(branchNameProblem("-rf")).toBe("leading-char");
    expect(branchNameProblem("/abs")).toBe("leading-char");
    expect(branchNameProblem("bad name")).toBe("space");
    expect(branchNameProblem("bad~name")).toBe("character");
    expect(branchNameProblem("bad:name")).toBe("character");
    expect(branchNameProblem("a//b")).toBe("double-slash");
    expect(branchNameProblem("a..b")).toBe("double-dot");
    expect(branchNameProblem("a.")).toBe("trailing-dot");
    expect(branchNameProblem("@")).toBe("at");
    expect(branchNameProblem("a@{b")).toBe("at-brace");
    expect(branchNameProblem("a/.hidden")).toBe("dot-segment");
    expect(branchNameProblem("a.lock/b")).toBe("lock-segment");
    expect(branchNameProblem("a".repeat(201))).toBe("too-long");
  });

  it("中文问题文案非空", () => {
    const t = (zh: string, _en: string) => zh;
    expect(branchNameProblemText("space", t)).toContain("空格");
    expect(branchNameProblemText("leading-char", t)).toContain("字母或数字");
  });
});

describe("worktreeNameErrorCode", () => {
  it("识别后端冲突 code，忽略其它错误", () => {
    expect(worktreeNameErrorCode({ body: { code: "branch_exists", error: "x" } })).toBe("branch_exists");
    expect(worktreeNameErrorCode({ body: { code: "dir_exists" } })).toBe("dir_exists");
    expect(worktreeNameErrorCode({ body: { code: "other" } })).toBeNull();
    expect(worktreeNameErrorCode(new Error("plain"))).toBeNull();
    expect(worktreeNameErrorCode(null)).toBeNull();
  });
});

describe("worktree prefix choice storage", () => {
  beforeEach(() => localStorage.clear());

  it("默认 true，切换后记住选择", () => {
    expect(getWorktreePrefixChoice()).toBe(true);
    setWorktreePrefixChoice(false);
    expect(getWorktreePrefixChoice()).toBe(false);
    setWorktreePrefixChoice(true);
    expect(getWorktreePrefixChoice()).toBe(true);
  });
});
