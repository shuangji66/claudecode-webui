import { useMemo, useState, type ReactNode } from "react";
import type { TimelineStatus } from "../../transport/types";
import { useT } from "../../lib/i18n";
import {
  activeTimelineTree,
  buildTimelineTree,
  formatTimelineProgress,
  timelineStatusLabel,
  type TimelineTaskNode,
} from "../../lib/timeline";
import { useAppStore } from "../../store/useAppStore";
import { useTimelineView } from "../../store/useTimelineView";
import { IconChevronRight, IconTimeline } from "../common/Icons";
import { TimelineProgress } from "./TimelineProgress";

const TREE_DOT: Record<TimelineStatus, string> = {
  done: "bg-ok",
  active: "bg-brand",
  pending: "bg-line-strong",
  paused: "bg-warn",
  blocked: "bg-danger",
  retired: "bg-line-strong",
};

/**
 * 进度条悬浮卡里的简单任务树：只摆状态点 + 标题（未完成的补一句状态），
 * 子任务按层级缩进。完整操作（优先级 / 讨论 / 详情）仍在右侧栏面板里。
 */
function TaskTreeRows({
  nodes,
  depth,
  t,
}: {
  nodes: TimelineTaskNode[];
  depth: number;
  t: (zh: string, en?: string) => string;
}): ReactNode {
  return (
    <>
      {nodes.map((node) => {
        const task = node.task;
        const done = task.status === "done";
        return (
          <span key={task.id} className="block">
            <span className="flex items-start gap-1.5" style={{ paddingLeft: depth * 12 }}>
              <span
                className={`mt-[5px] block h-1.5 w-1.5 shrink-0 rounded-full ${TREE_DOT[task.status] ?? TREE_DOT.pending}`}
                aria-hidden="true"
              />
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{task.title || task.id}</span>
              {!done ? (
                <span className="shrink-0 opacity-70">{timelineStatusLabel(task.status, t)}</span>
              ) : null}
            </span>
            {node.children.length > 0 ? (
              <TaskTreeRows nodes={node.children} depth={depth + 1} t={t} />
            ) : null}
          </span>
        );
      })}
    </>
  );
}

/** 输入框上方的当前任务树进度条（对齐 DSH 的 TaskDock）。 */
export function TimelineDock({
  sessionId,
  onOpen,
  onToggle,
  timelineVisible = false,
}: {
  sessionId: string;
  onOpen: () => void;
  onToggle: () => void;
  /** 右侧栏此刻是否正显示着时间线（决定右侧按钮是「打开」还是「关闭」）。 */
  timelineVisible?: boolean;
}): ReactNode {
  const t = useT();
  const enabled = useAppStore((s) => Boolean(s.settings?.timeline_active));
  const entry = useTimelineView(sessionId, enabled);
  const [hovered, setHovered] = useState(false);
  const tree = activeTimelineTree(entry?.trees, entry?.activeTreeId);
  const roots = useMemo(() => buildTimelineTree(tree?.tasks ?? []), [tree]);
  if (!enabled) return null;
  if (!tree) return null;
  const percent = formatTimelineProgress(tree.progress);
  const counts = tree.counts;
  const percentLabel = `${percent}%`;
  const total = counts.total;
  const heading =
    total > 0 && counts.done === total
      ? t(`${counts.done} 项已完成的工作 (${percentLabel})`, `${counts.done} completed tasks (${percentLabel})`)
      : t(`${counts.done}/${total} 项已完成 (${percentLabel})`, `${counts.done}/${total} done (${percentLabel})`);
  const toggleLabel = timelineVisible
    ? t("关闭右侧栏", "Close right sidebar")
    : t("在右侧栏打开时间线", "Open timeline in sidebar");
  return (
    <div className="mb-2">
      <div className="flex w-full items-center gap-1 rounded-xl border border-line bg-panel/60 px-2 py-1.5 transition hover:border-line-strong hover:bg-panel-strong/60">
        <button
          type="button"
          onClick={onOpen}
          className="flex min-w-0 flex-1 items-center gap-2 text-left"
          aria-label={t("打开时间线任务树", "Open timeline task tree")}
        >
          <IconTimeline size={14} className="shrink-0 text-brand" />
          <span className="max-w-[35%] shrink-0 truncate chat-secondary font-medium text-ink">{tree.title}</span>
          <span
            className="relative min-w-0 flex-1"
            onMouseEnter={() => setHovered(true)}
            onMouseLeave={() => setHovered(false)}
          >
            <TimelineProgress
              value={tree.progress}
              parts={tree.parts}
              label={t("任务进度", "Task progress")}
              showTooltip={false}
            />
            {hovered && (
              <span
                role="tooltip"
                onClick={(event) => event.stopPropagation()}
                className="pointer-events-auto absolute bottom-full left-1/2 z-30 block w-max max-w-[min(320px,80vw)] -translate-x-1/2 pb-2"
              >
                <span className="block max-h-64 overflow-y-auto thin-scroll rounded-xl bg-ink px-3 py-2 text-left chat-caption leading-relaxed text-canvas shadow-soft">
                  <span className="block font-medium">{heading}</span>
                  {roots.length > 0 ? (
                    <span className="mt-1 block space-y-0.5">
                      <TaskTreeRows nodes={roots} depth={0} t={t} />
                    </span>
                  ) : (
                    <span className="mt-1 block opacity-70">{t("任务树还是空的", "No tasks yet")}</span>
                  )}
                </span>
              </span>
            )}
          </span>
          <span className="shrink-0 chat-caption tabular-nums text-muted">{percentLabel}</span>
          <span className="hidden shrink-0 chat-caption text-faint sm:inline">
            {t(
              `${counts.done}/${counts.total} 项 · ${timelineStatusLabel(tree.status, t)}`,
              `${counts.done}/${counts.total} done · ${timelineStatusLabel(tree.status, t)}`,
            )}
          </span>
        </button>
        <button
          type="button"
          onClick={onToggle}
          aria-label={toggleLabel}
          aria-pressed={timelineVisible}
          title={toggleLabel}
          className={`shrink-0 rounded-lg p-1 transition ${
            timelineVisible ? "bg-brand-soft text-brand" : "text-faint hover:bg-black/5 hover:text-ink"
          }`}
        >
          <IconChevronRight
            size={13}
            className={`transition-transform ${timelineVisible ? "rotate-180" : ""}`}
          />
        </button>
      </div>
    </div>
  );
}
