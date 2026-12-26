import { lineCountParts, type GitTone } from "../../lib/workspace";
import type { GitLineCounts } from "../../transport/types";

export const TONE_TEXT: Record<GitTone, string> = {
  modified: "text-warn",
  added: "text-ok",
  deleted: "text-danger",
  untracked: "text-muted",
  renamed: "text-brand",
  copied: "text-brand",
  conflict: "text-danger",
};

/** 增删行数：绿色 `+N` / 红色 `−N` 各自一段，为 0 的一侧不渲染（不出 `−0`）。 */
export function LineCounts({ counts }: { counts: GitLineCounts | undefined }) {
  const parts = lineCountParts(counts);
  return (
    <>
      {parts.map((part, i) => (
        <span key={part.text} className={part.tone}>
          {i > 0 ? " " : ""}
          {part.text}
        </span>
      ))}
    </>
  );
}
