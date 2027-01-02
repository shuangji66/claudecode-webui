import { useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import type { IssueCommentItem, IssueRef } from "../../lib/forge";
import { openIssueDetail, refreshIssueDetail, useIssuesBucket } from "../../lib/forgeIssues";
import { Markdown } from "../common/Markdown";
import { Button } from "../common/Button";
import { IconChat, IconChevronLeft, IconExternal, IconRefresh } from "../common/Icons";

interface Props {
  scope: string;
  issueRef: IssueRef;
  active: boolean;
  onBack: () => void;
  /** 桌面双栏/整页并排时隐藏返回按钮（与 PRDetailView 同一约定）。 */
  showBack?: boolean;
  onQuoted?: () => void;
}

/** 议题详情（只读：正文 + 评论；P1 不提供评论/关闭等写操作）。 */
export function IssueDetailView({ scope, issueRef, active, onBack, showBack = true, onQuoted }: Props) {
  const t = useT();
  const requestQuote = useAppStore((s) => s.requestQuote);
  const bucket = useIssuesBucket(scope);
  const detail = bucket.detail && bucket.detail.ref.url === issueRef.url ? bucket.detail : null;
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    setError("");
    void openIssueDetail(scope, issueRef).catch((e) => {
      if (alive) setError(errText(e));
    });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, issueRef.url]);

  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      void refreshIssueDetail(scope, issueRef)
        .then(() => setError(""))
        .catch((e) => setError(errText(e)));
    }, 45_000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, scope, issueRef.url]);

  const reload = async () => {
    setBusy(true);
    setError("");
    try {
      await refreshIssueDetail(scope, issueRef);
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const quoteIssue = () => {
    if (!detail) return;
    requestQuote(
      `Issue #${detail.ref.number}: ${detail.title}\n${detail.ref.url}\n（状态：${detail.state}${detail.author ? `，作者：@${detail.author}` : ""}）`,
    );
    onQuoted?.();
  };

  const quoteComment = (c: IssueCommentItem) => {
    const header = `Issue #${issueRef.number}（${issueRef.owner}/${issueRef.repo}）${c.url ? ` ${c.url}` : ""} · @${c.author}`;
    const quote = [`> 来自议题评论 ${header}`, ...c.body.split("\n").map((l) => `> ${l}`)].join("\n");
    requestQuote(quote);
    onQuoted?.();
    useAppStore.getState().showToast(t("评论已引用到输入框，发送后模型即可读取", "Comment quoted into composer"));
  };

  const comments = bucket.comments;
  const commentsLoading = bucket.commentsLoading;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-line px-2 py-1.5">
        {showBack && (
          <button
            type="button"
            onClick={onBack}
            className="rounded-md p-0.5 text-muted hover:bg-black/5 hover:text-ink"
            aria-label={t("返回列表", "Back to list")}
          >
            <IconChevronLeft size={15} />
          </button>
        )}
        <span className="font-mono text-[11.5px] text-brand">Issue #{issueRef.number}</span>
        {detail && (
          <span className={`rounded-full px-1.5 py-0.5 text-[10px] ${detail.state === "OPEN" ? "bg-ok/10 text-ok" : "bg-panel-strong text-muted"}`}>
            {detail.state === "OPEN" ? t("打开", "Open") : t("已关闭", "Closed")}
          </span>
        )}
        <button
          type="button"
          onClick={() => window.open(issueRef.url, "_blank", "noopener,noreferrer")}
          className="ml-auto rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          title={t("在浏览器打开", "Open in browser")}
          aria-label={t("在浏览器打开", "Open in browser")}
        >
          <IconExternal size={13} />
        </button>
        <button
          type="button"
          onClick={() => void reload()}
          disabled={busy}
          className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          title={t("刷新", "Refresh")}
          aria-label={t("刷新详情", "Refresh detail")}
        >
          <IconRefresh size={13} className={busy ? "opacity-40" : ""} />
        </button>
      </div>

      {error && <div className="m-2 shrink-0 rounded-md bg-danger/10 px-2.5 py-1.5 text-[11px] break-words text-danger">{error}</div>}

      {!detail ? (
        <div className="flex flex-col items-center gap-2 px-4 py-8 text-center text-muted">
          <p className="text-[12px]">
            {error ? t("读取议题详情失败", "Failed to load issue") : t("读取议题详情…", "Loading issue…")}
          </p>
          {error && (
            <Button size="sm" variant="secondary" onClick={() => void reload()}>
              {t("重试", "Retry")}
            </Button>
          )}
        </div>
      ) : (
        <div className="dsh-scroll min-h-0 flex-1 space-y-3 overflow-y-auto p-3">
          <div>
            <h4 className="text-[13px] font-semibold leading-snug text-ink">{detail.title}</h4>
            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px] text-muted">
              {detail.author && <span>@{detail.author}</span>}
              {detail.assignees && detail.assignees.length > 0 && (
                <span>
                  {t("指派给", "Assigned to")} {detail.assignees.map((a) => `@${a}`).join(" ")}
                </span>
              )}
            </div>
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

          <Button size="sm" variant="ghost" className="w-full" icon={<IconChat size={12} />} onClick={quoteIssue}>
            {t("引用到对话，让模型继续处理", "Quote to chat for the model")}
          </Button>

          <div className="space-y-2">
            <p className="text-[11px] font-medium text-muted">
              {t("评论", "Comments")}
              {comments.length > 0 ? ` (${comments.length})` : ""}
            </p>
            {commentsLoading && comments.length === 0 && (
              <p className="text-[11.5px] text-faint">{t("读取评论…", "Loading comments…")}</p>
            )}
            {!commentsLoading && comments.length === 0 && (
              <p className="py-4 text-center text-[12px] text-muted">{t("暂无评论", "No comments yet")}</p>
            )}
            {comments.map((c, i) => (
              <div key={`${c.url || c.created_at || i}`} className="rounded-lg border border-line p-2.5">
                <div className="mb-1 flex flex-wrap items-center gap-1.5">
                  <span className="text-[11.5px] font-medium text-ink">@{c.author || "unknown"}</span>
                  <Button size="sm" variant="ghost" className="ml-auto" onClick={() => quoteComment(c)}>
                    {t("引用", "Quote")}
                  </Button>
                </div>
                <p className="whitespace-pre-wrap break-words text-[11.5px] leading-relaxed text-ink-2">
                  {c.body.length > 4000 ? c.body.slice(0, 4000) + "…" : c.body}
                </p>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
