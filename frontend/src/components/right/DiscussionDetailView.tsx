import { useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import type { DiscussionCommentItem, DiscussionRef } from "../../lib/forge";
import {
  openDiscussionDetail,
  refreshDiscussionDetail,
  useDiscussionsBucket,
} from "../../lib/forgeDiscussions";
import { Markdown } from "../common/Markdown";
import { Button } from "../common/Button";
import { IconChat, IconChevronLeft, IconExternal, IconRefresh } from "../common/Icons";

interface Props {
  scope: string;
  discRef: DiscussionRef;
  active: boolean;
  onBack: () => void;
  /** 桌面双栏/整页并排时隐藏返回按钮（与 PRDetailView 同一约定）。 */
  showBack?: boolean;
  onQuoted?: () => void;
}

function CommentCard({
  c,
  depth,
  discussionUrl,
  onQuote,
}: {
  c: DiscussionCommentItem;
  depth: number;
  discussionUrl: string;
  onQuote: (c: DiscussionCommentItem) => void;
}) {
  const t = useT();
  const shownReplies = c.replies?.length ?? 0;
  const hiddenReplies = Math.max(0, (c.replies_total_count ?? 0) - shownReplies);
  return (
    <div className={depth > 0 ? "ml-3 border-l-2 border-line pl-2" : ""}>
      <div className="rounded-lg border border-line p-2.5">
        <div className="mb-1 flex flex-wrap items-center gap-1.5">
          <span className="text-[11.5px] font-medium text-ink">@{c.author || "unknown"}</span>
          {c.is_answer && (
            <span className="rounded bg-ok/10 px-1.5 py-0.5 text-[10px] text-ok">{t("回答", "Answer")}</span>
          )}
          <Button size="sm" variant="ghost" className="ml-auto" onClick={() => onQuote(c)}>
            {t("引用", "Quote")}
          </Button>
        </div>
        <p className="whitespace-pre-wrap break-words text-[11.5px] leading-relaxed text-ink-2">
          {c.body.length > 4000 ? c.body.slice(0, 4000) + "…" : c.body}
        </p>
      </div>
      {shownReplies > 0 && (
        <div className="mt-2 space-y-2">
          {c.replies!.map((r, i) => (
            <CommentCard
              key={r.id || `${r.author}-${i}`}
              c={r}
              depth={depth + 1}
              discussionUrl={discussionUrl}
              onQuote={onQuote}
            />
          ))}
        </div>
      )}
      {hiddenReplies > 0 && (
        <button
          type="button"
          onClick={() => window.open(c.url || discussionUrl, "_blank", "noopener,noreferrer")}
          className="mt-1 text-[10.5px] text-brand hover:underline"
        >
          {t(
            `还有 ${hiddenReplies} 条回复未显示，在 GitHub 查看`,
            `${hiddenReplies} more replies not shown — view on GitHub`,
          )}
        </button>
      )}
    </div>
  );
}

/** GitHub Discussion 详情（只读：正文 + 评论；不提供评论/关闭等写操作）。 */
export function DiscussionDetailView({ scope, discRef, active, onBack, showBack = true, onQuoted }: Props) {
  const t = useT();
  const requestQuote = useAppStore((s) => s.requestQuote);
  const bucket = useDiscussionsBucket(scope);
  const detail = bucket.detail && bucket.detail.ref.url === discRef.url ? bucket.detail : null;
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    setError("");
    void openDiscussionDetail(scope, discRef).catch((e) => {
      if (alive) setError(errText(e));
    });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, discRef.url]);

  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      void refreshDiscussionDetail(scope, discRef)
        .then(() => setError(""))
        .catch((e) => setError(errText(e)));
    }, 45_000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, scope, discRef.url]);

  const reload = async () => {
    setBusy(true);
    setError("");
    try {
      await refreshDiscussionDetail(scope, discRef);
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const quoteDiscussion = () => {
    if (!detail) return;
    requestQuote(
      `GitHub Discussion #${detail.ref.number}: ${detail.title}\n${detail.ref.url}\n（状态：${detail.state}${detail.category ? `，分类：${detail.category}` : ""}${detail.author ? `，作者：@${detail.author}` : ""}）`,
    );
    onQuoted?.();
  };

  const quoteComment = (c: DiscussionCommentItem) => {
    const header = `GitHub Discussion #${discRef.number}（${discRef.owner}/${discRef.repo}）${c.url ? ` ${c.url}` : ""} · @${c.author}`;
    const quote = [`> 来自讨论评论 ${header}`, ...c.body.split("\n").map((l) => `> ${l}`)].join("\n");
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
        <span className="font-mono text-[11.5px] text-brand">Discussion #{discRef.number}</span>
        {detail && (
          <span
            className={`rounded-full px-1.5 py-0.5 text-[10px] ${
              detail.state === "OPEN" ? "bg-ok/10 text-ok" : "bg-panel-strong text-muted"
            }`}
          >
            {detail.state === "OPEN" ? t("打开", "Open") : t("已关闭", "Closed")}
          </span>
        )}
        {detail?.category && (
          <span className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">{detail.category}</span>
        )}
        <button
          type="button"
          onClick={() => window.open(discRef.url, "_blank", "noopener,noreferrer")}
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
            {error ? t("读取讨论详情失败", "Failed to load discussion") : t("读取讨论详情…", "Loading discussion…")}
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
              {detail.answered && (
                <span className="rounded bg-ok/10 px-1.5 py-0.5 text-ok">
                  {t("已解决", "Answered")}
                  {detail.answer_chosen_by ? ` · @${detail.answer_chosen_by}` : ""}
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

          <Button size="sm" variant="ghost" className="w-full" icon={<IconChat size={12} />} onClick={quoteDiscussion}>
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
              <CommentCard
                key={c.id || c.url || `${c.author}-${i}`}
                c={c}
                depth={0}
                discussionUrl={discRef.url}
                onQuote={quoteComment}
              />
            ))}
            {bucket.commentsTotal > comments.length && (
              <button
                type="button"
                onClick={() => window.open(discRef.url, "_blank", "noopener,noreferrer")}
                className="w-full rounded-md bg-panel-strong/60 px-2 py-1.5 text-[10.5px] text-muted hover:text-ink"
              >
                {t(
                  `共 ${bucket.commentsTotal} 条评论，仅显示前 ${comments.length} 条，在 GitHub 查看全部`,
                  `Showing ${comments.length} of ${bucket.commentsTotal} comments — view all on GitHub`,
                )}
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
