import { useCallback, useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import { dismissForgePR, trackForgePR, type PRSnapshot } from "../../lib/forge";
import { Button } from "../common/Button";
import { IconGitPull, IconPlus, IconRefresh } from "../common/Icons";
import { closePRDetail, getPullsBucket, loadPullsList, openPRDetail, pullsScopeKey, setPRDetailTab, setPullsListLocal, usePullsBucket } from "../../lib/forgePulls";
import { PRDetailView } from "./PRDetailView";

interface Props {
  cwd: string;
  active: boolean;
  sessionId?: string | null;
  onQuoted?: () => void;
}

export function PullRequestsPanel({ cwd, active, sessionId = "", onQuoted }: Props) {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const requestQuote = useAppStore((s) => s.requestQuote);
  const scope = pullsScopeKey(cwd, sessionId);

  const bucket = usePullsBucket(scope);
  const { pulls, discoveryError, loading, detail } = bucket;
  const [selectedRef, setSelectedRef] = useState<PRSnapshot | null>(detail);
  // 切对话/切仓库导致 scope 变化时组件可能并未卸载：必须把详情重置为新桶的 detail，
  // 否则面板继续显示上一条会话选中的 PR，用户会误以为在看当前对话的 PR 而操作旧 PR。
  useEffect(() => {
    setSelectedRef(getPullsBucket(scope).detail);
    setError("");
  }, [scope]);
  const [error, setError] = useState("");
  const [trackInput, setTrackInput] = useState("");
  const [trackOpen, setTrackOpen] = useState(false);
  const [manualLoading, setManualLoading] = useState(false);

  const refresh = useCallback(
    async (force = false) => {
      if (!settings?.github_enabled && !settings?.gitlab_enabled) return;
      try {
        await loadPullsList(scope, { force, quiet: true });
        setError("");
      } catch (e) {
        setError(errText(e));
      }
    },
    [scope, settings?.github_enabled, settings?.gitlab_enabled],
  );

  useEffect(() => {
    if (!active) return;
    void loadPullsList(scope, { force: false, quiet: false }).catch((e) => setError(errText(e)));
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      void refresh(true);
    }, 45000);
    return () => window.clearInterval(timer);
  }, [active, scope, refresh]);

  const openDetail = async (snap: PRSnapshot) => {
    setError("");
    // 列表项已带完整快照，直接打开；后台 diff 由 PRDetailView 自己拉。
    setSelectedRef(snap);
    try {
      await openPRDetail(scope, snap, "overview");
    } catch {
      // 缓存桶预热失败不影响详情展示
    }
  };



  const addTrack = async () => {
    const url = trackInput.trim();
    if (!url) return;
    setError("");
    try {
      await trackForgePR(cwd, url, sessionId || "");
      setTrackInput("");
      setTrackOpen(false);
      await refresh(true);
      useAppStore.getState().showToast(t("已添加跟踪", "Added to tracking"));
    } catch (e) {
      setError(errText(e));
    }
  };

  const removeTrack = async (snap: PRSnapshot) => {
    try {
      await dismissForgePR(cwd, snap.ref.url, sessionId || "");
      setPullsListLocal(scope, pulls.filter((p) => p.ref.url !== snap.ref.url));
      if (selectedRef?.ref.url === snap.ref.url) {
        setSelectedRef(null);
        closePRDetail(scope);
      }
    } catch (e) {
      setError(errText(e));
    }
  };

  if (!settings?.github_enabled && !settings?.gitlab_enabled) {
    return (
      <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
        <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
          <IconGitPull size={20} />
        </span>
        <p className="text-[12.5px] font-medium text-ink">{t("变更请求跟踪未开启", "Change request tracking is off")}</p>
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
      <PRDetailView
        key={selectedRef.ref.url}
        prRef={selectedRef.ref}
        initial={selectedRef}
        initialTab={getPullsBucket(scope).detail?.ref.url === selectedRef.ref.url ? getPullsBucket(scope).detailTab : "overview"}
        active={active}
        onQuoted={onQuoted}
        onBack={() => {
          setSelectedRef(null);
          closePRDetail(scope);
        }}
        onTabChange={(tab) => setPRDetailTab(scope, tab)}
        onUpdated={(snap) => {
          setSelectedRef(snap);
          setPullsListLocal(scope, pulls.map((p) => (p.ref.url === snap.ref.url ? snap : p)));
        }}
      />
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
        <span className="text-[11.5px] font-medium text-ink-2">{t("关联的变更请求", "Linked change requests")}</span>
        <button
          type="button"
          onClick={() => setTrackOpen((v) => !v)}
          className="ml-auto rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
          title={t("按 URL 手动添加 PR / MR", "Track a PR / MR by URL")}
          aria-label={t("手动添加 PR 或 MR", "Track PR or MR")}
        >
          <IconPlus size={14} />
        </button>
        <button
          type="button"
          onClick={() => {
            setManualLoading(true);
            void refresh(true).finally(() => setManualLoading(false));
          }}
          disabled={loading || manualLoading}
          aria-label={t("刷新变更请求", "Refresh change requests")}
          className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
        >
          <IconRefresh size={13} className={loading || manualLoading ? "opacity-40" : ""} />
        </button>
      </div>

      {trackOpen && (
        <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
          <input
            type="text"
            value={trackInput}
            onChange={(e) => setTrackInput(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && void addTrack()}
            placeholder="https://github.com/owner/repo/pull/123"
            className="min-w-0 flex-1 rounded-md border border-line-strong bg-canvas px-2 py-1 text-[11px] text-ink outline-none"
          />
          <Button size="sm" variant="secondary" onClick={() => void addTrack()}>
            {t("添加", "Add")}
          </Button>
        </div>
      )}

      <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-2">
        {error && <div className="mb-2 rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">{error}</div>}
        {discoveryError && !error && (
          <p className="mb-2 rounded-md bg-panel-strong/60 px-2 py-1 text-[10.5px] break-words text-muted" title={discoveryError}>
            {t("自动发现未成功（可点 + 手动粘贴链接）", "Auto-discovery unavailable (use + to add by URL)")}
          </p>
        )}
        {!loading && pulls.length === 0 && !error && (
          <div className="px-3 py-8 text-center text-[12px] text-muted">
            <p>{t("当前仓库暂无关联或开放的变更请求", "No linked or open change requests for this repo")}</p>
            <p className="mt-1.5 text-[11px] leading-relaxed text-faint">
              {t("会自动列出同分支 PR 与当前远端仓库的开放 PR/MR，也可点右上角 + 粘贴链接手动添加。", "Lists same-branch and open PRs/MRs of this remote repository automatically, or add a URL with +.")}
            </p>
          </div>
        )}
        <div className="space-y-1.5">
          {pulls.map((p) => {
            const noun = p.ref.forge === "gitlab" ? "MR" : "PR";
            const bad = p.checks_state === "failure" || p.review_decision === "changes_requested" || p.mergeable === "conflicting";
            return (
              <div key={p.ref.url} className="rounded-lg border border-line bg-canvas px-2.5 py-2">
                <div className="flex items-start gap-1.5">
                  <button
                    type="button"
                    onClick={() => void openDetail(p)}
                    className="min-w-0 flex-1 text-left"
                  >
                    <div className="flex items-center gap-1.5">
                      <span
                        className={`shrink-0 font-mono text-[11px] font-medium ${
                          p.state === "MERGED" ? "text-brand" : p.state === "CLOSED" ? "text-muted" : bad ? "text-danger" : "text-ok"
                        }`}
                      >
                        {p.ref.forge === "gitlab" ? "!" : "#"}
                        {p.ref.number}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-ink" title={p.title}>
                        {p.title || p.ref.url}
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[10.5px] text-muted">
                      <span className="rounded bg-panel-strong px-1.5 py-0.5">
                        {p.error ? t("读取失败", "Error") : p.draft ? t("草稿", "Draft") : p.state}
                      </span>
                      {p.checks_state && p.checks_state !== "none" && (
                        <span className={p.checks_state === "success" ? "text-ok" : p.checks_state === "failure" ? "text-danger" : "text-warn"}>
                          {p.checks_state === "success" ? t("检查通过", "checks ok") : p.checks_state === "failure" ? t("检查失败", "checks failed") : t("检查中", "checking")}
                        </span>
                      )}
                      {p.review_decision === "approved" && <span className="text-ok">{t("已批准", "approved")}</span>}
                      {p.review_decision === "changes_requested" && <span className="text-danger">{t("要求修改", "changes requested")}</span>}
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={() => void removeTrack(p)}
                    className="rounded p-1 text-faint hover:bg-black/5 hover:text-danger"
                    title={t("从本会话隐藏（不删除远端 PR）", "Hide from this session")}
                    aria-label={t("移除跟踪", "Dismiss tracking")}
                  >
                    ×
                  </button>
                </div>
                <div className="mt-1.5 flex items-center gap-2 border-t border-line/50 pt-1.5 text-[11px]">
                  <button type="button" onClick={() => void openDetail(p)} className="text-brand hover:underline">
                    {t("查看详情", "Details")}
                  </button>
                  <a
                    href={p.ref.url}
                    target="_blank"
                    rel="noreferrer"
                    onClick={(e) => {
                      e.preventDefault();
                      window.open(p.ref.url, "_blank", "noopener,noreferrer");
                    }}
                    className="text-muted hover:text-ink"
                  >
                    {t("原网页", "Web")}
                  </a>
                  <button
                    type="button"
                    onClick={() => {
                      requestQuote(`请处理 ${noun} #${p.ref.number}（${p.ref.url}，标题：${p.title}）里的检查失败与评审意见：\n1. 用 gh/glab 查看详情与评论；\n2. 在当前工作区修复并验证；\n3. 未经我确认不要推送或合并。`);
                      onQuoted?.();
                    }}
                    className="ml-auto text-brand hover:underline"
                  >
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
