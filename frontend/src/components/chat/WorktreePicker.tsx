import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useAppStore } from "../../store/useAppStore";
import { useT } from "../../lib/i18n";
import { fetchGitWorktrees, type WorktreeBase } from "../../lib/forge";
import { groupWorktreeBases, remoteBranchParts, type WorktreeBaseRow } from "../../lib/worktreeBases";
import { hasFinePointer } from "../../lib/pointer";
import { PORTAL_ATTR, useAnchoredPanel, useDismiss } from "../common/Menu";
import { IconCheck, IconChevronDown, IconGitBranch, IconPencil, IconPlus, IconSearch } from "../common/Icons";
import { WorktreeBranchDialog } from "../common/WorktreeBranchDialog";

/** 基准分支菜单里的一行（图标 + 分支名 + 可选标签 + 选中对勾）。 */
function BaseRow({
  row,
  selected,
  onPick,
  t,
}: {
  row: WorktreeBaseRow;
  selected: boolean;
  onPick: (ref: string) => void;
  t: (zh: string, en: string) => string;
}) {
  const parts = remoteBranchParts(row.base);
  const tagText =
    row.tag === "current"
      ? t("当前分支", "Current")
      : row.tag === "default"
        ? t("远程默认", "Remote default")
        : "";
  return (
    <button
      type="button"
      role="menuitemradio"
      aria-checked={selected}
      onClick={() => onPick(row.base.ref)}
      className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[11.5px] text-ink hover:bg-panel-strong"
    >
      <IconGitBranch size={13} className="shrink-0 text-muted" />
      <span className="min-w-0 flex-1 truncate font-mono text-[11.5px]">
        {parts.prefix && <span className="text-faint">{parts.prefix}</span>}
        {parts.rest}
      </span>
      {tagText && (
        <span className="shrink-0 rounded bg-panel-strong px-1.5 py-0.5 text-[10px] leading-[1.2] text-muted">
          {tagText}
        </span>
      )}
      {selected && <IconCheck size={13} className="shrink-0 text-brand" />}
    </button>
  );
}

/**
 * 新对话页上的「独立工作树」选项。
 *
 * 默认不勾选（在原工作区工作）；勾选后展开基准分支选择器：
 * - 选择器菜单带搜索框、当前分支 / 远程默认标签与分支图标，按本地分支和各远程
 *   分组列出基准分支；
 * - 菜单底部是「指定新分支名称… / 自动命名」入口，点开命名弹窗（对齐 DSH 的
 *   工作树菜单：自动命名收进选择器里，不再单独占一颗胶囊）。
 *
 * 首条消息落地创建会话时后端才实际 `git worktree add`（勾选本身不产生任何副作用）。
 * 勾选与已选分支按工作区缓存在本机（`lib/worktreeDraft`），切走再回到草稿页不丢。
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
  const [query, setQuery] = useState("");
  const [nameOpen, setNameOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    let cancelled = false;
    setBases([]);
    setAvailable(false);
    if (!currentWorkspace) return;
    void fetchGitWorktrees(currentWorkspace)
      .then((res) => {
        if (cancelled) return;
        const nextBases = res.bases ?? [];
        setAvailable(Boolean(res.root) && nextBases.length > 0);
        setBases(nextBases);
        setCurrentBranch(res.current || "");
        // 缓存里的基准分支可能已在这个仓库里被删掉（或来自另一个仓库）：
        // 分支列表到齐后就回落到现在分支或第一个基准，别把失效的 ref 发给后端。
        if (nextBases.length > 0 && useAppStore.getState().currentWorkspace === currentWorkspace) {
          const selected = useAppStore.getState().newChatWorktree;
          if (selected && !nextBases.some((b) => b.ref === selected.from)) {
            const currentRef = res.current ? `refs/heads/${res.current}` : "";
            const fallback =
              (currentRef && nextBases.some((b) => b.ref === currentRef) ? currentRef : nextBases[0]?.ref) || "";
            if (fallback) setValue({ branch: selected.branch, from: fallback });
          }
        }
      })
      .catch(() => {
        if (!cancelled) setAvailable(false);
      });
    return () => {
      cancelled = true;
    };
  }, [currentWorkspace, setValue]);

  const checked = value !== null;

  // 取消勾选（或切走草稿被清空）时收起菜单与命名弹窗。
  useEffect(() => {
    if (checked) return;
    setAnchor(null);
    setQuery("");
    setNameOpen(false);
  }, [checked]);

  useEffect(() => {
    if (disabled) {
      setAnchor(null);
      setQuery("");
    }
  }, [disabled]);

  const effectiveFrom = useMemo(() => {
    if (value?.from && bases.some((b) => b.ref === value.from)) return value.from;
    const currentRef = currentBranch ? `refs/heads/${currentBranch}` : "";
    if (currentRef && bases.some((b) => b.ref === currentRef)) return currentRef;
    return bases[0]?.ref || "";
  }, [value?.from, bases, currentBranch]);

  const open = anchor !== null;
  const width = typeof window === "undefined" ? 340 : Math.min(340, Math.max(220, window.innerWidth - 24));
  const pos = useAnchoredPanel(anchor, open, width, 420, "end");

  const closeMenu = useCallback(
    (restoreFocus = false) => {
      const trigger = anchor;
      setAnchor(null);
      setQuery("");
      if (restoreFocus) queueMicrotask(() => trigger?.focus());
    },
    [anchor],
  );
  const dismiss = useCallback(() => closeMenu(), [closeMenu]);
  useDismiss(open, menuRef, anchor, dismiss);

  const shown = open && pos !== null;
  // 桌面打开菜单就把焦点放进搜索框；触屏不主动弹软键盘（对齐 DSH 的 skipAutoFocusOnTouch）。
  useEffect(() => {
    if (!shown) return;
    if (hasFinePointer()) searchRef.current?.focus({ preventScroll: true });
  }, [shown]);

  const groups = useMemo(
    () => groupWorktreeBases(bases, currentBranch, query),
    [bases, currentBranch, query],
  );
  const noMatches =
    groups.pinned.length === 0 && groups.local.length === 0 && groups.remotes.length === 0;

  const pickBase = useCallback(
    (ref: string) => {
      if (value && ref !== value.from) setValue({ ...value, from: ref });
      closeMenu(true);
    },
    [value, setValue, closeMenu],
  );

  const onMenuKeyDown = (event: React.KeyboardEvent) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const items = Array.from(
      menuRef.current?.querySelectorAll<HTMLElement>(
        '[role="menuitemradio"]:not([disabled]), [role="menuitem"]:not([disabled])',
      ) ?? [],
    );
    if (items.length === 0) return;
    event.preventDefault();
    const active = items.indexOf(document.activeElement as HTMLElement);
    const step = event.key === "ArrowDown" ? 1 : -1;
    const next =
      active < 0 ? (step > 0 ? 0 : items.length - 1) : (active + step + items.length) % items.length;
    items[next]?.focus();
  };

  const onSearchKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
    event.preventDefault();
    // Enter 选择第一行匹配的基准分支；没有匹配时什么都不做（仍可点底部去命名）。
    const first = menuRef.current?.querySelector<HTMLButtonElement>('[role="menuitemradio"]');
    first?.click();
  };

  if (!available) return null;

  const baseName =
    bases.find((b) => b.ref === effectiveFrom)?.name || currentBranch || "";
  const baseText = baseName
    ? t(`基于 ${baseName}`, `From ${baseName}`)
    : t("基于当前 HEAD", "From the current HEAD");
  const selectedRowFor = (row: WorktreeBaseRow) => row.base.ref === effectiveFrom;
  const triggerTitle = value?.branch
    ? t(
        `新分支 ${value.branch}，基于 ${baseName || "当前 HEAD"}`,
        `New branch ${value.branch} from ${baseName || "the current HEAD"}`,
      )
    : baseText;

  return (
    <div className="flex w-full flex-wrap items-center gap-1.5">
      {checked && value && (
        <>
          <button
            type="button"
            disabled={disabled}
            onClick={(e) => {
              const el = e.currentTarget;
              if (anchor === el) {
                closeMenu();
                return;
              }
              setQuery("");
              setAnchor(el);
            }}
            aria-haspopup="menu"
            aria-expanded={open}
            title={triggerTitle}
            className="flex max-w-full items-center gap-1.5 rounded-full bg-panel-strong/70 px-2.5 py-1 text-[11.5px] text-ink-2 hover:bg-panel-strong disabled:opacity-40"
          >
            {value.branch ? (
              <>
                <span className="max-w-[9rem] truncate font-mono text-ink">{value.branch}</span>
                <span className="max-w-[9rem] truncate text-muted">· {baseText}</span>
              </>
            ) : (
              <span className="max-w-[12rem] truncate">{baseText}</span>
            )}
            <IconChevronDown
              size={11}
              className={`shrink-0 text-faint transition-transform ${open ? "rotate-180" : ""}`}
            />
          </button>
        </>
      )}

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
          onChange={(e) => setValue(e.target.checked ? { branch: "", from: effectiveFrom } : null)}
        />
        <IconGitBranch size={12} className="shrink-0" />
        <span>{t("独立工作树", "Separate worktree")}</span>
      </label>

      {checked && value && (
        <WorktreeBranchDialog
          open={nameOpen}
          initial={value.branch}
          onClose={() => setNameOpen(false)}
          onSubmit={async (branch) => {
            setValue({ ...value, branch });
            return true;
          }}
        />
      )}

      {checked &&
        value &&
        shown &&
        pos &&
        createPortal(
          <div
            ref={menuRef}
            role="menu"
            aria-label={t("选择工作树的基准分支", "Base branch for the new worktree")}
            {...{ [PORTAL_ATTR]: "" }}
            style={{ left: pos.left, top: pos.top, bottom: pos.bottom, width, maxHeight: pos.maxHeight }}
            onKeyDown={onMenuKeyDown}
            className="fixed z-[80] flex flex-col overflow-hidden rounded-xl border border-line bg-canvas shadow-soft"
          >
            <div className="flex shrink-0 items-center gap-2 border-b border-line px-2.5 py-2">
              <IconSearch size={13} className="shrink-0 text-faint" />
              <input
                ref={searchRef}
                type="text"
                role="searchbox"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={onSearchKeyDown}
                placeholder={t("搜索分支", "Search branches")}
                aria-label={t("搜索分支", "Search branches")}
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                className="min-w-0 flex-1 bg-transparent text-[11.5px] text-ink outline-none placeholder:text-faint"
              />
            </div>

            <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-1">
              {noMatches && (
                <p className="px-2 py-4 text-center text-[11px] text-faint">
                  {t("没有匹配的分支", "No matching branches")}
                </p>
              )}
              {groups.pinned.length > 0 && (
                <div role="group" aria-label={t("当前分支与远程默认分支", "Current and remote default branches")}>
                  {groups.pinned.map((row) => (
                    <BaseRow
                      key={row.base.ref}
                      row={row}
                      selected={selectedRowFor(row)}
                      onPick={pickBase}
                      t={t}
                    />
                  ))}
                </div>
              )}
              {groups.local.length > 0 && (
                <div role="group" aria-label={t("本地分支", "Local branches")}>
                  <div className="px-2.5 pb-0.5 pt-1.5 text-[10px] text-faint" role="presentation">
                    {t("本地分支", "Local branches")}
                  </div>
                  {groups.local.map((base) => (
                    <BaseRow
                      key={base.ref}
                      row={{ base }}
                      selected={base.ref === effectiveFrom}
                      onPick={pickBase}
                      t={t}
                    />
                  ))}
                </div>
              )}
              {groups.remotes.map((group) => (
                <div
                  key={group.name}
                  role="group"
                  aria-label={t(`远程 · ${group.name}`, `Remote · ${group.name}`)}
                >
                  <div className="px-2.5 pb-0.5 pt-1.5 text-[10px] text-faint" role="presentation">
                    {t(`远程 · ${group.name}`, `Remote · ${group.name}`)}
                  </div>
                  {group.branches.map((base) => (
                    <BaseRow
                      key={base.ref}
                      row={{ base }}
                      selected={base.ref === effectiveFrom}
                      onPick={pickBase}
                      t={t}
                    />
                  ))}
                </div>
              ))}
            </div>

            <button
              type="button"
              role="menuitem"
              onClick={() => {
                closeMenu();
                setNameOpen(true);
              }}
              className="flex shrink-0 items-center gap-2 border-t border-line px-2.5 py-2 text-left text-[11.5px] text-ink hover:bg-panel-strong"
            >
              {value.branch ? (
                <IconPencil size={13} className="shrink-0 text-muted" />
              ) : (
                <IconPlus size={13} className="shrink-0 text-muted" />
              )}
              <span className="min-w-0 flex-1 truncate">
                {value.branch
                  ? t("新分支名称", "New branch name")
                  : t("指定新分支名称…", "Name the new branch…")}
              </span>
              <span
                className={`max-w-[55%] shrink-0 truncate text-[10.5px] text-faint ${
                  value.branch ? "font-mono" : ""
                }`}
              >
                {value.branch || t("自动命名", "Auto name")}
              </span>
            </button>
          </div>,
          document.body,
        )}
    </div>
  );
}
