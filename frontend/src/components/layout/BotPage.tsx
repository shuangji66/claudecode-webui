import { useEffect, useMemo, useState } from "react";
import { useLocale, useT } from "../../lib/i18n";
import { useBotsStore } from "../../store/useBotsStore";
import { useAppStore } from "../../store/useAppStore";
import { modelOptionsFromSettings } from "../../lib/providerForm";
import type { BotBinding, BotInfo } from "../../transport/types";
import { Button } from "../common/Button";
import { Dialog } from "../common/Dialog";
import { askConfirm } from "../common/SystemDialogs";
import { IconAlert, IconPlus, IconRefresh } from "../common/Icons";
import { FEATURE_PAGE_MAX_W, PageShell } from "./FeaturePage";
import { SETTINGS_PANE_FLEX } from "./settings/SettingsSurface";
import { supportsActionsOf, EMPTY, scanBindTitle, type Draft, type BindTarget } from "./BotShared";
import { ScanBindDialog } from "./BotScanBindDialog";
import { BotCard, BindingRow } from "./BotCards";
import { BotForm } from "./BotForm";
import { BindForm } from "./BotBindForm";
import { LarkUserAuthDialog } from "./BotLarkAuthDialog";

type BotTab = "bots" | "chats";

export function BotPage({ onClose, onOpenSidebar }: { onClose: () => void; onOpenSidebar?: () => void }) {
  const t = useT();
  const locale = useLocale();
  const data = useBotsStore((s) => s.data);
  const error = useBotsStore((s) => s.error);
  const busy = useBotsStore((s) => s.busy);
  const load = useBotsStore((s) => s.load);
  const remove = useBotsStore((s) => s.remove);
  const update = useBotsStore((s) => s.update);

  const conversations = useAppStore((s) => s.conversations);
  const workspaces = useAppStore((s) => s.workspaces);
  const currentWorkspace = useAppStore((s) => s.currentWorkspace);
  const settings = useAppStore((s) => s.settings);
  const refreshConversations = useAppStore((s) => s.refreshConversations);

  /** 当前页签：与插件页一致，默认停在主列表（机器人）。 */
  const [tab, setTab] = useState<BotTab>("bots");
  /** null = 关；Draft = 新增 / 编辑机器人。 */
  const [editing, setEditing] = useState<Draft | null>(null);
  const [editID, setEditID] = useState<string | null>(null);
  /** 正在给哪个聊天改工作区。 */
  const [binding, setBinding] = useState<BindTarget | null>(null);
  /** 正在给哪条微信机器人扫码登录。 */
  const [scanning, setScanning] = useState<BotInfo | null>(null);
  /** 正在配置哪条飞书机器人的用户身份授权（智能体代发）。 */
  const [userAuthBotID, setUserAuthBotID] = useState<string | null>(null);

  useEffect(() => {
    void load();
    if (conversations.length === 0) void refreshConversations();
  }, [load, refreshConversations, conversations.length]);

  // 连接状态是后端实时算的：页面开着时每 5 秒拉一次，别让「已连接」变成一张旧照片。
  // 新出现的聊天（有人在群里 @ 了机器人）也会跟着冒出来。
  useEffect(() => {
    const timer = window.setInterval(() => void load(), 5000);
    return () => window.clearInterval(timer);
  }, [load]);

  const workspaceOptions = useMemo(() => {
    const list = Array.isArray(workspaces) ? workspaces : [];
    if (list.length === 0) return [{ value: currentWorkspace, label: currentWorkspace }];
    return list.map((w) => ({ value: w.path, label: w.name || w.path }));
  }, [workspaces, currentWorkspace]);

  const modelOptions = useMemo(() => modelOptionsFromSettings(settings), [settings]);

  const openNew = () => {
    setEditID(null);
    setEditing({
      ...EMPTY,
      platform: data.platforms[0] ?? "dingtalk",
      // 默认工作区预填当前工作区：用户来配机器人时几乎总是想接手上这个项目。
      defaults: { workspace: workspaceOptions[0]?.value ?? currentWorkspace },
      access: { mode: "open", allowed_users: [], allowed_chats: [], group_mode: "mention", deny_commands: false },
    });
  };
  const openEdit = (b: BotInfo) => {
    setEditID(b.id);
    setEditing({
      platform: b.platform,
      label: b.label,
      app_id: b.app_id,
      secret: "",
      domain: b.domain || "feishu",
      enabled: b.enabled,
      defaults: { ...b.defaults },
      access: {
        mode: b.access?.mode === "allowlist" ? "allowlist" : "open",
        allowed_users: [...(b.access?.allowed_users ?? [])],
        allowed_chats: [...(b.access?.allowed_chats ?? [])],
        group_mode: b.access?.group_mode === "all" ? "all" : "mention",
        deny_commands: !!b.access?.deny_commands,
      },
    });
  };

  const submit = async () => {
    if (!editing) return;
    const ok = editID ? await update(editID, editing) : await useBotsStore.getState().create(editing);
    if (ok) setEditing(null);
  };

  const askDelete = async (b: BotInfo) => {
    const confirmed = await askConfirm({
      title: t("删除机器人", "Delete bot"),
      message: t(
        `会停止「${b.label}」的连接，并删掉它的全部聊天绑定；平台那边的应用不会被改动。已经建出来的对话留在列表里。`,
        `This stops "${b.label}" and removes all its chat bindings. The platform-side app is left untouched, and conversations already created stay in the list.`,
      ),
      confirmText: t("删除", "Delete"),
      danger: true,
    });
    if (confirmed) await remove(b.id);
  };

  /** 改某个聊天的工作区（覆盖机器人默认）。 */
  const editBinding = (b: BotInfo, bind: BotBinding) => {
    setBinding({
      botID: b.id,
      botLabel: b.label,
      chatID: bind.chat_id,
      kind: bind.kind,
      title: bind.title ?? "",
      workspace: bind.workspace || b.defaults.workspace || workspaceOptions[0]?.value || currentWorkspace,
    });
  };

  const bindings = data.bots.flatMap((b) => b.bindings.map((bind) => ({ bot: b, bind })));
  // 还没配默认工作区的机器人：给它一条醒目的提示——收到消息只会回一句「请先配置」。
  const unconfigured = data.bots.filter((b) => b.enabled && !b.defaults.workspace);

  return (
    <PageShell
      title={t("BOT", "BOT")}
      onClose={onClose}
      onOpenSidebar={onOpenSidebar}
      actions={
        <>
          <Button
            variant="secondary"
            size="sm"
            icon={<IconRefresh size={14} />}
            onClick={() => void load()}
            disabled={busy}
          >
            {t("刷新", "Refresh")}
          </Button>
          <Button variant="secondary" size="sm" icon={<IconPlus size={14} />} onClick={openNew} disabled={busy}>
            {t("添加", "Add")}
          </Button>
        </>
      }
      bodyClassName={`${SETTINGS_PANE_FLEX} dsh-scroll overflow-y-auto pr-4 md:pr-8`}
    >
      <div className={`mx-auto w-full ${FEATURE_PAGE_MAX_W}`}>
        {/* 页签：与插件页（已安装 / 插件市场）同一形态——一行文字、底部一条细线、
            选中项压一条 2px 的实线。机器人列表与已接入的聊天回答的是两件事，
            分页之后同一屏只摆一块，聊天多起来也不会把机器人配置顶出屏幕。 */}
        <div role="tablist" aria-label={t("BOT", "BOT")} className="flex items-end gap-5 border-b border-line">
          {(
            [
              ["bots", t("机器人", "Bots")],
              ["chats", t("已接入的聊天", "Connected chats")],
            ] as const
          ).map(([key, label]) => {
            const active = tab === key;
            const count = key === "bots" ? data.bots.length : bindings.length;
            return (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(key)}
                className={`relative -mb-px shrink-0 border-b-2 pb-2 pt-1.5 text-[13px] transition ${
                  active ? "border-ink font-medium text-ink" : "border-transparent text-muted hover:text-ink"
                }`}
              >
                {label}
                {count > 0 && <span className="ml-1.5 text-[11px] font-normal text-faint">{count}</span>}
              </button>
            );
          })}
        </div>

        <div className="pt-4">
          {error && (
            <div className="mb-4 flex items-start gap-1.5 rounded-lg border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-[11px] text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
              <IconAlert size={12} className="mt-0.5 shrink-0" />
              <span className="min-w-0 break-words">{error}</span>
            </div>
          )}

          {unconfigured.length > 0 && (
            <div className="mb-4 flex items-start gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-2.5 py-1.5 text-[11px] leading-relaxed text-amber-800 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-300">
              <IconAlert size={12} className="mt-0.5 shrink-0" />
              <span className="min-w-0">
                {t(
                  `${unconfigured.map((b) => b.label).join("、")} 还没选默认工作区：现在收到消息只会回一句提示。点「编辑」选一个工作区就生效。`,
                  `${unconfigured.map((b) => b.label).join(", ")} has no default workspace yet: incoming messages only get a notice back. Use “Edit” to pick one.`,
                )}
              </span>
            </div>
          )}

          {tab === "bots" ? (
            <>
              <p className="mb-3 text-[11px] leading-relaxed text-muted">
                {t(
                  "钉钉 / 飞书 / QQ / 微信都支持卡片上「扫码绑定」，也可以手工填凭据；Telegram 只能去 @BotFather 拿 Bot Token（国内网络需先配代理）。",
                  "DingTalk / Feishu / QQ / WeChat all support “Scan to bind” on the card, or fill credentials manually; Telegram only takes a Bot Token from @BotFather (configure a proxy first if api.telegram.org is unreachable).",
                )}
              </p>
              {data.bots.length === 0 ? (
                <div className="rounded-xl border border-dashed border-line-strong px-4 py-8 text-center text-[12px] text-muted">
                  {t("还没有机器人。点右上角「添加」接入第一个。", "No bots yet. Add one from the top right.")}
                </div>
              ) : (
                <div className="space-y-3">
                  {data.bots.map((b) => (
                    <BotCard
                      key={b.id}
                      bot={b}
                      onEdit={() => openEdit(b)}
                      onDelete={() => void askDelete(b)}
                      onScan={() => setScanning(b)}
                      onUserAuth={() => setUserAuthBotID(b.id)}
                      onToggle={(next) =>
                        void update(b.id, {
                          platform: b.platform,
                          label: b.label,
                          app_id: b.app_id,
                          secret: "",
                          domain: b.domain,
                          enabled: next,
                          defaults: b.defaults,
                        })
                      }
                      disabled={busy}
                      workspaceLabel={
                        workspaceOptions.find((w) => w.value === b.defaults.workspace)?.label ?? b.defaults.workspace ?? ""
                      }
                    />
                  ))}
                </div>
              )}
            </>
          ) : (
            <>
              <p className="mb-3 text-[11px] leading-relaxed text-muted">
                {t(
                  "机器人收到过消息的群与单聊。每条聊天对应一条对话，第一次收到消息时按默认设置新建，之后一直复用；这里可以把某个聊天换到别的工作区。",
                  "Groups and DMs the bot has heard from. Each chat maps to one conversation, created on the first message with the defaults and reused afterwards; you can move a chat to another workspace here.",
                )}
              </p>
              {bindings.length === 0 ? (
                <div className="rounded-xl border border-dashed border-line-strong px-4 py-8 text-center text-[12px] text-muted">
                  {t(
                    "还没有聊天。在群里 @ 一下机器人，它就会出现在这里。",
                    "No chats yet. @ the bot in a group and it shows up here.",
                  )}
                </div>
              ) : (
                <div className="space-y-2">
                  {bindings.map(({ bot, bind }) => (
                    <BindingRow
                      key={`${bot.id}:${bind.id}`}
                      bot={bot}
                      bind={bind}
                      conversations={conversations}
                      workspaceLabel={
                        workspaceOptions.find((w) => w.value === (bind.workspace || bot.defaults.workspace))?.label ??
                        (bind.workspace || bot.defaults.workspace || "")
                      }
                      onEdit={() => editBinding(bot, bind)}
                      onUnbind={() => void useBotsStore.getState().unbind(bot.id, bind.id)}
                      disabled={busy}
                    />
                  ))}
                </div>
              )}
            </>
          )}
        </div>
      </div>

      <Dialog
        open={editing !== null}
        onClose={() => setEditing(null)}
        title={editID ? t("编辑机器人", "Edit bot") : t("添加机器人", "Add bot")}
        label={editID ? t("编辑机器人", "Edit bot") : t("添加机器人", "Add bot")}
        size="md"
        // **必须有横向内边距**：Dialog 的 body 默认没有 padding（见 Dialog.tsx 的注释），
        // 不给的话输入框会一路铺到面板边沿，框线和弹窗边框重合（用户截图报过）。
        bodyClassName="px-4 py-3.5"
        footer={
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setEditing(null)}>
              {t("取消", "Cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              onClick={() => void submit()}
              disabled={
                busy ||
                !editing?.label.trim() ||
                // 只有 Telegram 必须填 Bot Token（它没有扫码，只能 @BotFather）。
                // 其余平台都可以先空着凭据保存，再到卡片上点「扫码绑定」回填——
                // 微信的凭据更是只有扫码这一条路。编辑时凭据留空一律表示「不改」。
                (editing?.platform === "telegram" ? !editID && !editing?.secret.trim() : false)
              }
            >
              {t("保存", "Save")}
            </Button>
          </div>
        }
      >
        {editing && (
          <BotForm
            draft={editing}
            onChange={setEditing}
            editing={editID !== null}
            platforms={data.platforms}
            workspaceOptions={workspaceOptions}
            modelOptions={modelOptions}
            globalSelected={settings?.selected}
            sandboxEnabled={settings?.sandbox_enabled ?? true}
            autoModeEnabled={settings?.auto_mode_enabled ?? false}
            supportsActions={supportsActionsOf(editing.platform, data.bots, editID)}
            locale={locale}
          />
        )}
      </Dialog>

      <Dialog
        open={binding !== null}
        onClose={() => setBinding(null)}
        title={t("聊天的工作区", "Chat workspace")}
        label={t("聊天的工作区", "Chat workspace")}
        size="sm"
        bodyClassName="px-4 py-3.5"
        footer={null}
      >
        {binding && (
          <BindForm
            target={binding}
            workspaceOptions={workspaceOptions}
            onChange={setBinding}
            onDone={() => setBinding(null)}
          />
        )}
      </Dialog>

      <Dialog
        open={scanning !== null}
        onClose={() => setScanning(null)}
        title={scanBindTitle(scanning?.platform ?? "", t)}
        label={scanBindTitle(scanning?.platform ?? "", t)}
        size="sm"
        bodyClassName="px-4 py-3.5"
        footer={null}
      >
        {scanning && <ScanBindDialog bot={scanning} onDone={() => setScanning(null)} />}
      </Dialog>

      <Dialog
        open={userAuthBotID !== null}
        onClose={() => setUserAuthBotID(null)}
        title={t("飞书用户身份（智能体代发）", "Feishu user identity (agent attribution)")}
        label={t("飞书用户身份（智能体代发）", "Feishu user identity (agent attribution)")}
        size="md"
        bodyClassName="px-4 py-3.5"
        footer={null}
      >
        {userAuthBotID && <LarkUserAuthDialog botID={userAuthBotID} onClose={() => setUserAuthBotID(null)} />}
      </Dialog>
    </PageShell>
  );
}
