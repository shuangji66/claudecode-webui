import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import { fetchPRSnapshot, fetchViewerPRList, type PRSnapshot, type ViewerFilter, type ViewerPR } from "../../lib/forge";
import { useForgeAuthStatus } from "../../lib/forgeAuth";
import { PageShell } from "../layout/FeaturePage";
import { PRDetailView } from "../right/PRDetailView";
import { Button } from "../common/Button";
import { IconChangeRequest, IconRefresh } from "../common/Icons";

interface Props {
  onClose: () => void;
  onOpenSidebar?: () => void;
}

type ForgeKind = "github" | "gitlab";

/** 与右侧栏 pulls 列表一致：60s 内重进页面/切筛选直接复用列表快照，手动刷新强制重拉。 */
const LIST_TTL = 60_000;
const listCache = new Map<string, { items: ViewerPR[]; at: number }>();

export function clearReviewListCache() {
  listCache.clear();
}

/** 宽度 ≥768px（md）时左侧列表始终可见，返回按钮无意义。 */
function useIsDesktopLayout() {
  const [isDesktop, setIsDesktop] = useState(
    () => typeof window === "undefined" || window.matchMedia?.("(min-width: 768px)")?.matches !== false,
  );
  useEffect(() => {
    const mq = window.matchMedia?.("(min-width: 768px)");
    if (!mq) return;
    const onChange = () => setIsDesktop(mq.matches);
    onChange();
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  return isDesktop;
}

export function CodeReviewPage({ onClose, onOpenSidebar }: Props) {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const ghOn = settings?.github_enabled === true;
  const glOn = settings?.gitlab_enabled === true;
  const forgeAuth = useForgeAuthStatus();
  // 托管账号登录/登出/OAuth 完成后主机登录签名变化：清空按旧用户缓存的列表，防止展示上一账号的 PR。
  const authSig = (forgeAuth?.gh?.hosts ?? []).map((h) => `${h.host}:${h.logged_in}:${h.user ?? ""}`).join(",") +
    "|" +
    (forgeAuth?.glab?.hosts ?? []).map((h) => `${h.host}:${h.logged_in}:${h.user ?? ""}`).join(",");
  const lastAuthSigRef = useRef(authSig);

  const availableForges = useMemo<ForgeKind[]>(() => {
    const out: ForgeKind[] = [];
    if (ghOn) out.push("github");
    if (glOn) out.push("gitlab");
    return out;
  }, [ghOn, glOn]);

  const [forgeKind, setForgeKind] = useState<ForgeKind>("github");
  const [filter, setFilter] = useState<ViewerFilter>("review-requested");
  const [list, setList] = useState<ViewerPR[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [urlInput, setUrlInput] = useState("");
  const [urlOpen, setUrlOpen] = useState(false);
  const [selectedUrl, setSelectedUrl] = useState("");
  const [initialSnap, setInitialSnap] = useState<PRSnapshot | null>(null);
  const effectiveForge: ForgeKind =
    forgeKind === "github" ? (ghOn ? "github" : "gitlab") : glOn ? "gitlab" : "github";
  const [mobileDetail, setMobileDetail] = useState(false);
  const isDesktop = useIsDesktopLayout();
  const listKey = `${effectiveForge}|${filter}`;
  const lastKeyRef = useRef(listKey);

  const loadList = useCallback(
    async (force = false) => {
      if (availableForges.length === 0) return;
      const key = `${effectiveForge}|${filter}`;
      const cached = listCache.get(key);
      if (!force && cached) {
        setList(cached.items);
        setError("");
        if (Date.now() - cached.at < LIST_TTL) {
          setLoading(false);
          return;
        }
      }
      setLoading(true);
      setError("");
      try {
        const res = await fetchViewerPRList(effectiveForge, filter, force);
        const items = res.pulls ?? [];
        listCache.set(key, { items, at: Date.now() });
        // 慢请求回来时用户可能已切到别的筛选/平台，只写缓存不覆盖当前列表
        if (lastKeyRef.current === key) setList(items);
      } catch (e) {
        if (lastKeyRef.current !== key) return;
        setError(errText(e));
        if (!cached) setList([]);
      } finally {
        // 只有当前选中 key 的请求才收尾 loading，避免旧请求提前关掉新筛选的 loading
        if (lastKeyRef.current === key) setLoading(false);
      }
    },
    [availableForges.length, effectiveForge, filter],
  );

  useEffect(() => {
    lastKeyRef.current = listKey;
    void loadList();
  }, [listKey, loadList]);

  useEffect(() => {
    if (lastAuthSigRef.current === authSig) return;
    lastAuthSigRef.current = authSig;
    clearReviewListCache();
    void loadList(true);
  }, [authSig, loadList]);

  const openUrl = async (raw: string) => {
    const url = raw.trim();
    if (!url) return;
    setError("");
    try {
      // 先通过 ParsePRURL 支持的格式构造 ref，再拉快照校验存在性
      const snap = await fetchPRSnapshotByUrl(url);
      setSelectedUrl(snap.ref.url);
      setInitialSnap(snap);
      setUrlInput("");
      setUrlOpen(false);
      setMobileDetail(true);
    } catch (e) {
      setError(errText(e));
    }
  };

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return list;
    return list.filter(
      (p) =>
        p.title.toLowerCase().includes(q) ||
        p.ref.url.toLowerCase().includes(q) ||
        `${p.ref.owner}/${p.ref.repo}`.toLowerCase().includes(q) ||
        String(p.ref.number).includes(q),
    );
  }, [list, query]);

  const selectedRef = useMemo(() => {
    if (!selectedUrl) return null;
    if (initialSnap?.ref.url === selectedUrl) return initialSnap.ref;
    const m = /https?:\/\/([^/]+)\/(.+)\/pull\/(\d+)/.exec(selectedUrl);
    if (m) {
      return {
        forge: "github",
        host: m[1],
        owner: m[2].slice(0, m[2].lastIndexOf("/")),
        repo: m[2].slice(m[2].lastIndexOf("/") + 1),
        number: Number(m[3]),
        url: selectedUrl,
      };
    }
    const g = /https?:\/\/([^/]+)\/(.+)\/-\/merge_requests\/(\d+)/.exec(selectedUrl);
    if (g) {
      return {
        forge: "gitlab",
        host: g[1],
        owner: g[2].slice(0, g[2].lastIndexOf("/")),
        repo: g[2].slice(g[2].lastIndexOf("/") + 1),
        number: Number(g[3]),
        url: selectedUrl,
      };
    }
    return null;
  }, [selectedUrl, initialSnap]);

  return (
    <PageShell
      title={t("代码评审", "Code Review")}
      onClose={onClose}
      onOpenSidebar={onOpenSidebar}
      bodyClassName="flex min-h-0 flex-1 flex-col overflow-hidden"
      actions={
        <div className="flex items-center gap-1.5">
          {availableForges.length > 1 && (
            <div className="flex rounded-md bg-panel-strong p-0.5 text-[11.5px]">
              {availableForges.map((f) => (
                <button
                  key={f}
                  type="button"
                  onClick={() => setForgeKind(f)}
                  className={`rounded px-2 py-1 ${effectiveForge === f ? "bg-canvas font-medium text-ink shadow-sm" : "text-muted"}`}
                >
                  {f === "github" ? "GitHub" : "GitLab"}
                </button>
              ))}
            </div>
          )}
          <button
            type="button"
            onClick={() => void loadList(true)}
            disabled={loading}
            className="rounded-md p-1.5 text-muted hover:bg-black/5 hover:text-ink"
            aria-label={t("刷新列表", "Refresh list")}
            title={t("刷新列表", "Refresh list")}
          >
            <IconRefresh size={15} className={loading ? "animate-spin" : ""} />
          </button>
        </div>
      }
    >
      {availableForges.length === 0 ? (
        <div className="flex flex-col items-center gap-2 px-5 py-12 text-center">
          <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
            <IconChangeRequest size={20} />
          </span>
          <p className="text-[12.5px] font-medium text-ink">{t("尚未启用 GitHub 或 GitLab", "GitHub / GitLab is not enabled")}</p>
          <p className="max-w-sm text-[11.5px] leading-relaxed text-muted">
            {t(
              "在右侧栏「设置 → 代码托管」安装并登录 gh / glab 后开启开关，即可在这里审阅别人请你评审的 PR/MR，或直接粘贴链接打开。",
              "Install and sign in to gh / glab under Settings → Code hosting, then enable GitHub or GitLab to review pull requests here.",
            )}
          </p>
        </div>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          {/* 左侧列表 */}
          <div
            className={`flex w-full flex-col border-r border-line md:w-[340px] md:shrink-0 lg:w-[380px] ${mobileDetail ? "hidden md:flex" : "flex"}`}
          >
            <div className="space-y-2 border-b border-line px-3 py-2.5">
              <div className="flex gap-1">
                {(
                  [
                    ["review-requested", t("请我评审", "Review requested")],
                    ["authored", t("我创建", "Authored")],
                    ["involved", effectiveForge === "gitlab" ? t("最近开放", "Recent open") : t("我参与", "Involved")],
                  ] as const
                ).map(([id, label]) => (
                  <button
                    key={id}
                    type="button"
                    onClick={() => setFilter(id)}
                    className={`rounded-md px-2.5 py-1 text-[12px] ${filter === id ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"}`}
                  >
                    {label}
                  </button>
                ))}
              </div>
              <div className="flex items-center gap-1.5">
                <input
                  type="text"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder={t("筛选标题、仓库或编号…", "Filter title, repo or #…")}
                  className="min-w-0 flex-1 rounded-md border border-line bg-canvas px-2.5 py-1 text-[12px] text-ink outline-none focus:border-brand"
                />
                <Button size="sm" variant="secondary" onClick={() => setUrlOpen((v) => !v)}>
                  {t("URL", "URL")}
                </Button>
              </div>
              {urlOpen && (
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    void openUrl(urlInput);
                  }}
                  className="flex items-center gap-1.5"
                >
                  <input
                    type="url"
                    value={urlInput}
                    onChange={(e) => setUrlInput(e.target.value)}
                    placeholder="https://github.com/owner/repo/pull/17"
                    className="min-w-0 flex-1 rounded-md border border-line bg-canvas px-2 py-1 text-[11.5px] outline-none focus:border-brand"
                  />
                  <Button size="sm" variant="primary" type="submit">
                    {t("打开", "Open")}
                  </Button>
                </form>
              )}
            </div>

            {error && <div className="m-2 rounded-md bg-danger/10 px-2.5 py-2 text-[11.5px] break-words text-danger">{error}</div>}

            <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto">
              {loading && list.length === 0 && (
                <p className="px-4 py-8 text-center text-[12px] text-muted">{t("正在从代码托管平台拉取列表…", "Loading…")}</p>
              )}
              {!loading && filtered.length === 0 && !error && (
                <p className="px-4 py-8 text-center text-[12px] text-muted">
                  {query ? t("没有匹配的变更请求", "No matching items") : t("这个列表目前是空的", "This list is empty")}
                </p>
              )}
              {filtered.map((p) => {
                const activeRow = selectedUrl === p.ref.url;
                return (
                  <button
                    key={p.ref.url}
                    type="button"
                    onClick={() => {
                      setSelectedUrl(p.ref.url);
                      setInitialSnap(null);
                      setMobileDetail(true);
                    }}
                    className={`block w-full border-b border-line/60 px-3 py-2.5 text-left transition ${
                      activeRow ? "bg-brand/[0.08]" : "hover:bg-black/[0.03]"
                    }`}
                  >
                    <div className="flex items-center gap-1.5 text-[11px] text-muted">
                      <span className="font-mono text-brand">#{p.ref.number}</span>
                      <span className="truncate">{p.ref.owner}/{p.ref.repo}</span>
                      {p.draft && <span className="ml-auto rounded bg-panel-strong px-1 text-[10px]">Draft</span>}
                    </div>
                    <p className="mt-0.5 line-clamp-2 text-[12.5px] font-medium leading-snug text-ink">{p.title}</p>
                    {p.author && <p className="mt-0.5 text-[11px] text-faint">@{p.author}</p>}
                  </button>
                );
              })}
            </div>
          </div>

          {/* 右侧详情 */}
          <div
            className={`min-h-0 min-w-0 flex-1 flex-col bg-canvas ${mobileDetail ? "flex" : "hidden md:flex"}`}
          >
            {selectedRef ? (
              <PRDetailView
                key={selectedRef.url}
                prRef={selectedRef}
                initial={initialSnap}
                active={Boolean(selectedRef)}
                onBack={() => setMobileDetail(false)}
                showBack={!isDesktop}
              />
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 px-6 text-center text-muted">
                <IconChangeRequest size={26} />
                <p className="text-[12.5px]">{t("从左侧选择一个变更请求，或点「URL」粘贴链接打开", "Select a change request from the list or open by URL")}</p>
                <p className="text-[11px] text-faint">
                  {t("详情里的写操作（合并、关闭、自动合并等）都会先弹确认框，且不会触发推送。", "Write actions ask for confirmation and never push.")}
                </p>
              </div>
            )}
          </div>
        </div>
      )}
    </PageShell>
  );
}

async function fetchPRSnapshotByUrl(url: string): Promise<PRSnapshot> {
  return fetchPRSnapshot({
    forge: url.includes("/-/merge_requests/") ? "gitlab" : "github",
    host: "",
    owner: "",
    repo: "",
    number: 0,
    url,
  });
}
