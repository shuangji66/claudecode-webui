// 上次退出被中断会话的提醒卡片（右上角悬浮）。
//
// 铁律：只提醒，绝不自动 spawn / 发消息。只有用户点「继续所选」才会逐条
// `openConversation`（铺历史）→ `sendPrompt`（发继续消息，此时才起进程）。

import { useEffect, useRef, useState } from "react";
import { useT } from "../../lib/i18n";
import { useAppStore } from "../../store/useAppStore";
import { useTurnResumeStore, type InterruptedTurnItem } from "../../store/useTurnResumeStore";
import { Button } from "../common/Button";
import { IconClose } from "../common/Icons";

const CONTINUE_PROMPT_ZH =
  "上次服务退出时这个会话还在进行中，工作被中断了。请检查之前的进度（尤其是被中断的工具调用结果），接着把剩下的工作做完。";
const CONTINUE_PROMPT_EN =
  "The previous session was interrupted when the service exited. Check prior progress (including interrupted tool calls) and continue where you left off.";

/** 超过这个数量不再逐个勾选，只给「全部继续 / 全部忽略」。 */
const SELECTION_LIMIT = 10;

export function labelForItem(
  item: InterruptedTurnItem,
  conversations: { id: string; title?: string }[],
  fallbackUntitled: string,
): string {
  const live = conversations.find((c) => c.id === item.id)?.title?.trim();
  return live || item.title?.trim() || fallbackUntitled;
}

/** 纯函数：根据勾选排除集计算「继续」与「顺带忽略」两组 id。 */
export function splitSelection(all: InterruptedTurnItem[], excluded: ReadonlySet<string>): { resume: string[]; dismiss: string[] } {
  const resume: string[] = [];
  const dismiss: string[] = [];
  for (const item of all) {
    if (excluded.has(item.id)) dismiss.push(item.id);
    else resume.push(item.id);
  }
  return { resume, dismiss };
}

export function TurnResumeCard({ onOpenChatView }: { onOpenChatView?: () => void }) {
  const t = useT();
  const items = useTurnResumeStore((s) => s.items);
  const continuing = useTurnResumeStore((s) => s.continuing);
  const conversations = useAppStore((s) => s.conversations);

  const [excluded, setExcluded] = useState<ReadonlySet<string>>(() => new Set());
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    void useTurnResumeStore.getState().load();
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    // 列表刷新后剪掉已不在列表里的排除项（例如刚被外部忽略掉）。
    const valid = new Set(items.map((it) => it.id));
    setExcluded((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (valid.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [items]);

  if (items.length === 0) return null;

  const busy = continuing.length > 0 || progress !== null;
  const bulk = items.length > SELECTION_LIMIT;
  const selectedCount = bulk ? items.length : items.filter((it) => !excluded.has(it.id)).length;
  const untitled = t("未命名对话", "Untitled chat");

  const toggle = (id: string, checked: boolean) => {
    setExcluded((prev) => {
      const next = new Set(prev);
      if (checked) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const resumeIds = async (ids: string[]) => {
    if (ids.length === 0 || busy) return;
    setProgress({ done: 0, total: ids.length });
    useTurnResumeStore.getState().setContinuing(ids);
    const store = useAppStore.getState();
    const text = store.settings?.locale === "en" ? CONTINUE_PROMPT_EN : CONTINUE_PROMPT_ZH;
    const okIds: string[] = [];
    for (let i = 0; i < ids.length; i++) {
      if (!mounted.current) return;
      setProgress({ done: i, total: ids.length });
      const id = ids[i]!;
      const opened = await store.openConversation(id, true, () => onOpenChatView?.());
      if (!opened) continue;
      const sent = await useAppStore.getState().sendPrompt(text);
      if (sent) okIds.push(id);
    }
    if (!mounted.current) return;
    setProgress(null);
    useTurnResumeStore.getState().setContinuing([]);
    if (okIds.length > 0) {
      useTurnResumeStore.getState().removeLocal(okIds);
      await useTurnResumeStore.getState().dismiss(okIds).catch(() => undefined);
    }
    onOpenChatView?.();
  };

  const handleResumeSelected = async () => {
    if (busy || selectedCount === 0) return;
    const { resume, dismiss } = splitSelection(items, excluded);
    if (dismiss.length > 0) {
      await useTurnResumeStore.getState().dismiss(dismiss).catch(() => undefined);
    }
    await resumeIds(resume);
  };

  return (
    <section
      aria-label={t("被中断的会话", "Interrupted sessions")}
      className="fixed right-4 top-14 z-30 flex max-h-[70dvh] w-[min(360px,calc(100vw-2rem))] flex-col overflow-hidden rounded-[14px] border border-line bg-panel shadow-xl"
    >
      <div className="flex items-start justify-between gap-2 border-b border-line px-3.5 py-3">
        <div className="min-w-0">
          <h2 className="text-[13.5px] font-semibold text-ink">
            {progress
              ? t(`正在继续会话 ${progress.done}/${progress.total}`, `Resuming ${progress.done}/${progress.total}`)
              : items.length === 1
                ? t("1 个会话被上次退出中断", "1 session interrupted by shutdown")
                : t(`${items.length} 个会话被上次退出中断`, `${items.length} sessions interrupted by shutdown`)}
          </h2>
          <p className="mt-0.5 text-[11.5px] leading-relaxed text-muted">
            {t(
              "不会自动运行；确认后才会发送「继续」并开始新回合（消耗 token）。",
              "Nothing runs automatically. Continuing starts a new turn and uses tokens.",
            )}
          </p>
        </div>
        <button
          type="button"
          aria-label={t("全部忽略", "Dismiss all")}
          disabled={busy}
          onClick={() => void useTurnResumeStore.getState().dismiss()}
          className="shrink-0 rounded-lg p-1 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40"
        >
          <IconClose size={15} />
        </button>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-3.5 py-2">
        {!bulk && items.length > 1 && (
          <label className="flex items-center gap-2 py-1 text-[12px] text-ink-2">
            <input
              type="checkbox"
              disabled={busy}
              checked={selectedCount === items.length}
              ref={(el) => {
                if (el) el.indeterminate = selectedCount > 0 && selectedCount < items.length;
              }}
              onChange={(e) => setExcluded(e.target.checked ? new Set() : new Set(items.map((it) => it.id)))}
              className="accent-[var(--c-brand)]"
            />
            {t("全选", "Select all")}
          </label>
        )}
        {bulk && (
          <p className="py-1 text-[11.5px] text-muted">
            {t("会话较多，可全部继续或全部忽略。", "Many sessions: resume all or dismiss all.")}
          </p>
        )}
        <ul className="divide-y divide-line/60">
          {items.map((item) => (
            <li key={item.id} className="flex items-center gap-2 py-1.5">
              {!bulk && (
                <input
                  type="checkbox"
                  disabled={busy}
                  aria-label={labelForItem(item, conversations, untitled)}
                  checked={!excluded.has(item.id)}
                  onChange={(e) => toggle(item.id, e.target.checked)}
                  className="shrink-0 accent-[var(--c-brand)]"
                />
              )}
              <button
                type="button"
                disabled={busy}
                title={t("打开这条对话（不自动发送）", "Open this conversation without sending")}
                onClick={() => {
                  onOpenChatView?.();
                  void useAppStore.getState().openConversation(item.id);
                }}
                className="min-w-0 flex-1 truncate text-left text-[12.5px] text-ink hover:text-brand disabled:opacity-60"
              >
                {labelForItem(item, conversations, untitled)}
              </button>
            </li>
          ))}
        </ul>
      </div>

      <div className="flex items-center justify-end gap-2 border-t border-line px-3.5 py-2.5">
        <Button
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => void useTurnResumeStore.getState().dismiss()}
        >
          {t("全部不继续", "Dismiss all")}
        </Button>
        <Button size="sm" variant="primary" disabled={busy || selectedCount === 0} onClick={() => void handleResumeSelected()}>
          {bulk
            ? t(`全部继续（${items.length}）`, `Resume all (${items.length})`)
            : t(`继续所选（${selectedCount}）`, `Resume (${selectedCount})`)}
        </Button>
      </div>
    </section>
  );
}
