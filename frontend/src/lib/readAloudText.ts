// 朗读文本清洗与切段（纯函数，只供浏览器 `speechSynthesis` 使用）。
//
// 借鉴 DSH `read-aloud` 的思路，但不引 mdast（前端保持零 Markdown 解析依赖）：
// 块级复用 `components/common/Markdown` 的 `parseBlocks`，行内按与 `renderInline`
// 同一套正则优先级处理，保证「屏幕上怎么显示，就怎么念」。
import { parseBlocks } from "../components/common/Markdown";

/** 与 Markdown.tsx 的 INLINE_RE 同一份规则（每次新建，避免全局 lastIndex 串扰）。 */
const INLINE_RE =
  /(`[^`]+`)|(!\[[^\]\n]*\]\([^)\s]+\))|(\[[^\]\n]+\]\([^)\s]+\))|(\*\*[^*\n]+\*\*)|(__[^_\n]+__)|(~~[^~\n]+~~)|((?<![\w*])\*[^*\n]+\*(?![\w*]))|((?<![\w_])_[^_\n]+_(?![\w_]))/g;

/** ≤20 字符的行内公式保留原文；块公式与更长的行内公式删掉（念 LaTeX 是噪音）。 */
const FORMULA = /(?<!\\)\$\$[\s\S]+?\$\$|(?<!\\)\$(?!\s)([^$\n]+?)(?<!\s)\$(?!\d)/g;
const INLINE_MATH_LIMIT = 20;
const ESCAPABLE = /[!-/:-@[-`{-~]/g;
const PUNCT_ESCAPE = /\\([!-/:-@[-`{-~])/g;
const HTML_RE = /<\/?[A-Za-z][^>\n]*>|<!--[\s\S]*?-->/g;

function stripFormulasOutsideCode(s: string): string {
  // 先保护行内代码区间，公式识别不碰 `` ` `` 里的美元符号。
  const parts = s.split(/(`+[^`]*`+)/g);
  return parts
    .map((part, i) => {
      if (i % 2 === 1) return part;
      return part.replace(FORMULA, (_all, inline: string | undefined) => {
        if (inline === undefined || inline.length > INLINE_MATH_LIMIT) return " ";
        return inline.replace(ESCAPABLE, "\\$&");
      });
    })
    .join("");
}

/** 行内 Markdown → 朗读文本：保留链接文字与行内代码，剔除图片、HTML 与强调符号。 */
export function inlineSpeechText(s: string): string {
  let out = "";
  const cleaned = stripFormulasOutsideCode(s);
  const re = new RegExp(INLINE_RE.source, "g");
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(cleaned)) !== null) {
    if (m.index > last) out += cleaned.slice(last, m.index);
    const token = m[0];
    if (m[1]) out += token.slice(1, -1);
    else if (m[2]) out += ""; // 图片：不念 alt
    else if (m[3]) {
      const link = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(token);
      out += link ? inlineSpeechText(link[1]) : "";
    } else if (m[4] || m[5] || m[6]) out += inlineSpeechText(token.slice(2, -2));
    else out += inlineSpeechText(token.slice(1, -1));
    last = m.index + token.length;
  }
  if (last < cleaned.length) out += cleaned.slice(last);
  return out
    .replace(PUNCT_ESCAPE, "$1")
    .replace(HTML_RE, " ")
    .replace(/\s*\n\s*/g, " ")
    .replace(/[ \t]{2,}/g, " ")
    .trim();
}

/**
 * Markdown 回复 → 朗读纯文本。
 *
 * - 保留：段落、标题、引用、列表项、链接文字、行内代码、加粗/斜体/删除线文字；
 * - 剔除：代码块、表格、图片、分割线、HTML 标签、块公式与长行内公式；
 * - 未闭合的围栏与 `parseBlocks` 一致视为代码块整段剔除，不把代码念出来。
 */
export function speechText(markdown: string): string {
  const lines: string[] = [];
  for (const block of parseBlocks(markdown)) {
    switch (block.type) {
      case "para":
      case "heading": {
        const text = inlineSpeechText(block.text);
        if (text) lines.push(text);
        break;
      }
      case "quote": {
        // 引用是多行的：逐行洗，避免跨行粘连。
        const text = block.text.split("\n").map(inlineSpeechText).filter(Boolean).join("，");
        if (text) lines.push(text);
        break;
      }
      case "list": {
        for (const item of block.items) {
          const text = inlineSpeechText(item.text);
          if (text) lines.push(text);
        }
        break;
      }
      default:
        // code / table / hr / findings 都不读。
        break;
    }
  }
  return lines.join("\n").replace(/\n{3,}/g, "\n\n").trim();
}

const STRONG_MARKS = "。！？；.!?;\n";
const WEAK_MARKS = "，,";
/** 单段最长 UTF-16 code units（浏览器 utterance 过长会被静默截断，给足余量）。 */
const SEGMENT_MAX_CHARS = 280;
const UNIT_CAP = 100;
const READABLE = /[\p{L}\p{N}]/u;
const IDEOGRAPHIC = /[\u2E80-\u9FFF\uAC00-\uD7AF\uF900-\uFAFF\u{20000}-\u{3FFFF}]/u;

function pauses(mark: string, next: string | undefined): boolean {
  if (!STRONG_MARKS.includes(mark) && !WEAK_MARKS.includes(mark)) return false;
  // `3.14` / `a,b` 这种后紧跟 ASCII 字母数字的英文标点不当停顿。
  return mark === "\n" || mark.charCodeAt(0) > 0x7f || next === undefined || !/[A-Za-z0-9]/.test(next);
}

/** 估算朗读时长（ms）：汉字/假名/谚文/数字 200，其他字母 70，句末 +300，逗号 +150。 */
export function speechEstimateMs(text: string): number {
  const chars = Array.from(text);
  return chars.reduce((total, char, i) => {
    const next = chars[i + 1];
    if (READABLE.test(char)) return total + (IDEOGRAPHIC.test(char) || /\p{N}/u.test(char) ? 200 : 70);
    if (char === "、" || char === "：") return total + 150;
    if (!pauses(char, next)) return total;
    return total + (STRONG_MARKS.includes(char) ? 300 : 150);
  }, 0);
}

interface Unit {
  start: number;
  end: number;
  ms: number;
  tail: "strong" | "weak" | "hard";
  readable: boolean;
}

function clauses(text: string): { start: number; end: number }[] {
  const out: { start: number; end: number }[] = [];
  const chars = Array.from(text);
  let start = 0;
  let offset = 0;
  for (const [index, char] of chars.entries()) {
    offset += char.length;
    if (!pauses(char, chars[index + 1])) continue;
    out.push({ start, end: offset });
    start = offset;
  }
  if (start < text.length) out.push({ start, end: text.length });
  return out;
}

function capped(text: string, clause: { start: number; end: number }, cap: number): { start: number; end: number }[] {
  const out: { start: number; end: number }[] = [];
  let start = clause.start;
  while (clause.end - start > cap) {
    let end = start + cap;
    const space = text.lastIndexOf(" ", end - 1);
    if (space > start) end = space + 1;
    else if (end - 1 > start && (text.charCodeAt(end) & 0xfc00) === 0xdc00) end -= 1;
    out.push({ start, end });
    start = end;
  }
  out.push({ start, end: clause.end });
  return out;
}

/**
 * 把朗读文本切成适合逐段交给 `speechSynthesis.speak` 的片段：
 * 目标约 15 秒一段、上限 280 字符；优先在句末切，其次逗号/空格，过长硬切避开代理对。
 */
export function segmentSpeech(text: string, targetMs = 15_000, maxCharacters = SEGMENT_MAX_CHARS): string[] {
  const cap = Math.min(UNIT_CAP, maxCharacters);
  const units: Unit[] = clauses(text)
    .flatMap((clause) => capped(text, clause, cap))
    .map((r) => {
      const slice = text.slice(r.start, r.end);
      const last = slice.slice(-1);
      return {
        ...r,
        ms: speechEstimateMs(slice),
        tail: STRONG_MARKS.includes(last) ? "strong" : WEAK_MARKS.includes(last) || last === " " ? "weak" : "hard",
        readable: READABLE.test(slice),
      };
    });

  let later = false;
  const readableAfter = units
    .toReversed()
    .map((u) => {
      const after = later;
      later ||= u.readable;
      return after;
    })
    .reverse();

  const ranges: { start: number; end: number }[] = [];
  let start = 0;
  let end = 0;
  let ms = 0;
  let spent = 0;
  let readable = false;
  const total = units.reduce((sum, u) => sum + u.ms, 0);

  for (const [i, u] of units.entries()) {
    spent += u.ms;
    if (!readable && !u.readable) {
      start = u.end;
      continue;
    }
    readable = true;
    ms += u.ms;
    if (u.readable) end = u.end;
    const next = units[i + 1];
    if (next === undefined || !readableAfter[i]) continue;
    const full = next.end - start > maxCharacters;
    const due =
      ms >= targetMs &&
      total - spent > targetMs / 2 &&
      (u.tail === "strong" || ms >= targetMs * (u.tail === "weak" ? 1.5 : 2));
    if (!full && !due) continue;
    ranges.push({ start, end: u.end });
    start = u.end;
    ms = 0;
    readable = false;
  }
  if (readable) ranges.push({ start, end });

  return ranges.map((r) => text.slice(r.start, r.end).trim()).filter((s) => READABLE.test(s));
}
