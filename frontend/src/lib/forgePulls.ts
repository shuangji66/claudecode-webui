// PR/MR 列表与详情（含 diff、评论）的前端缓存：按仓库 cwd 分桶，跨标签页切换保留。
//
// 原来 PullRequestsPanel 在 GitPanel 里切走即卸载，pulls / detail / diffText / comments
// 全部归零，每次切回 PR/MR 页签都重新拉一轮 gh pr view，界面先空一下再出数据。
// 这里把数据缓存在模块级：切回时立即渲染上次的列表、打开的详情与已读过的 diff/评论；
// 列表只在过期（15s）或手动刷新时才发请求（先画缓存再静默更新）。手动「刷新」传 force=true 强刷。

import { useSyncExternalStore } from "react";
import {
  fetchForgePulls,
  fetchPRComments,
  fetchPRDiff,
  fetchPRSnapshot,
  type PRCommentItem,
  type PRSnapshot,
} from "./forge";

export type PRDetailTab = "overview" | "diff" | "comments";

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
// diff 按 (ref.key, headSha) 缓存：只要 PR 的 head 提交没变，diff 就永远不需要重新拉。
const diffCache: Record<string, { diff: string; head: string }> = {};
const cmtCache: Record<string, { comments: PRCommentItem[]; at: number }> = {};
const detailRefCache: Record<string, { snap: PRSnapshot; at: number }> = {};

const listeners = new Set<() => void>();
const inflightList: Record<string, Promise<void> | undefined> = {};

function emit() {
  for (const fn of listeners) fn();
}

function patchBucket(cwd: string, p: Partial<PullsBucket>) {
  buckets = { ...buckets, [cwd]: { ...(buckets[cwd] ?? EMPTY_BUCKET), ...p } };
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

export function usePullsBucket(cwd: string): PullsBucket {
  return useSyncExternalStore(subscribe, () => getPullsBucket(cwd), () => EMPTY_BUCKET);
}

export async function loadPullsList(cwd: string, opts: { force?: boolean; quiet?: boolean } = {}): Promise<void> {
  const b = getPullsBucket(cwd);
  if (!opts.force && b.fetchedAt > 0 && Date.now() - b.fetchedAt < LIST_TTL) {
    return;
  }
  if (inflightList[cwd] && !opts.force) return inflightList[cwd];
  if (!opts.quiet && b.fetchedAt === 0) patchBucket(cwd, { loading: true });
  const p = fetchForgePulls(cwd, opts.force ?? false)
    .then((res) => {
      const list = res.pulls ?? [];
      const cur = getPullsBucket(cwd);
      // 当前详情页里的快照同步刷新成列表里的最新状态（合并状态变化后立即体现）。
      const detail =
        cur.detail ? list.find((x) => x.ref.url === cur.detail!.ref.url) ?? cur.detail : null;
      patchBucket(cwd, {
        pulls: list,
        discoveryError: res.discovery_error || "",
        fetchedAt: Date.now(),
        loading: false,
        detail,
      });
    })
    .catch((e) => {
      patchBucket(cwd, { loading: false });
      throw e;
    })
    .finally(() => {
      inflightList[cwd] = undefined;
    });
  inflightList[cwd] = p;
  return p;
}

export async function openPRDetail(cwd: string, snap: PRSnapshot, tab: PRDetailTab = "overview"): Promise<void> {
  const key = snap.ref.url;
  // 若模块内已有比列表更晚拉到的单 PR 快照（30s 内），优先用它。
  const cachedSnap = detailRefCache[key];
  const initial = cachedSnap && Date.now() - cachedSnap.at < 30_000 ? cachedSnap.snap : snap;
  patchBucket(cwd, { detail: initial, detailTab: tab });
  await loadPRDetailTab(cwd, initial, tab, false);
}

export async function refreshPRDetail(cwd: string): Promise<void> {
  const cur = getPullsBucket(cwd);
  if (!cur.detail) return;
  const snap = await fetchPRSnapshot(cur.detail.ref, true);
  detailRefCache[snap.ref.url] = { snap, at: Date.now() };
  const list = getPullsBucket(cwd).pulls.map((p) => (p.ref.url === snap.ref.url ? snap : p));
  patchBucket(cwd, { detail: snap, pulls: list });
  await loadPRDetailTab(cwd, snap, getPullsBucket(cwd).detailTab, true);
}

export function closePRDetail(cwd: string) {
  patchBucket(cwd, { detail: null });
}

export function setPRDetailTab(cwd: string, tab: PRDetailTab) {
  const cur = getPullsBucket(cwd);
  patchBucket(cwd, { detailTab: tab });
  if (cur.detail) void loadPRDetailTab(cwd, cur.detail, tab, false);
}

export async function loadPRDetailTab(cwd: string, snap: PRSnapshot, tab: PRDetailTab, force: boolean): Promise<void> {
  if (tab === "diff") {
    const cached = diffCache[snap.ref.url];
    if (!force && cached && cached.head === snap.head_sha) {
      patchBucket(cwd, { diffText: cached.diff });
      return;
    }
    patchBucket(cwd, { diffLoading: true });
    try {
      const res = await fetchPRDiff(snap.ref, force);
      const text = res.diff || "";
      diffCache[snap.ref.url] = { diff: text, head: snap.head_sha };
      patchBucket(cwd, { diffText: text, diffLoading: false });
    } catch (e) {
      patchBucket(cwd, { diffText: "", diffLoading: false });
      throw e;
    }
    return;
  }
  if (tab === "comments") {
    const cached = cmtCache[snap.ref.url];
    if (!force && cached && Date.now() - cached.at < CMT_TTL) {
      patchBucket(cwd, { comments: cached.comments });
      return;
    }
    patchBucket(cwd, { commentsLoading: true });
    try {
      const res = await fetchPRComments(snap.ref, force);
      const list = res.comments ?? [];
      cmtCache[snap.ref.url] = { comments: list, at: Date.now() };
      patchBucket(cwd, { comments: list, commentsLoading: false });
    } catch (e) {
      patchBucket(cwd, { comments: [], commentsLoading: false });
      throw e;
    }
  }
}

export function setPullsListLocal(cwd: string, next: PRSnapshot[]) {
  patchBucket(cwd, { pulls: next });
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
