// 左侧会话行的 PR 状态徽标：按会话聚合「最需要关注」的一条绑定 PR 的轻量状态。
//
// 数据只来自本地绑定文件（/api/forge/session-bindings）与后端已缓存快照的批量摘要
// （/api/forge/briefs，服务端 SnapshotCached 45s TTL）。60s 慢轮询且页面隐藏时暂停；
// 收到 `forge.bindings.changed` 推送时立即触发一次刷新（2s 内多次推送合并成一次）。

import { useSyncExternalStore } from "react";
import { fetchForgeBriefs, fetchSessionPRBindings, type PRSummaryBrief } from "./forge";

export type PRBadgeTone = "danger" | "warn" | "open" | "merged" | "closed" | "muted";

export interface PRBadge {
  url: string;
  number: number;
  title: string;
  label: string;
  tone: PRBadgeTone;
  state: string;
  checksState: string;
}

let snapshot: Record<string, PRBadge> = {};
let enabled = false;
const listeners = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | null = null;
let refreshTimer: ReturnType<typeof setTimeout> | null = null;
let inflight: Promise<void> | null = null;

export function setPRBadgeEnabled(next: boolean) {
  if (enabled === next) return;
  enabled = next;
  if (enabled) {
    void refreshPRBadges();
    if (!timer) {
      timer = setInterval(() => {
        if (typeof document === "undefined" || !document.hidden) void refreshPRBadges();
      }, 60_000);
    }
  } else {
    if (timer) clearInterval(timer);
    timer = null;
    snapshot = {};
    emit();
  }
}

export function scheduleRefreshPRBadges() {
  if (!enabled) return;
  if (refreshTimer) return;
  refreshTimer = setTimeout(() => {
    refreshTimer = null;
    void refreshPRBadges();
  }, 1500);
}

export async function refreshPRBadges(force = false): Promise<void> {
  if (!enabled) return;
  if (inflight && !force) return inflight;
  inflight = (async () => {
    try {
      const bindRes = await fetchSessionPRBindings();
      const sessionMap = bindRes.sessions ?? {};
      const allUrls = Array.from(new Set(Object.values(sessionMap).flat()));
      const briefMap: Record<string, PRSummaryBrief> = {};
      // 后端单次最多 60 个 URL，分块拉
      for (let i = 0; i < allUrls.length; i += 60) {
        const chunk = allUrls.slice(i, i + 60);
        if (chunk.length === 0) continue;
        const r = await fetchForgeBriefs(chunk);
        for (const b of r.briefs ?? []) briefMap[b.url] = b;
      }
      const next: Record<string, PRBadge> = {};
      for (const [sid, urls] of Object.entries(sessionMap)) {
        const badges = urls
          .map((u) => briefMap[u])
          .filter((b): b is PRSummaryBrief => Boolean(b && !b.error))
          .map(toBadge);
        if (badges.length === 0) continue;
        badges.sort((a, b) => scoreBadge(b) - scoreBadge(a));
        next[sid] = badges[0];
      }
      snapshot = next;
      emit();
    } catch {
      // 徽标是辅助信息，读取失败静默保留旧快照
    }
  })().finally(() => {
    inflight = null;
  });
  return inflight;
}

function scoreBadge(b: PRBadge): number {
  if (b.state === "OPEN" && b.tone === "danger") return 5;
  if (b.state === "OPEN" && b.tone === "warn") return 4;
  if (b.state === "OPEN") return 3;
  if (b.state === "MERGED") return 1;
  return 0;
}

function toBadge(b: PRSummaryBrief): PRBadge {
  let tone: PRBadgeTone = "open";
  let label = "Open";
  if (b.state === "MERGED") {
    tone = "merged";
    label = "Merged";
  } else if (b.state === "CLOSED") {
    tone = "closed";
    label = "Closed";
  } else if (b.checks_state === "failure" || b.review_decision === "CHANGES_REQUESTED" || b.review_decision === "changes_requested") {
    tone = "danger";
    label = "Checks failed / changes requested";
  } else if (b.checks_state === "pending") {
    tone = "warn";
    label = "Checks running";
  } else if (b.draft) {
    tone = "muted";
    label = "Draft";
  }
  return {
    url: b.url,
    number: b.number,
    title: b.title,
    label,
    tone,
    state: b.state,
    checksState: b.checks_state,
  };
}

function emit() {
  for (const fn of listeners) fn();
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function usePRBadges(): Record<string, PRBadge> {
  return useSyncExternalStore(subscribe, () => snapshot, () => EMPTY);
}

const EMPTY: Record<string, PRBadge> = {};

export function getPRBadgesSnapshot(): Record<string, PRBadge> {
  return snapshot;
}

export function resetPRBadgesForTest() {
  if (timer) clearInterval(timer);
  if (refreshTimer) clearTimeout(refreshTimer);
  timer = null;
  refreshTimer = null;
  enabled = false;
  snapshot = {};
  inflight = null;
  emit();
}
