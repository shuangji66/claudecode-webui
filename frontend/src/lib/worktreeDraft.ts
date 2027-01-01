// 新对话草稿页上「独立工作树」的勾选状态与已选分支缓存（按工作区分桶，存本机 localStorage）。
//
// 它和输入框草稿一样属于「这台设备上还没发出的编辑状态」：切到别的对话或别的
// 工作区草稿再回来、甚至刷新页面，勾选和已选基准分支都不该消失（以前只放在
// store 里，`openNewChatDraft` / 切工作区一清就没了）。不写进 settings.json：
// 这台设备上临时勾的工作树选项不该飘到另一台设备上。
//
// 首条消息成功落地（或进入复用的已有空壳）后清掉该工作区的缓存：草稿已被消费，
// 下一张新对话页回到默认未勾选。落地失败 / 用户取消改名冲突时保留，继续停在这张
// 草稿页时勾选还在。

export interface WorktreeDraft {
  /** 指定的新分支名；空串表示自动命名。 */
  branch: string;
  /** 基准分支完整 ref（如 `refs/heads/main`）。 */
  from: string;
}

const STORAGE_KEY = "ccweb-worktree-drafts";
const MAX_ENTRIES = 100;
const MAX_BRANCH_CHARS = 200;
const MAX_REF_CHARS = 500;

function cleanDraft(value: unknown): WorktreeDraft | null {
  if (!value || typeof value !== "object") return null;
  const raw = value as { branch?: unknown; from?: unknown };
  const from = typeof raw.from === "string" ? raw.from.slice(0, MAX_REF_CHARS) : "";
  const branch = typeof raw.branch === "string" ? raw.branch.slice(0, MAX_BRANCH_CHARS) : "";
  // 没有基准分支的「勾选」没有意义（picker 也不会显示），当作没有缓存。
  if (!from.trim()) return null;
  return { branch, from };
}

type DraftMap = Record<string, WorktreeDraft>;

function readMap(): DraftMap {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out: DraftMap = {};
    for (const [workspace, value] of Object.entries(parsed as Record<string, unknown>)) {
      if (!workspace) continue;
      const cleaned = cleanDraft(value);
      if (cleaned) out[workspace] = cleaned;
    }
    return out;
  } catch {
    // 隐私模式 / 坏 JSON：当没有缓存，别拦着用户勾选。
    return {};
  }
}

function writeMap(map: DraftMap): void {
  try {
    if (Object.keys(map).length === 0) localStorage.removeItem(STORAGE_KEY);
    else localStorage.setItem(STORAGE_KEY, JSON.stringify(map));
  } catch {
    // 配额满 / 隐私模式：只是便利缓存，写失败不影响勾选与发送。
  }
}

/** 读取某个工作区草稿页的工作树选择；没有或数据损坏返回 null。 */
export function readWorktreeDraft(workspace: string | null | undefined): WorktreeDraft | null {
  if (!workspace) return null;
  return readMap()[workspace] ?? null;
}

/** 清除某个工作区草稿页的工作树选择。 */
export function clearWorktreeDraft(workspace: string | null | undefined): void {
  writeWorktreeDraft(workspace, null);
}

/** 保存（或传 null 清除）某个工作区草稿页的工作树选择。 */
export function writeWorktreeDraft(workspace: string | null | undefined, value: WorktreeDraft | null): void {
  if (!workspace) return;
  const map = readMap();
  const cleaned = value ? cleanDraft(value) : null;
  if (!cleaned) {
    if (!(workspace in map)) return;
    delete map[workspace];
    writeMap(map);
    return;
  }
  map[workspace] = cleaned;
  const keys = Object.keys(map);
  if (keys.length > MAX_ENTRIES) {
    for (const key of keys.slice(0, keys.length - MAX_ENTRIES)) delete map[key];
  }
  writeMap(map);
}
