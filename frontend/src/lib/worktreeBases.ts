// 新对话页工作树基准分支菜单的分组与过滤（纯函数）。
//
// 展示次序对齐 DSH 的 `parseWorktreeBases`：当前分支与各远程默认分支置顶，
// 然后是其余本地分支，最后按 remote 分组列出其余远程跟踪分支。远程名可能
// 自身含 `/`（如 `team/fork`），分组以服务端返回的 `remote_name` 为准，
// 老接口没有该字段时才退回按首个 `/` 切分。
import type { WorktreeBase } from "./forge";

export type WorktreeBaseTag = "current" | "default";

export interface WorktreeBaseRow {
  base: WorktreeBase;
  tag?: WorktreeBaseTag;
}

export interface WorktreeRemoteGroup {
  name: string;
  branches: WorktreeBase[];
}

export interface WorktreeBaseGroups {
  pinned: WorktreeBaseRow[];
  local: WorktreeBase[];
  remotes: WorktreeRemoteGroup[];
}

/** 远程分支名拆成暗色的远程前缀与其余部分；本地分支没有前缀。 */
export function remoteBranchParts(base: WorktreeBase): { prefix: string; rest: string } {
  if (!base.remote) return { prefix: "", rest: base.name };
  const remote = base.remote_name || (base.name.includes("/") ? base.name.slice(0, base.name.indexOf("/")) : "");
  if (remote && base.name.startsWith(`${remote}/`)) {
    return { prefix: `${remote}/`, rest: base.name.slice(remote.length + 1) };
  }
  return { prefix: "", rest: base.name };
}

function remoteKey(base: WorktreeBase): string {
  if (base.remote_name) return base.remote_name;
  const slash = base.name.indexOf("/");
  return slash > 0 ? base.name.slice(0, slash) : base.name;
}

/**
 * 把基准分支按当前分支 / 远程默认 / 本地分支 / 各远程分支分组，并只保留名称包含
 * `query` 的分支（忽略大小写，空查询不过滤）。同一个分支只会出现一次。
 */
export function groupWorktreeBases(bases: WorktreeBase[], current: string, query: string): WorktreeBaseGroups {
  const needle = query.trim().toLowerCase();
  const visible = needle === "" ? bases : bases.filter((b) => b.name.toLowerCase().includes(needle));
  const pinnedRefs = new Set<string>();
  const pinned: WorktreeBaseRow[] = [];

  const currentRef = current ? `refs/heads/${current}` : "";
  const currentBase = current
    ? visible.find((b) => !b.remote && (b.ref === currentRef || b.name === current))
    : undefined;
  if (currentBase) {
    pinned.push({ base: currentBase, tag: "current" });
    pinnedRefs.add(currentBase.ref);
  }
  for (const base of visible) {
    if (!base.default || pinnedRefs.has(base.ref)) continue;
    pinned.push({ base, tag: "default" });
    pinnedRefs.add(base.ref);
  }

  const local = visible.filter((b) => !b.remote && !pinnedRefs.has(b.ref));

  const remotes: WorktreeRemoteGroup[] = [];
  const byRemote = new Map<string, WorktreeRemoteGroup>();
  for (const base of visible) {
    if (!base.remote || pinnedRefs.has(base.ref)) continue;
    const name = remoteKey(base);
    let group = byRemote.get(name);
    if (!group) {
      group = { name, branches: [] };
      byRemote.set(name, group);
      remotes.push(group);
    }
    group.branches.push(base);
  }
  // origin 排在其他远程前面；其余保持服务端按提交时间给出的相对顺序。
  remotes.sort((a, b) => Number(b.name === "origin") - Number(a.name === "origin"));

  return { pinned, local, remotes };
}
