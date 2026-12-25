import { useCallback, useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import { PRDiffView } from "./PRDiffView";
import { Markdown } from "../common/Markdown";
import {
  dismissForgePR,
  forgePRMerge,
  forgePRReady,
  trackForgePR,
  type PRCommentItem,
  type PRSnapshot,
} from "../../lib/forge";
import { Button } from "../common/Button";
import { Select } from "../common/Select";
import { WrapToggle } from "../common/WrapToggle";
import { askConfirm } from "../common/SystemDialogs";
import { IconChat, IconChevronLeft, IconExternal, IconGitPull, IconPlus, IconRefresh } from "../common/Icons";
import {
  closePRDetail,
  loadPullsList,
  openPRDetail,
  refreshPRDetail,
  setPRDetailTab,
  pullsScopeKey,
  setPullsListLocal,
  usePullsBucket,
} from "../../lib/forgePulls";


interface Props {
  cwd: string;
  active: boolean;
  sessionId?: string | null;
  onQuoted?: () => void;
}

export function PullRequestsPanel({ cwd, active, sessionId = "", onQuoted }: Props) {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const requestQuote = useAppStore((s) => s.requestQuote);
  const scope = pullsScopeKey(cwd, sessionId);

  // 数据来自模块级缓存（按 cwd + sessionId 分桶）：切到「变更 / 历史 / 工作树」再切回 PR/MR 时立即渲染上次的
  // 列表、详情、diff 与评论，不再白等一轮 gh pr view。
  const bucket = usePullsBucket(scope);
  const { pulls, discoveryError, loading, detail, detailTab, diffText, diffLoading, comments, commentsLoading } = bucket;
  const [error, setError] = useState("");
  const [trackInput, setTrackInput] = useState("");
  const [trackOpen, setTrackOpen] = useState(false);
  const [wrap, setWrap] = useState(true);
  const [actionBusy, setActionBusy] = useState(false);
  const [manualLoading, setManualLoading] = useState(false);
  const [mergeMethod, setMergeMethod] = useState(() => detail?.merge_methods?.[0] || "squash");

  // refresh(force=false) 由 45s 慢轮询与切回页签触发：有新鲜缓存（15s 内）不发请求，过期则后台静默更新。
  // 用户手动点右上角「刷新」按钮传 force=true 强制拉远端最新。
  const refresh = useCallback(
    async (force = false) => {
      if (!settings?.github_enabled && !settings?.gitlab_enabled) return;
      try {
        await loadPullsList(scope, { force, quiet: true });
        setError("");
      } catch (e) {
        setError(errText(e));
      }
    },
    [scope, settings?.github_enabled, settings?.gitlab_enabled],
  );

  useEffect(() => {
    if (detail) setMergeMethod(detail.merge_methods?.[0] || "squash");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [detail?.ref.url]);

  useEffect(() => {
    if (!active) return;
    // 首次无任何缓存数据时显示 loading；有缓存时直接展示缓存，后台静默补新。
    void loadPullsList(scope, { force: false, quiet: false }).catch((e) => setError(errText(e)));
    // 只在面板可见时按 45s 慢速刷新远端状态（严格不做 fetch、不后台空跑）。
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      void refresh(true);
    }, 45000);
    return () => window.clearInterval(timer);
  }, [active, scope, refresh]);

  const openDetail = async (snap: PRSnapshot, tab: "overview" | "diff" | "comments" = "overview") => {
    setError("");
    setMergeMethod(snap.merge_methods?.[0] || "squash");
    try {
      await openPRDetail(scope, snap, tab);
    } catch (e) {
      setError(errText(e));
    }
  };

  const reloadDetailFromServer = async () => {
    setError("");
    try {
      await refreshPRDetail(scope);
    } catch (e) {
      setError(errText(e));
    }
  };

  const addTrack = async () => {
    const url = trackInput.trim();
    if (!url) return;
    setError("");
    try {
      await trackForgePR(cwd, url, sessionId || "");
      setTrackInput("");
      setTrackOpen(false);
      await refresh(true);
      showToastSafe(t("已添加跟踪", "Added to tracking"));
    } catch (e) {
      setError(errText(e));
    }
  };

  const removeTrack = async (snap: PRSnapshot) => {
    try {
      await dismissForgePR(cwd, snap.ref.url, sessionId || "");
      setPullsListLocal(scope, pulls.filter((p) => p.ref.url !== snap.ref.url));
      if (detail?.ref.url === snap.ref.url) closePRDetail(scope);
    } catch (e) {
      setError(errText(e));
    }
  };

  const showToastSafe = (msg: string) => useAppStore.getState().showToast(msg);

  const doReady = async () => {
    if (!detail) return;
    setActionBusy(true);
    try {
      await forgePRReady(detail.ref);
      showToastSafe(t("已标记为可评审", "Marked ready for review"));
      setMergeMethod(detail.merge_methods?.[0] || "squash");
      await reloadDetailFromServer();
      await refresh(true);
    } catch (e) {
      setError(errText(e));
    } finally {
      setActionBusy(false);
    }
  };

  const doMerge = async () => {
    if (!detail) return;
    const noun = detail.ref.forge === "gitlab" ? "合并请求 MR" : "PR";
    const ok = await askConfirm({
      title: t(`合并这个 ${noun}？`, `Merge this ${noun}?`),
      message: t(
        `标题：${detail.title}\n\n将按「${mergeMethod}」方式合并当前确认的提交 ${detail.head_sha.slice(0, 8)}（若远端之后有新提交会被自动拒绝）。合并是对外动作，执行后远端分支状态会立即改变。`,
        `Title: ${detail.title}\n\nThis merges commit ${detail.head_sha.slice(0, 8)} using "${mergeMethod}" (refused if new commits were pushed). This immediately changes remote branch state.`,
      ),
      danger: true,
      confirmText: t("确认合并", "Confirm merge"),
    });
    if (!ok) return;
    setActionBusy(true);
    setError("");
    try {
      await forgePRMerge(detail.ref, { headSha: detail.head_sha, method: mergeMethod });
      showToastSafe(t("合并成功", "Merged"));
      await refresh(true);
      await reloadDetailFromServer();
    } catch (e) {
      setError(errText(e));
    } finally {
      setActionBusy(false);
    }
  };

  const quoteComment = (c: PRCommentItem) => {
    const header = detail
      ? `${detail.ref.forge === "gitlab" ? "MR" : "PR"} #${detail.ref.number}（${detail.ref.owner}/${detail.ref.repo}）`
      : "";
    const quote = [`> 来自变更请求评论 ${header}${c.url ? ` ${c.url}` : ""} · @${c.author}`, ...c.body.split("\n").map((l) => `> ${l}`)].join("\n");
    requestQuote(quote);
    onQuoted?.();
    showToastSafe(t("评论已引用到输入框，发送后模型即可读取", "Comment quoted into composer"));
  };

  if (!settings?.github_enabled && !settings?.gitlab_enabled) {
    return (
      <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
        <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
          <IconGitPull size={20} />
        </span>
        <p className="text-[12.5px] font-medium text-ink">{t("变更请求跟踪未开启", "Change request tracking is off")}</p>
        <p className="text-[11.5px] leading-relaxed text-muted">
          {t(
            "在右侧栏「开始页 → 设置 → 代码托管」里安装并登录 gh / glab 后，打开 GitHub 或 GitLab 开关。",
            "Install and sign in to gh / glab under Sidebar Start → Settings → Code hosting, then enable GitHub or GitLab.",
          )}
        </p>
      </div>
    );
  }

  if (detail) {
    const noun = detail.ref.forge === "gitlab" ? "MR" : "PR";
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-line px-2 py-1.5">
          <button
            type="button"
            onClick={() => closePRDetail(cwd)}
            className="rounded-md p-0.5 text-muted hover:bg-black/5 hover:text-ink"
            aria-label={t("返回列表", "Back to list")}
          >
            <IconChevronLeft size={15} />
          </button>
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
            onClick={() => void reloadDetailFromServer()}
            className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
            title={t("刷新", "Refresh")}
            aria-label={t("刷新详情", "Refresh detail")}
          >
            <IconRefresh size={13} />
          </button>
        </div>

        <div className="flex shrink-0 items-center gap-1 border-b border-line px-2 py-1">
          {(
            [
              ["overview", t("概览", "Overview")],
              ["diff", t("代码差异", "Diff")],
              ["comments", t("评论", "Comments")],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              onClick={() => {
                setPRDetailTab(scope, id);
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

        {error && <div className="m-2 rounded-md bg-danger/10 px-2.5 py-1.5 text-[11px] break-words text-danger">{error}</div>}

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
                <strong className={detail.checks_state === "success" ? "text-ok" : detail.checks_state === "failure" ? "text-danger" : "text-warn"}>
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
                <span className="rounded-md bg-panel-strong px-2 py-0.5">
                  {t("评审", "Review")}: {detail.review_decision}
                </span>
              )}
              {detail.merge_state && (
                <span className="rounded-md bg-panel-strong px-2 py-0.5">
                  {t("合并状态", "Merge")}: {detail.merge_state}
                </span>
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
                  <div key={`${c.name}-${i}`} className="flex items-center justify-between py-0.5 text-[11px]">
                    <span className="min-w-0 flex-1 truncate text-ink-2">{c.name}</span>
                    <span className={c.state === "success" ? "text-ok" : c.state === "failure" ? "text-danger" : "text-warn"}>{c.state}</span>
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

            {/* 操作区：只放合并与标记可评审两类用户明确要求的安全操作 */}
            <div className="space-y-2 rounded-lg border border-line p-2.5">
              {detail.can_ready && (
                <Button size="sm" variant="secondary" className="w-full" disabled={actionBusy} onClick={() => void doReady()}>
                  {t("标记为可评审（Ready for review）", "Mark ready for review")}
                </Button>
              )}
              {detail.state === "OPEN" && (
                <div className="space-y-2">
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
                      {t("当前平台报告暂不可直接合并（草稿、冲突或未过必需检查）；仍可在远端条件满足后重试。", "The host currently blocks direct merge (draft, conflict, or required checks).")}
                    </p>
                  )}
                </div>
              )}
              {detail.ref.url && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="w-full"
                  icon={<IconChat size={12} />}
                  onClick={() =>
                    requestQuote(`${noun} #${detail.ref.number}: ${detail.title}\n${detail.ref.url}\n（分支：${detail.head_branch} → ${detail.base_branch}，最新提交 ${detail.head_sha.slice(0, 8)}）`)
                  }
                >
                  {t("引用到对话，让模型继续处理", "Quote to chat for the model")}
                </Button>
              )}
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
                  <Button size="sm" variant="ghost" icon={<IconPlus size={11} />} onClick={() => quoteComment(c)}>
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
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
        <span className="text-[11.5px] font-medium text-ink-2">{t("关联的变更请求", "Linked change requests")}</span>
        <button
          type="button"
          onClick={() => setTrackOpen((v) => !v)}
          className="ml-auto rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          title={t("按 URL 手动添加 PR / MR", "Track a PR / MR by URL")}
          aria-label={t("手动添加 PR 或 MR", "Track PR or MR")}
        >
          <IconPlus size={14} />
        </button>
        <button
          type="button"
          onClick={() => {
            setManualLoading(true);
            void refresh(true).finally(() => setManualLoading(false));
          }}
          disabled={loading || manualLoading}
          aria-label={t("刷新变更请求", "Refresh change requests")}
          className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
        >
          <IconRefresh size={13} className={loading || manualLoading ? "opacity-40" : ""} />
        </button>
      </div>

      {trackOpen && (
        <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
          <input
            type="text"
            value={trackInput}
            onChange={(e) => setTrackInput(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && void addTrack()}
            placeholder="https://github.com/owner/repo/pull/123"
            className="min-w-0 flex-1 rounded-md border border-line-strong bg-canvas px-2 py-1 text-[11px] text-ink outline-none"
          />
          <Button size="sm" variant="secondary" onClick={() => void addTrack()}>
            {t("添加", "Add")}
          </Button>
        </div>
      )}

      <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-2">
        {error && <div className="mb-2 rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">{error}</div>}
        {discoveryError && !error && (
          <p className="mb-2 rounded-md bg-panel-strong/60 px-2 py-1 text-[10.5px] break-words text-muted" title={discoveryError}>
            {t("自动发现未成功（可点 + 手动粘贴链接）", "Auto-discovery unavailable (use + to add by URL)")}
          </p>
        )}
        {!loading && pulls.length === 0 && !error && (
          <div className="px-3 py-8 text-center text-[12px] text-muted">
            <p>{t("还没有关联的变更请求", "No change requests linked yet")}</p>
            <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
              {sessionId
                ? t("当模型在本对话执行 gh pr create / gh pr view / git push 时会自动绑定，也可点右上角 + 粘贴链接。", "Appears automatically when the model runs gh pr create / gh pr view / git push in this conversation, or add a URL with +.")
                : t("当模型执行 gh pr create / git push 或有同分支 PR 时会自动出现，也可点右上角 + 粘贴链接。", "Appears automatically once a PR/MR exists for the current branch, or add one manually with +.")}
            </p>
          </div>
        )}
        <div className="space-y-1.5">
          {pulls.map((p) => {
            const noun = p.ref.forge === "gitlab" ? "MR" : "PR";
            const bad = p.checks_state === "failure" || p.review_decision === "changes_requested" || p.mergeable === "conflicting";
            return (
              <div key={p.ref.url} className="rounded-lg border border-line bg-canvas px-2.5 py-2">
                <div className="flex items-start gap-1.5">
                  <button
                    type="button"
                    onClick={() => void openDetail(p, "overview")}
                    className="min-w-0 flex-1 text-left"
                  >
                    <div className="flex items-center gap-1.5">
                      <span
                        className={`shrink-0 font-mono text-[11px] font-medium ${
                          p.state === "MERGED" ? "text-brand" : p.state === "CLOSED" ? "text-muted" : bad ? "text-danger" : "text-ok"
                        }`}
                      >
                        {p.ref.forge === "gitlab" ? "!" : "#"}
                        {p.ref.number}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-ink" title={p.title}>
                        {p.title || p.ref.url}
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px] text-muted">
                      <span className="rounded bg-panel-strong px-1.5 py-0.5">
                        {p.error ? t("读取失败", "Error") : p.draft ? t("草稿", "Draft") : p.state}
                      </span>
                      {p.checks_state && p.checks_state !== "none" && (
                        <span className={p.checks_state === "success" ? "text-ok" : p.checks_state === "failure" ? "text-danger" : "text-warn"}>
                          {p.checks_state === "success" ? t("检查通过", "checks ok") : p.checks_state === "failure" ? t("检查失败", "checks failed") : t("检查中", "checking")}
                        </span>
                      )}
                      {p.review_decision === "approved" && <span className="text-ok">{t("已批准", "approved")}</span>}
                      {p.review_decision === "changes_requested" && <span className="text-danger">{t("要求修改", "changes requested")}</span>}
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={() => void removeTrack(p)}
                    className="rounded p-1 text-faint hover:bg-black/5 hover:text-danger"
                    title={t("从本会话隐藏（不删除远端 PR）", "Hide from this session")}
                    aria-label={t("移除跟踪", "Dismiss tracking")}
                  >
                    ×
                  </button>
                </div>
                <div className="mt-1.5 flex items-center gap-2 border-t border-line/50 pt-1.5 text-[11px]">
                  <button type="button" onClick={() => void openDetail(p, "diff")} className="text-brand hover:underline">
                    {t("查看差异", "Diff")}
                  </button>
                  <button type="button" onClick={() => void openDetail(p, "comments")} className="text-muted hover:text-ink">
                    {t("评论", "Comments")}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      requestQuote(`请处理 ${noun} #${p.ref.number}（${p.ref.url}，标题：${p.title}）里的检查失败与评审意见：\n1. 用 gh/glab 查看详情与评论；\n2. 在当前工作区修复并验证；\n3. 未经我确认不要推送或合并。`);
                      onQuoted?.();
                    }}
                    className="ml-auto text-brand hover:underline"
                  >
                    {t("交给模型处理", "Ask agent")}
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
