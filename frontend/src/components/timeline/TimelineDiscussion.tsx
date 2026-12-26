import { useState } from "react";
import { useT } from "../../lib/i18n";
import { annotateTimeline, controlTimeline } from "../../lib/timelineApi";
import type { TimelineAnnotation, TimelineAnnotationTarget, TimelineTree } from "../../transport/types";

export function formatTime(ms: number, locale: string): string {
  return new Date(ms).toLocaleString(locale, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function annotationStatus(ann: TimelineAnnotation, t: (zh: string, en?: string) => string): string {
  if (!ann.control) return ann.reply ? t("已回复", "Replied") : t("待回复", "Open");
  const outcome = ann.control.outcome?.status;
  switch (outcome) {
    case "applied":
      return t("计划已更新", "Plan updated");
    case "completed":
      return t("已完成", "Completed");
    case "answered":
      return t("已回复，状态未变", "Replied, unchanged");
    case "superseded":
      return t("已被新请求替代", "Superseded");
    case "unavailable":
      return t("任务已不在计划中", "Unavailable");
    default:
      if (ann.control.delivery === "unknown") return t("未确认送达", "Delivery unknown");
      return ann.control.action === "pause" ? t("等待暂停确认", "Waiting to pause") : t("等待继续确认", "Waiting to resume");
  }
}

export function AnnotationList({
  annotations,
  locale,
  t,
}: {
  annotations: TimelineAnnotation[];
  locale: string;
  t: (zh: string, en?: string) => string;
}) {
  if (annotations.length === 0) return null;
  return (
    <ul className="mt-1.5 space-y-1.5">
      {annotations.map((ann) => (
        <li key={ann.id} className="rounded-lg border border-line bg-canvas px-2 py-1.5">
          <div className="flex items-center justify-between gap-2 chat-caption text-faint">
            <span>{formatTime(ann.created_at, locale)}</span>
            <span>{annotationStatus(ann, t)}</span>
          </div>
          <p className="mt-0.5 chat-caption leading-relaxed text-ink-2 [overflow-wrap:anywhere]">{ann.text}</p>
          {ann.reply ? (
            <div className="mt-1 border-l-2 border-brand/40 pl-2">
              <div className="flex items-center justify-between gap-2 chat-caption text-faint">
                <span>{t("智能体回复", "Agent reply")}</span>
                <span>{formatTime(ann.reply.created_at, locale)}</span>
              </div>
              <p className="mt-0.5 chat-caption leading-relaxed text-muted [overflow-wrap:anywhere]">{ann.reply.text}</p>
            </div>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

export function DiscussionComposer({
  sessionId,
  target,
  refresh,
}: {
  sessionId: string;
  target: TimelineAnnotationTarget;
  refresh: () => void;
}) {
  const t = useT();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = async () => {
    const value = text.trim();
    if (!value || busy) return;
    setBusy(true);
    setError("");
    try {
      const result = await annotateTimeline(sessionId, target, value);
      setText("");
      refresh();
      if (!result.notified) setError(t("讨论已保存，但未能确认消息已发送", "Saved, but delivery was not confirmed"));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="mt-1.5">
      <textarea
        value={text}
        onChange={(event) => setText(event.currentTarget.value)}
        rows={2}
        placeholder={t("对这项任务留言或提问…", "Ask or comment on this task…")}
        className="w-full resize-none rounded-lg border border-line-strong bg-canvas px-2 py-1.5 chat-caption text-ink outline-none placeholder:text-faint focus:border-brand/60"
      />
      <div className="mt-1 flex items-center justify-between gap-2">
        <span className="min-w-0 truncate chat-caption text-danger">{error}</span>
        <button
          type="button"
          disabled={busy || !text.trim()}
          onClick={() => void submit()}
          className="shrink-0 rounded-lg bg-brand px-2.5 py-1 chat-caption font-medium text-white transition hover:bg-brand-hover disabled:opacity-40"
        >
          {t("发送给智能体", "Send to agent")}
        </button>
      </div>
    </div>
  );
}

export function PlanControls({
  sessionId,
  tree,
  annotations,
  refresh,
  noteOpen,
  setNoteOpen,
}: {
  sessionId: string;
  tree: TimelineTree;
  annotations: TimelineAnnotation[];
  refresh: () => void;
  noteOpen: boolean;
  setNoteOpen: (open: boolean) => void;
}) {
  const t = useT();
  const locale = useLocaleLocale();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestControl = async (action: "pause" | "resume") => {
    if (busy) return;
    setBusy(true);
    setError("");
    const text =
      action === "pause"
        ? t(
            "请在安全节点暂停此范围内进行中或待开始的任务，并记录原因。保留已保存的进度和现有阻塞状态。",
            "Please pause active or pending tasks in this scope at a safe checkpoint and record the reason. Keep saved progress and existing blockers.",
          )
        : t(
            "继续所选范围内的任务，保留进度。先检查阻塞依赖，再将可执行叶任务设为进行中。",
            "Resume tasks in this scope, preserving progress. Recheck blocked dependencies, then mark runnable leaf tasks active.",
          );
    try {
      const result = await controlTimeline(sessionId, { kind: "tree", tree: tree.id }, action, text);
      refresh();
      if (!result.notified) setError(t("请求已保存，但未能确认消息送达", "Request saved, but delivery was not confirmed"));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="mt-2 border-t border-line/70 pt-2">
      <div className="flex items-center gap-1.5">
        {tree.status !== "done" ? (
          <button
            type="button"
            disabled={busy}
            onClick={() => void requestControl(tree.status === "active" ? "pause" : "resume")}
            className="rounded-md border border-line px-2 py-0.5 chat-caption text-muted transition hover:border-line-strong hover:text-ink disabled:opacity-40"
          >
            {tree.status === "active" ? t("请求暂停此任务树", "Pause plan") : t("请求继续此任务树", "Resume plan")}
          </button>
        ) : null}
        <button
          type="button"
          onClick={() => setNoteOpen(!noteOpen)}
          className="rounded-md border border-line px-2 py-0.5 chat-caption text-muted transition hover:border-line-strong hover:text-ink"
        >
          {t("讨论计划", "Discuss plan")}
        </button>
        {error ? <span className="min-w-0 truncate chat-caption text-danger">{error}</span> : null}
      </div>
      <AnnotationList annotations={annotations} locale={locale} t={t} />
      {noteOpen ? <DiscussionComposer sessionId={sessionId} target={{ kind: "tree", tree: tree.id }} refresh={refresh} /> : null}
    </div>
  );
}

export function useLocaleLocale(): string {
  // used only for date formatting; keep it simple and follow document language.
  return typeof document !== "undefined" && document.documentElement.lang ? document.documentElement.lang : "zh-CN";
}
