import { useMemo } from "react";
import { useT } from "../../lib/i18n";
import { diffStat, parseUnifiedDiff, type DiffLine } from "../../lib/workspace";
import { FileIcon } from "../common/FileIcon";
import { IconChevronLeft } from "../common/Icons";
import { WrapToggle } from "../common/WrapToggle";
import { LineCounts } from "./GitShared";

const MAX_DIFF_LINES = 4000;

interface DiffBodyProps {
  /** 已经解析好的行（提交按文件切段后不必再拼回文本重解析一遍）。 */
  lines: readonly DiffLine[];
  busy: boolean;
  /** 长行是否按面板宽度折行（默认开）。 */
  wrap: boolean;
}

/**
 * 差异正文：hunk 头 / meta / 增删行。
 *
 * 拆成独立组件是为了让「一处改动」与「提交里的一个文件」共用同一套行渲染——
 * 提交那一层按文件切段后，每个文件各渲染一份，样式必须完全一致。
 */
export function DiffBody({ lines, busy, wrap }: DiffBodyProps) {
  const t = useT();
  const shown = lines.slice(0, MAX_DIFF_LINES);
  // 折行：`whitespace-pre-wrap` 保住缩进、`[overflow-wrap:anywhere]` 让无空格的长串
  // （base64 / minified js / 长路径）也能断；容器不能再 `min-w-max`，否则整块按最长行
  // 撑开，横向滚动条一出现折行就失效了——那是「看起来开了却没生效」的来源。
  const codeWrap = wrap ? "whitespace-pre-wrap [overflow-wrap:anywhere]" : "whitespace-pre";

  if (shown.length === 0) {
    return <p className="px-3 py-3 text-[11.5px] text-faint">{t("没有文本差异（可能是二进制文件或改动已暂存）。", "No textual diff (binary file or already staged).")}</p>;
  }
  return (
    <>
      <div className={`py-1 font-mono text-[11px] leading-[1.55] pointer-coarse:text-[12px] pointer-coarse:leading-[1.6] ${wrap ? "" : "min-w-max"}`}>
        {shown.map((line, i) => {
          if (line.kind === "hunk") {
            return (
              <div key={i} className={`${codeWrap} bg-brand/[0.07] px-2 py-0.5 text-[10.5px] text-brand pointer-coarse:text-[11.5px]`}>
                {line.text}
              </div>
            );
          }
          if (line.kind === "meta") {
            return (
              <div key={i} className={`${codeWrap} px-2 py-0.5 text-[10px] text-faint pointer-coarse:text-[11px]`}>
                {line.text}
              </div>
            );
          }
          const add = line.kind === "add";
          const del = line.kind === "del";
          return (
            <div key={i} className={`flex ${add ? "bg-emerald-500/[0.09]" : del ? "bg-rose-500/[0.09]" : ""}`}>
              <span className="w-9 shrink-0 select-none pr-1.5 text-right text-[9.5px] text-faint pointer-coarse:w-11 pointer-coarse:text-[11px]">{line.oldNo ?? ""}</span>
              <span className="w-9 shrink-0 select-none pr-1.5 text-right text-[9.5px] text-faint pointer-coarse:w-11 pointer-coarse:text-[11px]">{line.newNo ?? ""}</span>
              <span className={`w-3 shrink-0 select-none text-center ${add ? "text-ok" : del ? "text-danger" : "text-faint"}`}>
                {add ? "+" : del ? "−" : " "}
              </span>
              <span className={`${codeWrap} pr-3 text-ink-2 ${wrap ? "min-w-0 flex-1" : ""}`}>{line.text || " "}</span>
            </div>
          );
        })}
      </div>
      {lines.length > MAX_DIFF_LINES && (
        <p className="px-3 py-2 text-[10.5px] text-warn">
          {t(`差异过大，仅显示前 ${MAX_DIFF_LINES} 行。`, `Diff too large; showing first ${MAX_DIFF_LINES} lines.`)}
        </p>
      )}
      {busy && <p className="px-3 py-1 text-[10px] text-faint">{t("正在更新…", "Updating…")}</p>}
    </>
  );
}

interface DiffViewProps {
  title: string;
  subtitle: string;
  text: string;
  busy: boolean;
  wrap: boolean;
  onToggleWrap: () => void;
  onBack: () => void;
}

/** 一处改动（工作区 / 索引侧的文件）的差异预览。 */
export function DiffView({ title, subtitle, text, busy, wrap, onToggleWrap, onBack }: DiffViewProps) {
  const t = useT();
  const lines = useMemo(() => parseUnifiedDiff(text), [text]);
  const stat = useMemo(() => diffStat(lines), [lines]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-start gap-1 border-b border-line px-2 py-1.5 pointer-coarse:py-2">
        <button
          type="button"
          onClick={onBack}
          className="mt-0.5 rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink pointer-coarse:p-1.5"
          aria-label={t("返回", "Back")}
          title={t("返回", "Back")}
        >
          <IconChevronLeft size={15} className="pointer-coarse:h-[17px] pointer-coarse:w-[17px]" />
        </button>
        <div className="min-w-0 flex-1">
          <p className="flex min-w-0 items-center gap-1.5 truncate text-[11.5px] font-medium text-ink pointer-coarse:text-[12.5px]" title={title}>
            <FileIcon name={title} size={13} className="shrink-0 pointer-coarse:h-[16px] pointer-coarse:w-[16px]" />
            <span className="truncate">{title}</span>
          </p>
          <p className="mt-0.5 flex items-center gap-1.5 truncate text-[9.5px] text-faint pointer-coarse:text-[11px]">
            <span className="truncate">{subtitle}</span>
            {lines.length > 0 && (
              <span className="shrink-0 font-mono">
                <LineCounts counts={{ additions: stat.added, deletions: stat.removed }} />
              </span>
            )}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <WrapToggle wrap={wrap} onToggle={onToggleWrap} />
        </div>
      </div>
      <div className="dsh-scroll min-h-0 flex-1 overflow-auto bg-canvas">
        <DiffBody lines={lines} busy={busy} wrap={wrap} />
      </div>
    </div>
  );
}
