import { useState } from "react";
import { useT } from "../../lib/i18n";
import type { TimelineEntry } from "../../store/useTimelineStore";
import type { TimelineAnnotation, TimelineReport } from "../../transport/types";
import { IconChevronLeft, IconChevronRight } from "../common/Icons";
import { AnnotationList, DiscussionComposer, formatTime, useLocaleLocale } from "./TimelineDiscussion";

const LEVEL_LABEL: Record<number, { zh: string; en: string }> = {
  0: { zh: "15 分钟", en: "15 min" },
  1: { zh: "1 小时", en: "1 hour" },
  2: { zh: "4 小时", en: "4 hours" },
};

export function ReportsView({
  sessionId,
  entry,
  selectedReportId,
  setSelectedReportId,
  annotations,
  refresh,
}: {
  sessionId: string;
  entry: TimelineEntry | undefined;
  selectedReportId: string | null;
  setSelectedReportId: (id: string | null) => void;
  annotations: TimelineAnnotation[];
  refresh: () => void;
}) {
  const t = useT();
  const locale = useLocaleLocale();
  const reports = entry?.reports ?? [];
  const selected = selectedReportId ? reports.find((report) => report.id === selectedReportId) ?? null : null;
  if (selected) {
    return (
      <ReportDetail
        sessionId={sessionId}
        report={selected}
        reports={reports}
        annotations={annotations.filter(
          (ann) => ann.target.kind === "report" && ann.target.report === selected.id,
        )}
        setSelectedReportId={setSelectedReportId}
        refresh={refresh}
        locale={locale}
        t={t}
      />
    );
  }
  if (reports.length === 0) {
    return (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 px-6 text-center">
        <p className="chat-secondary text-muted">{t("还没有报告", "No reports yet")}</p>
        <p className="chat-caption leading-relaxed text-faint">
          {t("智能体工作时会按周期生成定时报告。", "Timed reports are generated while the agent works.")}
        </p>
        {entry?.lastError ? <p className="chat-caption text-danger">{entry.lastError}</p> : null}
      </div>
    );
  }
  return (
    <div className="thin-scroll flex min-h-0 flex-1 flex-col overflow-y-auto px-3 py-2.5">
      {entry?.lastError ? <p className="mb-2 chat-caption text-danger">{entry.lastError}</p> : null}
      <ul className="space-y-1.5">
        {reports.map((report) => (
          <li key={report.id}>
            <button
              type="button"
              onClick={() => setSelectedReportId(report.id)}
              className="w-full rounded-xl border border-line bg-panel/40 px-3 py-2 text-left transition hover:border-line-strong hover:bg-panel-strong/50"
            >
              <div className="flex items-center gap-2 chat-caption text-faint">
                <span className="rounded bg-panel-strong px-1.5 py-0.5 text-muted">
                  {t(LEVEL_LABEL[report.level]?.zh ?? `层级 ${report.level + 1}`, LEVEL_LABEL[report.level]?.en ?? `Level ${report.level + 1}`)}
                </span>
                <span className="min-w-0 flex-1 truncate">
                  {formatTime(report.start, locale)} – {formatTime(report.end, locale)}
                </span>
                <IconChevronRight size={12} />
              </div>
              <p className="mt-1 line-clamp-2 chat-caption leading-relaxed text-ink-2">
                {report.summary.progress[0] ?? t("（空报告）", "(empty report)")}
              </p>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}

function ReportDetail({
  sessionId,
  report,
  reports,
  annotations,
  setSelectedReportId,
  refresh,
  locale,
  t,
}: {
  sessionId: string;
  report: TimelineReport;
  reports: TimelineReport[];
  annotations: TimelineAnnotation[];
  setSelectedReportId: (id: string | null) => void;
  refresh: () => void;
  locale: string;
  t: (zh: string, en?: string) => string;
}) {
  const [noteOpen, setNoteOpen] = useState(false);
  return (
    <div className="thin-scroll flex min-h-0 flex-1 flex-col overflow-y-auto px-3 py-2.5">
      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={() => setSelectedReportId(null)}
          className="flex items-center gap-0.5 rounded px-1 py-0.5 chat-caption text-muted hover:text-ink"
        >
          <IconChevronLeft size={13} />
          {t("报告", "Reports")}
        </button>
        <span className="rounded bg-panel-strong px-1.5 py-0.5 chat-caption text-muted">
          {t(LEVEL_LABEL[report.level]?.zh ?? `层级 ${report.level + 1}`, LEVEL_LABEL[report.level]?.en ?? `Level ${report.level + 1}`)}
        </span>
      </div>
      <p className="mt-1 chat-caption text-faint">
        {formatTime(report.start, locale)} – {formatTime(report.end, locale)}
        {typeof report.tool_count === "number" ? ` · ${report.tool_count} ${t("次工具调用", "tool calls")}` : ""}
      </p>
      <ReportSection title={t("进展", "Progress")} items={report.summary.progress} />
      <ReportSection title={t("待定事项", "Open questions")} items={report.summary.uncertainties} />
      <ReportSection title={t("你可以做的事", "Things you can do")} items={report.summary.user_actions} />
      {report.children && report.children.length > 0 ? (
        <div className="mt-2">
          <div className="chat-caption font-medium text-muted">{t("包含的报告", "Included reports")}</div>
          <ul className="mt-1 space-y-1">
            {report.children.map((id) => {
              const child = reports.find((item) => item.id === id);
              if (!child) return null;
              return (
                <li key={id}>
                  <button
                    type="button"
                    onClick={() => setSelectedReportId(id)}
                    className="flex w-full items-center gap-1.5 rounded-lg border border-line px-2 py-1 text-left chat-caption text-ink-2 hover:bg-panel/60"
                  >
                    <span className="min-w-0 flex-1 truncate">{child.summary.progress[0] ?? id}</span>
                    <IconChevronRight size={11} className="shrink-0 text-faint" />
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      ) : null}
      <div className="mt-3 border-t border-line/70 pt-2">
        <button
          type="button"
          onClick={() => setNoteOpen(!noteOpen)}
          className="rounded-md border border-line px-2 py-0.5 chat-caption text-muted hover:border-line-strong hover:text-ink"
        >
          {t("讨论报告", "Discuss report")}
        </button>
        <AnnotationList annotations={annotations} locale={locale} t={t} />
        {noteOpen ? (
          <DiscussionComposer
            sessionId={sessionId}
            target={{ kind: "report", report: report.id }}
            refresh={refresh}
          />
        ) : null}
      </div>
    </div>
  );
}

function ReportSection({ title, items }: { title: string; items: string[] }) {
  if (items.length === 0) return null;
  return (
    <section className="mt-2">
      <h4 className="chat-caption font-medium text-muted">{title}</h4>
      <ul className="mt-1 space-y-1">
        {items.map((item) => (
          <li key={item} className="chat-caption leading-relaxed text-ink-2 [overflow-wrap:anywhere]">
            {item}
          </li>
        ))}
      </ul>
    </section>
  );
}
