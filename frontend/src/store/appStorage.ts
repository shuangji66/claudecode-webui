// localStorage 里的 activeId / 新对话草稿标记读写（读写失败按隐私模式静默忽略）。

const ACTIVE_KEY = "ccweb-active-session";

export function token(): string {
  try {
    return localStorage.getItem("ccweb-token") ?? "";
  } catch {
    return "";
  }
}

export function readActiveId(): string {
  try {
    return localStorage.getItem(ACTIVE_KEY) ?? "";
  } catch {
    return "";
  }
}

export function writeActiveId(id: string | null): void {
  try {
    if (id) localStorage.setItem(ACTIVE_KEY, id);
    else localStorage.removeItem(ACTIVE_KEY);
  } catch {
    // 隐私模式忽略
  }
}

/**
 * 「用户此刻停在一张还没开始的新对话页上」这个状态的持久化标记。
 *
 * 为什么需要它：新对话页是 `activeId === null`，而 `null` 同时也可以表示「什么都没有」。
 * 首屏 `bootstrap` 分不清这两者，于是会去打开当前工作区最近的一条对话——用户按了
 * 「新对话」、刷新一下就被拉进一条旧对话里，白等一次 `--resume` 冷启动。
 *
 * 存 `ACTIVE_KEY` 本身不行：那个键的值要么是会话 id、要么没有，写不进「新」这个语义。
 * 所以单独一个键，与 `ACTIVE_KEY` **互斥写入**：`setActive(id)` 时清掉它，
 * 进新对话页时只置它。
 */
export const DRAFT_NEW_KEY = "ccweb-new-chat";

export function readDraftNewChat(): boolean {
  try {
    return localStorage.getItem(DRAFT_NEW_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeDraftNewChat(on: boolean): void {
  try {
    if (on) localStorage.setItem(DRAFT_NEW_KEY, "1");
    else localStorage.removeItem(DRAFT_NEW_KEY);
  } catch {
    // 隐私模式忽略
  }
}
