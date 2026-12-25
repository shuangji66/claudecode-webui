import { useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { fetchGitWorktrees, type WorktreeBase } from "../../lib/forge";
import { IconChevronDown, IconGitBranch } from "../common/Icons";
import { Menu, type MenuItem } from "../common/Menu";

/**
 * 新对话页上的「独立工作树」选项。
 *
 * 默认不勾选（在原工作区工作）；勾选后展开基准分支下拉与可选的分支名输入，
 * 首条消息落地创建会话时后端才实际 `git worktree add`（勾选本身不产生任何副作用）。
 */
export function WorktreePicker({ disabled = false }: { disabled?: boolean }) {
  const t = useT();
  const currentWorkspace = useAppStore((s) => s.currentWorkspace);
  const value = useAppStore((s) => s.newChatWorktree);
  const setValue = useAppStore((s) => s.setNewChatWorktree);

  const [bases, setBases] = useState<WorktreeBase[]>([]);
  const [currentBranch, setCurrentBranch] = useState("");
  const [available, setAvailable] = useState(false);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [nameOpen, setNameOpen] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setBases([]);
    setAvailable(false);
    if (!currentWorkspace) return;
    void fetchGitWorktrees(currentWorkspace)
      .then((res) => {
        if (cancelled) return;
        setAvailable(Boolean(res.root) && (res.bases?.length ?? 0) > 0);
        setBases(res.bases ?? []);
        setCurrentBranch(res.current || "");
      })
      .catch(() => {
        if (!cancelled) setAvailable(false);
      });
    return () => {
      cancelled = true;
    };
  }, [currentWorkspace]);

  // 切工作区时旧仓库的分支基准不再适用，重置掉。
  useEffect(() => {
    if (value) setValue(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentWorkspace]);

  if (!available) return null;

  const checked = value !== null;
  const baseRef = value?.from || (currentBranch ? `refs/heads/${currentBranch}` : "") || bases[0]?.ref || "";
  const baseLabel = bases.find((b) => b.ref === baseRef)?.name || currentBranch || t("当前 HEAD", "Current HEAD");

  const branchItems: MenuItem[] = bases.slice(0, 40).map((b) => ({
    id: b.ref,
    label: b.name,
    checked: b.ref === baseRef,
    onSelect: () => setValue({ branch: value?.branch ?? "", from: b.ref }),
  }));

  return (
    <div className="flex w-full flex-wrap items-center gap-1.5">
      <label
        className={`flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11.5px] select-none ${
          disabled ? "opacity-40" : "cursor-pointer"
        } ${checked ? "bg-brand/10 text-brand" : "bg-panel-strong/70 text-ink-2"}`}
        title={t(
          "勾选后，首条消息会在 .claude/worktrees/ 下新建独立工作树并在其中开始这条对话，不改动当前工作区",
          "When checked, the first message creates a separate git worktree under .claude/worktrees/ and starts the session there",
        )}
      >
        <input
          type="checkbox"
          className="h-3 w-3 accent-brand"
          checked={checked}
          disabled={disabled}
          onChange={(e) => setValue(e.target.checked ? { branch: "", from: baseRef } : null)}
        />
        <IconGitBranch size={12} className="shrink-0" />
        <span>{t("独立工作树", "Separate worktree")}</span>
      </label>

      {checked && value && (
        <>
          <button
            type="button"
            disabled={disabled}
            onClick={(e) => setAnchor(e.currentTarget)}
            className="flex max-w-full items-center gap-1 rounded-full bg-panel-strong px-2 py-1 text-[11px] text-ink-2 hover:text-ink disabled:opacity-40"
            title={t("选择工作树的基准分支", "Base branch for the new worktree")}
          >
            <span className="max-w-[180px] truncate">{baseLabel}</span>
            <IconChevronDown size={11} className="shrink-0 text-faint" />
          </button>
          <button
            type="button"
            disabled={disabled}
            onClick={() => setNameOpen((v) => !v)}
            className="rounded-full bg-panel-strong px-2 py-1 text-[11px] text-muted hover:text-ink"
            title={t("可选：指定新分支名称", "Optional: specify branch name")}
          >
            {value.branch ? value.branch : t("自动命名", "Auto name")}
          </button>
          {nameOpen && (
            <input
              autoFocus
              type="text"
              value={value.branch}
              disabled={disabled}
              placeholder={t("分支名（留空自动生成）", "Branch name (auto if empty)")}
              onChange={(e) => setValue({ ...value, branch: e.target.value })}
              className="w-[170px] rounded-md border border-line bg-canvas px-2 py-1 text-[11px] text-ink outline-none focus:border-brand/60"
            />
          )}
        </>
      )}
      <Menu
        open={anchor !== null}
        anchor={anchor}
        items={branchItems}
        onClose={() => setAnchor(null)}
        width={240}
        align="start"
      />
    </div>
  );
}
