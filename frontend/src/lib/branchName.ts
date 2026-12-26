// 工作树 / Git 分支名的纯函数校验、提示文案与前缀偏好存储。
//
// 规则与后端 `git check-ref-format --branch` + `ValidateBranchName` 对齐：
// 首字符必须是 ASCII 字母或数字（后端用来挡 `-` 开头的选项注入）、不含空格与
// `~ ^ : ? * [ \`、不含 `..`、`@{`、首尾 `/`、`.lock` 段等；最终以服务端 git 校验为准。

export type BranchNameProblemCode =
  | "empty"
  | "too-long"
  | "leading-char"
  | "space"
  | "character"
  | "leading-slash"
  | "trailing-slash"
  | "double-slash"
  | "double-dot"
  | "trailing-dot"
  | "at"
  | "at-brace"
  | "dot-segment"
  | "lock-segment";

const FORBIDDEN = /[\u0000-\u001f\u007f~^:?*[\\]/;

/** 新工作树分支名的默认前缀（自动生成与「加前缀」勾选共用）。 */
export const DEFAULT_WORKTREE_BRANCH_PREFIX = "ccweb/";

/**
 * 找出候选分支名违反的第一条规则；通过返回 null。
 * 空串返回 `empty`（调用方把「留空 = 自动命名」当合法选项时自行忽略 `empty`）。
 */
export function branchNameProblem(name: string): BranchNameProblemCode | null {
  if (!name) return "empty";
  if (name.length > 200) return "too-long";
  if (name === "@") return "at";
  const first = name[0];
  if (!/[a-zA-Z0-9]/.test(first)) return "leading-char";
  if (name.split("/").some((seg) => seg.startsWith("-"))) return "leading-char";
  if (/\s/.test(name)) return "space";
  if (FORBIDDEN.test(name)) return "character";
  if (name.startsWith("/")) return "leading-slash";
  if (name.endsWith("/")) return "trailing-slash";
  if (name.includes("//")) return "double-slash";
  if (name.includes("..")) return "double-dot";
  if (name.endsWith(".")) return "trailing-dot";
  if (name === "@") return "at";
  if (name.includes("@{")) return "at-brace";
  const segments = name.split("/");
  if (segments.some((seg) => seg.startsWith("."))) return "dot-segment";
  if (segments.some((seg) => seg.endsWith(".lock"))) return "lock-segment";
  return null;
}

export function branchNameProblemText(code: BranchNameProblemCode, t: (zh: string, en: string) => string): string {
  switch (code) {
    case "empty":
      return t("分支名不能为空", "Branch name cannot be empty");
    case "too-long":
      return t("分支名不能超过 200 个字符", "Branch name cannot exceed 200 characters");
    case "leading-char":
      return t("分支名必须以字母或数字开头", "Branch name must start with a letter or digit");
    case "space":
      return t("分支名不能包含空格", "Branch names cannot contain spaces");
    case "character":
      return t("分支名不能包含 ~ ^ : ? * [ \\ 这些字符", "Branch names cannot contain ~ ^ : ? * [ or \\");
    case "leading-slash":
      return t("分支名不能以「/」开头", "Branch names cannot start with '/'");
    case "trailing-slash":
      return t("分支名不能以「/」结尾", "Branch names cannot end with '/'");
    case "double-slash":
      return t("分支名不能包含连续的「/」", "Branch names cannot contain '//'");
    case "double-dot":
      return t("分支名不能包含「..」", "Branch names cannot contain '..'");
    case "trailing-dot":
      return t("分支名不能以「.」结尾", "Branch names cannot end with '.'");
    case "at":
      return t("分支名不能是「@」", "A branch cannot be named '@'");
    case "at-brace":
      return t("分支名不能包含「@{」", "Branch names cannot contain '@{'");
    case "dot-segment":
      return t("「/」分隔的每一段都不能以「.」开头", "No part between slashes can start with '.'");
    case "lock-segment":
      return t("「/」分隔的每一段都不能以「.lock」结尾", "No part between slashes can end with '.lock'");
  }
}

/** 「分支已存在 / 目录已存在 / 分支名非法 / 分支已检出 / 分支不存在」这几类可改名重试的错误码。 */
export type WorktreeNameErrorCode =
  | "branch_exists"
  | "dir_exists"
  | "invalid_branch"
  | "branch_checked_out"
  | "branch_missing";

const WORKTREE_NAME_ERROR_CODES = new Set<string>([
  "branch_exists",
  "dir_exists",
  "invalid_branch",
  "branch_checked_out",
  "branch_missing",
]);

/** 从 apiFetch 抛出的错误里取可重试的命名错误码（按形状读 body.code，兼容测试里 mock 掉 runtime 的情况）。 */
export function worktreeNameErrorCode(err: unknown): WorktreeNameErrorCode | null {
  if (!err || typeof err !== "object") return null;
  const body = (err as { body?: unknown }).body;
  if (!body || typeof body !== "object") return null;
  const code = (body as { code?: unknown }).code;
  return typeof code === "string" && WORKTREE_NAME_ERROR_CODES.has(code) ? (code as WorktreeNameErrorCode) : null;
}

const PREFIX_CHOICE_KEY = "ccweb-worktree-branch-prefix";

/** 读用户上次在命名弹窗里的「包含 ccweb/ 前缀」选择；默认 true。 */
export function getWorktreePrefixChoice(): boolean {
  try {
    return localStorage.getItem(PREFIX_CHOICE_KEY) !== "0";
  } catch {
    return true;
  }
}

export function setWorktreePrefixChoice(prefixed: boolean): void {
  try {
    localStorage.setItem(PREFIX_CHOICE_KEY, prefixed ? "1" : "0");
  } catch {
    // 隐私模式等 localStorage 不可用时只保留本次弹窗内的状态。
  }
}
