// PR/MR 列表与详情（含 diff、评论）的前端缓存：按 (cwd, sessionId) 分桶，跨标签页切换保留。
//
// 数据缓存在模块级：切回时立即渲染上次的列表、打开的详情与已读过的 diff/评论；
// 列表只在过期（15s）、手动刷新、或收到后端 `forge.bindings.changed` 推送时拉取。
// 分桶键是 scopeKey（cwd 或 cwd + "\n" + sessionId），不传 sessionId 时与旧行为完全一致。

import { useSyncExternalStore } from "react";
import {
  fetchForgePulls,
  fetchPRComments,
  fetchPRDiff,
  fetchPRSnapshot,
  type PRCommentItem,
  type PRSnapshot,
} from "./forge";

export interface PullsBucket {
  pulls: PRSnapshot[];
  discoveryError: string;
  fetchedAt: number;
  loading: boolean;
  detail: PRSnapshot | null;
  detailTab: PRDetailTab;
  diffText: string;
  diffLoading: boolean;
  comments: PRCommentItem[];
  commentsLoading: boolean;
}

export type PRDetailTab = "overview" | "diff" | "comments" | "commits";

export function pullsScopeKey(cwd: string, sessionId?: string | null): string {
  const sid = (sessionId ?? "").trim();
  return sid ? `${cwd}\n${sid}` : cwd;
}

function splitScope(key: string): { cwd: string; sessionId: string } {
  const idx = key.indexOf("\n");
  if (idx < 0) return { cwd: key, sessionId: "" };
  return { cwd: key.slice(0, idx), sessionId: key.slice(idx + 1) };
}

const EMPTY_BUCKET: PullsBucket = {
  pulls: [],
  discoveryError: "",
  fetchedAt: 0,
  loading: false,
  detail: null,
  detailTab: "overview",
  diffText: "",
  diffLoading: false,
  comments: [],
  commentsLoading: false,
};

const LIST_TTL = 15_000;
const CMT_TTL = 20_000;

let buckets: Record<string, PullsBucket> = {};
// diff 按 (ref.url, headSha) 缓存：只要 PR 的 head 提交没变，diff 就永远不需要重新拉。
const diffCache: Record<string, { diff: string; head: string }> = {};
const cmtCache: Record<string, { comments: PRCommentItem[]; at: number }> = {};
const detailRefCache: Record<string, { snap: PRSnapshot; at: number }> = {};

const listeners = new Set<() => void>();
const inflightList: Record<string, Promise<void> | undefined> = {};

function emit() {
  for (const fn of listeners) fn();
}

function patchBucket(key: string, p: Partial<PullsBucket>) {
  buckets = { ...buckets, [key]: { ...(buckets[key] ?? EMPTY_BUCKET), ...p } };
  emit();
}

export function getPullsBucket(cwd: string): PullsBucket {
  return buckets[cwd] ?? EMPTY_BUCKET;
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function usePullsBucket(key: string): PullsBucket {
  return useSyncExternalStore(subscribe, () => getPullsBucket(key), () => EMPTY_BUCKET);
}

export async function loadPullsList(
  key: string,
  opts: { force?: boolean; quiet?: boolean } = {},
): Promise<void> {
  const b = getPullsBucket(key);
  if (!opts.force && b.fetchedAt > 0 && Date.now() - b.fetchedAt < LIST_TTL) {
    return;
  }
  if (inflightList[key] && !opts.force) return inflightList[key];
  if (!opts.quiet && b.fetchedAt === 0) patchBucket(key, { loading: true });
  const { cwd, sessionId } = splitScope(key);
  const p = (sessionId ? fetchForgePulls(cwd, opts.force ?? false, sessionId) : fetchForgePulls(cwd, opts.force ?? false))
    .then((res) => {
      const list = res.pulls ?? [];
      const cur = getPullsBucket(key);
      // 当前详情页里的快照同步刷新成列表里的最新状态（合并状态变化后立即体现）。
      const detail =
        cur.detail ? list.find((x) => x.ref.url === cur.detail!.ref.url) ?? cur.detail : null;
      patchBucket(key, {
        pulls: list,
        discoveryError: res.discovery_error || "",
        fetchedAt: Date.now(),
        loading: false,
        detail,
      });
    })
    .catch((e) => {
      patchBucket(key, { loading: false });
      throw e;
    })
    .finally(() => {
      inflightList[key] = undefined;
    });
  inflightList[key] = p;
  return p;
}

// 后端通过 forge.bindings.changed 通知会话绑定发生变化：立即失效并后台拉最新列表。
export function invalidatePullsListForSession(sessionId: string) {
  if (!sessionId) return;
  for (const key of Object.keys(buckets)) {
    const parts = splitScope(key);
    if (parts.sessionId !== sessionId) continue;
    const b = buckets[key];
    if (!b || b.fetchedAt === 0) continue;
    void loadPullsList(key, { force: true, quiet: true }).catch(() => undefined);
  }
}

export async function openPRDetail(cwd: string, snap: PRSnapshot, tab: PRDetailTab = "overview"): Promise<void> {
  const key = snap.ref.url;
  // 若模块内已有比列表更晚拉到的单 PR 快照（30s 内），优先用它。
  const cachedSnap = detailRefCache[key];
  const initial = cachedSnap && Date.now() - cachedSnap.at < 30_000 ? cachedSnap.snap : snap;
  patchBucket(cwd, { detail: initial, detailTab: tab });
  await loadPRDetailTab(cwd, initial, tab, false);
}

export async function refreshPRDetail(key: string): Promise<void> {
  const cur = getPullsBucket(key);
  if (!cur.detail) return;
  const snap = await fetchPRSnapshot(cur.detail.ref, true);
  detailRefCache[snap.ref.url] = { snap, at: Date.now() };
  const list = getPullsBucket(key).pulls.map((p) => (p.ref.url === snap.ref.url ? snap : p));
  patchBucket(key, { detail: snap, pulls: list });
  await loadPRDetailTab(key, snap, getPullsBucket(key).detailTab, true);
}

export function closePRDetail(key: string) {
  patchBucket(key, { detail: null });
}

export function setPRDetailTab(key: string, tab: PRDetailTab) {
  const cur = getPullsBucket(key);
  patchBucket(key, { detailTab: tab });
  if (cur.detail) void loadPRDetailTab(key, cur.detail, tab, false);
}

export async function loadPRDetailTab(key: string, snap: PRSnapshot, tab: PRDetailTab, force: boolean): Promise<void> {
  if (tab === "diff") {
    const cached = diffCache[snap.ref.url];
    if (!force && cached && cached.head === snap.head_sha) {
      patchBucket(key, { diffText: cached.diff });
      return;
    }
    patchBucket(key, { diffLoading: true });
    try {
      const res = await fetchPRDiff(snap.ref, force);
      const text = res.diff || "";
      diffCache[snap.ref.url] = { diff: text, head: snap.head_sha };
      patchBucket(key, { diffText: text, diffLoading: false });
    } catch (e) {
      patchBucket(key, { diffText: "", diffLoading: false });
      throw e;
    }
    return;
  }
  if (tab === "comments") {
    const cached = cmtCache[snap.ref.url];
    if (!force && cached && Date.now() - cached.at < CMT_TTL) {
      patchBucket(key, { comments: cached.comments });
      return;
    }
    patchBucket(key, { commentsLoading: true });
    try {
      const res = await fetchPRComments(snap.ref, force);
      const list = res.comments ?? [];
      cmtCache[snap.ref.url] = { comments: list, at: Date.now() };
      patchBucket(key, { comments: list, commentsLoading: false });
    } catch (e) {
      patchBucket(key, { comments: [], commentsLoading: false });
      throw e;
    }
  }
}

export function setPullsListLocal(key: string, next: PRSnapshot[]) {
  patchBucket(key, { pulls: next });
}

export function getCachedPRDiff(url: string, headSha: string): string | null {
  if (!headSha) return null;
  const hit = diffCache[url];
  return hit && hit.head === headSha ? hit.diff : null;
}

export function getCachedPRComments(url: string): PRCommentItem[] | null {
  const hit = cmtCache[url];
  if (!hit || Date.now() - hit.at >= CMT_TTL) return null;
  return hit.comments;
}

export function clearPRDetailCache() {
  for (const k of Object.keys(diffCache)) delete diffCache[k];
  for (const k of Object.keys(cmtCache)) delete cmtCache[k];
  for (const k of Object.keys(detailRefCache)) delete detailRefCache[k];
}

export function clearForgePullsCacheForTest() {
  buckets = {};
  clearPRDetailCache();
  emit();
}
