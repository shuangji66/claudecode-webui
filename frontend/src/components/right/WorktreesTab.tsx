import { useCallback, useEffect, useMemo, useState } from "react";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import {
  checkoutGitBranch,
  checkoutRemoteGitBranch,
  createGitBranch,
  createGitWorktree,
  deleteGitRemoteBranch,
  deleteGitBranch,
  fetchGitBranchesManage,
  fetchGitRemoteRefs,
  fetchGitWorktrees,
  pruneGitWorktrees,
  removeGitWorktree,
  renameGitBranch,
  type BranchManageResponse,
  type LocalBranchEntry,
  type RemoteBranchEntry,
  type WorktreeListResponse,
} from "../../lib/forge";
import { askConfirm, askPrompt, askWorktreeBranch } from "../common/SystemDialogs";
import { Button } from "../common/Button";
import { branchNameProblem, branchNameProblemText, worktreeNameErrorCode } from "../../lib/branchName";
import { Select } from "../common/Select";
import { Menu, toggleAnchor, type MenuItem } from "../common/Menu";
import { IconGitBranch, IconMore, IconPlus, IconRefresh, IconTrash } from "../common/Icons";

interface Props {
  /** 当前 Git 面板选中的仓库 cwd（可能指向某个 worktree）。 */
  cwd: string;
  /** 当前查看路径（可能是某个 worktree）。 */
  viewCwd: string;
  active: boolean;
  onViewWorktree: (path: string) => void;
  onOpenFileInWorktree?: (path: string) => void;
  /** 分支发生增删改/切换后通知外层 Git 面板刷新状态与分支下拉。 */
  onBranchChanged?: () => void;
}

export function WorktreesTab({ cwd, viewCwd, active, onViewWorktree, onBranchChanged }: Props) {
  const t = useT();
  const [data, setData] = useState<WorktreeListResponse | null>(null);
  const [branchData, setBranchData] = useState<BranchManageResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [createMode, setCreateMode] = useState<"new" | "existing">("new");
  const [branch, setBranch] = useState("");
  const [existingBranch, setExistingBranch] = useState("");
  const [from, setFrom] = useState("");
  const [fetchRemote, setFetchRemote] = useState(false);
  const [creating, setCreating] = useState(false);

  const [branchTab, setBranchTab] = useState<"local" | "remote">("local");
  const [filter, setFilter] = useState("");
  const [newBranchForm, setNewBranchForm] = useState(false);
  const [newBranchName, setNewBranchName] = useState("");
  const [newBranchFrom, setNewBranchFrom] = useState("");

  const [menuAnchor, setMenuAnchor] = useState<HTMLElement | null>(null);
  const [menuBranch, setMenuBranch] = useState<string>("");

  const mainCwd = data?.root || cwd;

  const reload = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [wt, br] = await Promise.all([fetchGitWorktrees(cwd), fetchGitBranchesManage(cwd)]);
      setData(wt);
      setBranchData(br);
      if (!from && wt.current) setFrom(`refs/heads/${wt.current}`);
      if (!newBranchFrom && wt.current) setNewBranchFrom(`refs/heads/${wt.current}`);
    } catch (e) {
      setError(errText(e));
    } finally {
      setLoading(false);
    }
    // from / newBranchFrom 只在首次为空时回填，避免跟随每次请求重建。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cwd]);

  useEffect(() => {
    if (active) void reload();
  }, [cwd, active, reload]);

  const runAction = async (fn: () => Promise<void>, okMsg?: string) => {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await fn();
      if (okMsg) setNotice(okMsg);
      await reload();
      onBranchChanged?.();
      return true;
    } catch (e) {
      setError(errText(e));
      return false;
    } finally {
      setBusy(false);
    }
  };

  const branchRuleError = branch.trim() ? branchNameProblemText(branchNameProblem(branch.trim())!, t) : "";

  const create = async () => {
    if (createMode === "existing" && !existingBranch) {
      setError(t("请选择一个尚未检出的本地分支", "Select a local branch that is not checked out"));
      return;
    }
    if (createMode === "new" && branch.trim() && branchRuleError) {
      setError(branchRuleError);
      return;
    }
    setCreating(true);
    setError("");
    setNotice("");
    let branchName = branch.trim();
    try {
      for (let attempt = 0; ; attempt++) {
        try {
          const res = await createGitWorktree(cwd, {
            branch: createMode === "new" ? branchName : "",
            from: createMode === "new" ? from || "" : "",
            fetch: createMode === "new" ? fetchRemote : false,
            existingBranch: createMode === "existing" ? existingBranch : "",
          });
          setBranch("");
          setExistingBranch("");
          setNotice(t(`已创建工作树 ${res.branch}`, `Created worktree ${res.branch}`));
          await reload();
          onBranchChanged?.();
          onViewWorktree(res.path);
          return;
        } catch (e) {
          const code = createMode === "new" && attempt < 3 ? worktreeNameErrorCode(e) : null;
          if (!code) throw e;
          // 分支已存在 / 目录已存在 / 分支名被服务端判非法：直接弹改名重试框，不让用户重开表单。
          const next = await askWorktreeBranch({
            title: t("修改分支名后重试", "Rename branch and retry"),
            message: errText(e),
            initial: branchName,
          });
          if (next === null) return;
          branchName = next;
        }
      }
    } catch (e) {
      setError(errText(e));
    } finally {
      setCreating(false);
    }
  };

  const remove = async (path: string, forceFirst: boolean) => {
    const ok = await askConfirm({
      title: t("移除工作树？", "Remove worktree?"),
      message: forceFirst
        ? t(`将强制移除「${path}」并丢弃其中未提交改动（分支保留）。`, `Force remove "${path}" and discard its uncommitted changes (branch kept).`)
        : t(`将移除目录「${path}」（分支保留）。`, `Remove directory "${path}" (branch kept).`),
      danger: true,
      confirmText: t("移除", "Remove"),
    });
    if (!ok) return;
    setBusy(true);
    setError("");
    try {
      await removeGitWorktree(cwd, path, { force: forceFirst });
      setNotice(t("已移除工作树（分支已保留）", "Worktree removed (branch kept)"));
      if (viewCwd === path) onViewWorktree(mainCwd);
      await reload();
      onBranchChanged?.();
    } catch (e) {
      const msg = errText(e);
      setBusy(false);
      if (!forceFirst && /未提交|modified|untracked|dirty/i.test(msg)) {
        await remove(path, true);
      } else {
        setError(msg);
      }
      return;
    }
    setBusy(false);
  };

  const pruneWorktrees = async () => {
    const ok = await askConfirm({
      title: t("清理失效工作树登记？", "Prune stale worktree entries?"),
      message: t("移除目录已被手动删除的工作树登记信息，不影响现存目录与分支。", "Clean up registrations for missing worktree directories. Existing folders and branches are untouched."),
      confirmText: t("清理", "Prune"),
    });
    if (!ok) return;
    await runAction(() => pruneGitWorktrees(cwd).then(() => undefined), t("已清理失效登记", "Pruned stale entries"));
  };

  const checkoutLocal = async (b: LocalBranchEntry) => {
    const ok = await askConfirm({
      title: t("切换分支？", "Switch branch?"),
      message: t(`将在主工作区切换到「${b.name}」。`, `Switch main worktree to "${b.name}".`),
      confirmText: t("切换", "Switch"),
    });
    if (!ok) return;
    void runAction(async () => {
      await checkoutGitBranch(mainCwd, b.name);
      onViewWorktree(mainCwd);
    }, t(`已切换到 ${b.name}`, `Switched to ${b.name}`));
  };

  const checkoutRemote = async (r: RemoteBranchEntry) => {
    const info = splitRemoteRef(r.name, branchData?.remotes);
    const shortName = info.branch;
    const ok = await askConfirm({
      title: info.isRemote ? t("检出远程分支？", "Check out remote branch?") : t("检出本地引用？", "Check out local ref?"),
      message: info.isRemote
        ? t(
            `在主工作区检出「${r.name}」为本地分支「${shortName}」。`,
            `Check out "${r.name}" as local branch "${shortName}" in main worktree.`,
          )
        : t(
            `「${r.name}」不对应已配置的远程仓库，将按本地引用检出为本地分支「${shortName}」。`,
            `"${r.name}" is not a configured remote branch; check out as local branch "${shortName}".`,
          ),
      confirmText: t("检出", "Check out"),
    });
    if (!ok) return;
    void runAction(async () => {
      const res = await checkoutRemoteGitBranch(mainCwd, r.ref);
      onViewWorktree(mainCwd);
      setNotice(t(`已检出 ${res.branch || shortName}`, `Checked out ${res.branch || shortName}`));
    });
  };

  const worktreeForRemote = async (r: RemoteBranchEntry) => {
    const { branch: shortName } = splitRemoteRef(r.name, branchData?.remotes);
    const local = (branchData?.local ?? []).find((b) => b.name === shortName);
    await runAction(async () => {
      const res = await createGitWorktree(cwd, local
        ? { existingBranch: shortName }
        : { branch: shortName, from: r.ref });
      setNotice(t(`已基于 ${r.name} 创建工作树`, `Created worktree from ${r.name}`));
      onViewWorktree(res.path);
    });
  };

  const deleteBranch = async (b: LocalBranchEntry, force: boolean) => {
    const ok = await askConfirm({
      title: force ? t(`强制删除「${b.name}」？`, `Force delete "${b.name}"?`) : t(`删除分支「${b.name}」？`, `Delete branch "${b.name}"?`),
      message: force
        ? t("将以 -D 删除，未合并的提交引用会丢失且不可撤销。", "Deletes with -D; unmerged commit refs are lost and cannot be recovered.")
        : t("仅当分支已合并时可删除（-d）。", "Git only allows deleting merged branches (-d)."),
      danger: true,
      confirmText: t("删除", "Delete"),
    });
    if (!ok) return;
    await runAction(async () => {
      await deleteGitBranch(mainCwd, b.name, force);
    }, t(`已删除分支 ${b.name}`, `Deleted branch ${b.name}`));
  };

  const renameBranch = async (b: LocalBranchEntry) => {
    const name = await askPrompt({
      title: t(`重命名分支「${b.name}」`, `Rename branch "${b.name}"`),
      initial: b.name,
      confirmText: t("重命名", "Rename"),
    });
    if (!name || name.trim() === b.name) return;
    await runAction(async () => {
      await renameGitBranch(mainCwd, b.name, name.trim());
    }, t(`已重命名为 ${name.trim()}`, `Renamed to ${name.trim()}`));
  };

  /** 删除远程分支：远端还在 → 走 gh/glab 删远端分支（本地分支保留）；远端已不在 → 只清本地跟踪引用。
   *  首段不是已配置 remote（如 `pr1/head`）时只是本地引用，直接清理本地引用。 */
  const removeRemote = async (r: RemoteBranchEntry) => {
    const info = splitRemoteRef(r.name, branchData?.remotes);
    const shortName = info.branch;
    const ok = await askConfirm({
      title: info.isRemote
        ? t(`删除远程分支「${r.name}」？`, `Delete remote branch "${r.name}"?`)
        : t(`删除本地引用「${r.name}」？`, `Delete local ref "${r.name}"?`),
      message: info.isRemote
        ? t(
            `远端存在时删除远端分支（保留本地分支）；远端已删除时仅清理本地跟踪引用。`,
            `Deletes the remote branch if present (local branch kept), otherwise cleans up the local tracking ref.`,
          )
        : t(
            `它不是已配置远程仓库的分支（常见于手动 fetch PR 生成的本地引用），只删除本地引用，不影响远端与本地分支。`,
            `Not a branch of a configured remote (often from manually fetching a PR). Only removes this local ref.`,
          ),
      danger: true,
      confirmText: t("删除", "Delete"),
    });
    if (!ok) return;
    await runAction(async () => {
      const res = await deleteGitRemoteBranch(cwd, { ref: r.ref });
      setNotice(
        res.deleted_remote
          ? t(`已删除远端分支 ${shortName}（本地分支已保留）`, `Deleted remote branch ${shortName} (local branch kept)`)
          : info.isRemote
            ? t(`远端已无 ${shortName}，已清理本地缓存引用`, `Remote ${shortName} already gone; cleaned local ref`)
            : t(`已清理本地引用 ${r.name}`, `Cleaned local ref ${r.name}`),
      );
    });
  };

  const pruneRemoteRefs = async () => {
    const ok = await askConfirm({
      title: t("清理失效远程引用？", "Prune stale remote refs?"),
      message: t("执行 git fetch --prune，删除远端已不存在的本地跟踪引用（如 origin/topic-a），并清理 pr1/head 这类不属于已配置远程仓库的孤立本地引用，不影响本地分支。", "Run git fetch --prune to remove local tracking refs whose remote branches are gone, and remove orphaned refs under refs/remotes/ (e.g. pr1/head). Local branches are kept."),
      danger: true,
      confirmText: t("清理", "Prune"),
    });
    if (!ok) return;
    await runAction(async () => {
      await deleteGitRemoteBranch(cwd, { pruneAll: true, remote: "origin" });
    }, t("已同步并清理远端已删除分支的本地引用（git fetch --prune）", "Pruned stale remote-tracking refs (git fetch --prune)"));
  };

  const pullRemoteRefs = async () => {
    await runAction(async () => {
      await fetchGitRemoteRefs(cwd);
    }, t("已拉取远程分支引用", "Fetched remote branches"));
  };

  const bases = data?.bases ?? [];
  const localBranches = branchData?.local ?? [];
  const remoteBranches = branchData?.remote ?? [];
  const availableExisting = localBranches.filter((b) => !b.checked_out_at);

  useEffect(() => {
    if (availableExisting.length && !availableExisting.some((b) => b.name === existingBranch)) {
      setExistingBranch(availableExisting[0].name);
    }
  }, [availableExisting, existingBranch]);

  const q = filter.trim().toLowerCase();
  const filteredLocal = useMemo(
    () => localBranches.filter((b) => !q || b.name.toLowerCase().includes(q)),
    [localBranches, q],
  );
  const filteredRemote = useMemo(
    () => remoteBranches.filter((b) => !q || b.name.toLowerCase().includes(q)),
    [remoteBranches, q],
  );
  const hasMissingDir = (data?.worktrees ?? []).some((w) => !w.exists || w.prunable);

  const menuItems: MenuItem[] = useMemo(() => {
    const b = localBranches.find((x) => x.name === menuBranch);
    if (!b) return [];
    const items: MenuItem[] = [
      { id: "rename", label: t("重命名分支", "Rename branch"), onSelect: () => void renameBranch(b) },
      {
        id: "delete",
        label: b.merged ? t("删除分支（已合并）", "Delete branch (merged)") : t("删除分支（-d 校验）", "Delete branch (-d)"),
        danger: true,
        onSelect: () => void deleteBranch(b, false),
      },
    ];
    if (!b.merged) {
      items.push({
        id: "force-delete",
        label: t("强制删除分支", "Force delete branch"),
        danger: true,
        onSelect: () => void deleteBranch(b, true),
      });
    }
    return items;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [localBranches, menuBranch]);

  return (
    <div className="space-y-2.5 p-2.5">
      <div className="flex items-center justify-between px-0.5">
        <span className="text-[11.5px] font-medium text-ink-2">
          {t(`工作树（${data?.worktrees.length ?? 0}）`, `Worktrees (${data?.worktrees.length ?? 0})`)}
        </span>
        <div className="flex items-center gap-1">
          {hasMissingDir && (
            <button
              type="button"
              onClick={() => void pruneWorktrees()}
              className="rounded-md px-1.5 py-1 text-[10.5px] text-warn hover:bg-black/5"
              title={t("清理目录已被手动删除的工作树登记", "Prune stale worktree registrations")}
            >
              {t("清理失效", "Prune")}
            </button>
          )}
          <button
            type="button"
            onClick={() => void reload()}
            disabled={loading}
            aria-label={t("刷新工作树列表", "Refresh worktrees")}
            className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40"
          >
            <IconRefresh size={13} />
          </button>
        </div>
      </div>

      {error && <div className="rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">{error}</div>}
      {notice && <div className="rounded-md bg-ok/10 px-2 py-1.5 text-[11px] text-ok">{notice}</div>}

      <div className="space-y-1.5">
        {(data?.worktrees ?? []).map((w) => {
          const isViewing = viewCwd === w.path;
          const relName = w.is_main ? t("主工作区", "Main checkout") : w.path.split("/").slice(-2).join("/");
          return (
            <div
              key={w.path}
              className={`rounded-lg border px-2.5 py-2 ${
                isViewing ? "border-brand/40 bg-brand/[0.05]" : "border-line bg-canvas"
              }`}
            >
              <div className="flex items-start justify-between gap-2">
                <button
                  type="button"
                  onClick={() => onViewWorktree(w.path)}
                  className="min-w-0 flex-1 text-left"
                  title={w.path}
                >
                  <div className="flex flex-wrap items-center gap-1.5">
                    <IconGitBranch size={12} className="shrink-0 text-muted" />
                    <span className="truncate text-[12px] font-medium text-ink">
                      {w.branch || (w.detached ? w.head?.slice(0, 8) : t("未知", "unknown"))}
                    </span>
                    {w.is_main && (
                      <span className="shrink-0 rounded bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
                        {t("主目录", "main")}
                      </span>
                    )}
                    {w.locked && (
                      <span className="shrink-0 rounded bg-warn/10 px-1.5 py-0.5 text-[10px] text-warn">
                        {t("已锁定", "locked")}
                      </span>
                    )}
                    {isViewing && <span className="shrink-0 text-[10px] text-brand">{t("正在查看", "viewing")}</span>}
                  </div>
                  {!w.exists && (
                    <p className="mt-0.5 text-[10.5px] text-warn">
                      {t("目录已不存在（点上方「清理失效」移除登记）", "Directory missing on disk (use Prune above)")}
                    </p>
                  )}
                </button>
                <div className="flex shrink-0 items-center gap-1">
                  {!w.is_main && !isViewing && (
                    <Button size="sm" variant="ghost" onClick={() => onViewWorktree(w.path)}>
                      {t("查看", "View")}
                    </Button>
                  )}
                  {!w.is_main && w.managed && (
                    <Button
                      size="sm"
                      variant="ghost"
                      icon={<IconTrash size={12} />}
                      title={t(`移除 ${relName}`, `Remove ${relName}`)}
                      onClick={() => void remove(w.path, false)}
                    >
                      {t("移除", "Remove")}
                    </Button>
                  )}
                </div>
              </div>
            </div>
          );
        })}
      </div>

      {/* 新建工作树 */}
      <div className="rounded-lg border border-line p-2.5">
        <div className="mb-2 flex items-center justify-between gap-2">
          <p className="text-[11.5px] font-medium text-ink-2">{t("新建独立工作树", "Create worktree")}</p>
          <div className="flex rounded-md bg-panel-strong p-0.5 text-[10.5px]">
            <button
              type="button"
              onClick={() => setCreateMode("new")}
              className={`rounded px-2 py-0.5 ${createMode === "new" ? "bg-canvas text-ink shadow-sm" : "text-muted"}`}
            >
              {t("新分支", "New branch")}
            </button>
            <button
              type="button"
              onClick={() => setCreateMode("existing")}
              className={`rounded px-2 py-0.5 ${createMode === "existing" ? "bg-canvas text-ink shadow-sm" : "text-muted"}`}
            >
              {t("已有分支", "Existing")}
            </button>
          </div>
        </div>
        <div className="space-y-2">
          {createMode === "new" ? (
            <>
              <input
                type="text"
                value={branch}
                onChange={(e) => setBranch(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing && !branchRuleError) void create();
                }}
                aria-invalid={!!branchRuleError}
                placeholder={t("新分支名（留空自动生成 ccweb/…）", "New branch name (auto ccweb/… if empty)")}
                className={`w-full rounded-md border bg-canvas px-2 py-1.5 text-[11.5px] text-ink outline-none ${
                  branchRuleError ? "border-danger/60" : "border-line-strong"
                }`}
              />
              {branchRuleError && <p className="text-[11px] text-danger">{branchRuleError}</p>}
              <div className="flex items-center gap-2">
                <span className="shrink-0 text-[11px] text-muted">{t("基准", "Base")}</span>
                <div className="min-w-0 flex-1">
                  <Select
                    variant="pill"
                    ariaLabel={t("工作树基准分支", "Worktree base branch")}
                    value={from || bases[0]?.ref || ""}
                    options={
                      bases.length
                        ? bases.map((b) => ({ value: b.ref, label: b.name }))
                        : [{ value: "", label: t("当前 HEAD", "Current HEAD") }]
                    }
                    onChange={(v) => setFrom(v)}
                    menuWidth={240}
                  />
                </div>
              </div>
              {from.startsWith("refs/remotes/") && (
                <label className="flex items-center gap-1.5 text-[11px] text-muted select-none">
                  <input
                    type="checkbox"
                    checked={fetchRemote}
                    onChange={(e) => setFetchRemote(e.target.checked)}
                    className="accent-brand"
                  />
                  {t("创建前先从远端拉取最新该分支", "Fetch latest of this remote branch first")}
                </label>
              )}
            </>
          ) : (
            <div>
              {availableExisting.length > 0 ? (
                <Select
                  variant="pill"
                  ariaLabel={t("选择已有分支", "Select existing branch")}
                  value={existingBranch}
                  options={availableExisting.map((b) => ({ value: b.name, label: b.name }))}
                  onChange={setExistingBranch}
                  menuWidth={240}
                />
              ) : (
                <p className="text-[11px] text-muted">
                  {t("所有本地分支都已在某个工作树中检出。", "Every local branch is already checked out in a worktree.")}
                </p>
              )}
            </div>
          )}
          <div className="flex items-center justify-end">
            <Button
              size="sm"
              variant="primary"
              icon={<IconPlus size={12} />}
              disabled={creating || (createMode === "existing" && !availableExisting.length) || (createMode === "new" && !!branchRuleError)}
              onClick={() => void create()}
            >
              {creating ? t("创建中…", "Creating…") : t("创建并查看", "Create & view")}
            </Button>
          </div>
        </div>
      </div>

      {/* 分支管理 */}
      <div className="rounded-lg border border-line p-2.5 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setBranchTab("local")}
              className={`text-[11.5px] font-medium ${branchTab === "local" ? "text-ink" : "text-muted hover:text-ink"}`}
            >
              {t(`本地分支（${localBranches.length}）`, `Local (${localBranches.length})`)}
            </button>
            <button
              type="button"
              onClick={() => setBranchTab("remote")}
              className={`text-[11.5px] font-medium ${branchTab === "remote" ? "text-ink" : "text-muted hover:text-ink"}`}
            >
              {t(`远程分支（${remoteBranches.length}）`, `Remote (${remoteBranches.length})`)}
            </button>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => void pullRemoteRefs()}
              disabled={busy}
              title={t("git fetch 更新远程分支列表（如 origin/topic-a）", "git fetch to update remote branches (e.g. origin/topic-a)")}
              className="rounded-md px-1.5 py-1 text-[10.5px] text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40"
            >
              {t("拉取远程", "Fetch")}
            </button>
            {branchTab === "remote" && (
              <button
                type="button"
                onClick={() => void pruneRemoteRefs()}
                disabled={busy}
                title={t("执行 git fetch --prune：清理远端已不存在分支的本地跟踪引用（如合并后留下的 origin/topic-a）", "git fetch --prune: clean up local refs for branches deleted on the remote")}
                className="rounded-md px-1.5 py-1 text-[10.5px] text-muted hover:bg-black/5 hover:text-ink disabled:opacity-40"
              >
                {t("清理失效", "Prune")}
              </button>
            )}
            <button
              type="button"
              onClick={() => setNewBranchForm((v) => !v)}
              aria-expanded={newBranchForm}
              className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
              aria-label={t("新建分支", "New branch")}
              title={t("新建本地分支", "Create local branch")}
            >
              <IconPlus size={13} />
            </button>
          </div>
        </div>

        {newBranchForm && (
          <div className="space-y-2 rounded-md border border-line bg-panel-strong/40 p-2">
            <input
              type="text"
              value={newBranchName}
              onChange={(e) => setNewBranchName(e.target.value)}
              placeholder={t("分支名，如 fix/topic-a", "Branch name, e.g. fix/topic-a")}
              className="w-full rounded-md border border-line-strong bg-canvas px-2 py-1.5 text-[11.5px] text-ink outline-none"
            />
            <div className="flex items-center gap-2">
              <span className="shrink-0 text-[11px] text-muted">{t("起点", "From")}</span>
              <div className="min-w-0 flex-1">
                <Select
                  variant="pill"
                  ariaLabel={t("新分支起点", "New branch base")}
                  value={newBranchFrom || bases[0]?.ref || ""}
                  options={bases.map((b) => ({ value: b.ref, label: b.name }))}
                  onChange={setNewBranchFrom}
                  menuWidth={240}
                />
              </div>
            </div>
            <div className="flex justify-end gap-1.5">
              <Button
                size="sm"
                disabled={busy || !newBranchName.trim()}
                onClick={() => {
                  const name = newBranchName.trim();
                  void runAction(async () => {
                    await createGitBranch(mainCwd, { branch: name, from: newBranchFrom || undefined });
                    setNewBranchName("");
                    setNewBranchForm(false);
                  }, t(`已创建分支 ${name}`, `Created branch ${name}`));
                }}
              >
                {t("仅创建", "Create only")}
              </Button>
              <Button
                size="sm"
                variant="primary"
                disabled={busy || !newBranchName.trim()}
                onClick={() => {
                  const name = newBranchName.trim();
                  void runAction(async () => {
                    await createGitBranch(mainCwd, { branch: name, from: newBranchFrom || undefined, checkout: true });
                    setNewBranchName("");
                    setNewBranchForm(false);
                    onViewWorktree(mainCwd);
                  }, t(`已创建并切换到 ${name}`, `Created & switched to ${name}`));
                }}
              >
                {t("创建并切换", "Create & switch")}
              </Button>
            </div>
          </div>
        )}

        <input
          type="text"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder={t("筛选分支名（如 topic-a）", "Filter branches (e.g. topic-a)")}
          className="w-full rounded-md border border-line bg-canvas px-2 py-1 text-[11px] text-ink outline-none"
        />

        <div className="space-y-1">
          {branchTab === "local"
            ? filteredLocal.map((b) => {
                const occupiedHere = b.checked_out_at && b.checked_out_at !== mainCwd;
                return (
                  <div key={b.name} className="rounded-md border border-line/70 bg-canvas px-2 py-1.5">
                    <div className="flex items-center justify-between gap-1.5">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1">
                          <span className="truncate text-[11.5px] font-medium text-ink">{b.name}</span>
                          {b.current && (
                            <span className="rounded bg-brand/10 px-1 py-0.5 text-[9.5px] text-brand">{t("当前", "current")}</span>
                          )}
                          {!b.merged && (
                            <span className="rounded bg-warn/10 px-1 py-0.5 text-[9.5px] text-warn">{t("未合并", "unmerged")}</span>
                          )}
                          {b.checked_out_at && !b.current && (
                            <span className="truncate text-[9.5px] text-muted" title={b.checked_out_at}>
                              {occupiedHere
                                ? t("在工作树", "in worktree")
                                : t("在主目录", "in main")}
                            </span>
                          )}
                        </div>
                        {b.upstream && <div className="truncate text-[10px] text-faint">↑ {b.upstream}</div>}
                      </div>
                      <div className="flex shrink-0 items-center gap-0.5">
                        {!b.checked_out_at && (
                          <>
                            <Button size="sm" variant="ghost" disabled={busy} onClick={() => void checkoutLocal(b)}>
                              {t("切换", "Switch")}
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              disabled={busy}
                              title={t("为该分支创建独立工作树", "Create a worktree for this branch")}
                              onClick={() =>
                                void runAction(async () => {
                                  const res = await createGitWorktree(cwd, { existingBranch: b.name });
                                  onViewWorktree(res.path);
                                }, t(`已为 ${b.name} 创建工作树`, `Worktree created for ${b.name}`))
                              }
                            >
                              {t("工作树", "Worktree")}
                            </Button>
                          </>
                        )}
                        <button
                          type="button"
                          aria-label={t(`管理分支 ${b.name}`, `Manage branch ${b.name}`)}
                          onClick={(e) => {
                            const anchor = e.currentTarget;
                            setMenuBranch(b.name);
                            setMenuAnchor((prev) => toggleAnchor(prev, anchor));
                          }}
                          className="rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
                        >
                          <IconMore size={13} />
                        </button>
                      </div>
                    </div>
                  </div>
                );
              })
            : filteredRemote.map((r) => {
                const info = splitRemoteRef(r.name, branchData?.remotes);
                const shortName = info.branch;
                const local = localBranches.find((b) => b.name === shortName);
                const canCreateWt = local ? !local.checked_out_at : true;
                return (
                  <div key={r.ref} className="rounded-md border border-line/70 bg-canvas px-2 py-1.5">
                    <div className="flex items-center justify-between gap-1.5">
                      <div className="min-w-0 flex-1">
                        <span className="block truncate text-[11.5px] font-medium text-ink">{r.name}</span>
                        {local && (
                          <span className="text-[10px] text-faint">
                            {local.checked_out_at ? t("本地同名分支已检出", "Local branch checked out") : t(`已有本地分支 ${shortName}`, `Local ${shortName} exists`)}
                          </span>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-0.5">
                        <Button size="sm" variant="ghost" disabled={busy} onClick={() => void checkoutRemote(r)}>
                          {t("检出", "Check out")}
                        </Button>
                        {canCreateWt && (
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={busy}
                            title={t("用该远程分支创建独立工作树（不占用主目录）", "Open a worktree from this remote branch")}
                            onClick={() => void worktreeForRemote(r)}
                          >
                            {t("工作树", "Worktree")}
                          </Button>
                        )}
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-danger hover:bg-danger/10"
                          disabled={busy}
                          title={
                            info.isRemote
                              ? t("删除远端分支（远端已删则只清理本地引用）", "Delete remote branch (or clean local ref if already gone)")
                              : t("只删除本地引用（非已配置远程仓库的分支）", "Delete local ref only (not a configured remote branch)")
                          }
                          onClick={() => void removeRemote(r)}
                        >
                          {t("删除", "Delete")}
                        </Button>
                      </div>
                    </div>
                  </div>
                );
              })}
          {branchTab === "local" && !filteredLocal.length && (
            <p className="py-1 text-[11px] text-faint">{t("没有匹配的本地分支", "No matching local branches")}</p>
          )}
          {branchTab === "remote" && !filteredRemote.length && (
            <p className="py-1 text-[11px] text-faint">{t("没有匹配的远程分支，可点「拉取远程」获取最新引用", "No matching remote branches; click Fetch to update")}</p>
          )}
        </div>
      </div>

      <Menu
        open={menuAnchor !== null}
        anchor={menuAnchor}
        items={menuItems}
        onClose={() => setMenuAnchor(null)}
        width={184}
      />
    </div>
  );
}

/** 把 `origin/feature/x` 拆成 remote 与分支名；首段不在已知 remote 列表里（如 `pr1/head`）时视为纯本地引用。 */
function splitRemoteRef(name: string, knownRemotes?: string[]): { remote: string; branch: string; isRemote: boolean } {
  const slash = name.indexOf("/");
  if (slash < 0) return { remote: "", branch: name, isRemote: false };
  const remote = name.slice(0, slash);
  const rest = name.slice(slash + 1);
  if (knownRemotes && !knownRemotes.includes(remote)) {
    return { remote: "", branch: name.replace(/\//g, "-"), isRemote: false };
  }
  return { remote, branch: rest, isRemote: true };
}
