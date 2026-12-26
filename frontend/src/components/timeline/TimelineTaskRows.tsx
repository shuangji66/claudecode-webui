import { useMemo } from "react";
import { useT } from "../../lib/i18n";
import { buildTimelineTree, formatTimelineProgress, formatTimelineWeight, type TimelineTaskNode } from "../../lib/timeline";
import type { TimelineAnnotation, TimelineStatus, TimelineTree } from "../../transport/types";
import { IconChevronDown, IconChevronRight, IconCheck } from "../common/Icons";
import { TimelineProgress } from "./TimelineProgress";
import { TimelineStatusPill } from "./TimelineStatusPill";
import { PrioritySelect, TaskDetail } from "./TimelineTaskDetail";

const STATUS_DOT: Record<TimelineStatus, string> = {
  pending: "bg-line-strong",
  active: "bg-brand",
  paused: "bg-warn",
  blocked: "bg-danger",
  done: "bg-ok",
  retired: "bg-line-strong",
};

export function TaskRows({
  sessionId,
  tree,
  collapsed,
  onToggle,
  selectedTaskId,
  onSelectTask,
  annotations,
  refresh,
  onChangePriority,
}: {
  sessionId: string;
  tree: TimelineTree;
  collapsed: Record<string, boolean>;
  onToggle: (id: string) => void;
  selectedTaskId: string | null;
  onSelectTask: (id: string) => void;
  annotations: TimelineAnnotation[];
  refresh: () => void;
  onChangePriority: (taskId: string, priority: string) => void;
}) {
  const roots = useMemo(() => buildTimelineTree(tree.tasks), [tree.tasks]);
  return (
    <ul className="space-y-0.5">
      {roots.map((node) => (
        <TaskRow
          key={node.task.id}
          sessionId={sessionId}
          tree={tree}
          node={node}
          depth={0}
          collapsed={collapsed}
          onToggle={onToggle}
          selectedTaskId={selectedTaskId}
          onSelectTask={onSelectTask}
          annotations={annotations}
          refresh={refresh}
          onChangePriority={onChangePriority}
        />
      ))}
    </ul>
  );
}

function TaskRow({
  sessionId,
  tree,
  node,
  depth,
  collapsed,
  onToggle,
  selectedTaskId,
  onSelectTask,
  annotations,
  refresh,
  onChangePriority,
}: {
  sessionId: string;
  tree: TimelineTree;
  node: TimelineTaskNode;
  depth: number;
  collapsed: Record<string, boolean>;
  onToggle: (id: string) => void;
  selectedTaskId: string | null;
  onSelectTask: (id: string) => void;
  annotations: TimelineAnnotation[];
  refresh: () => void;
  onChangePriority: (taskId: string, priority: string) => void;
}) {
  const t = useT();
  const task = node.task;
  const nested = node.children.length > 0;
  const closed = collapsed[task.id] === true;
  const selected = selectedTaskId === task.id;
  const openCount = annotations.filter(
    (ann) =>
      ann.reply === null &&
      ann.target.kind === "task" &&
      ann.target.task === task.id,
  ).length;
  return (
    <li>
      <div
        className={`rounded-lg px-2 py-1.5 transition ${selected ? "bg-brand-soft/30" : "hover:bg-panel/50"}`}
        style={{ paddingLeft: `${8 + depth * 14}px` }}
      >
        <div className="flex min-w-0 items-start gap-1.5">
          {nested ? (
            <button
              type="button"
              onClick={() => onToggle(task.id)}
              className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded text-muted hover:bg-black/5 hover:text-ink"
              aria-label={closed ? t("展开子任务", "Expand subtasks") : t("收起子任务", "Collapse subtasks")}
              aria-expanded={!closed}
            >
              {closed ? <IconChevronRight size={12} /> : <IconChevronDown size={12} />}
            </button>
          ) : (
            <span className="mt-1 flex h-4 w-4 shrink-0 items-center justify-center" aria-hidden="true">
              {task.status === "done" ? (
                <IconCheck size={12} className="text-ok" />
              ) : (
                <span className={`h-2 w-2 rounded-full ${STATUS_DOT[task.status] ?? STATUS_DOT.pending}`} />
              )}
            </span>
          )}
          <div className="min-w-0 flex-1">
            <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1">
              <button
                type="button"
                onClick={() => onSelectTask(task.id)}
                className={`min-w-0 text-left chat-secondary leading-snug [overflow-wrap:anywhere] ${
                  task.status === "done" ? "text-faint" : task.status === "active" ? "text-ink" : "text-ink-2"
                } hover:underline`}
                aria-expanded={selected}
              >
                {task.title}
              </button>
              <TimelineStatusPill status={task.status} />
              <span className="inline-flex shrink-0 items-center gap-1">
                <span className="chat-caption text-faint">{t("优先级", "Priority")}</span>
                <PrioritySelect
                  value={task.priority ?? ""}
                  effective={task.effective_priority}
                  label={t(`${task.title} 优先级`, `${task.title} priority`)}
                  onChange={(value) => onChangePriority(task.id, value)}
                />
              </span>
              {openCount > 0 ? (
                <span className="shrink-0 chat-caption text-brand">{t(`${openCount} 条讨论`, `${openCount} notes`)}</span>
              ) : null}
              {task.weight !== 1 ? (
                <span className="shrink-0 chat-caption text-faint" title={t("权重", "Weight")}>
                  ×{formatTimelineWeight(task.weight)}
                </span>
              ) : null}
              <span className="ml-auto shrink-0 chat-caption tabular-nums text-muted">
                {formatTimelineProgress(task.progress)}%
              </span>
            </div>
            <div className="mt-1.5">
              <TimelineProgress
                value={task.progress}
                status={task.status}
                parts={task.parts}
                label={`${task.title} ${t("进度", "progress")}`}
                height="h-1"
              />
            </div>
            {task.note ? (
              <p className="mt-1 chat-caption leading-relaxed text-muted [overflow-wrap:anywhere]">{task.note}</p>
            ) : null}
            {task.description && task.description !== task.note ? (
              <p className="mt-0.5 chat-caption leading-relaxed text-faint [overflow-wrap:anywhere]">{task.description}</p>
            ) : null}
          </div>
        </div>
      </div>
      {selected ? (
        <TaskDetail
          sessionId={sessionId}
          tree={tree}
          task={task}
          annotations={annotations.filter(
            (ann) => ann.target.kind === "task" && ann.target.task === task.id,
          )}
          refresh={refresh}
          onClose={() => onSelectTask(task.id)}
        />
      ) : null}
      {nested && !closed ? (
        <ul className="ml-3 border-l border-line/80 pl-1">
          {node.children.map((child) => (
            <TaskRow
              key={child.task.id}
              sessionId={sessionId}
              tree={tree}
              node={child}
              depth={depth + 1}
              collapsed={collapsed}
              onToggle={onToggle}
              selectedTaskId={selectedTaskId}
              onSelectTask={onSelectTask}
              annotations={annotations}
              refresh={refresh}
              onChangePriority={onChangePriority}
            />
          ))}
        </ul>
      ) : null}
    </li>
  );
}
