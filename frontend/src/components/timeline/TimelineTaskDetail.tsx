import { useState } from "react";
import { useT } from "../../lib/i18n";
import { formatTimelineProgress, formatTimelineWeight } from "../../lib/timeline";
import { controlTimeline, setTimelinePriority } from "../../lib/timelineApi";
import type { TimelineAnnotation, TimelineRevision, TimelineTask, TimelineTree } from "../../transport/types";
import { Select } from "../common/Select";
import { AnnotationList, DiscussionComposer, formatTime, useLocaleLocale } from "./TimelineDiscussion";

const PRIORITY_OPTIONS: { value: string; zh: string; en: string }[] = [
  { value: "", zh: "无", en: "None" },
  { value: "P0", zh: "P0 · 紧急", en: "P0 · Urgent" },
  { value: "P1", zh: "P1 · 高", en: "P1 · High" },
  { value: "P2", zh: "P2 · 中", en: "P2 · Medium" },
  { value: "P3", zh: "P3 · 低", en: "P3 · Low" },
];

export function PrioritySelect({
  value,
  effective,
  label,
  onChange,
}: {
  value: string;
  effective?: string;
  label: string;
  onChange: (value: string) => void;
}) {
  const t = useT();
  const inherited = value === "" && effective ? effective : "";
  return (
    <Select
      variant="ghost"
      ariaLabel={label}
      value={value}
      onChange={onChange}
      options={PRIORITY_OPTIONS.map((option) => ({
        value: option.value,
        label:
          option.value === "" && inherited
            ? t(`继承 (${inherited})`, `Inherit (${inherited})`)
            : t(option.zh, option.en),
      }))}
    />
  );
}

export function TaskDetail({
  sessionId,
  tree,
  task,
  annotations,
  refresh,
  onClose,
}: {
  sessionId: string;
  tree: TimelineTree;
  task: TimelineTask;
  annotations: TimelineAnnotation[];
  refresh: () => void;
  onClose: () => void;
}) {
  const t = useT();
  const locale = useLocaleLocale();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const run = async (fn: () => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await fn();
      refresh();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  };
  const changePriority = (value: string) => {
    void run(() => setTimelinePriority(sessionId, tree.id, task.id, value === "" ? null : value));
  };
  const requestControl = (action: "pause" | "resume") => {
    const text =
      action === "pause"
        ? t(
            "请在安全节点暂停这项任务，并记录原因。保留已保存的进度和现有阻塞状态。",
            "Please pause this task at a safe checkpoint and record the reason. Keep saved progress and existing blockers.",
          )
        : t(
            "继续这项任务，保留进度。先检查阻塞依赖，再将其设为进行中。",
            "Resume this task, preserving progress. Recheck blockers, then mark it active.",
          );
    void run(async () => {
      const result = await controlTimeline(
        sessionId,
        { kind: "task", tree: tree.id, task: task.id },
        action,
        text,
      );
      if (!result.notified) setError(t("请求已保存，但未能确认消息送达", "Request saved, but delivery was not confirmed"));
    });
  };
  const history = (task.history ?? []).slice(-10).reverse();
  return (
    <section className="mt-3 rounded-xl border border-brand/30 bg-brand-soft/20 px-3 py-2.5" aria-label={t("任务详情", "Task details")}>
      <div className="flex items-center gap-2">
        <strong className="min-w-0 flex-1 truncate chat-secondary font-semibold text-ink">{task.title}</strong>
        <button type="button" onClick={onClose} className="shrink-0 rounded px-1 chat-caption text-muted hover:text-ink">
          {t("收起", "Close")}
        </button>
      </div>
      {task.description ? <p className="mt-1 chat-caption leading-relaxed text-muted">{task.description}</p> : null}
      {task.details ? (
        <p className="mt-1 whitespace-pre-wrap chat-caption leading-relaxed text-ink-2 [overflow-wrap:anywhere]">
          {task.details}
        </p>
      ) : null}
      <div className="mt-2 flex flex-wrap items-center gap-2 chat-caption text-muted">
        <span className="flex items-center gap-1">
          <span>{t("优先级", "Priority")}</span>
          <PrioritySelect
            value={task.priority ?? ""}
            effective={task.effective_priority}
            label={t("优先级", "Priority")}
            onChange={changePriority}
          />
        </span>
        <span>{t("权重", "Weight")} {formatTimelineWeight(task.weight)}</span>
        {!task.group ? (
          <span>
            {t("完成步数", "Units")} {task.done[0]}/{task.done[1]}
          </span>
        ) : null}
        {task.effective_priority && task.effective_priority !== task.priority ? (
          <span>{t("继承优先级", "Inherited")} {task.effective_priority}</span>
        ) : null}
      </div>
      {task.status !== "done" && task.status !== "retired" ? (
        <div className="mt-2 flex items-center gap-1.5">
          <button
            type="button"
            disabled={busy}
            onClick={() => requestControl(task.status === "active" ? "pause" : "resume")}
            className="rounded-md border border-line px-2 py-0.5 chat-caption text-muted transition hover:border-line-strong hover:text-ink disabled:opacity-40"
          >
            {task.status === "active" ? t("请求暂停", "Pause task") : t("请求继续", "Resume task")}
          </button>
          {error ? <span className="min-w-0 truncate chat-caption text-danger">{error}</span> : null}
        </div>
      ) : error ? (
        <p className="mt-1 chat-caption text-danger">{error}</p>
      ) : null}
      {history.length > 0 ? (
        <details className="mt-2">
          <summary className="cursor-pointer chat-caption text-faint hover:text-muted">
            {t("更改记录", "Change history")} ({history.length})
          </summary>
          <ul className="mt-1 space-y-1">
            {history.map((rev, index) => (
              <RevisionRow key={`${rev.at}-${index}`} rev={rev} locale={locale} />
            ))}
          </ul>
        </details>
      ) : null}
      <div className="mt-2">
        <div className="chat-caption text-faint">{t("讨论", "Discussion")}</div>
        <AnnotationList annotations={annotations} locale={locale} t={t} />
        <DiscussionComposer sessionId={sessionId} target={{ kind: "task", tree: tree.id, task: task.id }} refresh={refresh} />
      </div>
    </section>
  );
}

function RevisionRow({
  rev,
  locale,
}: {
  rev: TimelineRevision;
  locale: string;
}) {
  const progress =
    rev.previous_progress !== undefined && formatTimelineProgress(rev.previous_progress) !== formatTimelineProgress(rev.progress)
      ? `${formatTimelineProgress(rev.previous_progress)}% → ${formatTimelineProgress(rev.progress)}%`
      : `${formatTimelineProgress(rev.progress)}%`;
  return (
    <li className="rounded-md bg-panel/40 px-2 py-1 chat-caption text-muted">
      <div className="flex items-center justify-between gap-2 text-faint">
        <span>{formatTime(rev.at, locale)}</span>
        <span>{progress}</span>
      </div>
      {rev.note ? <p className="mt-0.5 text-ink-2 [overflow-wrap:anywhere]">{rev.note}</p> : null}
      {rev.details_preview ? (
        <p className="mt-0.5 text-faint [overflow-wrap:anywhere]">{rev.details_preview}</p>
      ) : null}
    </li>
  );
}
