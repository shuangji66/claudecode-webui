import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useT } from "../../lib/i18n";
import { activeTimelineTree, formatTimelineProgress } from "../../lib/timeline";
import { setTimelinePriority } from "../../lib/timelineApi";
import { useAppStore } from "../../store/useAppStore";
import { useTimelineView } from "../../store/useTimelineView";
import { useTimelineStore } from "../../store/useTimelineStore";
import { IconTimeline } from "../common/Icons";
import { Select } from "../common/Select";
import { TimelineProgress } from "./TimelineProgress";
import { TimelineStatusPill } from "./TimelineStatusPill";
import { PlanControls } from "./TimelineDiscussion";
import { TaskDetail } from "./TimelineTaskDetail";
import { ReportsView } from "./TimelineReports";
import { TaskRows } from "./TimelineTaskRows";

const TAB_CLASS = (active: boolean) =>
  `flex-1 rounded-lg px-2 py-1 chat-caption font-medium transition ${
    active ? "bg-canvas text-ink shadow-sm dark:bg-line-strong" : "text-muted hover:text-ink"
  }`;

/** 右侧栏的「时间线」面板：任务树 + 详情/讨论/控制，以及定时报告列表。 */
export function TimelinePanel({
  sessionId,
  active,
}: {
  sessionId: string | null;
  active: boolean;
}): ReactNode {
  const t = useT();
  const enabled = useAppStore((s) => Boolean(s.settings?.timeline_active));
  const entry = useTimelineView(enabled ? sessionId : null, enabled, active);
  const [selectedTreeId, setSelectedTreeId] = useState<string | null>(null);
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [tab, setTab] = useState<"tasks" | "reports">("tasks");
  const [selectedTaskId, setSelectedTaskId] = useState<string | null>(null);
  const [selectedReportId, setSelectedReportId] = useState<string | null>(null);
  const [treeNoteOpen, setTreeNoteOpen] = useState(false);

  useEffect(() => {
    setSelectedTreeId(null);
    setCollapsed({});
    setSelectedTaskId(null);
    setSelectedReportId(null);
    setTreeNoteOpen(false);
    setTab("tasks");
  }, [sessionId]);

  const trees = entry?.trees ?? [];
  const tree = useMemo(() => {
    if (selectedTreeId) {
      const picked = trees.find((item) => item.id === selectedTreeId);
      if (picked) return picked;
    }
    return activeTimelineTree(trees, entry?.activeTreeId);
  }, [trees, selectedTreeId, entry?.activeTreeId]);

  if (!enabled) return null;
  if (!sessionId) {
    return (
      <div className="flex h-full items-center justify-center px-6 text-center chat-secondary text-muted">
        {t("先打开一条对话，这里会显示它的任务树进度。", "Open a conversation first; its task tree progress shows here.")}
      </div>
    );
  }
  const annotations = entry?.annotations ?? [];
  const reports = entry?.reports ?? [];
  const selectedTask = tree && selectedTaskId ? tree.tasks.find((task) => task.id === selectedTaskId) ?? null : null;
  const taskAnnotations = selectedTask
    ? annotations.filter(
        (ann) =>
          ann.target.kind === "task" &&
          ann.target.tree === tree?.id &&
          ann.target.task === selectedTask.id,
      )
    : [];
  const treeAnnotations = tree
    ? annotations.filter((ann) => ann.target.kind === "tree" && ann.target.tree === tree.id)
    : [];

  const refresh = () => useTimelineStore.getState().load(sessionId);

  const changePriority = async (taskId: string, value: string) => {
    try {
      await setTimelinePriority(sessionId, tree?.id ?? "", taskId, value === "" ? null : value);
      refresh();
    } catch (reason) {
      useAppStore.getState().showToast(reason instanceof Error ? reason.message : String(reason));
    }
  };

  const onSelectTask = (id: string) => {
    setSelectedTaskId((current) => (current === id ? null : id));
  };

  if (!tree) {
    if (entry?.error) {
      return (
        <div className="flex h-full flex-col items-center justify-center gap-2 px-6 text-center">
          <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-rose-50 text-danger dark:bg-rose-950/30">
            <IconTimeline size={20} />
          </span>
          <p className="chat-secondary text-danger">{entry.error}</p>
        </div>
      );
    }
    if (!entry?.loaded) {
      return (
        <div className="flex h-full items-center justify-center px-6 text-center chat-secondary text-muted">
          {t("正在加载时间线…", "Loading timeline…")}
        </div>
      );
    }
    return (
      <div className="flex h-full flex-col">
        <div className="flex shrink-0 gap-1 border-b border-line p-2">
          <button type="button" className={TAB_CLASS(tab === "tasks")} onClick={() => setTab("tasks")}>
            {t("任务树", "Tasks")}
          </button>
          <button type="button" className={TAB_CLASS(tab === "reports")} onClick={() => setTab("reports")}>
            {t("报告", "Reports")}
            {reports.length > 0 ? <span className="ml-1 text-faint">{reports.length}</span> : null}
          </button>
        </div>
        {tab === "reports" ? (
          <ReportsView
            sessionId={sessionId}
            entry={entry}
            selectedReportId={selectedReportId}
            setSelectedReportId={setSelectedReportId}
            annotations={annotations}
            refresh={refresh}
          />
        ) : (
          <div className="flex h-full flex-col items-center justify-center gap-3 px-6 text-center">
            <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
              <IconTimeline size={20} />
            </span>
            <div>
              <p className="chat-secondary font-medium text-ink">{t("还没有任务树", "No task tree yet")}</p>
              <p className="mt-1 chat-caption leading-relaxed text-muted">
                {t(
                  "让智能体处理需要多步完成的任务，它会在这里维护任务树与进度；简单回复不会建树。",
                  "Ask the agent to handle multi-step work and it will maintain a task tree here. Simple replies do not create one.",
                )}
              </p>
            </div>
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 gap-1 border-b border-line p-2">
        <button type="button" className={TAB_CLASS(tab === "tasks")} onClick={() => setTab("tasks")}>
          {t("任务树", "Tasks")}
        </button>
        <button type="button" className={TAB_CLASS(tab === "reports")} onClick={() => setTab("reports")}>
          {t("报告", "Reports")}
          {reports.length > 0 ? <span className="ml-1 text-faint">{reports.length}</span> : null}
        </button>
      </div>
      {tab === "reports" ? (
        <ReportsView
          sessionId={sessionId}
          entry={entry}
          selectedReportId={selectedReportId}
          setSelectedReportId={setSelectedReportId}
          annotations={annotations}
          refresh={refresh}
        />
      ) : tree ? (
        <div className="thin-scroll flex min-h-0 flex-1 flex-col overflow-y-auto px-3 py-3">
          <header className="mb-2 flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="flex items-center gap-1.5">
                <IconTimeline size={14} className="shrink-0 text-brand" />
                <strong className="truncate text-[13px] font-semibold text-ink">{tree.title}</strong>
              </div>
              {tree.description ? (
                <p className="mt-1 chat-caption leading-relaxed text-muted">{tree.description}</p>
              ) : null}
            </div>
            {trees.length > 1 ? (
              <span className="min-w-0 max-w-[9rem] shrink-0">
                <Select
                  variant="ghost"
                  className="max-w-full text-ink"
                  ariaLabel={t("选择任务树", "Select task tree")}
                  value={tree.id}
                  onChange={setSelectedTreeId}
                  options={trees.map((item) => ({ value: item.id, label: item.title }))}
                />
              </span>
            ) : null}
          </header>

          <section className="mb-3 rounded-xl border border-line bg-panel/40 px-3 py-2.5" aria-label={t("总体进度", "Overall progress")}>
            <div className="flex items-center justify-between gap-2">
              <TimelineStatusPill status={tree.status} />
              <strong className="chat-secondary tabular-nums text-ink">{formatTimelineProgress(tree.progress)}%</strong>
            </div>
            <div className="mt-2">
              <TimelineProgress
                value={tree.progress}
                status={tree.status}
                parts={tree.parts}
                label={t("任务树进度", "Task tree progress")}
                height="h-2"
              />
            </div>
            <div className="mt-1.5 flex items-center justify-between gap-2 chat-caption text-muted">
              <span>
                {t(
                  `${tree.counts.done}/${tree.counts.total} 项任务已完成`,
                  `${tree.counts.done}/${tree.counts.total} tasks done`,
                )}
              </span>
              {tree.counts.blocked > 0 ? (
                <span className="text-danger">
                  {t(`${tree.counts.blocked} 项阻塞`, `${tree.counts.blocked} blocked`)}
                </span>
              ) : null}
            </div>
            <PlanControls
              sessionId={sessionId}
              tree={tree}
              annotations={treeAnnotations}
              refresh={refresh}
              noteOpen={treeNoteOpen}
              setNoteOpen={setTreeNoteOpen}
            />
          </section>

          {tree.tasks.length === 0 ? (
            <p className="px-2 py-4 chat-caption text-muted">
              {t("任务树还是空的，智能体开始拆分任务后会出现在这里。", "The tree is empty; tasks will appear once the agent splits the work.")}
            </p>
          ) : (
            <TaskRows
              tree={tree}
              collapsed={collapsed}
              onToggle={(id) => setCollapsed((prev) => ({ ...prev, [id]: !prev[id] }))}
              selectedTaskId={selectedTaskId}
              onSelectTask={onSelectTask}
              annotations={annotations.filter(
                (ann) => ann.target.kind !== "report" && ann.target.tree === tree.id,
              )}
              refresh={refresh}
              onChangePriority={changePriority}
            />
          )}

          {selectedTask ? (
            <TaskDetail
              sessionId={sessionId}
              tree={tree}
              task={selectedTask}
              annotations={taskAnnotations}
              refresh={refresh}
              onClose={() => setSelectedTaskId(null)}
            />
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
