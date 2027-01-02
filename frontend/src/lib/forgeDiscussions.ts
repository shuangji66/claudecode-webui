// GitHub Discussions 列表与详情（含评论）的前端缓存：与 forgeIssues.ts 同一套模式。
//
// 列表按 cwd + state 缓存（15s）；详情 30s、评论 20s；手动刷新绕过缓存。
// 额外记录 disabled（仓库未开启 Discussions），由面板展示说明而不是红色报错。
// 每个请求带序号：手动强刷时在途的旧响应晚到会被丢弃，不覆盖新快照。

import { useSyncExternalStore } from "react";
import {
  fetchDiscussion,
  fetchDiscussionComments,
  fetchForgeDiscussions,
  type DiscussionCommentItem,
  type DiscussionDetail,
  type DiscussionListItem,
  type DiscussionRef,
  type DiscussionStateFilter,
} from "./forge";

interface ForgeRepoInfo {
  forge: string;
  host: string;
  owner: string;
  name: string;
}

export interface DiscussionsBucket {
  state: DiscussionStateFilter;
  repo: ForgeRepoInfo | null;
  disabled: boolean;
  items: DiscussionListItem[];
  loading: boolean;
  fetchedAt: number;
  detail: DiscussionDetail | null;
  detailLoading: boolean;
  comments: DiscussionCommentItem[];
  commentsTotal: number;
  commentsLoading: boolean;
}

const EMPTY_BUCKET: DiscussionsBucket = {
  state: "open",
  repo: null,
  disabled: false,
  items: [],
  loading: false,
  fetchedAt: 0,
  detail: null,
  detailLoading: false,
  comments: [],
  commentsTotal: 0,
  commentsLoading: false,
};

const LIST_TTL = 15_000;
const DETAIL_TTL = 30_000;
const CMT_TTL = 20_000;

let buckets: Record<string, DiscussionsBucket> = {};
const listCache: Record<string, { items: DiscussionListItem[]; repo: ForgeRepoInfo | null; disabled: boolean; at: number }> =
  {};
const detailCache: Record<string, { detail: DiscussionDetail; at: number }> = {};
const commentCache: Record<string, { comments: DiscussionCommentItem[]; total: number; at: number }> = {};
const listeners = new Set<() => void>();
const inflightList: Record<string, Promise<void> | undefined> = {};
const listSeq: Record<string, number> = {};
const detailSeq: Record<string, number> = {};
const commentSeq: Record<string, number> = {};
const detailWanted: Record<string, string | undefined> = {};

function emit() {
  for (const fn of listeners) fn();
}

function patchBucket(key: string, p: Partial<DiscussionsBucket>) {
  buckets = { ...buckets, [key]: { ...(buckets[key] ?? EMPTY_BUCKET), ...p } };
  emit();
}

export function getDiscussionsBucket(scope: string): DiscussionsBucket {
  return buckets[scope] ?? EMPTY_BUCKET;
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function useDiscussionsBucket(scope: string): DiscussionsBucket {
  return useSyncExternalStore(subscribe, () => getDiscussionsBucket(scope), () => EMPTY_BUCKET);
}

function listKey(scope: string, state: DiscussionStateFilter): string {
  return `${scope}\n${state}`;
}

export function setDiscussionsState(scope: string, state: DiscussionStateFilter) {
  const cached = listCache[listKey(scope, state)];
  if (cached) {
    patchBucket(scope, {
      state,
      items: cached.items,
      repo: cached.repo,
      disabled: cached.disabled,
      fetchedAt: cached.at,
      loading: false,
    });
    return;
  }
  patchBucket(scope, { state, items: [], disabled: false, fetchedAt: 0, loading: false });
}

export async function loadDiscussionsList(
  scope: string,
  state: DiscussionStateFilter,
  opts: { force?: boolean; quiet?: boolean } = {},
): Promise<void> {
  const lk = listKey(scope, state);
  const cached = listCache[lk];
  if (!opts.force && cached && Date.now() - cached.at < LIST_TTL) {
    if (getDiscussionsBucket(scope).state === state) {
      patchBucket(scope, {
        items: cached.items,
        repo: cached.repo,
        disabled: cached.disabled,
        fetchedAt: cached.at,
        loading: false,
      });
    }
    return;
  }
  if (inflightList[lk] && !opts.force) return inflightList[lk];
  const seq = (listSeq[lk] ?? 0) + 1;
  listSeq[lk] = seq;
  const cur = getDiscussionsBucket(scope);
  if (!opts.quiet && cur.state === state && cur.fetchedAt === 0) patchBucket(scope, { loading: true });
  let p: Promise<void>;
  p = fetchForgeDiscussions(scope, state, opts.force ?? false)
    .then((res) => {
      if (listSeq[lk] !== seq) return;
      const items = res.discussions ?? [];
      const repo = res.repo ?? null;
      const disabled = Boolean(res.disabled);
      listCache[lk] = { items, repo, disabled, at: Date.now() };
      if (getDiscussionsBucket(scope).state === state) {
        patchBucket(scope, { items, repo, disabled, fetchedAt: Date.now(), loading: false });
      }
    })
    .catch((e) => {
      if (listSeq[lk] !== seq) return;
      if (getDiscussionsBucket(scope).state === state) patchBucket(scope, { loading: false });
      throw e;
    })
    .finally(() => {
      if (inflightList[lk] === p) inflightList[lk] = undefined;
    });
  inflightList[lk] = p;
  return p;
}

export async function loadDiscussionDetail(scope: string, ref: DiscussionRef, force = false): Promise<void> {
  const url = ref.url;
  const cached = detailCache[url];
  if (!force && cached && Date.now() - cached.at < DETAIL_TTL) {
    if (detailWanted[scope] === url) patchBucket(scope, { detail: cached.detail, detailLoading: false });
    return;
  }
  const seq = (detailSeq[url] ?? 0) + 1;
  detailSeq[url] = seq;
  if (detailWanted[scope] === url) patchBucket(scope, { detailLoading: true });
  try {
    const detail = await fetchDiscussion(ref, force);
    if (detailSeq[url] !== seq) return;
    detailCache[url] = { detail, at: Date.now() };
    if (detailWanted[scope] === url) patchBucket(scope, { detail, detailLoading: false });
  } catch (e) {
    if (detailSeq[url] !== seq) return;
    if (detailWanted[scope] === url) patchBucket(scope, { detailLoading: false });
    throw e;
  }
}

export async function loadDiscussionComments(scope: string, ref: DiscussionRef, force = false): Promise<void> {
  const url = ref.url;
  const cached = commentCache[url];
  if (!force && cached && Date.now() - cached.at < CMT_TTL) {
    if (detailWanted[scope] === url) {
      patchBucket(scope, { comments: cached.comments, commentsTotal: cached.total, commentsLoading: false });
    }
    return;
  }
  const seq = (commentSeq[url] ?? 0) + 1;
  commentSeq[url] = seq;
  if (detailWanted[scope] === url) patchBucket(scope, { commentsLoading: true });
  try {
    const res = await fetchDiscussionComments(ref, force);
    if (commentSeq[url] !== seq) return;
    const comments = res.comments ?? [];
    const total = res.total ?? comments.length;
    commentCache[url] = { comments, total, at: Date.now() };
    if (detailWanted[scope] === url) patchBucket(scope, { comments, commentsTotal: total, commentsLoading: false });
  } catch (e) {
    if (commentSeq[url] !== seq) return;
    if (detailWanted[scope] === url) patchBucket(scope, { commentsLoading: false });
    throw e;
  }
}

export async function openDiscussionDetail(
  scope: string,
  ref: DiscussionRef,
  opts: { force?: boolean } = {},
): Promise<void> {
  const url = ref.url;
  detailWanted[scope] = url;
  const force = opts.force ?? false;
  const cached = detailCache[url];
  const cmtCached = commentCache[url];
  const detailFresh = Boolean(cached && !force && Date.now() - cached.at < DETAIL_TTL);
  const cmtFresh = Boolean(cmtCached && !force && Date.now() - cmtCached.at < CMT_TTL);
  patchBucket(scope, {
    detail: cached?.detail ?? null,
    detailLoading: !detailFresh,
    comments: cmtCached?.comments ?? [],
    commentsTotal: cmtCached?.total ?? 0,
    commentsLoading: !cmtFresh,
  });
  const tasks: Promise<void>[] = [];
  if (!detailFresh) tasks.push(loadDiscussionDetail(scope, ref, force));
  if (!cmtFresh) tasks.push(loadDiscussionComments(scope, ref, force));
  await Promise.all(tasks);
}

export async function refreshDiscussionDetail(scope: string, ref: DiscussionRef): Promise<void> {
  detailWanted[scope] = ref.url;
  await Promise.all([loadDiscussionDetail(scope, ref, true), loadDiscussionComments(scope, ref, true)]);
}

export function closeDiscussionDetail(scope: string) {
  delete detailWanted[scope];
  patchBucket(scope, {
    detail: null,
    detailLoading: false,
    comments: [],
    commentsTotal: 0,
    commentsLoading: false,
  });
}

export function clearForgeDiscussionsCacheForTest() {
  buckets = {};
  for (const k of Object.keys(listCache)) delete listCache[k];
  for (const k of Object.keys(detailCache)) delete detailCache[k];
  for (const k of Object.keys(commentCache)) delete commentCache[k];
  for (const k of Object.keys(detailWanted)) delete detailWanted[k];
  for (const k of Object.keys(listSeq)) delete listSeq[k];
  for (const k of Object.keys(detailSeq)) delete detailSeq[k];
  for (const k of Object.keys(commentSeq)) delete commentSeq[k];
  emit();
}
