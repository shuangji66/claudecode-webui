import { useCallback, useEffect, useRef, useState } from "react";
import { useT } from "../../../lib/i18n";
import { apiFetch } from "../../../lib/runtime";
import { formatBytes } from "../../../lib/attachments";
import { askConfirm } from "../../common/SystemDialogs";
import { Button } from "../../common/Button";
import { IconAlert, IconClear, IconFile, IconImage, IconRefresh, IconSearch, IconTrash } from "../../common/Icons";
import { Section, SettingsPage } from "./Section";

/**
 * 「设置 → 附件」：附件目录里全部字节的列表、搜索、分页与删除。
 *
 * ## 为什么要有这一页
 *
 * 附件**不再自动清理**（理由见 `internal/attachstore` 的包注释：附件进了消息正文之后
 * 与转录同寿，30 天 TTL 会留下指向不存在路径的指令）。代价是磁盘只增不减，所以必须
 * 给用户一个能看见占用、能自己删的入口——**这一页就是那个入口**。
 *
 * 别把「自动清理」加回来当省事：那会重新引入上面那个矛盾。要清就由用户在这里清。
 *
 * ## 不做「关联对话」
 *
 * 后端索引里只有「哪条草稿键引用着它」（`Refs`），草稿键可能是会话 id，也可能是
 * `ws:<目录>`（新对话页还没落地时的键）。要显示成对话标题得反查 conversations.json，
 * 而那份记录会因为改名、归档、删除而漂移，显示出来的东西时对时不对，比不显示更糟。
 * 所以这一页只给名字、大小、时间——**这三样是索引里本来就有的，永远准**。
 *
 * ## 分页与搜索
 *
 * 都走后端（`GET /api/attachments/all`），不在前端拉全量：NAS 上的附件目录迟早会到
 * 几万条，一次拉全量既慢又占内存。搜索框按文件名做包含匹配（大小写不敏感），
 * 防抖 300ms——每敲一个字都发一次请求，在 NAS 上是白耗 I/O。
 */
interface AttachmentMeta {
  id: string;
  name: string;
  media_type: string;
  size: number;
  created: number;
  at: number;
}

interface AttachmentPage {
  items: AttachmentMeta[];
  total: number;
  offset: number;
  limit: number;
  total_bytes: number;
  total_count: number;
}

const PAGE_SIZE = 50;
const SEARCH_DEBOUNCE_MS = 300;

/** 按 unix ms 画成「2026-03-14 09:21」；时间戳为 0 时显示破折号（老索引可能没有）。 */
export function formatAttachmentTime(ms: number): string {
  if (!ms || ms <= 0) return "—";
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return "—";
  const pad = (n: number) => String(n).padStart(2, "0");
  return (
    `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ` +
    `${pad(d.getHours())}:${pad(d.getMinutes())}`
  );
}

/** 一页的总页数；0 条时也算 1 页（界面上显示「第 1 / 1 页」而不是「1 / 0」）。 */
export function attachmentPageCount(total: number, size: number): number {
  if (size <= 0) return 1;
  return Math.max(1, Math.ceil(total / size));
}

export function AttachmentsSettings() {
  const t = useT();
  const [page, setPage] = useState<AttachmentPage | null>(null);
  const [offset, setOffset] = useState(0);
  const [query, setQuery] = useState("");
  /** 真正发给后端的查询串（防抖之后的值）。 */
  const [applied, setApplied] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [deleting, setDeleting] = useState(false);
  /** 清理草稿附件（`/api/attachments/purge`）进行中。 */
  const [purging, setPurging] = useState(false);
  /** 清理完成的一句回执（「已清理 N 份」），显示在列表上方。 */
  const [notice, setNotice] = useState<string | null>(null);

  // 搜索防抖：敲字过程中不发请求，停手 300ms 才查一次。
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setApplied(query.trim());
      // 查询变了就回第一页：停在第 5 页再搜，搜出来可能只有一页，
      // 用户会以为「什么都没找到」。
      setOffset(0);
    }, SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [query]);

  /**
   * 拉一页。
   *
   * 用 `seq` 挡掉迟到的响应：慢盘上翻页时连点两下「下一页」，第一个请求可能后回来，
   * 把第二页的内容盖成第一页的——列表看起来「点了没反应」。
   */
  const seq = useRef(0);
  const load = useCallback(async () => {
    const mine = ++seq.current;
    setLoading(true);
    setError(null);
    try {
      const qs = new URLSearchParams({ offset: String(offset), limit: String(PAGE_SIZE) });
      if (applied) qs.set("q", applied);
      const res = await apiFetch<AttachmentPage>(`/api/attachments/all?${qs.toString()}`);
      if (mine !== seq.current) return;
      setPage(res);
      // 占用提醒**不在这里弹**：它由 `App` 在进前端时统一负责（见
      // `lib/attachmentUsage`）。设置页再弹一次，用户从首页点进来会看到同一条话
      // 弹两遍；而且这一页的 `load()` 会被翻页 / 搜索 / 删除后刷新反复调用。
      // 删除之后当前页可能空了（删光了这一页）：退回到有内容的那一页。
      // 判据是「这一页 0 条但总数 > 0」，不是「总数变了」——后者在正常翻页时也成立。
      if (res.total > 0 && res.items.length === 0 && offset >= res.total) {
        setOffset(Math.max(0, Math.floor((res.total - 1) / PAGE_SIZE) * PAGE_SIZE));
      }
    } catch (e) {
      if (mine !== seq.current) return;
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (mine === seq.current) setLoading(false);
    }
  }, [offset, applied]);

  useEffect(() => {
    void load();
  }, [load]);

  // 换页 / 换查询时清掉勾选：勾着的行已经不在视野里，留着「删除」按钮上的数字
  // 会与用户看到的对不上。
  useEffect(() => {
    setSelected(new Set());
  }, [offset, applied]);

  const items = page?.items ?? [];
  const allSelected = items.length > 0 && items.every((it) => selected.has(it.id));

  const toggle = (id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleAll = () => {
    setSelected((prev) => {
      if (items.every((it) => prev.has(it.id))) {
        const next = new Set(prev);
        for (const it of items) next.delete(it.id);
        return next;
      }
      return new Set([...prev, ...items.map((it) => it.id)]);
    });
  };

  /**
   * 清理草稿附件：删掉**没有任何草稿引用**的字节。
   *
   * 与 `remove` 的差别是判据由后端决定（`attachstore.DeleteOrphans`）：前端不需要
   * 知道哪些是孤儿。**有引用的一个都不动**——那是用户明天还想发的图，所以这条
   * 路径比勾选删除安全，确认文案也就不需要摆「无法撤销」那套吓人的话。
   */
  const purge = async () => {
    const ok = await askConfirm({
      title: t("清理草稿附件？", "Clean up draft attachments?"),
      message: t(
        "只删除没有任何草稿引用的字节：已经发出去、释放失败的，以及草稿被丢掉的。还挂在任何输入框里的附件不会被删。",
        "Only bytes no draft references any more are removed: files released after sending, and drafts that were discarded. Attachments still sitting in any composer are never touched.",
      ),
      confirmText: t("清理", "Clean up"),
    });
    if (!ok) return;
    setPurging(true);
    setError(null);
    try {
      const res = await apiFetch<{ removed?: number; bytes?: number }>("/api/attachments/purge", {
        method: "POST",
      });
      setNotice(
        res?.removed
          ? t(
              `已清理 ${res.removed} 份，释放 ${formatBytes(res.bytes ?? 0)}。`,
              `Removed ${res.removed} file(s), freed ${formatBytes(res.bytes ?? 0)}.`,
            )
          : t("没有可清理的附件。", "Nothing to clean up."),
      );
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPurging(false);
    }
  };

  const remove = async (ids: string[]) => {
    if (ids.length === 0) return;
    const ok = await askConfirm({
      title: t(`删除 ${ids.length} 份附件？`, `Delete ${ids.length} attachment(s)?`),
      message: t(
        "字节会被直接删掉，引用它们的草稿与历史对话里将取不回这些文件。此操作无法撤销。",
        "The bytes are removed for good; drafts and past conversations that reference them will no longer be able to load these files. This cannot be undone.",
      ),
      confirmText: t("删除", "Delete"),
      danger: true,
    });
    if (!ok) return;
    setDeleting(true);
    setError(null);
    try {
      await apiFetch("/api/attachments/delete", {
        method: "POST",
        body: JSON.stringify({ ids }),
      });
      setSelected(new Set());
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setDeleting(false);
    }
  };

  const totalPages = attachmentPageCount(page?.total ?? 0, PAGE_SIZE);
  const currentPage = Math.floor(offset / PAGE_SIZE) + 1;

  return (
    <SettingsPage
      title={t("附件", "Attachments")}
      desc={t(
        "上传的附件保存在这个目录，会被历史对话引用，可查看占用并手动清理。",
        "Uploaded attachments are kept in this folder and referenced by past conversations. Review usage and clean up here.",
      )}
    >
      <Section
        title={t("占用", "Usage")}
        desc={
          page
            ? t(
                `共 ${page.total_count} 份，合计 ${formatBytes(page.total_bytes)}`,
                `${page.total_count} file(s), ${formatBytes(page.total_bytes)} total`,
              )
            : undefined
        }
        // 「刷新」摆在「占用」这一块的标题行右端，而不是页头：它刷的正是这块的数字
        // 与下面的列表，贴在它管的东西旁边才说得通（页头是整页的）。
        // `secondary`（带边框）而不是 `ghost`：ghost 在深色主题下几乎融进背景。
        actions={
          <Button variant="secondary" size="sm" onClick={() => void load()} disabled={loading}>
            <IconRefresh size={14} />
            {t("刷新", "Refresh")}
          </Button>
        }
      >
        {/* 搜索 + 批量动作：贴在列表上方，与它管的那些行挨在一起。 */}
        <div className="mb-2 flex flex-wrap items-center gap-2">
          <label className="relative min-w-0 flex-1">
            <span className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint">
              <IconSearch size={13} />
            </span>
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t("按文件名搜索", "Search by file name")}
              aria-label={t("搜索附件", "Search attachments")}
              className="h-8 w-full rounded-lg border border-line bg-canvas pl-8 pr-2.5 text-[12px] text-ink outline-none placeholder:text-faint focus:border-brand/60"
            />
          </label>
          {selected.size > 0 && (
            <Button variant="danger" onClick={() => void remove([...selected])} disabled={deleting}>
              <IconTrash size={14} />
              {t(`删除 ${selected.size} 份`, `Delete ${selected.size}`)}
            </Button>
          )}
          {selected.size === 0 && (
            // 「清理草稿附件」：只删**没有任何草稿引用**的字节，所以永远安全。
            //
            // 与勾选删除的区别说清楚（放在 title 里）：这个按钮不需要用户先知道哪些是
            // 孤儿——那是实现细节。用户要知道的是「点了会不会删掉我还想发的东西」，
            // 答案是「不会」。
            <Button
              variant="ghost"
              onClick={() => void purge()}
              disabled={deleting || purging}
              title={t(
                "只清理没有任何草稿引用的字节（发出去之后释放失败的、草稿被丢掉的）。还挂在输入框里的附件不会被删。",
                "Only removes bytes that no draft references any more (released after sending, or drafts discarded). Attachments still sitting in a composer are never touched.",
              )}
            >
              <IconClear size={14} />
              {t("清理草稿附件", "Clean up drafts")}
            </Button>
          )}
        </div>

        {notice && (
          <p className="mb-2 text-[11.5px] text-muted" role="status">
            {notice}
          </p>
        )}

        {error && (
          <p className="mb-2 flex items-start gap-1.5 text-[11.5px] text-danger">
            <IconAlert size={13} className="mt-0.5 shrink-0" />
            <span className="min-w-0">{error}</span>
          </p>
        )}

        {items.length === 0 ? (
          <p className="rounded-lg border border-line bg-panel/40 px-3 py-6 text-center text-[11.5px] text-muted">
            {applied
              ? t("没有匹配的附件。", "No attachments match.")
              : t("这个目录里还没有附件。", "No attachments yet.")}
          </p>
        ) : (
          <div className="overflow-hidden rounded-lg border border-line">
            {/* 表头：勾选全选 + 三列标题。用 grid 而不是 table——行里要放按钮与
                截断的路径，table 的列宽算法在窄面板上会把名字挤成省略号。 */}
            <div className="flex items-center gap-2 border-b border-line bg-panel/50 px-2.5 py-1.5 text-[10.5px] text-faint">
              <input
                type="checkbox"
                checked={allSelected}
                onChange={toggleAll}
                aria-label={t("全选本页", "Select all on this page")}
                className="shrink-0 accent-[var(--brand)]"
              />
              <span className="min-w-0 flex-1">{t("文件名", "File")}</span>
              <span className="w-16 shrink-0 text-right">{t("大小", "Size")}</span>
              <span className="hidden w-32 shrink-0 text-right sm:block">{t("上传时间", "Uploaded")}</span>
              <span className="w-7 shrink-0" />
            </div>
            <ul>
              {items.map((it) => {
                const isImage = it.media_type.toLowerCase().startsWith("image/");
                return (
                  <li
                    key={it.id}
                    className="flex items-center gap-2 border-b border-line/60 px-2.5 py-1.5 last:border-b-0 hover:bg-panel/30"
                  >
                    <input
                      type="checkbox"
                      checked={selected.has(it.id)}
                      onChange={() => toggle(it.id)}
                      aria-label={t(`选择 ${it.name}`, `Select ${it.name}`)}
                      className="shrink-0 accent-[var(--brand)]"
                    />
                    <span className="shrink-0 text-muted">
                      {isImage ? <IconImage size={13} /> : <IconFile size={13} />}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-[12px] text-ink" title={it.name}>
                      {it.name || t("未命名", "unnamed")}
                    </span>
                    <span className="w-16 shrink-0 text-right text-[11px] tabular-nums text-muted">
                      {formatBytes(it.size)}
                    </span>
                    <span className="hidden w-32 shrink-0 text-right text-[11px] tabular-nums text-muted sm:block">
                      {formatAttachmentTime(it.created)}
                    </span>
                    <button
                      type="button"
                      onClick={() => void remove([it.id])}
                      disabled={deleting}
                      aria-label={t(`删除 ${it.name}`, `Delete ${it.name}`)}
                      title={t("删除", "Delete")}
                      className="shrink-0 rounded p-1 text-faint transition hover:bg-danger/10 hover:text-danger disabled:opacity-40"
                    >
                      <IconTrash size={13} />
                    </button>
                  </li>
                );
              })}
            </ul>
          </div>
        )}

        {/* 分页：只在多于一页时出现。总页数按后端给的 total 算，不在前端猜。 */}
        {totalPages > 1 && (
          <div className="mt-2 flex items-center justify-between text-[11px] text-muted">
            <span>
              {t(
                `第 ${currentPage} / ${totalPages} 页`,
                `Page ${currentPage} of ${totalPages}`,
              )}
              {applied ? t(`（筛出 ${page?.total ?? 0} 份）`, ` (${page?.total ?? 0} matched)`) : ""}
            </span>
            <div className="flex gap-1.5">
              {/* 翻页按钮用 `secondary`（带边框）：它们与列表里的「删除」、搜索框
                  同属页内控件，ghost 在深色主题下太像一行普通文字，看不出可点。 */}
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setOffset(Math.max(0, offset - PAGE_SIZE))}
                disabled={offset === 0 || loading}
              >
                {t("上一页", "Previous")}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => setOffset(offset + PAGE_SIZE)}
                disabled={loading || offset + PAGE_SIZE >= (page?.total ?? 0)}
              >
                {t("下一页", "Next")}
              </Button>
            </div>
          </div>
        )}
      </Section>
    </SettingsPage>
  );
}
