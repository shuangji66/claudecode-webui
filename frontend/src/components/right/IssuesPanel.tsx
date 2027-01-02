import { useCallback, useEffect, useRef, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import type { IssueListItem, IssueRef, IssueStateFilter } from "../../lib/forge";
import {
  closeIssueDetail,
  getIssuesBucket,
  loadIssuesList,
  setIssuesState,
  useIssuesBucket,
} from "../../lib/forgeIssues";
import { IconChecklist, IconRefresh } from "../common/Icons";
import { IssueDetailView } from "./IssueDetailView";

interface Props {
  cwd: string;
  active: boolean;
  sessionId?: string | null;
  onQuoted?: () => void;
}

const STATE_FILTERS: IssueStateFilter[] = ["open", "closed", "all"];

/** 右侧栏「议题」面板：仓库级 GitHub / GitLab Issue 列表 + 详情 + 评论（只读）。 */
export function IssuesPanel({ cwd, active, onQuoted }: Props) {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const requestQuote = useAppStore((s) => s.requestQuote);
  const scope = cwd;
  const bucket = useIssuesBucket(scope);
  const { state, repo, items, loading, disabled } = bucket;
  // 选中项带上 scope：切换工作区/cwd 时旧仓库的详情不能继续挂在当前 scope 下；
  // 子组件的 effect 会比父组件的 scope 重置 effect 先跑，若只存 IssueRef 会把旧 ref
  // 写进新 scope 的桶。scope 不匹配时直接视为未选中（子组件卸载），再由 effect 恢复新桶记录。
  const [selected, setSelected] = useState<{ scope: string; ref: IssueRef } | null>(() => {
    const d = getIssuesBucket(scope).detail;
    return d ? { scope, ref: d.ref } : null;
  });
  const selectedRef = selected && selected.scope === scope ? selected.ref : null;
  const currentRef = useRef({ scope, state });
  currentRef.current = { scope, state };
  const [error, setError] = useState("");
  const [manualLoading, setManualLoading] = useState(false);
  const enabled = Boolean(settings?.github_enabled || settings?.gitlab_enabled);

  // 换仓库/切对话导致 scope 变化时，恢复到新桶上次打开的详情（与 PR 面板同一理由：
  // 不能让旧仓库的议题详情继续挂在当前仓库上）。
  useEffect(() => {
    const d = getIssuesBucket(scope).detail;
    setSelected(d ? { scope, ref: d.ref } : null);
    setError("");
  }, [scope]);

  const refresh = useCallback(
    async (force = false) => {
      if (!enabled) return;
      try {
        await loadIssuesList(scope, state, { force, quiet: true });
        if (currentRef.current.scope === scope && currentRef.current.state === state) setError("");
      } catch (e) {
        // 切走筛选/工作区之后，旧请求的失败不能盖到新列表上。
        if (currentRef.current.scope === scope && currentRef.current.state === state) setError(errText(e));
      }
    },
    [scope, state, enabled],
  );

  useEffect(() => {
    if (!active || !enabled) return;
    const same = () => currentRef.current.scope === scope && currentRef.current.state === state;
    void loadIssuesList(scope, state, { force: false, quiet: false })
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

  const quoteIssue = (it: IssueListItem) => {
    requestQuote(
      `请处理 Issue #${it.ref.number}（${it.ref.url}，标题：${it.title}）：\n1. 用 gh/glab 查看议题正文与评论；\n2. 在当前工作区定位相关代码并给出修复/处理建议；\n3. 未经我确认不要改代码或关闭议题。`,
    );
    onQuoted?.();
  };

  if (!enabled) {
    return (
      <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
        <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
          <IconChecklist size={20} />
        </span>
        <p className="text-[12.5px] font-medium text-ink">{t("代码托管未开启", "Code hosting is off")}</p>
        <p className="text-[11.5px] leading-relaxed text-muted">
          {t(
            "在右侧栏「开始页 → 设置 → 代码托管」里安装并登录 gh / glab 后，打开 GitHub 或 GitLab 开关。",
            "Install and sign in to gh / glab under Sidebar Start → Settings → Code hosting, then enable GitHub or GitLab.",
          )}
        </p>
      </div>
    );
  }

  if (selectedRef) {
    return (
      <IssueDetailView
        key={selectedRef.url}
        scope={scope}
        issueRef={selectedRef}
        active={active}
        onQuoted={onQuoted}
        onBack={() => {
          setSelected(null);
          closeIssueDetail(scope);
        }}
      />
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
        <span className="text-[11.5px] font-medium text-ink-2">{t("议题", "Issues")}</span>
        <div className="flex items-center gap-0.5 rounded-md bg-panel-strong/60 p-0.5">
          {STATE_FILTERS.map((s) => (
            <button
              key={s}
              type="button"
              onClick={() => {
                setError("");
                setIssuesState(scope, s);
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
          aria-label={t("刷新议题", "Refresh issues")}
        >
          <IconRefresh size={13} className={loading || manualLoading ? "opacity-40" : ""} />
        </button>
      </div>

      <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-2">
        {error && <div className="mb-2 rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">{error}</div>}
        {!loading && items.length === 0 && !error && (
          <div className="px-3 py-8 text-center text-[12px] text-muted">
            {bucket.fetchedAt > 0 && !repo ? (
              <p>{t("当前工作区未识别到 GitHub / GitLab 远端仓库", "No GitHub / GitLab remote repository detected for this workspace")}</p>
            ) : disabled ? (
              <>
                <p>
                  {t(
                    `${repo?.forge === "gitlab" ? "GitLab" : "GitHub"} 代码托管开关未开启`,
                    `${repo?.forge === "gitlab" ? "GitLab" : "GitHub"} code hosting is off`,
                  )}
                </p>
                <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
                  {t(
                    "请在右侧栏「开始页 → 设置 → 代码托管」里打开对应平台开关。",
                    "Enable that platform under Sidebar Start → Settings → Code hosting.",
                  )}
                </p>
              </>
            ) : (
              <>
                <p>
                  {state === "open"
                    ? t("当前没有打开的议题", "No open issues")
                    : state === "closed"
                      ? t("当前没有已关闭的议题", "No closed issues")
                      : t("当前仓库没有议题", "No issues in this repository")}
                </p>
                {state !== "all" && (
                  <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
                    {t("可切换到「全部」查看其它状态的议题。", "Switch to All to see issues in other states.")}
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
                  <button type="button" onClick={() => quoteIssue(it)} className="ml-auto text-brand hover:underline">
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
