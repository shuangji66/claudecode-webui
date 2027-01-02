import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useT } from "../../lib/i18n";
import { asAddedDiff, groupChanges, repoLabels, type ChangeRow } from "../../lib/workspace";
import { useGitRepo } from "../../store/useGitRepo";
import { useSidebarStore } from "../../store/useSidebarStore";
import { useAppStore } from "../../store/useAppStore";
import { acquireGitWatch } from "../../store/gitWatch";
import { Select } from "../common/Select";
import { askConfirm } from "../common/SystemDialogs";
import type { GitBranchRef, GitCommit, GitLogEntry } from "../../transport/types";
import { IconGitBranch, IconGitCommit, IconGitPull, IconGitPush, IconRetry } from "../common/Icons";
import { GitErrorBar } from "./GitErrorBar";
import { WorktreesTab } from "./WorktreesTab";
import { PullRequestsPanel } from "./PullRequestsPanel";
import { IssuesPanel } from "./IssuesPanel";
import { DiscussionsPanel } from "./DiscussionsPanel";
import { LocalScopePanel } from "./LocalScopePanel";
import { ChangeGroup } from "./GitChangeGroup";
import { HistoryList } from "./GitHistoryList";
import { DiffView } from "./GitDiffView";
import { CommitView } from "./GitCommitView";

export { commitBody } from "./GitCommitView";

interface Props {
  cwd: string;
  active: boolean;
  sessionId?: string | null;
  onQuoted?: () => void;
}

type Mode = "changes" | "history" | "worktrees" | "prs" | "issues" | "discussions";

/**
 * 打开的是「一处改动」还是「一次提交」。
 *
 * 两者都渲染 diff，但提交多出元数据（作者 / 时间 / 完整 hash / 父提交 / 正文），
 * 而正文与补丁是两件事：正文是给人读的，补丁是给眼睛比对的，塞进同一屏只会互相挤。
 * 所以提交这一层再分两个页签（提交详情 / 差异）。
 */
type DiffViewState =
  | { kind: "change"; title: string; subtitle: string; text: string }
  | { kind: "commit"; commit: GitCommit };

/** 右侧栏 Git 面板：变更分组 + diff 预览 + 提交框 + 最近提交 + 分支底栏。 */
interface PropsWithWorktree {
  cwd: string;
  active: boolean;
  sessionId?: string | null;
  onQuoted?: () => void;
}

/** Git 面板外壳：负责「当前查看的工作树目录」覆盖；切到别的对话/cwd 时自动复位主目录。 */
export function GitPanel({ cwd, active, sessionId, onQuoted }: Props) {
  const [worktreeView, setWorktreeView] = useState<string | null>(null);
  useEffect(() => {
    setWorktreeView(null);
  }, [cwd]);
  return (
    <GitPanelBody
      cwd={cwd}
      active={active}
      sessionId={sessionId}
      onQuoted={onQuoted}
      viewWorktree={worktreeView}
      onViewWorktree={setWorktreeView}
    />
  );
}

function GitPanelBody({ cwd, active, sessionId, onQuoted, viewWorktree, onViewWorktree }: PropsWithWorktree & {
  viewWorktree: string | null;
  onViewWorktree: (path: string | null) => void;
}) {
  const t = useT();
  // 每个 GitPanel 实例自己的仓库状态：分栏后两栏可以各看一个仓库，互不跟随。
  const {
    repos,
    repo: repoRoot,
    git,
    gitLoading,
    gitError,
    gitIssue,
    branches,
    log,
    logBranch,
    logHasMore,
    logLoading,
    logError,
    logLoaded,
    actionError,
    actionIssue,
    selectRepo,
    refreshGit,
    fetchAndRefresh,
    loadBranches,
    loadLog,
    loadMoreLog,
    setLogBranch,
    loadDiff,
    showCommit,
    stage,
    unstage,
    discard,
    commit,
    checkout,
    pull,
    push,
    sync,
    clearActionError,
  } = useGitRepo(cwd, active, viewWorktree || "");
  const repoLabel = useMemo(() => repoLabels(repos), [repos]);
  const readFile = useSidebarStore((s) => s.readFile);
  const githubEnabled = useAppStore((s) => Boolean(s.settings?.github_enabled));
  const gitlabEnabled = useAppStore((s) => Boolean(s.settings?.gitlab_enabled));
  const forgeEnabled = githubEnabled || gitlabEnabled;

  const [mode, setMode] = useState<Mode>("changes");
  /** 「分支」范围差异面板：覆盖在列表之上，点返回关闭。 */
  const [localScopeOpen, setLocalScopeOpen] = useState(false);

  // GitHub / GitLab 开关都关闭时 PR/MR 与议题标签隐藏；若当前正停在这两个页签，自动退回「变更」。
  useEffect(() => {
    if (!forgeEnabled && (mode === "prs" || mode === "issues")) {
      setMode("changes");
      setDiff(null);
    }
  }, [forgeEnabled, mode]);
  // 讨论（GitHub Discussions）只随 GitHub 开关显示；关闭 GitHub 时退回「变更」。
  useEffect(() => {
    if (!githubEnabled && mode === "discussions") {
      setMode("changes");
      setDiff(null);
    }
  }, [githubEnabled, mode]);
  /** 主仓库根（进入某个 worktree 查看时保留，便于一键回到主目录）。 */

  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  /**
   * 正在提交。
   *
   * 与 `busy`（有任何 Git 动作在跑）分开：拉取、暂存、切分支也会把 `busy` 置真，
   * 拿它当提交按钮的文案依据时，点一下拉取那颗同步图标，提交按钮就变成「提交中…」
   * ——用户在提交框里根本没提交任何东西。`busy` 继续负责禁用（一次只跑一个动作），
   * 文案只认这一颗。
   */
  const [committing, setCommitting] = useState(false);
  /**
   * 正在向远端 fetch（刷新按钮点下去的那一段）。
   *
   * 单独一颗状态而不是复用 `gitLoading`：fetch 走的是网络，可能几秒，而 `gitLoading`
   * 是「本地状态接口在跑」，几十毫秒就回来了。拿后者当文案依据的话，网络慢的时候
   * 按钮看起来毫无反应；拿它当禁用依据又会把本地刷新也一起挡住。
   */
  const [fetching, setFetching] = useState(false);
  const [selected, setSelected] = useState<{ path: string; staged: boolean } | null>(null);
  const [diff, setDiff] = useState<DiffViewState | null>(null);
  const [diffLoading, setDiffLoading] = useState(false);
  const [diffError, setDiffError] = useState("");
  /**
   * diff 里的长行是否按面板宽度折行（默认折行）。
   *
   * 右侧栏宽度是拖出来的，窄栏里横向滚动条基本没法用（与文件源码预览同一条理由）；
   * 但 diff 逐行标了行号，看大段改动时也有人更想要「一行就是一行」，所以给个开关。
   * 状态放在面板这一层而不是 DiffView 里面：关掉再打开文件时不该自己弹回去。
   */
  const [wrap, setWrap] = useState(true);
  /** 连续点不同文件时，只允许最后一次请求发布结果。 */
  const diffSeq = useRef(0);
  /**
   * 列表（变更 / 历史）的滚动容器，以及「进详情之前停在哪」。
   *
   * 详情（diff 预览 / 提交详情）与列表是**互斥渲染**的两棵子树：一点开某条，
   * 列表那一整块就卸载了，`scrollTop` 随节点一起没掉；返回时是新节点，从 0 开始。
   * 于是「滚到第 30 条提交 → 看一眼 → 返回」会回到顶部，用户得重新找回去
   * （变更页同理：翻到下面点一个文件，回来看不到刚才那一屏）。
   *
   * 所以在**点开的那一刻**记下容器当前的 `scrollTop`（那一刻它还在），
   * 列表挂回来时用 layout effect 原样写回——在绘制前写，不会闪一下顶部再跳回去。
   */
  const listRef = useRef<HTMLDivElement | null>(null);
  const savedScroll = useRef(0);
  /**
   * 列表下一次重新挂载时要落到哪（`null` = 不管）。
   *
   * 一个 ref 同时表达「从详情返回，回到原处」（写回 `savedScroll`）与
   * 「换页签 / 换仓库，回到顶部」（写 0）——两者都是「等这一棵子树挂回来，再落位」，
   * 分开写两个标记的话，很容易只清了恢复标记、忘了位置还留在复用的 DOM 上。
   */
  const pendingScroll = useRef<number | null>(null);

  useEffect(() => {
    diffSeq.current += 1;
    setMode("changes");
    setMessage("");
    setSelected(null);
    setDiff(null);
    setDiffError("");
    setDiffLoading(false);
    // 换了工作区 / 仓库，上一处列表的位置没有意义。
    savedScroll.current = 0;
    pendingScroll.current = null;
  }, [cwd]);

  // 历史按需加载；切到历史页签才请求，避免每次开侧栏都跑一条 git log。
  //
  // 守卫用 `logLoaded` 而不是 `log.length === 0`：空仓库（一次提交都没有）请求
  // 回来也是空数组，拿长度当「还没加载」会让这个 effect 依赖自己写回的结果，
  // 于是永远满足条件、无限重复请求 `/api/git/log`。
  useEffect(() => {
    if (active && mode === "history" && !logLoaded && !logLoading && !logError) void loadLog();
  }, [active, mode, logLoaded, logLoading, logError, loadLog]);

  // 可见时不再自己轮询：让后端盯住这个仓库，变了就推 `git.changed`
  // （系统通道的 git.watch，见 useAppStore.acquireGitWatch）。切走标签就释放，
  // 否则关掉的侧栏也会一直让 NAS 上每几秒跑一次 git status。
  // 用**可重入**的 acquire：分栏时两栏可能各有一个 Git 面板，一边切走不能把
  // 另一边还在看的订阅一起退掉。
  const watchCwd = repoRoot || cwd;
  useEffect(() => {
    if (!active || !watchCwd) return;
    return acquireGitWatch(watchCwd);
  }, [active, watchCwd]);

  // 推送只在「变了」时来：重新可见时要先把停用期间的变化补齐，不然面板停在旧数据上。
  useEffect(() => {
    if (!active) return;
    void refreshGit();
    // loadLog 只补历史那一页；没打开过历史就不必为它跑一条 git log。
    if (mode === "history") void loadLog();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active]);

  const groups = useMemo(() => groupChanges(git?.entries ?? []), [git?.entries]);
  const stagedCount = groups.staged.length;
  const totalCount = useMemo(() => {
    const paths = new Set<string>();
    for (const row of [...groups.conflicts, ...groups.staged, ...groups.unstaged]) paths.add(row.entry.path);
    return paths.size;
  }, [groups]);

  /** 历史页「查看分支」的选项：本地 + 远程。老后端只给 names 时按本地分支兜底。 */
  const historyBranches = useMemo<GitBranchRef[]>(
    () =>
      branches?.refs?.length
        ? branches.refs
        : (branches?.names ?? []).map((name) => ({ ref: `refs/heads/${name}`, name })),
    [branches],
  );
  /** 判断 `%D` 里的一个名字是远程分支还是本地分支（不能按有没有斜杠猜）。 */
  const remoteNames = useMemo(
    () => new Set(historyBranches.filter((item) => item.remote).map((item) => item.name)),
    [historyBranches],
  );

  /** 进详情之前记下列表停在哪（容器此刻还在，读到的就是真实值）。 */
  const rememberListScroll = () => {
    savedScroll.current = listRef.current?.scrollTop ?? 0;
    pendingScroll.current = savedScroll.current;
  };

  /**
   * 换页签 / 换仓库：列表 DOM 是**复用的同一个滚动容器**（`listRef` 那一层没有换 key），
   * 所以只清「恢复」意图不够——位置会原样留在节点上，变更页滚到 500、点「历史」，
   * 新的一屏也从 500 开始（列表短的时候直接是空的）。这里显式落回顶部。
   */
  const resetListScroll = () => {
    savedScroll.current = 0;
    pendingScroll.current = 0;
    if (listRef.current) listRef.current.scrollTop = 0;
  };

  const openChange = async (row: ChangeRow, staged: boolean) => {
    const seq = diffSeq.current + 1;
    diffSeq.current = seq;
    rememberListScroll();
    setSelected({ path: row.entry.path, staged });
    setDiff(null);
    setDiffError("");
    setDiffLoading(true);
    try {
      let text = await loadDiff(row.entry.path, staged);
      if (!text && !staged && row.entry.xy === "??") {
        // 未跟踪文件的相对路径是相对**仓库根**的（嵌套仓库时与工作区根不同）。
        const file = await readFile(row.entry.path, { cwd: repoRoot || cwd });
        text = asAddedDiff(file.content);
      }
      if (diffSeq.current !== seq) return;
      setDiff({
        kind: "change",
        title: row.entry.path,
        subtitle: staged ? t("已暂存", "Staged") : t("工作区", "Working tree"),
        text,
      });
    } catch (reason) {
      if (diffSeq.current !== seq) return;
      setDiffError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      if (diffSeq.current === seq) setDiffLoading(false);
    }
  };

  const openCommit = async (entry: GitLogEntry) => {
    const seq = diffSeq.current + 1;
    diffSeq.current = seq;
    rememberListScroll();
    setDiff(null);
    setDiffError("");
    setDiffLoading(true);
    try {
      const commit = await showCommit(entry.hash);
      if (diffSeq.current !== seq) return;
      setDiff({ kind: "commit", commit });
    } catch (reason) {
      if (diffSeq.current !== seq) return;
      setDiffError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      if (diffSeq.current === seq) setDiffLoading(false);
    }
  };

  const run = async (fn: () => Promise<boolean>) => {
    if (busy) return;
    setBusy(true);
    const ok = await fn();
    setBusy(false);
    if (ok) {
      setDiff(null);
      setSelected(null);
    }
  };

  const askDiscard = async (row: ChangeRow) => {
    if (row.entry.xy === "??") return;
    const ok = await askConfirm({
      title: t("丢弃工作区改动", "Discard changes"),
      message: t(`「${row.entry.path}」的未暂存改动会被丢弃，此操作不可撤销。`, `Unstaged changes in "${row.entry.path}" will be discarded. This cannot be undone.`),
      danger: true,
      confirmText: t("丢弃", "Discard"),
    });
    if (ok) void run(() => discard(row.entry.path));
  };

  const askCheckout = async (branch: string) => {
    if (!branch || branch === git?.branch) return;
    const ok = await askConfirm({
      title: t("切换分支", "Switch branch"),
      message: t(`切换到「${branch}」？工作区未提交的改动会跟着带过去。`, `Switch to "${branch}"? Uncommitted changes come along.`),
      confirmText: t("切换", "Switch"),
    });
    if (ok) void run(() => checkout(branch));
  };

  // 远程仓库操作（拉取 / 推送 / 同步）一律二次确认，文案精简、只说动作与目标。
  const pullRemote = async () => {
    if (!git?.upstream || git.detached || busy) return;
    const ok = await askConfirm({
      title: t("拉取远端更新？", "Pull from remote?"),
      message: t(
        `从「${git.upstream}」拉取并快进合并到当前分支。`,
        `Pull from "${git.upstream}" and fast-forward into the current branch.`,
      ),
      confirmText: t("拉取", "Pull"),
    });
    if (ok) void run(() => pull());
  };

  /** 推送当前分支：每次都确认目标；非快进被拒时提供 --force-with-lease 确认重试（绝不裸 --force）。 */
  const pushRemote = async (forceWithLease = false) => {
    if (!git?.branch || git.detached || busy) return;
    const branch = git.branch!;
    const target = git.upstream ?? `origin/${branch}`;
    const setUpstream = !git.upstream && !forceWithLease;
    setBusy(true);
    if (!forceWithLease) {
      const ok = await askConfirm({
        title: t(`推送到 ${target}？`, `Push to ${target}?`),
        message: t(
          `将「${branch}」的本地提交推送到远端${setUpstream ? "，并建立上游跟踪" : ""}。`,
          `Push local commits of "${branch}" to the remote${setUpstream ? " and set upstream" : ""}.`,
        ),
        confirmText: t("推送", "Push"),
      });
      if (!ok) {
        setBusy(false);
        return;
      }
    }
    const errMsg = await push(
      setUpstream
        ? { setUpstream: true, branch }
        : forceWithLease
          ? { branch, forceWithLease: true }
          : {},
    );
    setBusy(false);
    if (errMsg && !forceWithLease && /non-fast-forward|fetch first|rejected/i.test(errMsg)) {
      const okForce = await askConfirm({
        title: t("强推覆盖远端？", "Force push to remote?"),
        message: t(
          "远端有新提交导致推送被拒。可用 --force-with-lease 强推（不覆盖他人刚推的提交）。",
          "Push rejected. Retry with --force-with-lease (won't overwrite commits pushed after your last fetch).",
        ),
        danger: true,
        confirmText: t("安全强推", "Force with lease"),
      });
      if (okForce) await pushRemote(true);
    }
  };

  /** 同步（先 pull --ff-only 再 push），执行前二次确认。 */
  const syncRemote = async () => {
    if (!git?.branch || git.detached || busy) return;
    const ok = await askConfirm({
      title: t("同步远端仓库？", "Sync with remote?"),
      message: t("先拉取远端更新（仅快进），再推送本地提交。", "Pull remote updates (fast-forward only), then push local commits."),
      confirmText: t("同步", "Sync"),
    });
    if (ok) void run(() => sync());
  };

  /**
   * 右上角刷新：先 fetch 再重读状态（`fetchAndRefresh`）。
   *
   * 为什么不只是「重读状态」：`branch.ab` 比的是本地保存的上游引用，那个引用只在
   * fetch / pull 时更新。纯本地重读的话，别人往远端推了东西，`behind` 永远显示 0，
   * 「刷新」这颗按钮就刷不出用户想看的那个数。
   *
   * 没有上游 / 分离 HEAD 时退回纯本地刷新：fetch 在这种仓库上要么没得取，
   * 要么会因为「没有跟踪分支」直接报错，那颗按钮就成了一个只会弹红条的入口。
   */
  const refreshAll = async () => {
    // 与暂存 / 提交 / 拉取互斥：fetch 和 pull 同时跑会抢 ref 锁，谁先谁后都可能失败。
    if (fetching || busy) return;
    const canFetch = Boolean(git?.upstream) && !git?.detached && repo;
    if (!canFetch) {
      await refreshGit();
      if (mode === "history") void loadLog();
      return;
    }
    setFetching(true);
    try {
      await fetchAndRefresh();
    } finally {
      setFetching(false);
    }
    // 拉到的提交必须出现在「历史」里（与 pull 后刷新同一条理由）。
    if (mode === "history") void loadLog();
  };

  const submit = async () => {
    const text = message.trim();
    if (!text || stagedCount === 0 || groups.conflicts.length > 0 || busy) return;
    setBusy(true);
    setCommitting(true);
    try {
      const ok = await commit(text);
      if (ok) setMessage("");
    } finally {
      setCommitting(false);
      setBusy(false);
    }
  };

  const backFromDiff = () => {
    diffSeq.current += 1;
    setDiff(null);
    setDiffError("");
    setSelected(null);
  };

  // 列表重新挂回来时落位（回原处 / 回顶部，看 `pendingScroll` 是哪一种）。layout
  // 阶段写：绘制前完成，不会先闪一帧顶部再跳下去。落完即清，之后用户自己滚。
  const listVisible = !diff && !diffLoading && !diffError;
  useLayoutEffect(() => {
    if (!listVisible || pendingScroll.current === null) return;
    const el = listRef.current;
    if (el) el.scrollTop = pendingScroll.current;
    pendingScroll.current = null;
  }, [listVisible]);

  const repo = git?.is_repo === true;

  return (
    // 底部安全区：右侧栏当全屏抽屉时面板底边就是屏幕底边（最下面是分支胶囊
    // 那一行、或专注 diff / 提交详情时的补丁末行），不留白会被 iPhone 的
    // Home Indicator 压住。留白放在整列上（不是逐个分支加），变更 / 历史 / diff /
    // 提交详情四条渲染路径一次覆盖。
    // **值走 `--ccweb-safe-bottom` 而不是直接读 `env()`**：平板以上这一栏的底边
    // 不再等于屏幕底边，`RightSidebar` 会把 inset 清零（那块留白在那时只是空地）。
    <div className="flex h-full min-h-0 flex-col pb-[calc(var(--ccweb-safe-bottom)+8px)]">
      {/* 工作区里并排放着好几个仓库时给一排切换 chip；只有一个仓库就不用占这行。
          嵌套仓库（子模块 / 独立检出）跟在它所属的仓库后面，用 `└` 标出层级：
          它们各自是独立仓库，但只显示名字时看起来像并排的兄弟目录。
          **不要挂 `.dsh-scroll`**：那一档带的是纵向容器的 `overscroll-behavior: contain`，
          挂在只开 `overflow-x` 的行上会让滚轮停在 chip 上就滚不动下面的变更列表。
          横向那一半用 `overscroll-x-contain`，滚动条走 `.thin-scroll`（同一套 8px
          占位滚动条，但不带 `contain`）。 */}
      {repos.length > 1 && (
        <div className="thin-scroll flex shrink-0 items-center gap-1 overflow-x-auto overscroll-x-contain border-b border-line px-2 py-1.5">
          {repos.map((r) => (
            <button
              key={r.root}
              type="button"
              aria-pressed={r.root === repoRoot}
              onClick={() => {
                diffSeq.current += 1;
                // 换仓库 = 换一份列表，旧位置没有意义。
                resetListScroll();
                setDiff(null);
                setSelected(null);
                setMode("changes");
                void selectRepo(r.root);
              }}
              title={r.path ? `${r.path}${r.nested ? t("（嵌套仓库）", " (nested repo)") : ""}` : t("工作区根", "Workspace root")}
              className={`shrink-0 rounded-full px-2 py-0.5 text-[11px] pointer-coarse:px-2.5 pointer-coarse:py-1 pointer-coarse:text-[12px] ${
                r.root === repoRoot ? "bg-panel-strong font-medium text-ink" : "text-muted hover:bg-black/[0.03] hover:text-ink"
              }`}
            >
              {r.nested ? <span className="mr-0.5 text-faint">└</span> : null}
              {repoLabel.get(r.root) ?? r.name}
            </button>
          ))}
        </div>
      )}

      <div className="flex h-[42px] shrink-0 items-stretch border-b border-line pr-2 pointer-coarse:h-[48px]">
        <div className="thin-scroll flex min-w-0 flex-1 items-center gap-1 overflow-x-auto overscroll-x-contain px-2">
          <button
            type="button"
            onClick={() => {
              diffSeq.current += 1;
              // 换页签是「换一份列表」，不该把上一页的位置搬到这一页。
              resetListScroll();
              setMode("changes");
              setLocalScopeOpen(false);
              setDiff(null);
            }}
            aria-pressed={mode === "changes" && diff?.kind !== "commit"}
            className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
              mode === "changes" && diff?.kind !== "commit" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
            }`}
          >
            {t("变更", "Changes")}
            {totalCount > 0 && (
              <span className="ml-1 rounded-full bg-brand/12 px-1.5 text-[10px] text-brand">{totalCount}</span>
            )}
          </button>
          <button
            type="button"
            onClick={() => {
              diffSeq.current += 1;
              resetListScroll();
              setMode("history");
              setLocalScopeOpen(false);
              setDiff(null);
            }}
            aria-pressed={mode === "history"}
            className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
              mode === "history" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
            }`}
          >
            {t("历史", "History")}
          </button>
          <button
            type="button"
            onClick={() => {
              resetListScroll();
              setDiff(null);
              setLocalScopeOpen(false);
              setMode((m) => (m === "worktrees" ? "changes" : "worktrees"));
            }}
            aria-pressed={mode === "worktrees"}
            className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
              mode === "worktrees" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
            }`}
            title={t("管理工作树与切换查看目录", "Manage worktrees and inspect them")}
          >
            {t("工作树", "Trees")}
          </button>
          {forgeEnabled && (
            <button
              type="button"
              onClick={() => {
                resetListScroll();
                setDiff(null);
                setLocalScopeOpen(false);
                setMode((m) => (m === "prs" ? "changes" : "prs"));
              }}
              aria-pressed={mode === "prs"}
              className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
                mode === "prs" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
              }`}
              title={t("变更请求（GitHub PR / GitLab MR）", "Change requests (PR / MR)")}
            >
              {t("PR/MR", "PR/MR")}
            </button>
          )}
          {forgeEnabled && (
            <button
              type="button"
              onClick={() => {
                resetListScroll();
                setDiff(null);
                setLocalScopeOpen(false);
                setMode((m) => (m === "issues" ? "changes" : "issues"));
              }}
              aria-pressed={mode === "issues"}
              className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
                mode === "issues" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
              }`}
              title={t("议题（GitHub Issues / GitLab Issues）", "Issues (GitHub / GitLab)")}
            >
              {t("议题", "Issues")}
            </button>
          )}
          {githubEnabled && (
            <button
              type="button"
              onClick={() => {
                resetListScroll();
                setDiff(null);
                setLocalScopeOpen(false);
                setMode((m) => (m === "discussions" ? "changes" : "discussions"));
              }}
              aria-pressed={mode === "discussions"}
              className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
                mode === "discussions" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
              }`}
              title={t("GitHub Discussions", "GitHub Discussions")}
            >
              {t("讨论", "Discussions")}
            </button>
          )}
          <button
            type="button"
            onClick={() => {
              setDiff(null);
              setLocalScopeOpen((v) => !v);
            }}
            aria-pressed={localScopeOpen}
            aria-label={t("范围对比", "Scope diff")}
            title={t("对比分支分叉点或指定暂存/未提交范围", "Compare against a base branch fork point or scope")}
            className={`shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-[11.5px] pointer-coarse:px-2.5 pointer-coarse:py-1.5 pointer-coarse:text-[12.5px] ${
              localScopeOpen ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"
            }`}
          >
            {t("对比", "Diff")}
          </button>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            onClick={() => void pullRemote()}
            disabled={busy || !git?.upstream || git?.detached || groups.conflicts.length > 0}
            className="shrink-0 rounded-md p-1.5 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-35 pointer-coarse:p-2"
            aria-label={t("拉取", "Pull")}
            aria-busy={busy || undefined}
            title={!git?.upstream ? t("没有上游分支，无法拉取", "No upstream branch to pull") : t("拉取", "Pull")}
          >
            <IconGitPull size={14} className="pointer-coarse:h-4 pointer-coarse:w-4" />
          </button>
          {forgeEnabled && (
            <button
              type="button"
              onClick={() => void pushRemote(false)}
              disabled={busy || !git?.branch || git?.detached}
              className="shrink-0 rounded-md p-1.5 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-35 pointer-coarse:p-2"
              aria-label={t("推送到远端", "Push to remote")}
              aria-busy={busy || undefined}
              title={
                git?.detached
                  ? t("分离 HEAD 不能推送", "Cannot push in detached HEAD")
                  : git?.upstream
                    ? t(`推送 ${git.branch} → ${git.upstream}`, `Push ${git.branch} → ${git.upstream}`)
                    : t("推送分支到 origin 并建立跟踪", "Push branch to origin and set upstream")
              }
            >
              <IconGitPush size={14} className="pointer-coarse:h-4 pointer-coarse:w-4" />
            </button>
          )}
          <button
            type="button"
            onClick={() => void refreshAll()}
            disabled={fetching || busy}
            className="shrink-0 rounded-md p-1.5 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-50 pointer-coarse:p-2"
            aria-label={t("刷新 Git 状态", "Refresh git status")}
            aria-busy={fetching || undefined}
            title={
              fetching
                ? t("正在从远端获取…", "Fetching from remote…")
                : git?.upstream && !git?.detached
                  ? t("刷新（同时从远端获取）", "Refresh (also fetches from remote)")
                  : t("刷新", "Refresh")
            }
          >
            <IconRetry
              size={14}
              className={`pointer-coarse:h-4 pointer-coarse:w-4 ${gitLoading || fetching ? "opacity-50" : ""}`}
            />
          </button>
        </div>
      </div>

      {(gitError || actionError) && (
        <GitErrorBar
          message={gitError || actionError}
          issue={gitError ? gitIssue : actionIssue}
          // `gitError` 是「状态接口失败」，下一次刷新就会自己重试，摆关闭键只会在
          // 面板明明不可用的时候让红条消失得像是好了；动作错误才能关。
          onDismiss={gitError ? undefined : clearActionError}
        />
      )}

      {localScopeOpen ? (
        <LocalScopePanel
          cwd={repoRoot || cwd}
          active={active && localScopeOpen}
          branchRefs={branches?.refs ?? []}
          onClose={() => setLocalScopeOpen(false)}
        />
      ) : mode === "worktrees" ? (
        <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto">
          <WorktreesTab
            cwd={repoRoot || cwd}
            viewCwd={repoRoot || cwd}
            active={active}
            onViewWorktree={(p) => {
              onViewWorktree(p);
              setMode("changes");
            }}
            onBranchChanged={() => {
              void refreshGit(true);
              void loadBranches();
              void loadLog();
            }}
          />
        </div>
      ) : mode === "prs" && forgeEnabled ? (
        <PullRequestsPanel cwd={repoRoot || cwd} active={active} sessionId={sessionId} onQuoted={onQuoted} />
      ) : mode === "issues" && forgeEnabled ? (
        <IssuesPanel cwd={repoRoot || cwd} active={active} sessionId={sessionId} onQuoted={onQuoted} />
      ) : mode === "discussions" && githubEnabled ? (
        <DiscussionsPanel cwd={repoRoot || cwd} active={active} sessionId={sessionId} onQuoted={onQuoted} />
      ) : diff || diffLoading || diffError ? (
        <div className="flex min-h-0 flex-1 flex-col">
          {diffLoading && <p className="px-3 py-3 text-[11.5px] text-faint">{t("读取差异…", "Loading diff…")}</p>}
          {diffError && (
            <div className="m-3 rounded-lg border border-danger/25 bg-danger/[0.06] px-2.5 py-2 text-[11.5px] leading-relaxed text-danger">
              {diffError}
            </div>
          )}
          {diff && !diffLoading && (
            diff.kind === "commit" ? (
              <CommitView
                // 换一条提交就重开：页签回到「提交详情」，折叠状态也跟着复位。
                key={diff.commit.hash_full || diff.commit.hash}
                commit={diff.commit}
                busy={busy}
                wrap={wrap}
                onToggleWrap={() => setWrap((v) => !v)}
                onBack={backFromDiff}
              />
            ) : (
              <DiffView
                title={diff.title}
                subtitle={diff.subtitle}
                text={diff.text}
                busy={busy}
                wrap={wrap}
                onToggleWrap={() => setWrap((v) => !v)}
                onBack={backFromDiff}
              />
            )
          )}
          {!diff && !diffLoading && diffError && (
            <button
              type="button"
              onClick={backFromDiff}
              className="mx-3 mt-2 self-start rounded-md border border-line-strong px-2 py-1 text-[11px] text-ink hover:bg-panel-strong"
            >
              {t("返回", "Back")}
            </button>
          )}
        </div>
      ) : (
        <>
          {mode === "changes" && repo && (
            <div className="shrink-0 border-b border-line">
            {viewWorktree && (
              <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line bg-brand/[0.04] px-2.5 py-1 text-[10.5px] text-muted">
                <span className="min-w-0 truncate">工作树：{viewWorktree.split("/").slice(-2).join("/")}</span>
                <button
                  type="button"
                  onClick={() => onViewWorktree(null)}
                  className="shrink-0 text-brand hover:underline"
                >
                  {t("回主工作区", "Back to workspace")}
                </button>
              </div>
            )}
            </div>
          )}

          {mode === "changes" && repo && (
            <>
            <div className="border-b border-line p-2">
              <textarea
                value={message}
                onChange={(e) => setMessage(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                    e.preventDefault();
                    void submit();
                  }
                }}
                rows={3}
                placeholder={t("提交信息（Ctrl/⌘ + Enter 提交）", "Commit message (Ctrl/⌘ + Enter)")}
                className="w-full resize-y rounded-lg border border-line-strong bg-canvas px-2 py-1.5 font-mono text-[11.5px] leading-relaxed text-ink outline-none placeholder:text-faint focus:border-brand/60 pointer-coarse:px-2.5 pointer-coarse:py-2 pointer-coarse:text-[12.5px]"
              />
              <div className="mt-1.5 flex items-center gap-2">
                <span className="min-w-0 truncate text-[10px] text-faint">
                  {groups.conflicts.length > 0
                    ? t("先解决合并冲突", "Resolve conflicts first")
                    : stagedCount > 0
                      ? t(`${stagedCount} 个文件已暂存`, `${stagedCount} staged`)
                      : t("暂存文件后才能提交", "Stage files to commit")}
                </span>
                <button
                  type="button"
                  onClick={() => void submit()}
                  disabled={busy || !message.trim() || stagedCount === 0 || groups.conflicts.length > 0}
                  className="ml-auto shrink-0 rounded-lg bg-ink px-3 py-1.5 text-[11.5px] font-medium text-canvas hover:opacity-90 disabled:opacity-35 pointer-coarse:px-3.5 pointer-coarse:py-2 pointer-coarse:text-[12.5px]"
                >
                  {committing ? t("提交中…", "Committing…") : t("提交", "Commit")}
                </button>
              </div>
            </div>
            </>
          )}

          {/* 历史页的分支过滤：只看某一条分支的历史，与底栏「切换分支」是两件事
              （那个会 checkout，这个只换视图）。放在列表上方、只在历史页出现。 */}
          {repo && mode === "history" && (
            <div className="flex shrink-0 items-center gap-1.5 border-b border-line px-2 py-1.5">
              <IconGitBranch size={12} className="shrink-0 text-muted" />
              <span className="min-w-0 max-w-[13rem]">
                <Select
                  variant="ghost"
                  className="max-w-full text-[11.5px] text-ink"
                  ariaLabel={t("查看分支历史", "Branch to view")}
                  value={logBranch}
                  onChange={setLogBranch}
                  options={[
                    { value: "", label: t("所有分支", "All branches") },
                    ...historyBranches.map((item) => ({ value: item.ref, label: item.name })),
                  ]}
                />
              </span>
            </div>
          )}

          <div ref={listRef} className="dsh-scroll min-h-0 flex-1 overflow-y-auto">
            {!git && gitLoading && <p className="px-3 py-3 text-[11.5px] text-faint">{t("读取 Git 状态…", "Loading git status…")}</p>}
            {git && !repo && (
              <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
                <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-muted">
                  <IconGitBranch size={20} />
                </span>
                <p className="text-[12.5px] font-medium text-ink">{t("不是 Git 仓库", "Not a Git repository")}</p>
                <p className="text-[11px] leading-relaxed text-muted">
                  {t("在终端里执行 git init 后，点右上角刷新。", "Run git init in the terminal, then refresh.")}
                </p>
              </div>
            )}
            {repo && mode === "changes" && (
              <>
                {totalCount === 0 && (
                  <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
                    <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-panel-strong text-ok">
                      <IconGitCommit size={20} />
                    </span>
                    <p className="text-[11px] text-muted">{t("没有未提交的改动。", "No uncommitted changes.")}</p>
                  </div>
                )}
                {groups.conflicts.length > 0 && (
                  <ChangeGroup
                    title={t("合并冲突", "Merge")}
                    rows={groups.conflicts}
                    side="conflict"
                    busy={busy}
                    active={selected}
                    onOpen={(row) => void openChange(row, false)}
                  />
                )}
                {groups.staged.length > 0 && (
                  <ChangeGroup
                    title={t("已暂存", "Staged")}
                    rows={groups.staged}
                    side="staged"
                    busy={busy}
                    active={selected}
                    onOpen={(row) => void openChange(row, true)}
                    onStageAll={undefined}
                    onUnstageAll={() => void run(() => unstage())}
                  />
                )}
                {groups.unstaged.length > 0 && (
                  <ChangeGroup
                    title={t("更改", "Changes")}
                    rows={groups.unstaged}
                    side="unstaged"
                    busy={busy}
                    active={selected}
                    onOpen={(row) => void openChange(row, false)}
                    onStage={(path) => void run(() => stage(path))}
                    onDiscard={askDiscard}
                    onStageAll={groups.conflicts.length === 0 ? () => void run(() => stage()) : undefined}
                  />
                )}
                {git?.truncated && (
                  <p className="px-3 py-2 text-[10.5px] text-warn">{t("改动过多，仅显示前 2000 条。", "Too many changes; showing first 2000.")}</p>
                )}
              </>
            )}
            {repo && mode === "history" && (
              <HistoryList
                entries={log}
                loading={logLoading}
                hasMore={logHasMore}
                error={logError}
                remotes={remoteNames}
                onLoadMore={() => void loadMoreLog()}
                onOpen={(entry) => void openCommit(entry)}
              />
            )}
          </div>
        </>
      )}

      {repo && !diff && mode !== "worktrees" && mode !== "prs" && mode !== "issues" && mode !== "discussions" && (
        <div className="shrink-0 border-t border-line px-2 py-1.5 pointer-coarse:py-2">
          <div className="flex items-center gap-1.5">
            <IconGitBranch size={13} className="shrink-0 text-muted pointer-coarse:h-[15px] pointer-coarse:w-[15px]" />
            {/* 分支胶囊按内容收窄：整行拉满会把下面一行挤成两截，也点不出「这是个下拉」。
                触屏上整行大一档（字号 11.5 → 13、上下内边距 4 → 6）：这一行在手机上
                是切分支的唯一入口，11.5px 配 4px 内边距点不准也看不清。 */}
            <span className="min-w-0 max-w-[10rem]">
              <Select
                variant="ghost"
                className="max-w-full text-[11.5px] text-ink pointer-coarse:py-1.5 pointer-coarse:text-[13px]"
                ariaLabel={t("切换分支", "Switch branch")}
                value={git?.branch ?? ""}
                disabled={busy || !branches || branches.names.length === 0}
                placeholder={git?.detached ? t("分离 HEAD", "detached HEAD") : t("选择分支", "Select branch")}
                onChange={(next) => void askCheckout(next)}
                options={(branches?.names ?? (git?.branch ? [git.branch] : [])).map((name) => ({ value: name, label: name }))}
              />
            </span>
            {/*
              有上游才显示这两个数：没有上游时 ahead/behind 恒为 0，摆一个 `↑0 ↓0`
              会让人以为「与远端齐平」，而真相是「根本没有远端可比」。
              为 0 的一侧照样显示（`↓0` 是有信息量的：它说明 fetch 过了、确实没落后）；
              这一条与「增删行数为 0 的一侧不显示」不冲突，那是同一侧的两种状态。
            */}
            {forgeEnabled && !git?.detached && git?.branch && (
              <button
                type="button"
                onClick={() => void syncRemote()}
                disabled={busy}
                aria-label={t("同步（先拉取后推送）", "Sync (pull then push)")}
                title={t("同步：先 pull --ff-only 拉取，再 push 推送本地提交", "Sync: pull --ff-only then push local commits")}
                className="ml-auto shrink-0 rounded px-1.5 py-0.5 font-mono text-[10.5px] text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40 pointer-coarse:py-1 pointer-coarse:text-[12px]"
              >
                {t("同步", "Sync")}
              </button>
            )}
            {git?.upstream && !git?.detached && (
              <span
                className={`shrink-0 font-mono text-[10px] text-faint pointer-coarse:text-[11.5px] ${forgeEnabled && !git?.detached && git?.branch ? "" : "ml-auto"}`}
                title={t(`相对 ${git.upstream}`, `Relative to ${git.upstream}`)}
              >
                <span className={git.ahead ? "text-ink-2" : undefined}>↑{git.ahead ?? 0}</span>{" "}
                <span className={git.behind ? "text-warn" : undefined}>↓{git.behind ?? 0}</span>
              </span>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
