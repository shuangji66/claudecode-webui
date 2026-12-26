import { useMemo, useState } from "react";
import { parseDiffFiles, type DiffFile, type DiffLine } from "../../lib/workspace";
import { useT } from "../../lib/i18n";
import { FileIcon } from "../common/FileIcon";
import { IconChevronRight } from "../common/Icons";

const MAX_FILE_LINES = 3000;
const TEST_OR_DOC_RE =
  /(^|\/)(?:__tests__|tests?|specs?)(?:\/|$)|\.(?:test|spec)\.[^/]+$|_test\.go$|(^|\/)(?:docs?)(?:\/|$)|\.(?:md|markdown)$/i;

const EXPAND_BUDGET = 2000;

function defaultExpanded(files: readonly DiffFile[]): Set<number> {
  const out = new Set<number>();
  let used = 0;
  files.forEach((f, i) => {
    if (f.lines.length === 0) return;
    if (TEST_OR_DOC_RE.test(f.path)) return;
    if (out.size === 0 || used + f.lines.length <= EXPAND_BUDGET) {
      out.add(i);
      used += f.lines.length;
    }
  });
  return out;
}

function LineCounts({ added, removed }: { added: number; removed: number }) {
  return (
    <span className="flex shrink-0 items-center gap-1 font-mono text-[10.5px]">
      {added > 0 && <span className="text-ok">+{added}</span>}
      {removed > 0 && <span className="text-danger">−{removed}</span>}
    </span>
  );
}

function DiffBody({
  lines,
  wrap,
  path,
  onCommentLine,
  onQuoteSelection,
}: {
  lines: readonly DiffLine[];
  wrap: boolean;
  path: string;
  onCommentLine?: (info: { path: string; side: "RIGHT" | "LEFT"; line: number; endLine: number; text: string }) => void;
  onQuoteSelection?: (text: string) => void;
}) {
  const t = useT();
  // anchor/range 必须连同所在侧 side 一起记：左旧侧第 10 行 anchor、右新侧第 20 行 Shift 点击时，
  // 若只比数字会跨 LEFT/RIGHT 混算区间，最后以点击按钮一侧的 side 提交到错误行号。
  const [anchor, setAnchor] = useState<{ line: number; side: "RIGHT" | "LEFT" } | null>(null);
  const [range, setRange] = useState<{ start: number; end: number; side: "RIGHT" | "LEFT" } | null>(null);
  const shown = lines.slice(0, MAX_FILE_LINES);
  const codeWrap = wrap ? "whitespace-pre-wrap [overflow-wrap:anywhere]" : "whitespace-pre";
  if (shown.length === 0) {
    return (
      <p className="px-3 py-3 text-[11.5px] text-faint">
        {t("没有文本差异（可能是二进制文件）。", "No textual diff (possibly binary).")}
      </p>
    );
  }
  return (
    <>
      <div
        className={`py-1 font-mono text-[11px] leading-[1.55] ${wrap ? "" : "min-w-max"}`}
        data-testid="pr-diff-body"
      >
        {shown.map((line, i) => {
          if (line.kind === "hunk") {
            return (
              <div key={i} className={`${codeWrap} bg-brand/[0.07] px-2 py-0.5 text-[10.5px] text-brand`}>
                {line.text}
              </div>
            );
          }
          if (line.kind === "meta") {
            // diff --git 头已在文件标题展示，正文里折叠掉重复路径头；保留二进制等说明。
            if (line.text.startsWith("diff --git ")) return null;
            return (
              <div key={i} className={`${codeWrap} px-2 py-0.5 text-[10px] text-faint`}>
                {line.text}
              </div>
            );
          }
          const add = line.kind === "add";
          const del = line.kind === "del";
          const side: "RIGHT" | "LEFT" = del ? "LEFT" : "RIGHT";
          const lineNo = (del ? line.oldNo : line.newNo) ?? 0;
          const inRange = Boolean(range && range.side === side && lineNo >= range.start && lineNo <= range.end);
          return (
            <div
              key={i}
              className={`group/line flex ${inRange ? "bg-brand/[0.12]" : add ? "bg-emerald-500/[0.09]" : del ? "bg-rose-500/[0.09]" : ""}`}
              onClick={(e) => {
                if (lineNo <= 0 || (!onCommentLine && !onQuoteSelection)) return;
                if (e.shiftKey && anchor !== null && anchor.side === side) {
                  setRange({ start: Math.min(anchor.line, lineNo), end: Math.max(anchor.line, lineNo), side });
                } else {
                  // 跨侧 Shift：重置为当前点击单行，不生成跨侧区间。
                  setAnchor({ line: lineNo, side });
                  setRange({ start: lineNo, end: lineNo, side });
                }
              }}
            >
              {onCommentLine && lineNo > 0 && (
                <button
                  type="button"
                  aria-label={`Comment on ${path}:${lineNo} ${line.text.slice(0, 24)}`}
                  title={t("在此行写行内评论（Shift+点击可选多行）", "Add an inline review comment here")}
                  onClick={(e) => {
                    e.stopPropagation();
                    const sel = range && range.side === side && range.end > range.start
                      ? range
                      : { start: lineNo, end: lineNo, side };
                    const text = shown
                      .filter((l) => l.kind !== "hunk" && l.kind !== "meta" && (l.kind === "del" ? "LEFT" : "RIGHT") === sel.side)
                      .map((l) => ({ l, no: l.kind === "del" ? l.oldNo ?? 0 : l.newNo ?? 0 }))
                      .filter(({ no }) => no >= sel.start && no <= sel.end)
                      .map(({ l }) => l.text)
                      .join("\n");
                    onCommentLine({
                      path,
                      side,
                      line: sel.end,
                      endLine: sel.start,
                      text: text || line.text,
                    });
                  }}
                  className="w-5 shrink-0 select-none self-stretch text-center font-sans text-[12px] leading-none text-brand opacity-0 transition group-hover/line:opacity-100 hover:bg-brand/15 focus-visible:opacity-100"
                >
                  +
                </button>
              )}
              <span className="w-9 shrink-0 select-none pr-1.5 text-right text-[9.5px] text-faint">
                {line.oldNo ?? ""}
              </span>
              <span className="w-9 shrink-0 select-none pr-1.5 text-right text-[9.5px] text-faint">
                {line.newNo ?? ""}
              </span>
              <span
                className={`w-3 shrink-0 select-none text-center ${add ? "text-ok" : del ? "text-danger" : "text-faint"}`}
              >
                {add ? "+" : del ? "−" : " "}
              </span>
              <span className={`${codeWrap} pr-3 text-ink-2 ${wrap ? "min-w-0 flex-1" : ""}`}>
                {line.text || " "}
              </span>
              {onQuoteSelection && lineNo > 0 && (
                <button
                  type="button"
                  title={t("引用选中的代码行到对话", "Quote selected lines to chat")}
                  onClick={(e) => {
                    e.stopPropagation();
                    const sel = range && range.side === side && range.end > range.start
                      ? range
                      : { start: lineNo, end: lineNo, side };
                    const text = shown
                      .filter((l) => l.kind !== "hunk" && l.kind !== "meta" && (l.kind === "del" ? "LEFT" : "RIGHT") === sel.side)
                      .map((l) => ({ l, no: l.kind === "del" ? l.oldNo ?? 0 : l.newNo ?? 0 }))
                      .filter(({ no }) => no >= sel.start && no <= sel.end)
                      .map(({ l }) => l.text)
                      .join("\n");
                    onQuoteSelection(
                      `代码引用（${path}:${sel.start}-${sel.end}）：\n\`\`\`\n${text || line.text}\n\`\`\``,
                    );
                    setRange(null);
                    setAnchor(null);
                  }}
                  className={`shrink-0 px-1.5 font-sans text-[10px] text-brand hover:underline ${inRange ? "" : "opacity-0 group-hover/line:opacity-100 focus-visible:opacity-100"}`}
                >
                  {t("引用", "Quote")}
                </button>
              )}
            </div>
          );
        })}
      </div>
      {lines.length > MAX_FILE_LINES && (
        <p className="px-3 py-2 text-[10.5px] text-warn">
          {t(`单文件差异过大，仅显示前 ${MAX_FILE_LINES} 行。`, `Large file diff; showing first ${MAX_FILE_LINES} lines.`)}
        </p>
      )}
    </>
  );
}

export function PRDiffView({
  diff,
  wrap,
  onCommentLine,
  onQuoteSelection,
}: {
  diff: string;
  wrap: boolean;
  onCommentLine?: (info: { path: string; side: "RIGHT" | "LEFT"; line: number; endLine: number; text: string }) => void;
  onQuoteSelection?: (text: string) => void;
}) {
  const t = useT();
  const files = useMemo(() => parseDiffFiles(diff), [diff]);
  const [expanded, setExpanded] = useState<Set<number>>(() => defaultExpanded(files));
  const [hideTests, setHideTests] = useState(false);

  const visible = useMemo(
    () => files.map((f, i) => ({ f, i })).filter(({ f }) => !hideTests || !TEST_OR_DOC_RE.test(f.path)),
    [files, hideTests],
  );

  if (files.length === 0) {
    return (
      <p className="px-4 py-8 text-center text-[12px] text-muted">
        {t("没有代码差异（可能只有二进制改动或空提交）。", "No code changes (binary-only or empty).")}
      </p>
    );
  }

  const allOpen = visible.length > 0 && visible.every(({ i }) => expanded.has(i));

  return (
    <div className="flex flex-col">
      <div className="sticky top-0 z-10 flex items-center gap-2 border-b border-line bg-canvas/95 px-2.5 py-1.5 backdrop-blur">
        <span className="text-[11px] text-muted">
          {t(`${visible.length} 个文件`, `${visible.length} files`)}
        </span>
        <button
          type="button"
          onClick={() =>
            setExpanded(allOpen ? new Set() : new Set(visible.map(({ i }) => i)))
          }
          className="rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-black/5 hover:text-ink"
        >
          {allOpen ? t("全部收起", "Collapse all") : t("全部展开", "Expand all")}
        </button>
        <label className="ml-auto flex cursor-pointer items-center gap-1 text-[11px] text-muted">
          <input
            type="checkbox"
            checked={hideTests}
            onChange={(e) => setHideTests(e.target.checked)}
            className="h-3 w-3"
          />
          {t("隐藏测试与文档", "Hide tests & docs")}
        </label>
      </div>
      <div>
        {visible.map(({ f, i }) => {
          const open = expanded.has(i);
          return (
            <section key={`${f.path}:${i}`} className="border-b border-line last:border-b-0">
              <button
                type="button"
                aria-expanded={open}
                onClick={() =>
                  setExpanded((cur) => {
                    const next = new Set(cur);
                    if (next.has(i)) next.delete(i);
                    else next.add(i);
                    return next;
                  })
                }
                className="sticky top-[30px] z-[1] flex w-full items-center gap-1.5 border-b border-line/60 bg-panel px-2.5 py-1.5 text-left hover:bg-panel-strong/70"
              >
                <IconChevronRight
                  size={13}
                  className={`shrink-0 text-muted transition-transform ${open ? "rotate-90" : ""}`}
                />
                <FileIcon name={f.path || "file"} size={13} className="shrink-0" />
                <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-ink" title={f.path}>
                  {f.oldPath && f.tag === "renamed" ? `${f.oldPath} → ${f.path}` : f.path || t("（未知文件）", "(unknown)")}
                </span>
                {f.tag && (
                  <span className="shrink-0 rounded bg-panel-strong px-1.5 py-0.5 text-[9.5px] text-muted">
                    {f.tag === "added"
                      ? t("新增", "added")
                      : f.tag === "deleted"
                        ? t("删除", "deleted")
                        : f.tag === "renamed"
                          ? t("改名", "renamed")
                          : t("二进制", "binary")}
                  </span>
                )}
                <LineCounts added={f.added} removed={f.removed} />
              </button>
              {open && (
                <DiffBody
                  lines={f.lines}
                  wrap={wrap}
                  path={f.path}
                  onCommentLine={onCommentLine}
                  onQuoteSelection={onQuoteSelection}
                />
              )}
            </section>
          );
        })}
      </div>
    </div>
  );
}
