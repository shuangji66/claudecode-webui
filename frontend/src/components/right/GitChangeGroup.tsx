import { useState } from "react";
import { useT } from "../../lib/i18n";
import type { ChangeRow } from "../../lib/workspace";
import { FileIcon } from "../common/FileIcon";
import { IconMinus, IconPlus, IconTrash } from "../common/Icons";
import { LineCounts, TONE_TEXT } from "./GitShared";

interface GroupProps {
  title: string;
  rows: ChangeRow[];
  side: "conflict" | "staged" | "unstaged";
  busy: boolean;
  active: { path: string; staged: boolean } | null;
  onOpen: (row: ChangeRow) => void;
  onStage?: (path: string) => void;
  onUnstage?: (path: string) => void;
  onDiscard?: (row: ChangeRow) => void;
  onStageAll?: () => void;
  onUnstageAll?: () => void;
}

export function ChangeGroup({ title, rows, side, busy, active, onOpen, onStage, onUnstage, onDiscard, onStageAll, onUnstageAll }: GroupProps) {
  const t = useT();
  const [open, setOpen] = useState(true);
  const additions = rows.reduce((n, row) => n + (side === "staged" ? row.entry.staged?.additions ?? 0 : row.entry.unstaged?.additions ?? 0), 0);
  const deletions = rows.reduce((n, row) => n + (side === "staged" ? row.entry.staged?.deletions ?? 0 : row.entry.unstaged?.deletions ?? 0), 0);

  return (
    <section className="border-b border-line/70">
      <div className="sticky top-0 z-10 flex items-center gap-1 bg-canvas/95 px-2 py-1.5 backdrop-blur pointer-coarse:py-2">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
          aria-expanded={open}
        >
          <span className="min-w-0 truncate text-[11px] font-semibold uppercase tracking-wide text-muted pointer-coarse:text-[12px]">{title}</span>
          <span className="shrink-0 rounded-full bg-panel-strong px-1.5 text-[10px] text-muted pointer-coarse:text-[11px]">{rows.length}</span>
          {side !== "conflict" && (additions > 0 || deletions > 0) && (
            <span className="shrink-0 font-mono text-[9.5px]">
              <LineCounts counts={{ additions, deletions }} />
            </span>
          )}
        </button>
        {side === "staged" && onUnstageAll && (
          <button
            type="button"
            disabled={busy}
            onClick={onUnstageAll}
            className="rounded p-1 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40 pointer-coarse:p-1.5"
            aria-label={t("全部取消暂存", "Unstage all")}
            title={t("全部取消暂存", "Unstage all")}
          >
            <IconMinus size={13} className="pointer-coarse:h-[15px] pointer-coarse:w-[15px]" />
          </button>
        )}
        {side === "unstaged" && onStageAll && (
          <button
            type="button"
            disabled={busy}
            onClick={onStageAll}
            className="rounded p-1 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40 pointer-coarse:p-1.5"
            aria-label={t("全部暂存", "Stage all")}
            title={t("全部暂存", "Stage all")}
          >
            <IconPlus size={13} className="pointer-coarse:h-[15px] pointer-coarse:w-[15px]" />
          </button>
        )}
      </div>
      {open && (
        <div className="pb-1">
          {rows.map((row) => {
            const counts = side === "staged" ? row.entry.staged : row.entry.unstaged;
            const isActive = active?.path === row.entry.path && active?.staged === (side === "staged");
            const dir = row.entry.path.includes("/") ? row.entry.path.slice(0, row.entry.path.lastIndexOf("/") + 1) : "";
            const name = dir ? row.entry.path.slice(dir.length) : row.entry.path;
            return (
              <div
                key={`${side}:${row.entry.path}`}
                className={`group flex items-center gap-1 px-1 ${isActive ? "bg-brand/[0.07]" : ""}`}
              >
                <button
                  type="button"
                  onClick={() => onOpen(row)}
                  title={row.entry.path}
                  className="flex min-w-0 flex-1 items-center gap-1.5 rounded px-1 py-[3px] text-left hover:bg-black/[0.035] pointer-coarse:py-2"
                >
                  <FileIcon name={name} size={13} className="shrink-0 pointer-coarse:h-[16px] pointer-coarse:w-[16px]" />
                  <span
                    className={`inline-flex h-[17px] w-[17px] shrink-0 items-center justify-center rounded-[4px] border border-line-strong bg-panel font-mono text-[10px] font-semibold pointer-coarse:h-5 pointer-coarse:w-5 ${TONE_TEXT[row.status.tone]}`}
                    aria-hidden="true"
                  >
                    {row.status.letter}
                  </span>
                  <span className="min-w-0 truncate text-[11.5px] text-ink-2 pointer-coarse:text-[12.5px]">
                    {dir && <span className="text-faint">{dir}</span>}
                    <span className="text-ink">{name}</span>
                  </span>
                  {counts && (
                    <span className="ml-auto shrink-0 font-mono text-[9.5px]">
                      <LineCounts counts={counts} />
                    </span>
                  )}
                </button>
                <div className="flex shrink-0 items-center opacity-100 transition md-hover:opacity-0 md-hover:group-hover:opacity-100 md-hover:group-has-focus-visible:opacity-100">
                  {side === "staged" && onUnstage && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => onUnstage(row.entry.path)}
                      className="rounded p-1 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40 pointer-coarse:p-1.5"
                      aria-label={`${t("取消暂存", "Unstage")} ${row.entry.path}`}
                      title={t("取消暂存", "Unstage")}
                    >
                      <IconMinus size={12} className="pointer-coarse:h-[15px] pointer-coarse:w-[15px]" />
                    </button>
                  )}
                  {side === "unstaged" && onStage && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => onStage(row.entry.path)}
                      className="rounded p-1 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40 pointer-coarse:p-1.5"
                      aria-label={`${t("暂存", "Stage")} ${row.entry.path}`}
                      title={t("暂存", "Stage")}
                    >
                      <IconPlus size={12} className="pointer-coarse:h-[15px] pointer-coarse:w-[15px]" />
                    </button>
                  )}
                  {side === "unstaged" && onDiscard && row.entry.xy !== "??" && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => onDiscard(row)}
                      className="rounded p-1 text-muted hover:bg-danger/10 hover:text-danger disabled:opacity-40 pointer-coarse:p-1.5"
                      aria-label={`${t("丢弃改动", "Discard changes")} ${row.entry.path}`}
                      title={t("丢弃改动", "Discard changes")}
                    >
                      <IconTrash size={12} className="pointer-coarse:h-[15px] pointer-coarse:w-[15px]" />
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
