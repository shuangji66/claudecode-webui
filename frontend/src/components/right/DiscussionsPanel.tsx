import { useCallback, useEffect, useRef, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import type { DiscussionListItem, DiscussionRef, DiscussionStateFilter } from "../../lib/forge";
import {
  closeDiscussionDetail,
  getDiscussionsBucket,
  loadDiscussionsList,
  setDiscussionsState,
  useDiscussionsBucket,
} from "../../lib/forgeDiscussions";
import { IconChat, IconRefresh } from "../common/Icons";
import { DiscussionDetailView } from "./DiscussionDetailView";

interface Props {
  cwd: string;
  active: boolean;
  sessionId?: string | null;
  onQuoted?: () => void;
}

const STATE_FILTERS: DiscussionStateFilter[] = ["open", "closed", "all"];

/** 右侧栏「讨论」面板：GitHub Discussions 列表 + 详情 + 评论（只读，走 gh discussion）。 */
export function DiscussionsPanel({ cwd, active, onQuoted }: Props) {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const requestQuote = useAppStore((s) => s.requestQuote);
  const scope = cwd;
  const bucket = useDiscussionsBucket(scope);
  const { state, repo, items, loading, disabled } = bucket;
  // 选中项带上 scope：防止切 cwd 时子组件 effect 先把旧讨论写进新 scope 的桶
  // （与 IssuesPanel 同一处理）。
  const [selected, setSelected] = useState<{ scope: string; ref: DiscussionRef } | null>(() => {
    const d = getDiscussionsBucket(scope).detail;
    return d ? { scope, ref: d.ref } : null;
  });
  const selectedRef = selected && selected.scope === scope ? selected.ref : null;
  const currentRef = useRef({ scope, state });
  currentRef.current = { scope, state };
  const [error, setError] = useState("");
  const [manualLoading, setManualLoading] = useState(false);
  const enabled = Boolean(settings?.github_enabled);

  // 换仓库/切对话导致 scope 变化时恢复新桶上次打开的详情。
  useEffect(() => {
    const d = getDiscussionsBucket(scope).detail;
    setSelected(d ? { scope, ref: d.ref } : null);
    setError("");
  }, [scope]);

  const refresh = useCallback(
    async (force = false) => {
      if (!enabled) return;
      try {
        await loadDiscussionsList(scope, state, { force, quiet: true });
        if (currentRef.current.scope === scope && currentRef.current.state === state) setError("");
      } catch (e) {
        if (currentRef.current.scope === scope && currentRef.current.state === state) setError(errText(e));
      }
    },
    [scope, state, enabled],
  );

  useEffect(() => {
    if (!active || !enabled) return;
    const same = () => currentRef.current.scope === scope && currentRef.current.state === state;
    void loadDiscussionsList(scope, state, { force: false, quiet: false })
      .then(() => {
        if (same()) setError("");
      })
      .catch((e) => {
        if (same()) setError(errText(e));
      });
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      void refresh(true);
    }, 45_000);
    return () => window.clearInterval(timer);
  }, [active, enabled, scope, state, refresh]);

  const quoteDiscussion = (it: DiscussionListItem) => {
    requestQuote(
      `请处理 GitHub Discussion #${it.ref.number}（${it.ref.url}，标题：${it.title}）：\n1. 用 gh discussion view 查看讨论正文与评论；\n2. 在当前工作区定位相关代码并给出处理建议；\n3. 未经我确认不要改代码或在 GitHub 上回复。`,
    );
    onQuoted?.();
  };

  if (!enabled) {
    return (
      <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
        <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
          <IconChat size={20} />
        </span>
        <p className="text-[12.5px] font-medium text-ink">{t("GitHub 代码托管未开启", "GitHub code hosting is off")}</p>
        <p className="text-[11.5px] leading-relaxed text-muted">
          {t(
            "在右侧栏「开始页 → 设置 → 代码托管」里安装并登录 gh 后，打开 GitHub 开关。",
            "Install and sign in to gh under Sidebar Start → Settings → Code hosting, then enable GitHub.",
          )}
        </p>
      </div>
    );
  }

  if (selectedRef) {
    return (
      <DiscussionDetailView
        key={selectedRef.url}
        scope={scope}
        discRef={selectedRef}
        active={active}
        onQuoted={onQuoted}
        onBack={() => {
          setSelected(null);
          closeDiscussionDetail(scope);
        }}
      />
    );
  }

  const showNotice = bucket.fetchedAt > 0 && !error && items.length === 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
        <span className="text-[11.5px] font-medium text-ink-2">{t("讨论", "Discussions")}</span>
        <div className="flex items-center gap-0.5 rounded-md bg-panel-strong/60 p-0.5">
          {STATE_FILTERS.map((s) => (
            <button
              key={s}
              type="button"
              onClick={() => {
                setError("");
                setDiscussionsState(scope, s);
              }}
              aria-pressed={state === s}
              className={`rounded px-1.5 py-0.5 text-[10.5px] ${
                state === s ? "bg-canvas font-medium text-ink" : "text-muted hover:text-ink"
              }`}
            >
              {s === "open" ? t("打开", "Open") : s === "closed" ? t("已关闭", "Closed") : t("全部", "All")}
            </button>
          ))}
        </div>
        <button
          type="button"
          onClick={() => {
            setManualLoading(true);
            void refresh(true).finally(() => setManualLoading(false));
          }}
          disabled={loading || manualLoading}
          className="ml-auto rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          aria-label={t("刷新讨论", "Refresh discussions")}
        >
          <IconRefresh size={13} className={loading || manualLoading ? "opacity-40" : ""} />
        </button>
      </div>

      <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-2">
        {error && <div className="mb-2 rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">{error}</div>}
        {showNotice && (
          <div className="px-3 py-8 text-center text-[12px] text-muted">
            {!repo ? (
              <p>{t("当前工作区未识别到 GitHub 远端仓库", "No GitHub remote repository detected for this workspace")}</p>
            ) : repo.forge !== "github" ? (
              <>
                <p>{t("GitLab 没有 GitHub Discussions 对应的独立讨论区", "GitLab has no standalone Discussions equivalent")}</p>
                <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
                  {t(
                    "议题与 MR 下的评论线程请在「议题」或「PR/MR」页签查看。",
                    "See the Issues or PR/MR tabs for issue and merge request comment threads.",
                  )}
                </p>
              </>
            ) : disabled ? (
              <>
                <p>{t("该仓库未开启 GitHub Discussions", "GitHub Discussions is disabled for this repository")}</p>
                <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
                  {t(
                    "可在 GitHub 仓库的 Settings → Features 中开启 Discussions。",
                    "Enable Discussions under the repository's Settings → Features on GitHub.",
                  )}
                </p>
              </>
            ) : (
              <>
                <p>
                  {state === "open"
                    ? t("当前没有打开的讨论", "No open discussions")
                    : state === "closed"
                      ? t("当前没有已关闭的讨论", "No closed discussions")
                      : t("当前仓库没有讨论", "No discussions in this repository")}
                </p>
                {state !== "all" && (
                  <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
                    {t("可切换到「全部」查看其它状态的讨论。", "Switch to All to see discussions in other states.")}
                  </p>
                )}
              </>
            )}
          </div>
        )}
        <div className="space-y-1.5">
          {items.map((it) => {
            const open = it.state === "OPEN";
            return (
              <div key={it.ref.url} className="rounded-lg border border-line bg-canvas px-2.5 py-2">
                <button type="button" onClick={() => setSelected({ scope, ref: it.ref })} className="w-full min-w-0 text-left">
                  <div className="flex items-center gap-1.5">
                    <span className={`shrink-0 font-mono text-[11px] font-medium ${open ? "text-ok" : "text-muted"}`}>
                      #{it.ref.number}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-ink" title={it.title}>
                      {it.title || it.ref.url}
                    </span>
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px] text-muted">
                    <span className="rounded bg-panel-strong px-1.5 py-0.5">{open ? t("打开", "Open") : t("已关闭", "Closed")}</span>
                    {it.category && (
                      <span className="rounded bg-panel-strong px-1.5 py-0.5">{it.category}</span>
                    )}
                    {it.answered && <span className="text-ok">{t("已解决", "Answered")}</span>}
                    {it.author && <span>@{it.author}</span>}
                    {(it.labels ?? []).slice(0, 4).map((label) => (
                      <span key={label} className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px]">
                        {label}
                      </span>
                    ))}
                  </div>
                </button>
                <div className="mt-1.5 flex items-center gap-2 border-t border-line/50 pt-1.5 text-[11px]">
                  <button type="button" onClick={() => setSelected({ scope, ref: it.ref })} className="text-brand hover:underline">
                    {t("查看详情", "Details")}
                  </button>
                  <a
                    href={it.ref.url}
                    target="_blank"
                    rel="noreferrer"
                    onClick={(e) => {
                      e.preventDefault();
                      window.open(it.ref.url, "_blank", "noopener,noreferrer");
                    }}
                    className="text-muted hover:text-ink"
                  >
                    {t("原网页", "Web")}
                  </a>
                  <button type="button" onClick={() => quoteDiscussion(it)} className="ml-auto text-brand hover:underline">
                    {t("交给模型处理", "Ask agent")}
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
