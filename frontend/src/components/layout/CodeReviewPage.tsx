import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import {
  fetchDiscussion,
  fetchIssue,
  fetchPRSnapshot,
  fetchViewerDiscussionList,
  fetchViewerIssueList,
  fetchViewerPRList,
  type DiscussionRef,
  type IssueRef,
  type PRRef,
  type PRSnapshot,
  type ViewerFilter,
} from "../../lib/forge";
import { useForgeAuthStatus } from "../../lib/forgeAuth";
import { PageShell } from "../layout/FeaturePage";
import { PRDetailView } from "../right/PRDetailView";
import { IssueDetailView } from "../right/IssueDetailView";
import { DiscussionDetailView } from "../right/DiscussionDetailView";
import { Button } from "../common/Button";
import { IconChangeRequest, IconRefresh } from "../common/Icons";

interface Props {
  onClose: () => void;
  onOpenSidebar?: () => void;
}

type ForgeKind = "github" | "gitlab";
type ItemKind = "pr" | "issue" | "discussion";

interface ReviewRowBase {
  key: string;
  url: string;
  number: number;
  title: string;
  repo: string;
  author?: string;
}

type ReviewRow =
  | (ReviewRowBase & { kind: "pr"; draft?: boolean; state?: string; ref: PRRef })
  | (ReviewRowBase & { kind: "issue"; state: string; labels?: string[]; ref: IssueRef })
  | (ReviewRowBase & { kind: "discussion"; state: string; answered?: boolean; category?: string; ref: DiscussionRef });

type Selection =
  | { kind: "pr"; url: string; ref: PRRef; initial: PRSnapshot | null }
  | { kind: "issue"; url: string; ref: IssueRef }
  | { kind: "discussion"; url: string; ref: DiscussionRef };

/** 与右侧栏 pulls 列表一致：60s 内重进页面/切筛选直接复用列表快照，手动刷新强制重拉。 */
const LIST_TTL = 60_000;
const listCache = new Map<string, { items: ReviewRow[]; at: number }>();

/** 代码评审页里 IssueDetailView / DiscussionDetailView 共用的详情缓存 scope（不与工作区 cwd 撞 key）。 */
const REVIEW_DETAIL_SCOPE = "code-review";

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

function detectUrlKind(raw: string): ItemKind | null {
  const url = raw.trim();
  if (/\/-\/merge_requests\/\d+/.test(url) || /\/pull\/\d+/.test(url)) return "pr";
  if (/\/-\/issues\/\d+/.test(url) || /\/issues\/\d+/.test(url)) return "issue";
  if (/\/discussions\/\d+/.test(url)) return "discussion";
  return null;
}

function refStub(url: string) {
  return { forge: "", host: "", owner: "", repo: "", number: 0, url };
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
  const [kind, setKind] = useState<ItemKind>("pr");
  const [filter, setFilter] = useState<ViewerFilter>("review-requested");
  const [items, setItems] = useState<ReviewRow[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [urlInput, setUrlInput] = useState("");
  const [urlOpen, setUrlOpen] = useState(false);
  const [selection, setSelection] = useState<Selection | null>(null);
  const effectiveForge: ForgeKind =
    forgeKind === "github" ? (ghOn ? "github" : "gitlab") : glOn ? "gitlab" : "github";
  const [mobileDetail, setMobileDetail] = useState(false);
  const isDesktop = useIsDesktopLayout();
  const listKey = `${kind}|${effectiveForge}|${filter}`;
  const lastKeyRef = useRef(listKey);

  const typeTabs = useMemo<{ id: ItemKind; label: string }[]>(() => {
    const tabs: { id: ItemKind; label: string }[] = [
      { id: "pr", label: "PR/MR" },
      { id: "issue", label: t("议题", "Issues") },
    ];
    if (effectiveForge === "github") tabs.push({ id: "discussion", label: t("讨论", "Discussions") });
    return tabs;
  }, [effectiveForge, t]);

  const filterTabs = useMemo<{ id: ViewerFilter; label: string }[]>(() => {
    if (kind === "pr") {
      return [
        { id: "review-requested", label: t("请我评审", "Review requested") },
        { id: "authored", label: t("我创建", "Authored") },
        { id: "involved", label: effectiveForge === "gitlab" ? t("最近开放", "Recent open") : t("我参与", "Involved") },
      ];
    }
    if (kind === "issue") {
      const tabs: { id: ViewerFilter; label: string }[] = [
        { id: "review-requested", label: t("指派给我", "Assigned to me") },
        { id: "authored", label: t("我创建", "Authored") },
      ];
      // GitLab /issues 的 scope=all 在 GitLab.com 返回 400，没有「我参与」这一档。
      if (effectiveForge === "github") tabs.push({ id: "involved", label: t("我参与", "Involved") });
      return tabs;
    }
    return [
      { id: "review-requested", label: t("涉及我", "Involved") },
      { id: "authored", label: t("我创建", "Authored") },
      { id: "involved", label: t("我评论过", "Commented") },
    ];
  }, [kind, effectiveForge, t]);

  // 切换类型/平台后当前筛选不在新页签集合里时退回第一档。
  useEffect(() => {
    if (!filterTabs.some((tab) => tab.id === filter)) setFilter("review-requested");
  }, [filterTabs, filter]);

  // 讨论只支持 GitHub；当前生效平台不是 GitHub 时退回 PR/MR 列表。
  useEffect(() => {
    if (kind === "discussion" && effectiveForge !== "github") setKind("pr");
  }, [kind, effectiveForge]);

  // 切换类型或平台时先清掉上一类条目，避免新列表加载期间还能点到旧类型的行。
  useEffect(() => {
    setItems([]);
  }, [kind, effectiveForge]);

  const loadList = useCallback(
    async (force = false) => {
      if (availableForges.length === 0) return;
      if (kind === "discussion" && effectiveForge !== "github") {
        setItems([]);
        setLoading(false);
        return;
      }
      const key = `${kind}|${effectiveForge}|${filter}`;
      const cached = listCache.get(key);
      if (!force && cached) {
        setItems(cached.items);
        setError("");
        if (Date.now() - cached.at < LIST_TTL) {
          setLoading(false);
          return;
        }
      }
      setLoading(true);
      setError("");
      try {
        let rows: ReviewRow[] = [];
        if (kind === "pr") {
          const res = await fetchViewerPRList(effectiveForge, filter, force);
          rows = (res.pulls ?? []).map((p) => ({
            kind: "pr" as const,
            key: p.ref.url,
            url: p.ref.url,
            number: p.ref.number,
            title: p.title,
            repo: `${p.ref.owner}/${p.ref.repo}`,
            author: p.author,
            draft: p.draft,
            state: p.state,
            ref: p.ref,
          }));
        } else if (kind === "issue") {
          const res = await fetchViewerIssueList(effectiveForge, filter, force);
          rows = (res.issues ?? []).map((it) => ({
            kind: "issue" as const,
            key: it.ref.url,
            url: it.ref.url,
            number: it.ref.number,
            title: it.title,
            repo: `${it.ref.owner}/${it.ref.repo}`,
            author: it.author,
            state: it.state,
            labels: it.labels,
            ref: it.ref,
          }));
        } else {
          const res = await fetchViewerDiscussionList(effectiveForge, filter, force);
          rows = (res.discussions ?? []).map((it) => ({
            kind: "discussion" as const,
            key: it.ref.url,
            url: it.ref.url,
            number: it.ref.number,
            title: it.title,
            repo: `${it.ref.owner}/${it.ref.repo}`,
            author: it.author,
            state: it.state,
            answered: it.answered,
            category: it.category,
            ref: it.ref,
          }));
        }
        listCache.set(key, { items: rows, at: Date.now() });
        // 慢请求回来时用户可能已切到别的类型/平台/筛选，只写缓存不覆盖当前列表
        if (lastKeyRef.current === key) setItems(rows);
      } catch (e) {
        if (lastKeyRef.current !== key) return;
        setError(errText(e));
        if (!cached) setItems([]);
      } finally {
        // 只有当前选中 key 的请求才收尾 loading，避免旧请求提前关掉新筛选的 loading
        if (lastKeyRef.current === key) setLoading(false);
      }
    },
    [availableForges.length, effectiveForge, filter, kind],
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
    const detected = detectUrlKind(url);
    if (!detected) {
      setError(t("不支持的链接：支持 PR/MR、Issue 与 GitHub Discussion", "Unsupported URL: use a PR/MR, issue, or GitHub Discussion link"));
      return;
    }
    try {
      if (detected === "pr") {
        // 先通过 ParsePRURL 支持的格式构造 ref，再拉快照校验存在性
        const snap = await fetchPRSnapshotByUrl(url);
        if (snap.ref.forge === "github" || snap.ref.forge === "gitlab") {
          if (availableForges.includes(snap.ref.forge)) setForgeKind(snap.ref.forge);
        }
        setSelection({ kind: "pr", url: snap.ref.url, ref: snap.ref, initial: snap });
      } else if (detected === "issue") {
        const detail = await fetchIssue(refStub(url), false);
        if (detail.ref.forge === "github" || detail.ref.forge === "gitlab") {
          if (availableForges.includes(detail.ref.forge)) setForgeKind(detail.ref.forge);
        }
        setKind("issue");
        setSelection({ kind: "issue", url: detail.ref.url, ref: detail.ref });
      } else {
        const detail = await fetchDiscussion(refStub(url), false);
        if (availableForges.includes("github")) setForgeKind("github");
        setKind("discussion");
        setSelection({ kind: "discussion", url: detail.ref.url, ref: detail.ref });
      }
      setUrlInput("");
      setUrlOpen(false);
      setMobileDetail(true);
    } catch (e) {
      setError(errText(e));
    }
  };

  const selectRow = (row: ReviewRow) => {
    if (row.kind === "pr") {
      setSelection({ kind: "pr", url: row.url, ref: row.ref, initial: null });
    } else if (row.kind === "issue") {
      setSelection({ kind: "issue", url: row.url, ref: row.ref });
    } else {
      setSelection({ kind: "discussion", url: row.url, ref: row.ref });
    }
    setMobileDetail(true);
  };

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(
      (it) =>
        it.title.toLowerCase().includes(q) ||
        it.url.toLowerCase().includes(q) ||
        it.repo.toLowerCase().includes(q) ||
        String(it.number).includes(q),
    );
  }, [items, query]);

  const urlPlaceholder =
    kind === "issue"
      ? "https://github.com/owner/repo/issues/17"
      : kind === "discussion"
        ? "https://github.com/owner/repo/discussions/17"
        : "https://github.com/owner/repo/pull/17";

  const listEmptyText = query
    ? t("没有匹配的结果", "No matching items")
    : kind === "pr"
      ? t("这个列表目前是空的", "This list is empty")
      : kind === "issue"
        ? t("当前没有议题", "No issues")
        : t("当前没有讨论", "No discussions");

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
                  onClick={() => {
                    setForgeKind(f);
                    setSelection(null);
                    setMobileDetail(false);
                  }}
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
              <div className="flex w-fit items-center gap-0.5 rounded-md bg-panel-strong/60 p-0.5 text-[11.5px]">
                {typeTabs.map((tab) => (
                  <button
                    key={tab.id}
                    type="button"
                    onClick={() => {
                      setError("");
                      setKind(tab.id);
                      setSelection(null);
                      setMobileDetail(false);
                    }}
                    aria-pressed={kind === tab.id}
                    className={`rounded px-2 py-0.5 ${kind === tab.id ? "bg-canvas font-medium text-ink shadow-sm" : "text-muted hover:text-ink"}`}
                  >
                    {tab.label}
                  </button>
                ))}
              </div>
              <div className="flex flex-wrap gap-1">
                {filterTabs.map((tab) => (
                  <button
                    key={tab.id}
                    type="button"
                    onClick={() => setFilter(tab.id)}
                    aria-pressed={filter === tab.id}
                    className={`rounded-md px-2.5 py-1 text-[12px] ${filter === tab.id ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"}`}
                  >
                    {tab.label}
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
                    placeholder={urlPlaceholder}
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
              {loading && items.length === 0 && (
                <p className="px-4 py-8 text-center text-[12px] text-muted">{t("正在从代码托管平台拉取列表…", "Loading…")}</p>
              )}
              {!loading && filtered.length === 0 && !error && (
                <p className="px-4 py-8 text-center text-[12px] text-muted">{listEmptyText}</p>
              )}
              {filtered.map((row) => {
                const activeRow = selection?.url === row.url;
                return (
                  <button
                    key={row.key}
                    type="button"
                    onClick={() => selectRow(row)}
                    className={`block w-full border-b border-line/60 px-3 py-2.5 text-left transition ${
                      activeRow ? "bg-brand/[0.08]" : "hover:bg-black/[0.03]"
                    }`}
                  >
                    <div className="flex items-center gap-1.5 text-[11px] text-muted">
                      <span className="font-mono text-brand">#{row.number}</span>
                      <span className="truncate">{row.repo}</span>
                      {row.kind === "pr" && row.draft && (
                        <span className="ml-auto rounded bg-panel-strong px-1 text-[10px]">Draft</span>
                      )}
                      {row.kind === "issue" && row.state === "CLOSED" && (
                        <span className="ml-auto rounded bg-panel-strong px-1 text-[10px]">{t("已关闭", "Closed")}</span>
                      )}
                      {row.kind === "discussion" && row.category && (
                        <span className="ml-auto shrink-0 rounded bg-panel-strong px-1 text-[10px]">{row.category}</span>
                      )}
                      {row.kind === "discussion" && row.answered && (
                        <span className="shrink-0 text-[10px] text-ok">{t("已解决", "Answered")}</span>
                      )}
                    </div>
                    <p className="mt-0.5 line-clamp-2 text-[12.5px] font-medium leading-snug text-ink">{row.title}</p>
                    {row.author && <p className="mt-0.5 text-[11px] text-faint">@{row.author}</p>}
                  </button>
                );
              })}
            </div>
          </div>

          {/* 右侧详情 */}
          <div
            className={`min-h-0 min-w-0 flex-1 flex-col bg-canvas ${mobileDetail ? "flex" : "hidden md:flex"}`}
          >
            {selection ? (
              selection.kind === "pr" ? (
                <PRDetailView
                  key={selection.url}
                  prRef={selection.ref}
                  initial={selection.initial}
                  active={Boolean(selection)}
                  onBack={() => setMobileDetail(false)}
                  showBack={!isDesktop}
                  onQuoted={onClose}
                />
              ) : selection.kind === "issue" ? (
                <IssueDetailView
                  key={selection.url}
                  scope={REVIEW_DETAIL_SCOPE}
                  issueRef={selection.ref}
                  active={Boolean(selection)}
                  onBack={() => setMobileDetail(false)}
                  showBack={!isDesktop}
                  onQuoted={onClose}
                />
              ) : (
                <DiscussionDetailView
                  key={selection.url}
                  scope={REVIEW_DETAIL_SCOPE}
                  discRef={selection.ref}
                  active={Boolean(selection)}
                  onBack={() => setMobileDetail(false)}
                  showBack={!isDesktop}
                  onQuoted={onClose}
                />
              )
            ) : (
              <div className="flex flex-1 flex-col items-center justify-center gap-2 px-6 text-center text-muted">
                <IconChangeRequest size={26} />
                <p className="text-[12.5px]">
                  {kind === "pr"
                    ? t("从左侧选择一个变更请求，或点「URL」粘贴链接打开", "Select a change request from the list or open by URL")
                    : kind === "issue"
                      ? t("从左侧选择一个议题，或点「URL」粘贴链接打开", "Select an issue from the list or open by URL")
                      : t("从左侧选择一个讨论，或点「URL」粘贴链接打开", "Select a discussion from the list or open by URL")}
                </p>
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
