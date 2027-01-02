// 议题列表与详情（含评论）的前端缓存：按 cwd 分桶，切页签 / 卸载重挂保留。
//
// 列表按 state 单独缓存；详情与评论按 issue URL 缓存。列表只在过期（15s）、
// 手动刷新时拉取；详情 30s、评论 20s。与 forgePulls.ts 同一套 subscribe 模式。
// 每个请求带序号：手动强刷时在途的旧响应晚到会被丢弃，不覆盖新快照。

import { useSyncExternalStore } from "react";
import {
  fetchForgeIssues,
  fetchIssue,
  fetchIssueComments,
  type IssueCommentItem,
  type IssueDetail,
  type IssueListItem,
  type IssueRef,
  type IssueStateFilter,
} from "./forge";

interface ForgeRepoInfo {
  forge: string;
  host: string;
  owner: string;
  name: string;
}

export interface IssuesBucket {
  state: IssueStateFilter;
  repo: ForgeRepoInfo | null;
  disabled: boolean;
  items: IssueListItem[];
  loading: boolean;
  fetchedAt: number;
  detail: IssueDetail | null;
  detailLoading: boolean;
  comments: IssueCommentItem[];
  commentsLoading: boolean;
}

const EMPTY_BUCKET: IssuesBucket = {
  state: "open",
  repo: null,
  disabled: false,
  items: [],
  loading: false,
  fetchedAt: 0,
  detail: null,
  detailLoading: false,
  comments: [],
  commentsLoading: false,
};

const LIST_TTL = 15_000;
const DETAIL_TTL = 30_000;
const CMT_TTL = 20_000;

let buckets: Record<string, IssuesBucket> = {};
const listCache: Record<string, { items: IssueListItem[]; repo: ForgeRepoInfo | null; disabled: boolean; at: number }> =
  {};
const detailCache: Record<string, { detail: IssueDetail; at: number }> = {};
const commentCache: Record<string, { comments: IssueCommentItem[]; at: number }> = {};
const listeners = new Set<() => void>();
const inflightList: Record<string, Promise<void> | undefined> = {};
const listSeq: Record<string, number> = {};
const detailSeq: Record<string, number> = {};
const commentSeq: Record<string, number> = {};
// 当前希望展示的详情 URL：防止返回列表/关闭后，迟到的详情或评论响应把详情又打开。
const detailWanted: Record<string, string | undefined> = {};

function emit() {
  for (const fn of listeners) fn();
}

function patchBucket(key: string, p: Partial<IssuesBucket>) {
  buckets = { ...buckets, [key]: { ...(buckets[key] ?? EMPTY_BUCKET), ...p } };
  emit();
}

export function getIssuesBucket(scope: string): IssuesBucket {
  return buckets[scope] ?? EMPTY_BUCKET;
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function useIssuesBucket(scope: string): IssuesBucket {
  return useSyncExternalStore(subscribe, () => getIssuesBucket(scope), () => EMPTY_BUCKET);
}

function listKey(scope: string, state: IssueStateFilter): string {
  return `${scope}\n${state}`;
}

export function setIssuesState(scope: string, state: IssueStateFilter) {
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

export async function loadIssuesList(
  scope: string,
  state: IssueStateFilter,
  opts: { force?: boolean; quiet?: boolean } = {},
): Promise<void> {
  const lk = listKey(scope, state);
  const cached = listCache[lk];
  if (!opts.force && cached && Date.now() - cached.at < LIST_TTL) {
    if (getIssuesBucket(scope).state === state) {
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
  const cur = getIssuesBucket(scope);
  if (!opts.quiet && cur.state === state && cur.fetchedAt === 0) patchBucket(scope, { loading: true });
  let p: Promise<void>;
  p = fetchForgeIssues(scope, state, opts.force ?? false)
    .then((res) => {
      if (listSeq[lk] !== seq) return;
      const items = res.issues ?? [];
      const repo = res.repo ?? null;
      const disabled = Boolean(res.disabled);
      listCache[lk] = { items, repo, disabled, at: Date.now() };
      if (getIssuesBucket(scope).state === state) {
        patchBucket(scope, { items, repo, disabled, fetchedAt: Date.now(), loading: false });
      }
    })
    .catch((e) => {
      if (listSeq[lk] !== seq) return;
      if (getIssuesBucket(scope).state === state) patchBucket(scope, { loading: false });
      throw e;
    })
    .finally(() => {
      if (inflightList[lk] === p) inflightList[lk] = undefined;
    });
  inflightList[lk] = p;
  return p;
}

export async function loadIssueDetail(scope: string, ref: IssueRef, force = false): Promise<void> {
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
    const detail = await fetchIssue(ref, force);
    if (detailSeq[url] !== seq) return;
    detailCache[url] = { detail, at: Date.now() };
    if (detailWanted[scope] === url) patchBucket(scope, { detail, detailLoading: false });
  } catch (e) {
    if (detailSeq[url] !== seq) return;
    if (detailWanted[scope] === url) patchBucket(scope, { detailLoading: false });
    throw e;
  }
}

export async function loadIssueComments(scope: string, ref: IssueRef, force = false): Promise<void> {
  const url = ref.url;
  const cached = commentCache[url];
  if (!force && cached && Date.now() - cached.at < CMT_TTL) {
    if (detailWanted[scope] === url) patchBucket(scope, { comments: cached.comments, commentsLoading: false });
    return;
  }
  const seq = (commentSeq[url] ?? 0) + 1;
  commentSeq[url] = seq;
  if (detailWanted[scope] === url) patchBucket(scope, { commentsLoading: true });
  try {
    const res = await fetchIssueComments(ref, force);
    if (commentSeq[url] !== seq) return;
    const comments = res.comments ?? [];
    commentCache[url] = { comments, at: Date.now() };
    if (detailWanted[scope] === url) patchBucket(scope, { comments, commentsLoading: false });
  } catch (e) {
    if (commentSeq[url] !== seq) return;
    if (detailWanted[scope] === url) patchBucket(scope, { commentsLoading: false });
    throw e;
  }
}

export async function openIssueDetail(scope: string, ref: IssueRef, opts: { force?: boolean } = {}): Promise<void> {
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
    commentsLoading: !cmtFresh,
  });
  const tasks: Promise<void>[] = [];
  if (!detailFresh) tasks.push(loadIssueDetail(scope, ref, force));
  if (!cmtFresh) tasks.push(loadIssueComments(scope, ref, force));
  await Promise.all(tasks);
}

export async function refreshIssueDetail(scope: string, ref: IssueRef): Promise<void> {
  detailWanted[scope] = ref.url;
  await Promise.all([loadIssueDetail(scope, ref, true), loadIssueComments(scope, ref, true)]);
}

export function closeIssueDetail(scope: string) {
  delete detailWanted[scope];
  patchBucket(scope, { detail: null, detailLoading: false, comments: [], commentsLoading: false });
}

export function clearForgeIssuesCacheForTest() {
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
