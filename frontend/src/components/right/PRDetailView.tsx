import { useCallback, useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import { PRDiffView } from "./PRDiffView";
import { Markdown } from "../common/Markdown";
import {
  fetchPRComments,
  fetchPRCommitDiff,
  fetchPRCommits,
  fetchPRDiff,
  fetchPRSnapshot,
  forgePRAutoMerge,
  forgePRMerge,
  forgePRReady,
  forgePRState,
  forgePRUpdateBranch,
  type PRCommentItem,
  type PRCommitItem,
  type PRRef,
  type PRSnapshot,
} from "../../lib/forge";
import { getCachedPRComments, getCachedPRDiff } from "../../lib/forgePulls";
import { Button } from "../common/Button";
import { Select } from "../common/Select";
import { WrapToggle } from "../common/WrapToggle";
import { askConfirm } from "../common/SystemDialogs";
import { IconChat, IconChevronLeft, IconChevronRight, IconExternal, IconRefresh } from "../common/Icons";

export type DetailTab = "overview" | "diff" | "comments" | "commits";

interface Props {
  prRef: PRRef;
  initial?: PRSnapshot | null;
  initialTab?: DetailTab;
  /** 无返回按钮时（例如宽屏双栏并排详情）传 false。 */
  onBack?: () => void;
  onUpdated?: (snap: PRSnapshot) => void;
  onTabChange?: (tab: DetailTab) => void;
  onQuoted?: () => void;
  active?: boolean;
}

export function PRDetailView({ prRef, initial = null, initialTab = "overview", onBack, onUpdated, onTabChange, onQuoted, active = true }: Props) {
  const t = useT();
  const requestQuote = useAppStore((s) => s.requestQuote);
  const [detail, setDetail] = useState<PRSnapshot | null>(initial);
  const [detailTab, setDetailTab] = useState<DetailTab>(initialTab);
  const [wrap, setWrap] = useState(true);
  const [error, setError] = useState("");
  const [actionBusy, setActionBusy] = useState(false);
  const [mergeMethod, setMergeMethod] = useState(initial?.merge_methods?.[0] || "squash");

  const [diffText, setDiffText] = useState(() => (initial ? getCachedPRDiff(initial.ref.url, initial.head_sha) ?? "" : ""));
  const [diffLoading, setDiffLoading] = useState(false);
  const [comments, setComments] = useState<PRCommentItem[]>(() => getCachedPRComments(prRef.url) ?? []);
  const [commentsLoading, setCommentsLoading] = useState(false);
  const [commits, setCommits] = useState<PRCommitItem[]>([]);
  const [commitsLoading, setCommitsLoading] = useState(false);
  const [selectedSha, setSelectedSha] = useState("");
  const [commitDiff, setCommitDiff] = useState("");
  const [commitDiffLoading, setCommitDiffLoading] = useState(false);

  const showToast = (msg: string) => useAppStore.getState().showToast(msg);

  const applySnap = useCallback(
    (snap: PRSnapshot) => {
      setDetail(snap);
      setMergeMethod((prev) => (snap.merge_methods?.includes(prev) ? prev : snap.merge_methods?.[0] || "squash"));
      onUpdated?.(snap);
    },
    [onUpdated],
  );

  const reload = useCallback(
    async (force = true) => {
      setError("");
      try {
        const snap = await fetchPRSnapshot(prRef, force);
        applySnap(snap);
      } catch (e) {
        setError(errText(e));
      }
    },
    [prRef.url, applySnap], // eslint-disable-line react-hooks/exhaustive-deps
  );

  // 首次进入若没有快照则拉一次
  useEffect(() => {
    if (!detail) void reload(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [prRef.url]);

  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) void reload(true);
    }, 45_000);
    return () => window.clearInterval(timer);
  }, [active, reload]);

  const loadTabData = useCallback(
    async (tab: DetailTab, force = false) => {
      if (tab === "diff") {
        if (!force && diffText) return;
        setDiffLoading(true);
        try {
          const res = await fetchPRDiff(prRef, force);
          setDiffText(res.diff || "");
        } catch (e) {
          setError(errText(e));
        } finally {
          setDiffLoading(false);
        }
      } else if (tab === "comments") {
        if (!force && comments.length > 0) return;
        setCommentsLoading(true);
        try {
          const res = await fetchPRComments(prRef, force);
          setComments(res.comments ?? []);
        } catch (e) {
          setError(errText(e));
        } finally {
          setCommentsLoading(false);
        }
      } else if (tab === "commits") {
        setCommitsLoading(true);
        try {
          const res = await fetchPRCommits(prRef);
          setCommits(res.commits ?? []);
        } catch (e) {
          setError(errText(e));
        } finally {
          setCommitsLoading(false);
        }
      }
    },
    [prRef, diffText, comments.length],
  );

  useEffect(() => {
    if (!active) return;
    void loadTabData(detailTab);
  }, [active, detailTab, loadTabData]);

  const selectCommit = async (sha: string) => {
    setSelectedSha(sha);
    setCommitDiffLoading(true);
    try {
      const res = await fetchPRCommitDiff(prRef, sha);
      setCommitDiff(res.diff || "");
    } catch (e) {
      setError(errText(e));
      setCommitDiff("");
    } finally {
      setCommitDiffLoading(false);
    }
  };

  const runAction = async (fn: () => Promise<unknown>, okMsg: string) => {
    setActionBusy(true);
    setError("");
    try {
      await fn();
      showToast(okMsg);
      await reload(true);
    } catch (e) {
      setError(errText(e));
    } finally {
      setActionBusy(false);
    }
  };

  const doReady = () =>
    void runAction(() => forgePRReady(prRef), t("已标记为可评审", "Marked ready for review"));

  const confirmAction = async (title: string, message: string, fn: () => Promise<unknown>, okMsg: string, danger = false) => {
    const ok = await askConfirm({
      title,
      message,
      danger,
      confirmText: t("确认", "Confirm"),
    });
    if (!ok) return;
    await runAction(fn, okMsg);
  };

  const doMerge = async () => {
    const noun = prRef.forge === "gitlab" ? "合并请求 MR" : "PR";
    await confirmAction(
      t(`合并这个 ${noun}？`, `Merge this ${noun}?`),
      t(
        `标题：${detail?.title ?? ""}\n\n将按「${mergeMethod}」方式合并当前确认的提交 ${(detail?.head_sha ?? "").slice(0, 8)}（若远端之后有新提交会被自动拒绝）。合并是对外动作，执行后远端分支状态会立即改变。`,
        `This merges commit ${(detail?.head_sha ?? "").slice(0, 8)} using "${mergeMethod}". This immediately changes remote branch state.`,
      ),
      () => forgePRMerge(prRef, { headSha: detail?.head_sha ?? "", method: mergeMethod }),
      t("合并成功", "Merged"),
      true,
    );
  };

  const quoteComment = (c: PRCommentItem) => {
    const header = `${prRef.forge === "gitlab" ? "MR" : "PR"} #${prRef.number}（${prRef.owner}/${prRef.repo}）`;
    const quote = [`> 来自变更请求评论 ${header}${c.url ? ` ${c.url}` : ""} · @${c.author}`, ...c.body.split("\n").map((l) => `> ${l}`)].join("\n");
    requestQuote(quote);
    onQuoted?.();
    showToast(t("评论已引用到输入框，发送后模型即可读取", "Comment quoted into composer"));
  };

  if (!detail) {
    return (
      <div className="flex flex-col items-center gap-2 px-4 py-8 text-center text-muted">
        <p className="text-[12px]">{error || t("读取变更请求详情…", "Loading pull request…")}</p>
        <Button size="sm" variant="secondary" onClick={() => void reload(true)}>
          {t("重试", "Retry")}
        </Button>
      </div>
    );
  }

  const noun = detail.ref.forge === "gitlab" ? "MR" : "PR";
  const isGithub = detail.ref.forge === "github";

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-line px-2 py-1.5">
        {onBack && (
          <button
            type="button"
            onClick={onBack}
            className="rounded-md p-0.5 text-muted hover:bg-black/5 hover:text-ink"
            aria-label={t("返回列表", "Back to list")}
          >
            <IconChevronLeft size={15} />
          </button>
        )}
        <span className="font-mono text-[11.5px] text-brand">
          {noun} #{detail.ref.number}
        </span>
        <span className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
          {detail.state}
          {detail.draft ? " · Draft" : ""}
        </span>
        <button
          type="button"
          onClick={() => window.open(detail.ref.url, "_blank", "noopener,noreferrer")}
          className="ml-auto rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          title={t("在浏览器打开", "Open in browser")}
          aria-label={t("在浏览器打开", "Open in browser")}
        >
          <IconExternal size={13} />
        </button>
        <button
          type="button"
          onClick={() => void reload(true)}
          className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          title={t("刷新", "Refresh")}
          aria-label={t("刷新详情", "Refresh detail")}
        >
          <IconRefresh size={13} />
        </button>
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-line px-2 py-1">
        {(
          [
            ["overview", t("概览", "Overview")],
            ["diff", t("代码差异", "Diff")],
            ["comments", t("评论", "Comments")],
            ...(isGithub ? ([["commits", t("提交", "Commits")]] as const) : []),
          ] as const
        ).map(([id, label]) => (
          <button
            key={id}
            type="button"
            onClick={() => {
              setDetailTab(id);
              onTabChange?.(id);
            }}
            className={`rounded-md px-2 py-1 text-[11px] ${detailTab === id ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"}`}
          >
            {label}
          </button>
        ))}
        {detailTab === "diff" && (
          <div className="ml-auto">
            <WrapToggle wrap={wrap} onToggle={() => setWrap((v) => !v)} />
          </div>
        )}
      </div>

      {error && <div className="m-2 shrink-0 rounded-md bg-danger/10 px-2.5 py-1.5 text-[11px] break-words text-danger">{error}</div>}

      {detailTab === "overview" && (
        <div className="dsh-scroll min-h-0 flex-1 space-y-3 overflow-y-auto p-3">
          <div>
            <h4 className="text-[13px] font-semibold leading-snug text-ink">{detail.title}</h4>
            <p className="mt-1 font-mono text-[10.5px] text-muted">
              {detail.head_branch} → {detail.base_branch} · {detail.author || ""}
            </p>
            {(detail.labels?.length ?? 0) > 0 && (
              <div className="mt-1.5 flex flex-wrap gap-1">
                {detail.labels!.map((label) => (
                  <span key={label} className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
                    {label}
                  </span>
                ))}
              </div>
            )}
          </div>

          {detail.body && detail.body.trim() !== "" && (
            <div className="rounded-lg border border-line bg-canvas p-2.5 text-[12px] leading-relaxed text-ink-2">
              <Markdown text={detail.body} />
            </div>
          )}

          <div className="flex flex-wrap gap-2 text-[11px]">
            <span className="rounded-md bg-panel-strong px-2 py-0.5">
              {t("检查", "Checks")}:{" "}
              <strong
                className={
                  detail.checks_state === "success"
                    ? "text-ok"
                    : detail.checks_state === "failure"
                      ? "text-danger"
                      : "text-warn"
                }
              >
                {detail.checks_state === "success"
                  ? t("通过", "passing")
                  : detail.checks_state === "failure"
                    ? t("失败", "failing")
                    : detail.checks_state === "pending"
                      ? t("进行中", "pending")
                      : t("无", "none")}
              </strong>
            </span>
            {detail.review_decision && (
              <span className="rounded-md bg-panel-strong px-2 py-0.5">{t("评审", "Review")}: {detail.review_decision}</span>
            )}
            {detail.merge_state && (
              <span className="rounded-md bg-panel-strong px-2 py-0.5">{t("合并状态", "Merge")}: {detail.merge_state}</span>
            )}
            {(detail.additions > 0 || detail.deletions > 0) && (
              <span className="rounded-md bg-panel-strong px-2 py-0.5 font-mono">
                <span className="text-ok">+{detail.additions}</span> <span className="text-danger">−{detail.deletions}</span>
              </span>
            )}
          </div>

          {(detail.checks?.length ?? 0) > 0 && (
            <div className="rounded-lg border border-line p-2">
              <p className="mb-1 text-[11px] font-medium text-muted">{t("检查明细", "Checks")}</p>
              {detail.checks!.map((c, i) => (
                <div key={`${c.name}-${i}`} className="flex items-center gap-2 py-0.5 text-[11px]">
                  <span className="min-w-0 flex-1 truncate text-ink-2">{c.name}</span>
                  {c.link && (
                    <button
                      type="button"
                      onClick={() => window.open(c.link, "_blank", "noopener,noreferrer")}
                      className="shrink-0 text-brand hover:underline"
                    >
                      {t("日志", "Logs")}
                    </button>
                  )}
                  <span
                    className={
                      c.state === "success" ? "text-ok" : c.state === "failure" ? "text-danger" : "text-warn"
                    }
                  >
                    {c.state}
                  </span>
                </div>
              ))}
            </div>
          )}

          {(detail.reviewers?.length ?? 0) > 0 && (
            <div className="rounded-lg border border-line p-2">
              <p className="mb-1 text-[11px] font-medium text-muted">{t("评审人", "Reviewers")}</p>
              {detail.reviewers!.map((r) => (
                <div key={r.login} className="flex items-center justify-between py-0.5 text-[11px]">
                  <span className="text-ink-2">@{r.login}</span>
                  <span className="text-muted">{r.state}</span>
                </div>
              ))}
            </div>
          )}

          {/* 状态操作：全部带二次确认；head 相关操作绑定当前 head_sha */}
          <div className="space-y-2 rounded-lg border border-line p-2.5">
            <p className="text-[11px] font-medium text-muted">{t("状态操作", "State actions")}</p>
            <div className="flex flex-wrap gap-1.5">
              {detail.can_ready && (
                <Button size="sm" variant="secondary" disabled={actionBusy} onClick={doReady}>
                  {t("标记可评审", "Mark ready")}
                </Button>
              )}
              {detail.state === "OPEN" && !detail.draft && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={actionBusy}
                  onClick={() =>
                    void confirmAction(
                      t("转为草稿？", "Convert to draft?"),
                      t("转为草稿后评审人会看到它尚未准备好合并。", "Marks this change request as work in progress."),
                      () => forgePRState(prRef, "draft"),
                      t("已转为草稿", "Converted to draft"),
                    )
                  }
                >
                  {t("转回草稿", "To draft")}
                </Button>
              )}
              {detail.state === "CLOSED" && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={actionBusy}
                  onClick={() =>
                    void confirmAction(
                      t(`重新打开这个 ${noun}？`, `Reopen this ${noun}?`),
                      t("会在代码托管平台上重新打开该变更请求。", "Reopens it on the hosting platform."),
                      () => forgePRState(prRef, "reopen"),
                      t("已重新打开", "Reopened"),
                    )
                  }
                >
                  {t("重新打开", "Reopen")}
                </Button>
              )}
              {(detail.state === "OPEN" || detail.state === "REOPENED") && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={actionBusy}
                  onClick={() =>
                    void confirmAction(
                      t(`关闭这个 ${noun}？`, `Close this ${noun}?`),
                      t("仅关闭变更请求，不会删除分支或推送任何内容。之后可重新打开。", "Closes the change request without deleting branches or pushing. Can be reopened."),
                      () => forgePRState(prRef, "close"),
                      t("已关闭", "Closed"),
                      true,
                    )
                  }
                  aria-label={t(`关闭 ${noun} #${detail.ref.number}`, `Close ${noun} #${detail.ref.number}`)}
                >
                  {t("关闭", "Close")}
                </Button>
              )}
              {detail.state === "OPEN" && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={actionBusy}
                  onClick={() =>
                    void confirmAction(
                      detail.auto_merge ? t("取消自动合并？", "Disable auto-merge?") : t("开启自动合并？", "Enable auto-merge?"),
                      detail.auto_merge
                        ? t("远端将在满足条件前不再自动合并此变更请求。", "Disables auto-merge on the host.")
                        : t(
                            `当必需检查通过后自动按「${mergeMethod}」合并提交 ${detail.head_sha.slice(0, 8)}（有新提交会被拒绝）。`,
                            `Merges commit ${detail.head_sha.slice(0, 8)} automatically once required checks pass.`,
                          ),
                      () =>
                        forgePRAutoMerge(prRef, {
                          enable: !detail.auto_merge,
                          method: mergeMethod,
                          headSha: detail.head_sha,
                        }),
                      detail.auto_merge ? t("已取消自动合并", "Auto-merge disabled") : t("已开启自动合并", "Auto-merge enabled"),
                    )
                  }
                >
                  {detail.auto_merge ? t("取消自动合并", "Disable auto-merge") : t("开启自动合并", "Auto-merge")}
                </Button>
              )}
              {detail.state === "OPEN" && isGithub && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={actionBusy}
                  onClick={() =>
                    void confirmAction(
                      t("把目标分支更新进当前分支？", "Update branch from base?"),
                      t(
                        `将把 ${detail.base_branch} 的最新提交合并进 ${detail.head_branch}（基于确认的提交 ${detail.head_sha.slice(0, 8)}）。`,
                        `Merges ${detail.base_branch} into ${detail.head_branch} on the host.`,
                      ),
                      () => forgePRUpdateBranch(prRef, detail.head_sha),
                      t("已请求更新分支", "Branch update requested"),
                    )
                  }
                >
                  {t("更新分支", "Update branch")}
                </Button>
              )}
            </div>

            {detail.state === "OPEN" && (
              <div className="space-y-2 pt-1">
                <div className="flex items-center gap-2">
                  <span className="text-[11px] text-muted">{t("合并方式", "Method")}</span>
                  <div className="min-w-0 flex-1">
                    <Select
                      variant="pill"
                      ariaLabel={t("合并方式", "Merge method")}
                      value={mergeMethod}
                      options={(detail.merge_methods?.length ? detail.merge_methods : ["merge", "squash"]).map((m) => ({
                        value: m,
                        label: m,
                      }))}
                      onChange={setMergeMethod}
                      menuWidth={120}
                    />
                  </div>
                </div>
                <Button
                  size="sm"
                  variant={detail.can_merge ? "primary" : "secondary"}
                  className="w-full"
                  disabled={actionBusy}
                  onClick={() => void doMerge()}
                >
                  {actionBusy ? t("处理中…", "Working…") : t("合并到目标分支…", "Merge into base…")}
                </Button>
                {!detail.can_merge && (
                  <p className="text-[10.5px] leading-relaxed text-muted">
                    {t(
                      "当前平台报告暂不可直接合并（草稿、冲突或未过必需检查）；条件满足后可重试或开启自动合并。",
                      "The host currently blocks direct merge (draft, conflict, or required checks).",
                    )}
                  </p>
                )}
              </div>
            )}

            <Button
              size="sm"
              variant="ghost"
              className="w-full"
              icon={<IconChat size={12} />}
              onClick={() =>
                requestQuote(
                  `${noun} #${detail.ref.number}: ${detail.title}\n${detail.ref.url}\n（分支：${detail.head_branch} → ${detail.base_branch}，最新提交 ${detail.head_sha.slice(0, 8)}）`,
                )
              }
            >
              {t("引用到对话，让模型继续处理", "Quote to chat for the model")}
            </Button>
          </div>
        </div>
      )}

      {detailTab === "diff" && (
        <div className="dsh-scroll min-h-0 flex-1 overflow-auto">
          {diffLoading && !diffText && <p className="p-4 text-[11.5px] text-faint">{t("读取代码差异…", "Loading diff…")}</p>}
          {!diffLoading && !diffText && <p className="p-4 text-center text-[12px] text-muted">{t("没有差异", "No diff")}</p>}
          {diffText && (
            <>
              {diffLoading && <p className="px-3 py-1 text-[10.5px] text-faint">{t("正在更新差异…", "Refreshing diff…")}</p>}
              <PRDiffView diff={diffText} wrap={wrap} />
            </>
          )}
        </div>
      )}

      {detailTab === "comments" && (
        <div className="dsh-scroll min-h-0 flex-1 space-y-2 overflow-y-auto p-2.5">
          {commentsLoading && <p className="p-3 text-[11.5px] text-faint">{t("读取评论…", "Loading comments…")}</p>}
          {!commentsLoading && comments.length === 0 && (
            <p className="py-8 text-center text-[12px] text-muted">{t("暂无评论", "No comments yet")}</p>
          )}
          {comments.map((c, i) => (
            <div key={i} className="rounded-lg border border-line p-2.5">
              <div className="mb-1 flex items-center justify-between">
                <span className="text-[11.5px] font-medium text-ink">@{c.author || "unknown"}</span>
                <Button size="sm" variant="ghost" onClick={() => quoteComment(c)}>
                  {t("引用", "Quote")}
                </Button>
              </div>
              <p className="whitespace-pre-wrap break-words text-[11.5px] leading-relaxed text-ink-2">
                {c.body.length > 2000 ? c.body.slice(0, 2000) + "…" : c.body}
              </p>
            </div>
          ))}
        </div>
      )}

      {detailTab === "commits" && (
        <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-2.5">
          {commitsLoading && <p className="p-2 text-[11.5px] text-faint">{t("读取提交列表…", "Loading commits…")}</p>}
          {!commitsLoading && commits.length === 0 && (
            <p className="py-8 text-center text-[12px] text-muted">{t("暂无提交记录", "No commits")}</p>
          )}
          <div className="space-y-1">
            {commits.map((c) => {
              const sel = selectedSha === c.oid;
              return (
                <div key={c.oid}>
                  <button
                    type="button"
                    onClick={() => (sel ? setSelectedSha("") : void selectCommit(c.oid))}
                    className={`flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[11.5px] ${sel ? "bg-panel-strong text-ink" : "text-ink-2 hover:bg-black/5"}`}
                  >
                    <IconChevronRight size={12} className={`shrink-0 text-muted transition-transform ${sel ? "rotate-90" : ""}`} />
                    <code className="shrink-0 font-mono text-[10.5px] text-brand">{c.oid.slice(0, 7)}</code>
                    <span className="min-w-0 flex-1 truncate" title={c.message_headline}>
                      {c.message_headline}
                    </span>
                  </button>
                  {sel && (
                    <div className="mt-1 overflow-x-auto rounded-md border border-line bg-canvas">
                      {commitDiffLoading ? (
                        <p className="p-3 text-[11px] text-faint">{t("读取提交差异…", "Loading commit diff…")}</p>
                      ) : (
                        <PRDiffView diff={commitDiff} wrap={wrap} />
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
