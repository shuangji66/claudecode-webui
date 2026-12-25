import { useCallback, useEffect, useState } from "react";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import {
  createGitWorktree,
  fetchGitWorktrees,
  removeGitWorktree,
  type WorktreeListResponse,
} from "../../lib/forge";
import { askConfirm } from "../common/SystemDialogs";
import { Button } from "../common/Button";
import { Select } from "../common/Select";
import { IconGitBranch, IconPlus, IconRefresh, IconTrash } from "../common/Icons";

interface Props {
  /** 当前 Git 面板选中的仓库 cwd。 */
  cwd: string;
  /** 当前查看路径（可能是某个 worktree）。 */
  viewCwd: string;
  active: boolean;
  onViewWorktree: (path: string) => void;
  onOpenFileInWorktree?: (path: string) => void;
}

export function WorktreesTab({ cwd, viewCwd, active, onViewWorktree }: Props) {
  const t = useT();
  const [data, setData] = useState<WorktreeListResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [branch, setBranch] = useState("");
  const [from, setFrom] = useState("");
  const [fetchRemote, setFetchRemote] = useState(false);
  const [creating, setCreating] = useState(false);

  const reload = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const res = await fetchGitWorktrees(cwd);
      setData(res);
      if (!from && res.current) setFrom(`refs/heads/${res.current}`);
    } catch (e) {
      setError(errText(e));
    } finally {
      setLoading(false);
    }
  }, [cwd, from]);

  useEffect(() => {
    if (active) void reload();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cwd, active]);

  const create = async () => {
    setCreating(true);
    setError("");
    setNotice("");
    try {
      const res = await createGitWorktree(cwd, {
        branch: branch.trim(),
        from: fetchRemote ? from : from || "",
        fetch: fetchRemote,
      });
      setBranch("");
      setNotice(t(`已创建工作树 ${res.branch}`, `Created worktree ${res.branch}`));
      await reload();
      onViewWorktree(res.path);
    } catch (e) {
      setError(errText(e));
    } finally {
      setCreating(false);
    }
  };

  const remove = async (path: string, branchName: string | undefined, forceFirst: boolean) => {
    const ok = await askConfirm({
      title: t("移除工作树？", "Remove worktree?"),
      message: forceFirst
        ? t(
            `目录 ${path} 存在未提交改动。强制移除将丢弃这些未提交改动（分支保留）。`,
            `${path} has uncommitted changes. Forcing removal discards them (branch is kept).`,
          )
        : t(
            `将移除工作树目录 ${path}。仅当工作树干净（无未提交改动）时成功；分支默认保留。`,
            `Removes worktree directory ${path}. Succeeds only when clean; the branch is kept.`,
          ),
      danger: true,
      confirmText: t("移除", "Remove"),
    });
    if (!ok) return;
    setError("");
    try {
      await removeGitWorktree(cwd, path, { force: forceFirst });
      setNotice(t("已移除工作树（分支已保留）", "Worktree removed (branch kept)"));
      if (viewCwd === path) onViewWorktree(cwd);
      await reload();
    } catch (e) {
      const msg = errText(e);
      if (!forceFirst && /未提交|dirty|modified|untracked/i.test(msg)) {
        await remove(path, branchName, true);
      } else {
        setError(msg);
      }
    }
  };

  const bases = data?.bases ?? [];

  return (
    <div className="space-y-2.5 p-2.5">
      <div className="flex items-center justify-between px-0.5">
        <span className="text-[11.5px] font-medium text-ink-2">
          {t(`工作树（${data?.worktrees.length ?? 0}）`, `Worktrees (${data?.worktrees.length ?? 0})`)}
        </span>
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

      {error && <div className="rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">{error}</div>}
      {notice && <div className="rounded-md bg-ok/10 px-2 py-1.5 text-[11px] text-ok">{notice}</div>}

      <div className="space-y-1.5">
        {(data?.worktrees ?? []).map((w) => {
          const isViewing = viewCwd === w.path;
          const relName = w.is_main
            ? t("主工作区", "Main checkout")
            : w.path.split("/").slice(-2).join("/");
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
                  <div className="flex items-center gap-1.5">
                    <IconGitBranch size={12} className="shrink-0 text-muted" />
                    <span className="truncate text-[12px] font-medium text-ink">
                      {w.branch || (w.detached ? w.head?.slice(0, 8) : t("未知", "unknown"))}
                    </span>
                    {w.is_main && (
                      <span className="shrink-0 rounded bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
                        {t("主目录", "main")}
                      </span>
                    )}
                    {isViewing && (
                      <span className="shrink-0 text-[10px] text-brand">{t("正在查看", "viewing")}</span>
                    )}
                  </div>
                  {!w.exists && (
                    <p className="mt-0.5 text-[10.5px] text-warn">{t("目录已不存在（可在终端 git worktree prune）", "Directory missing on disk")}</p>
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
                      onClick={() => void remove(w.path, w.branch, false)}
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
        <p className="mb-2 text-[11.5px] font-medium text-ink-2">{t("新建独立工作树", "Create worktree")}</p>
        <div className="space-y-2">
          <input
            type="text"
            value={branch}
            onChange={(e) => setBranch(e.target.value)}
            placeholder={t("新分支名（留空自动生成）", "New branch name (optional)")}
            className="w-full rounded-md border border-line-strong bg-canvas px-2 py-1.5 text-[11.5px] text-ink outline-none"
          />
          <div className="flex items-center gap-2">
            <span className="shrink-0 text-[11px] text-muted">{t("基准", "Base")}</span>
            <div className="min-w-0 flex-1">
              <Select
                variant="pill"
                ariaLabel={t("工作树基准分支", "Worktree base branch")}
                value={from || (bases[0]?.ref ?? "")}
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
          <div className="flex items-center justify-end">
            <Button
              size="sm"
              variant="primary"
              icon={<IconPlus size={12} />}
              disabled={creating}
              onClick={() => void create()}
            >
              {creating ? t("创建中…", "Creating…") : t("创建并查看", "Create & view")}
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}
