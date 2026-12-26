import { useState } from "react";
import { useT } from "../../lib/i18n";
import { conversationTitle, permissionLabel } from "../../lib/labels";
import { chatDisplayName, maskChatID } from "../../lib/chatIds";
import { effortName } from "../../lib/providerForm";
import type { BotBinding, BotInfo } from "../../transport/types";
import { Button } from "../common/Button";
import { Switch } from "../common/Switch";
import { IconBot, IconEye, IconEyeOff, IconTrash } from "../common/Icons";
import { platformName, STATE_LABEL, scanKindOf } from "./BotShared";

/** 最近说话人的平台 id：与聊天 id 一样默认打码，点眼睛看明文（配白名单时要复制它）。 */
function SpeakerID({ id }: { id: string }) {
  const t = useT();
  const [shown, setShown] = useState(false);
  if (!id) return null;
  return (
    <span className="inline-flex items-center gap-1">
      <span
        className="font-mono text-[10px]"
        title={shown ? t("发送者 id（明文）", "Sender id (plain)") : t("发送者 id 已脱敏", "Sender id is masked")}
        data-speaker-id={shown ? "plain" : "masked"}
      >
        {shown ? id : maskChatID(id)}
      </span>
      <button
        type="button"
        onClick={() => setShown((v) => !v)}
        aria-label={shown ? t("隐藏发送者 id", "Hide sender id") : t("显示发送者 id", "Show sender id")}
        title={shown ? t("隐藏发送者 id", "Hide sender id") : t("显示发送者 id", "Show sender id")}
        className="shrink-0 rounded p-0.5 text-faint transition hover:bg-black/5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand/40 dark:hover:bg-white/10"
      >
        {shown ? <IconEyeOff size={11} /> : <IconEye size={11} />}
      </button>
    </span>
  );
}

/**
 * 聊天 id 的展示：默认打码，点眼睛看明文。
 *
 * 明文只在**本地展开**：它本来就已经在这个响应里（后端回给前端是为了排障），
 * 这里挡的是「截图、旁人瞄一眼」，不是权限边界。按钮上带 title / aria-label，
 * 键盘与读屏都能操作。
 */
export function ChatID({ id, mono = false }: { id: string; mono?: boolean }) {
  const t = useT();
  const [shown, setShown] = useState(false);
  if (!id) return null;
  return (
    <span className="inline-flex items-center gap-1">
      <span
        className={`font-mono ${mono ? "" : "text-[10px]"}`}
        title={shown ? t("聊天 id（明文）", "Chat id (plain)") : t("聊天 id 已脱敏", "Chat id is masked")}
        data-chat-id={shown ? "plain" : "masked"}
      >
        {shown ? id : maskChatID(id)}
      </span>
      <button
        type="button"
        onClick={() => setShown((v) => !v)}
        aria-label={shown ? t("隐藏聊天 id", "Hide chat id") : t("显示聊天 id", "Show chat id")}
        title={shown ? t("隐藏聊天 id", "Hide chat id") : t("显示聊天 id", "Show chat id")}
        className="shrink-0 rounded p-0.5 text-faint transition hover:bg-black/5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand/40 dark:hover:bg-white/10"
      >
        {shown ? <IconEyeOff size={11} /> : <IconEye size={11} />}
      </button>
    </span>
  );
}

export function BotCard({
  bot,
  onEdit,
  onDelete,
  onToggle,
  onScan,
  onUserAuth,
  disabled,
  workspaceLabel,
}: {
  bot: BotInfo;
  onEdit: () => void;
  onDelete: () => void;
  onToggle: (next: boolean) => void;
  onScan: () => void;
  onUserAuth: () => void;
  disabled: boolean;
  workspaceLabel: string;
}) {
  const t = useT();
  const state = STATE_LABEL[bot.state] ?? STATE_LABEL.offline;
  const tone =
    bot.state === "online"
      ? "bg-emerald-500"
      : bot.state === "error"
        ? "bg-rose-500"
        : bot.state === "connecting"
          ? "bg-amber-400"
          : "bg-line-strong";
  const d = bot.defaults ?? {};
  return (
    <div className="rounded-xl border border-line bg-canvas px-3.5 py-3" data-bot={bot.id}>
      <div className="flex items-start gap-3">
        <span className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-panel-strong text-ink-2">
          <IconBot size={16} />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="truncate text-[13px] font-medium text-ink">{bot.label}</span>
            <span className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
              {platformName(bot.platform, bot.domain, t)}
            </span>
            <span className="inline-flex items-center gap-1 text-[10.5px] text-muted">
              <span className={`h-1.5 w-1.5 rounded-full ${tone}`} />
              {t(state.zh, state.en)}
            </span>
            {bot.bindings.length > 0 && (
              <span className="text-[10.5px] text-muted">
                {t(`${bot.bindings.length} 个聊天`, `${bot.bindings.length} chat(s)`)}
              </span>
            )}
          </div>
          <div className="mt-0.5 truncate font-mono text-[10.5px] text-faint">
            {bot.app_id ||
              (scanKindOf(bot.platform)
                ? bot.platform === "weixin"
                  ? t("还没有扫码登录", "Not logged in yet")
                  : t("还没有凭据（点「扫码绑定」）", "No credentials yet (use “Scan to bind”)")
                : "")}
          </div>
          {/* 默认设置是这张卡最重要的一行：IM 那边来消息时就是按它起对话的。 */}
          <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[10.5px] text-muted">
            <span className={workspaceLabel ? "" : "text-amber-600 dark:text-amber-400"}>
              {workspaceLabel || t("未选默认工作区", "No default workspace")}
            </span>
            {d.permission_mode && <span>· {permissionLabel(d.permission_mode)}</span>}
            {d.model && (
              <span>
                · {d.model}
                {d.effort ? ` (${effortName(d.effort)})` : ""}
              </span>
            )}
            {d.mode === "minimal" && <span>· {t("极简", "Minimal")}</span>}
            {d.mode === "chat" && <span>· {t("聊天", "Chat")}</span>}
          </div>
          {bot.platform === "lark" && bot.lark_user && (
            <div
              className="mt-1 text-[10.5px] text-muted"
              data-lark-user={bot.lark_user.authorized ? (bot.lark_user.enabled ? "enabled" : "authorized") : bot.lark_user.needs_reauth ? "reauth" : "none"}
            >
              {bot.lark_user.authorized
                ? bot.lark_user.enabled
                  ? t(
                      `智能体代发：已开启${bot.lark_user.name ? `（${bot.lark_user.name}）` : ""}`,
                      `Agent attribution: on${bot.lark_user.name ? ` (${bot.lark_user.name})` : ""}`,
                    )
                  : t("智能体代发：已授权，已关闭", "Agent attribution: authorized, off")
                : bot.lark_user.needs_reauth
                  ? t("智能体代发：授权已过期，需重新授权", "Agent attribution: expired, authorize again")
                  : t("智能体代发：未授权（消息以机器人身份发送）", "Agent attribution: not authorized (sent as the bot)")}
            </div>
          )}
          {bot.last_error && (
            <div className="mt-1 break-words rounded-md bg-rose-50 px-2 py-1 text-[10.5px] leading-relaxed text-danger dark:bg-rose-950/30">
              {bot.last_error}
            </div>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Switch checked={bot.enabled} onChange={onToggle} label={t("启用机器人", "Enable bot")} disabled={disabled} />
        </div>
      </div>
      <div className="mt-2.5 flex flex-wrap items-center gap-2">
        <Button variant="secondary" size="sm" onClick={onEdit} disabled={disabled}>
          {t("编辑", "Edit")}
        </Button>
        {/* 扫码绑定 / 登录：四个平台都支持官方扫码（微信 iLink、QQ bind-task、
            钉钉设备流、飞书 RFC 8628）。手工填凭据那条路照旧可用——扫码只是捷径。
            Telegram 没有扫码，只能填 Bot Token。 */}
        {scanKindOf(bot.platform) && (
          <Button variant="secondary" size="sm" onClick={onScan} disabled={disabled}>
            {bot.platform === "weixin" ? t("扫码登录", "Scan to log in") : t("扫码绑定", "Scan to bind")}
          </Button>
        )}
        {bot.platform === "lark" && (
          <Button variant="secondary" size="sm" onClick={onUserAuth} disabled={disabled}>
            {bot.lark_user?.authorized ? t("用户身份", "User identity") : t("用户身份授权", "Authorize identity")}
          </Button>
        )}
        <Button variant="secondary" size="sm" icon={<IconTrash size={13} />} onClick={onDelete} disabled={disabled}>
          {t("删除", "Delete")}
        </Button>
      </div>
    </div>
  );
}

export function BindingRow({
  bot,
  bind,
  conversations,
  workspaceLabel,
  onEdit,
  onUnbind,
  disabled,
}: {
  bot: BotInfo;
  bind: BotBinding;
  conversations: { id: string; title: string; messages: number }[];
  workspaceLabel: string;
  onEdit: () => void;
  onUnbind: () => void;
  disabled: boolean;
}) {
  const t = useT();
  const target = bind.conversation_id ? conversations.find((c) => c.id === bind.conversation_id) : undefined;
  const title = target ? conversationTitle(target.title, undefined, undefined, target.messages) : "";
  return (
    <div className="flex items-center gap-3 rounded-lg border border-line bg-canvas px-3 py-2" data-bind={bind.id}>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
          <span className="truncate text-[12px] text-ink">{chatDisplayName(bind.title, bind.chat_id)}</span>
          <span className="text-[10.5px] text-muted">{bind.kind === "group" ? t("群聊", "Group") : t("单聊", "Direct")}</span>
          {/* 平台要单独标出来：机器人可以重名（都叫「test」），而两条聊天 id 长得
              一样读不出来历——不标平台就只能靠 id 前缀猜这是 QQ 还是钉钉。 */}
          <span className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
            {platformName(bot.platform, bot.domain, t)}
          </span>
          <span className="text-[10px] text-faint">· {bot.label}</span>
          {(!bind.workspace || bind.workspace === bot.defaults.workspace) && (
            <span className="rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
              {t("默认工作区", "default")}
            </span>
          )}
        </div>
        {/* 聊天 id 是平台侧的不透明标识：整串既读不出来历，又会把「这条聊天叫什么」
            挤成省略号。展示用打码头尾，真值只在请求里传（见 lib/chatIds）。
            旁边那个眼睛是给排障用的：要拿整串去平台后台核对是哪个群时点开看。
            工作区另起一行——原来 `id → 路径` 挤在同一行，两个长串互相抢宽度，
            箭头指的正是那一行读不清的地方。 */}
        <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[10px] text-faint">
          <ChatID id={bind.chat_id} />
          {bind.user_id && (
            <span className="inline-flex items-center gap-1">
              <span className="text-muted">{t("最近说话", "Last sender")}</span>
              <SpeakerID id={bind.user_id} />
            </span>
          )}
          <span className="text-muted">
            {workspaceLabel || t("未设置工作区", "no workspace")}
          </span>
        </div>
        <div className="mt-0.5 truncate text-[10.5px] text-muted">
          {title
            ? t(`对话：${title}`, `Conversation: ${title}`)
            : t("对话：还没开始（第一条消息时自动新建）", "Conversation: not started yet (created on the first message)")}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-1">
        <Button variant="secondary" size="sm" onClick={onEdit} disabled={disabled}>
          {t("改工作区", "Change")}
        </Button>
        <Button variant="secondary" size="sm" icon={<IconTrash size={13} />} onClick={onUnbind} disabled={disabled}>
          {t("解除", "Unbind")}
        </Button>
      </div>
    </div>
  );
}
