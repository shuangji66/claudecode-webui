import { useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { createPortal } from "react-dom";
import { useT } from "../../lib/i18n";
import { refPills, type RefPill } from "../../lib/workspace";
import { edgePath, graphWidth, laneX, layoutGraph, LANE_COLORS, type GraphLayoutRow } from "../../lib/gitGraph";
import { placePreview, type PreviewPlacement } from "../../lib/previewPlacement";
import { PORTAL_ATTR } from "../common/Menu";
import type { GitLogEntry } from "../../transport/types";
import { IconCheck, IconGitCommit } from "../common/Icons";

/**
 * 历史行的最小高度（像素）与泳道几何。
 *
 * 泳道的纵向坐标是「这一行的 0 / 0.5 / 1」，所以**每行的 SVG height 必须等于这一行
 * 按钮最终渲染出来的 height**。行高不是常量：ref 胶囊多到一行装不下时会折行，
 * 行就跟着长高。两件事靠同一个机制保证——
 *
 * 1. 行按钮的高度由**内容**决定（`minHeight` 只兜底一个下限）；
 * 2. SVG **绝对定位**、按 `ResizeObserver` 实测出来的行高画。
 *
 * 第 2 条是关键：SVG 若留在 flex 流里，它的 height 会反过来撑高行，实测值又变、
 * 又撑高……量出来永远对不上（表现为线接不上或越滚越高）。绝对定位把它从布局里摘出去，
 * 循环就断了。`layoutGraph` 只输出泳道与线段、不碰高度，前缀稳定性不受影响。
 */
const HISTORY_ROW_HEIGHT = 36;
/** 一列最多画多少条泳道：再多的分支挤在一起已经不可读，宁可让列宽收住。 */
const HISTORY_MAX_LANES = 10;

/**
 * 泳道配色（`styles.css` 的 `--c-lane-0..4`）。
 *
 * 必须是字面量类名组成的数组：Tailwind 只扫描源码里的完整 token，拼出来的
 * `stroke-lane-${n}` 一个都生成不出来，界面上就是一张灰线。
 */
const LANE_STROKE = ["stroke-lane-0", "stroke-lane-1", "stroke-lane-2", "stroke-lane-3", "stroke-lane-4"] as const;
const LANE_FILL = ["fill-lane-0", "fill-lane-1", "fill-lane-2", "fill-lane-3", "fill-lane-4"] as const;

const laneTone = (colorIndex: number) => ((colorIndex % LANE_COLORS) + LANE_COLORS) % LANE_COLORS;

/**
 * ref 胶囊：一律主题色，名字**永远完整**。
 *
 * 三件事都不能改回去：
 * - **不参与收缩**（`shrink-0`）。以前它和标题都是默认的 `flex-shrink:1`，标题一长，
 *   空间就从两边按比例同时收——`master` 被压成 `mas…`。现在收缩全部交给标题
 *   （行里那个 `flex-1` + `truncate`），胶囊一个字母都不让。
 * - **放不下就折行，不截断**（`whitespace-nowrap` + 外层 `flex-wrap`）：整行占满之前
 *   每颗都完整；真的挤到下一行，行高跟着长（见 `HISTORY_ROW_HEIGHT` 那段说明）。
 *   唯一的例外是**单个名字比整行还宽**（`origin/…-2026` 这种几十字符的分支）：
 *   `max-w-full` 把它收到行宽、内部 `truncate` 兜底，否则整行横向溢出、把滚动条挤出来。
 *   那种名字的完整写法在悬停预览卡里。
 * - **不分档配色**：本地 / 远程 / 标签 / 当前分支全用主题色，当前那颗靠前面的对勾
 *   区分。灰阶四档在浅色下几乎看不出边界，还像是四种不同的语义。
 *
 * `wide` 只给悬停卡片用：卡片把宽度上限放到 `100vw`，行里被 `max-w-full` 收掉的
 * 那颗超长名字到这里才真的完整。卡片自身的 left/width 已按视口算过，不会溢出去。
 */
function RefBadge({ pill, wide = false }: { pill: RefPill; wide?: boolean }) {
  return (
    <span
      className={`flex shrink-0 items-center gap-0.5 whitespace-nowrap rounded-full bg-brand/12 px-1.5 text-[9.5px] leading-[14px] text-brand pointer-coarse:px-2 pointer-coarse:text-[11px] pointer-coarse:leading-[17px] ${
        wide ? "max-w-[100vw]" : "max-w-full"
      }`}
    >
      {pill.current && <IconCheck size={9} className="shrink-0 pointer-coarse:h-3 pointer-coarse:w-3" />}
      <span className="min-w-0 truncate">{pill.name}</span>
    </span>
  );
}

interface HistoryListProps {
  entries: GitLogEntry[];
  loading: boolean;
  hasMore: boolean;
  error: string;
  /** 远程分支名字集合：判 `%D` 里的名字是远程还是本地（不能按斜杠猜）。 */
  remotes: ReadonlySet<string>;
  onLoadMore: () => void;
  onOpen: (entry: GitLogEntry) => void;
}

/** 悬浮预览卡的宽度与高度估算（高度只用来决定会不会溢出视口，内容多了在卡内滚动）。 */
const PREVIEW_WIDTH = 300;
const PREVIEW_HEIGHT = 150;
/** 悬停多久才弹卡片：划过列表时不该一路闪卡片（与左侧栏的概览同一个节奏）。 */
const PREVIEW_DELAY_MS = 220;

/**
 * 历史行的悬浮预览：一次提交的身份信息。
 *
 * 为什么不用原生 `title`：它会弹在鼠标正下方、压住下面几条提交，字数也被浏览器
 * 截成一行多；而这里要同时显示**完整的分支名**（行上两颗以上时只能截断）、
 * 完整 hash、作者与精确时间。所以做成一张贴在行侧边的小卡片。
 *
 * 定位走 `lib/previewPlacement.placePreview`（优先放右边、放不下翻到左边）：
 * 列表一行挨一行，往下弹等于盖住下一条提交。
 */
function CommitHoverPreview({ anchor, entry, pills }: { anchor: HTMLElement; entry: GitLogEntry; pills: RefPill[] }) {
  const t = useT();
  const [pos, setPos] = useState<PreviewPlacement | null>(null);

  // 面板宽度变了要重新算落点（右侧栏可拖动）；**滚轮不跟随**：列表一滚就直接收卡片
  // （见 `HistoryList` 里那条 scroll 监听），与左侧栏概览的口径一致——滚到别的行上时
  // 卡片还停在原地，比没有卡片更让人困惑。
  useLayoutEffect(() => {
    const update = () => {
      setPos(
        placePreview(anchor.getBoundingClientRect(), PREVIEW_WIDTH, PREVIEW_HEIGHT, {
          width: window.innerWidth,
          height: window.innerHeight,
        }),
      );
    };
    update();
    window.addEventListener("resize", update);
    return () => window.removeEventListener("resize", update);
  }, [anchor]);

  if (!pos) return null;
  return createPortal(
    <div
      role="tooltip"
      {...{ [PORTAL_ATTR]: "" }}
      style={{ left: pos.left, top: pos.top, width: pos.width, maxHeight: pos.maxHeight }}
      className="thin-scroll pointer-events-none fixed z-[70] overflow-y-auto rounded-xl border border-line bg-canvas p-2.5 shadow-soft"
    >
      <p className="break-words text-[12px] font-medium leading-snug text-ink pointer-coarse:text-[13px]">
        {entry.subject || t("（无提交信息）", "(no subject)")}
      </p>
      {pills.length > 0 && (
        <div className="mt-1.5 flex flex-wrap items-center gap-1">
          {/* 卡片是行上截断的兜底：行里只有「单个名字比整行还宽」那一颗会被
              `max-w-full` 收掉，所以卡片的宽度上限要给得比行宽更宽——`100vw` 撑到
              视口（卡片自己已经按视口算过 left/width，不会溢出）。 */}
          {pills.map((pill) => (
            <RefBadge key={`${pill.kind}:${pill.name}`} pill={pill} wide />
          ))}
        </div>
      )}
      <p className="mt-1.5 flex flex-wrap items-center gap-x-1.5 text-[10.5px] text-faint pointer-coarse:text-[11.5px]">
        <span className="text-ink-2">{entry.author}</span>
        {/* 完整时间（含时区）：卡片存在的意义之一就是不看 `2026-12-06 11:5…` 猜是哪天。 */}
        <span className="font-mono text-[10px] pointer-coarse:text-[11px]">{entry.date}</span>
      </p>
      <p className="mt-1 break-all font-mono text-[10.5px] text-faint pointer-coarse:text-[11.5px]">{entry.hash_full || entry.hash}</p>
    </div>,
    document.body,
  );
}

interface HistoryRowProps {
  entry: GitLogEntry;
  row: GraphLayoutRow | undefined;
  tone: number;
  graphWidth: number;
  pills: RefPill[];
  /** 胶囊单独占一行（两颗以上）。 */
  stacked: boolean;
  onOpen: (entry: GitLogEntry) => void;
  onEnter: (event: ReactPointerEvent<HTMLButtonElement>, entry: GitLogEntry) => void;
  onLeave: () => void;
  onFocus: () => void;
}

/**
 * 一条提交行。**高度由内容决定**，SVG 按实测高度绝对定位画在左边。
 *
 * 为什么不能让 SVG 留在流里、用固定高度把行钉住：ref 胶囊一行装不下时要折行，
 * 一行 4 颗长标签在 300px 面板里会占两行，钉死高度就会把它们裁掉（那正是
 * 「标记要显示完整」要解决的）。所以反过来——内容占多高、行就多高，泳道图去适配它。
 *
 * `ResizeObserver` 量的是**外层按钮**的高度，SVG 绝对定位不参与那次测量，因此
 * 不会出现「SVG 高度撑高行高 → 实测变大 → 再撑高」的回环。
 */
function HistoryRow({ entry, row, tone, graphWidth, pills, stacked, onOpen, onEnter, onLeave, onFocus }: HistoryRowProps) {
  const t = useT();
  const ref = useRef<HTMLButtonElement | null>(null);
  const [height, setHeight] = useState(HISTORY_ROW_HEIGHT);

  useLayoutEffect(() => {
    const node = ref.current;
    if (!node) return;
    const measure = () => setHeight(node.getBoundingClientRect().height || HISTORY_ROW_HEIGHT);
    measure();
    if (typeof ResizeObserver !== "function") return;
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);

  return (
    <button
      ref={ref}
      type="button"
      onClick={() => onOpen(entry)}
      // 悬停预览替代原生 `title`：原生提示弹在鼠标正下方、会盖住下面几条提交，
      // 也装不下完整分支名与完整 hash。`aria-label` 给读屏与找不到卡片的场景兜底。
      aria-label={`${entry.hash} ${entry.subject || entry.hash}`}
      onPointerEnter={(e) => onEnter(e, entry)}
      onPointerLeave={onLeave}
      onFocus={onFocus}
      // `relative` 是 SVG 的定位基准；`minHeight` 只兜底一个下限（没有胶囊的行也
      // 不会比原来矮）；左侧 padding 让出泳道宽度。
      className="relative flex w-full items-center gap-1.5 py-1 pr-2.5 text-left hover:bg-black/[0.035] pointer-coarse:py-2"
      style={{ minHeight: HISTORY_ROW_HEIGHT, paddingLeft: graphWidth + 4 }}
    >
      <svg
        width={graphWidth}
        height={height}
        viewBox={`0 0 ${graphWidth} ${height}`}
        className="pointer-events-none absolute left-0 top-0"
        aria-hidden="true"
      >
        {row?.segments.map((segment, i) => (
          <path
            key={i}
            d={edgePath(segment, laneX, height)}
            fill="none"
            strokeWidth={1.5}
            className={LANE_STROKE[laneTone(segment.colorIndex)]}
          />
        ))}
        <circle cx={laneX(row?.lane ?? 0)} cy={height / 2} r={3} className={LANE_FILL[tone]} />
      </svg>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        {stacked && (
          // **折行不截断**：一行放得下就一行（那是最常见的形态），放不下就换行、
          // 行高自己长。胶囊是 `shrink-0`，一个字母都不会被压掉。
          <span className="flex min-w-0 flex-wrap items-center gap-1">
            {pills.map((pill) => (
              <RefBadge key={`${pill.kind}:${pill.name}`} pill={pill} />
            ))}
          </span>
        )}
        <span className="flex min-w-0 items-center gap-1">
          {!stacked && pills.map((pill) => <RefBadge key={`${pill.kind}:${pill.name}`} pill={pill} />)}
          {/* `flex-1` 不能省：胶囊是 `shrink-0`，标题必须是那个唯一让位的元素，
              否则整行溢出面板、把右边的滚动条挤出去。 */}
          <span className="min-w-0 flex-1 truncate text-[11.5px] leading-[15px] text-ink pointer-coarse:text-[12.5px] pointer-coarse:leading-[17px]">
            {entry.subject || t("（无提交信息）", "(no subject)")}
          </span>
        </span>
        <span className="flex min-w-0 items-center gap-1 text-[9.5px] leading-[13px] text-faint pointer-coarse:text-[11px] pointer-coarse:leading-[15px]">
          <span className="shrink-0 font-mono">{entry.hash}</span>
          <span className="shrink-0">·</span>
          <span className="truncate">{entry.author}</span>
          <span className="shrink-0">·</span>
          <span className="shrink-0">{entry.date.slice(0, 16)}</span>
        </span>
      </span>
    </button>
  );
}

/**
 * 历史列表：提交图泳道 + ref 胶囊 + 翻页。
 *
 * 泳道在**整个已加载前缀**上重算（`layoutGraph` 保证前缀稳定）：只算新来的一页，
 * 穿过这一页的线会从半空中开始。翻页到底时 `IntersectionObserver` 自动追加，
 * 同时保留一颗「加载更多」——没有观察者（jsdom / 老 WebView）时它是唯一入口。
 *
 * **行高由内容决定、每行不一定一样**（见 `HistoryRow`）：只有一颗 ref 胶囊时它与标题
 * 同行（36px 起），两颗以上时胶囊单独占一行，标签再多就折行、行继续长高。泳道 SVG 按
 * 每行实测高度画，拐弯全在行内完成，行与行之间是纯竖直的线，高矮不同的盒子相邻也接得上。
 */
export function HistoryList({ entries, loading, hasMore, error, remotes, onLoadMore, onOpen }: HistoryListProps) {
  const t = useT();
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  const hoverTimer = useRef<number | null>(null);
  const [hover, setHover] = useState<{ entry: GitLogEntry; anchor: HTMLElement } | null>(null);
  const rows = useMemo(
    () => layoutGraph(entries.map((entry) => ({ hashFull: entry.hash_full || entry.hash, parents: entry.parents ?? [] }))),
    [entries],
  );
  const lanes = Math.min(HISTORY_MAX_LANES, Math.max(1, ...rows.map((row) => row.laneCount)));
  const width = graphWidth(lanes);

  const cancelHover = () => {
    if (hoverTimer.current) {
      window.clearTimeout(hoverTimer.current);
      hoverTimer.current = null;
    }
  };

  /** 悬停 220ms 才弹卡片；触屏没有 hover，一律不弹。 */
  const armHover = (event: ReactPointerEvent<HTMLButtonElement>, entry: GitLogEntry) => {
    if (event.pointerType !== "mouse") return;
    cancelHover();
    const anchor = event.currentTarget;
    hoverTimer.current = window.setTimeout(() => setHover({ entry, anchor }), PREVIEW_DELAY_MS);
  };

  const endHover = () => {
    cancelHover();
    setHover(null);
  };

  // 列表滚动 / 换一页之后，卡片攥着的 anchor 可能已经挪位或脱离文档，直接收掉。
  // 卸载时也要收定时器：220ms 后对已卸载的组件 setState 会留下一个悬空闭包。
  useEffect(() => {
    if (!hover) return;
    const close = () => setHover(null);
    window.addEventListener("scroll", close, true);
    return () => window.removeEventListener("scroll", close, true);
  }, [hover]);
  useEffect(() => () => cancelHover(), []);
  useEffect(() => {
    cancelHover();
    setHover(null);
  }, [entries]);

  // 滚到底自动翻页。`entries.length` 进依赖是为了「一页还没把屏幕填满」时重新挂观察者
  // ——哨兵一直在视口里，不重挂就不会再触发；`loading` 期间不挂，避免同一次追加发两遍。
  useEffect(() => {
    if (!hasMore || loading) return;
    const node = sentinelRef.current;
    if (!node || typeof IntersectionObserver !== "function") return;
    const observer = new IntersectionObserver(
      (list) => {
        if (list.some((item) => item.isIntersecting)) onLoadMore();
      },
      { rootMargin: "160px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [hasMore, loading, entries.length, onLoadMore]);

  if (loading && entries.length === 0) {
    return <p className="px-3 py-3 text-[11.5px] text-faint">{t("读取提交历史…", "Loading history…")}</p>;
  }
  if (error && entries.length === 0) {
    return <p className="px-3 py-3 text-[11px] leading-relaxed text-danger">{error}</p>;
  }
  if (entries.length === 0) {
    return (
      <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
        <IconGitCommit size={22} className="text-faint" />
        <p className="text-[11.5px] text-muted">{t("还没有提交。", "No commits yet.")}</p>
      </div>
    );
  }
  return (
    <div className="py-1">
      {entries.map((entry, index) => {
        const row = rows[index];
        const tone = laneTone(row?.colorIndex ?? 0);
        const pills = entry.refs ? refPills(entry.refs, remotes) : [];
        // 两颗以上就把胶囊单独摆一行：和标题挤在同一行时，标题一长就会把胶囊压成
        // `mas…`——「标记要显示完整」正是要解决这个。
        const stacked = pills.length >= 2;
        return (
          <HistoryRow
            key={entry.hash_full || entry.hash}
            entry={entry}
            row={row}
            tone={tone}
            graphWidth={width}
            pills={pills}
            stacked={stacked}
            onOpen={onOpen}
            onEnter={armHover}
            onLeave={endHover}
            onFocus={() => setHover(null)}
          />
        );
      })}
      {hover && <CommitHoverPreview anchor={hover.anchor} entry={hover.entry} pills={refPills(hover.entry.refs, remotes)} />}
      {error && (
        <p className="px-3 py-2 text-[10.5px] leading-relaxed text-danger">{error}</p>
      )}
      {hasMore && (
        <div ref={sentinelRef} className="flex justify-center px-3 py-2">
          <button
            type="button"
            onClick={onLoadMore}
            disabled={loading}
            className="rounded-md border border-line-strong px-2.5 py-1 text-[11px] text-ink hover:bg-panel-strong disabled:opacity-40"
          >
            {loading ? t("加载中…", "Loading…") : t("加载更多", "Load more")}
          </button>
        </div>
      )}
    </div>
  );
}
