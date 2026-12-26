import { useEffect, useState } from "react";
import { NO_AUTOFILL } from "../../lib/autofill";
import { useT } from "../../lib/i18n";
import { permissionLabel } from "../../lib/labels";
import {
  EFFORT_DEFAULT,
  effortChoices,
  effortName,
  findOption,
  modelOptionsFromSettings,
} from "../../lib/providerForm";
import { isDangerousPermissionMode, permissionModeOptionsFor } from "../../lib/permissionModes";
import type { BotAccess, BotDefaults, Selection } from "../../transport/types";
import { Select } from "../common/Select";
import { Switch } from "../common/Switch";
import { SETTINGS_INPUT } from "./settings/Section";
import { PLATFORM_LABEL, LARK_DOMAINS, platformFields, scanKindOf, type Draft } from "./BotShared";

export function BotForm({
  draft,
  onChange,
  editing,
  platforms,
  workspaceOptions,
  modelOptions,
  globalSelected,
  sandboxEnabled,
  autoModeEnabled,
  supportsActions,
  locale,
}: {
  draft: Draft;
  onChange: (d: Draft) => void;
  editing: boolean;
  platforms: string[];
  workspaceOptions: { value: string; label: string }[];
  modelOptions: ReturnType<typeof modelOptionsFromSettings>;
  /** 设置页里选中的模型：机器人没单独指定模型时，用的就是它。 */
  globalSelected: Selection | undefined;
  sandboxEnabled: boolean;
  autoModeEnabled: boolean;
  /** 这个平台能不能发卡片按钮（决定要不要渲染「单聊里审批」）。 */
  supportsActions: boolean;
  locale: string;
}) {
  const t = useT();
  const set = (patch: Partial<Draft>) => onChange({ ...draft, ...patch });
  const setDefaults = (patch: Partial<BotDefaults>) => onChange({ ...draft, defaults: { ...draft.defaults, ...patch } });
  const setAccess = (patch: Partial<BotAccess>) => onChange({ ...draft, access: { ...draft.access, ...patch } });
  const d = draft.defaults;
  const access = draft.access ?? {};
  const allowlist = access.mode === "allowlist";

  const modelKey = d.model ? `${d.provider ?? ""}/${d.model}` : "";
  // 推理等级跟「这条机器人实际会用哪个模型」走：显式选了模型就用它，没选就是全局默认
  // 那一个（与投递时一致，见 gateway.DeliverBotChat）。以前只在**显式选过模型**时才
  // 渲染这一行，于是「跟随设置里的默认」时整行消失——用户根本找不到默认推理等级在哪设。
  const selected = d.model
    ? findOption(modelOptions, d.provider ?? "", d.model)
    : findOption(modelOptions, globalSelected?.provider ?? "", globalSelected?.model ?? "");
  const efforts = effortChoices(selected?.spec);
  const globalEffort = globalSelected?.effort ?? EFFORT_DEFAULT;
  const permModes = permissionModeOptionsFor(d.permission_mode ?? "", sandboxEnabled, autoModeEnabled);
  // 入站媒体预算（零值按默认：10 MiB / 9 个，与 dsh 同）。
  //
  // 输入框用**本地草稿**（`mediaDraft`），失焦才提交：直接受控于计算值的话，
  // 用户清空重打或打到 `0.` 时会被「非正数即忽略」的守卫按回去，光标里的值
  // 立刻跳回旧数字（改不动）。提交时把非法输入折回当前有效值。
  const mediaBytes = d.media?.max_bytes || 10 << 20;
  const mediaMB = Math.round((mediaBytes / (1 << 20)) * 10) / 10 || 10;
  const mediaItems = d.media?.max_items || 9;
  const [mediaDraft, setMediaDraft] = useState({ mb: String(mediaMB), items: String(mediaItems) });
  useEffect(() => {
    setMediaDraft({ mb: String(mediaMB), items: String(mediaItems) });
  }, [mediaMB, mediaItems]);
  const commitMediaDraft = () => {
    const mb = Number(mediaDraft.mb);
    const items = Math.round(Number(mediaDraft.items));
    const nextMB = Number.isFinite(mb) && mb > 0 ? Math.min(1024, mb) : mediaMB;
    const nextItems = Number.isFinite(items) && items > 0 ? Math.min(50, items) : mediaItems;
    setMediaDraft({ mb: String(nextMB), items: String(nextItems) });
    if (nextMB === mediaMB && nextItems === mediaItems) return;
    setDefaults({ media: { max_bytes: Math.round(nextMB * 1024 * 1024), max_items: nextItems } });
  };
  const fields = platformFields(draft.platform, t);
  const isLark = draft.platform === "lark";

  return (
    <div className="space-y-3">
      <label className="block">
        <span className="mb-1 block text-[11px] text-muted">{t("平台", "Platform")}</span>
        <Select
          value={draft.platform}
          ariaLabel={t("平台", "Platform")}
          disabled={editing}
          options={platforms.map((p) => ({
            value: p,
            label: t(PLATFORM_LABEL[p]?.zh ?? p, PLATFORM_LABEL[p]?.en ?? p),
          }))}
          onChange={(v) => set({ platform: v })}
        />
      </label>
      <label className="block">
        <span className="mb-1 block text-[11px] text-muted">{t("名称", "Label")}</span>
        <input
          {...NO_AUTOFILL}
          className={`${SETTINGS_INPUT} w-full`}
          value={draft.label}
          onChange={(e) => set({ label: e.target.value })}
          placeholder={t("运维群机器人", "Ops bot")}
        />
      </label>
      {/* 飞书 / Lark 是两个主机（国内版与国际版），两套 AppID 与密钥互不相通，
          所以逐机器人选，不做成全局设置。 */}
      {isLark && (
        <label className="block">
          <span className="mb-1 block text-[11px] text-muted">{t("域名", "Domain")}</span>
          <Select
            value={draft.domain || "feishu"}
            ariaLabel={t("域名", "Domain")}
            options={Object.entries(LARK_DOMAINS).map(([value, label]) => ({
              value,
              label: t(label.zh, label.en),
            }))}
            onChange={(v) => set({ domain: v })}
          />
        </label>
      )}
      {/* Telegram 只有一整串 Bot Token（`123456:ABC…`），不拆成两个框：
          拆开让用户填「哪段是 AppID」只会填错。后端保存时会把它拆成 AppID + Secret。
          微信没有 AppID / 密钥：凭据靠扫码登录换 bot_token，保存后在卡片上点「扫码登录」。
          钉钉 / QQ / 飞书可以填，也可以空着先保存再扫码绑定——这里给一句提示。 */}
      {fields.scanLogin ? (
        <div className="rounded-lg border border-line bg-panel/50 px-3 py-2 text-[11px] leading-relaxed text-muted">
          {t(
            "微信没有 AppID / 密钥：先保存这条机器人，再在卡片上点「扫码登录」，用手机微信扫描二维码即可。回复只能跟在用户发来的消息后面（不能主动推送）。",
            "WeChat has no AppID / secret: save the bot first, then click “Scan to log in” on the card and scan the QR code with WeChat. Replies can only follow a message from the user (no unsolicited push).",
          )}
        </div>
      ) : (
        <>
          {!fields.singleToken && (
            <label className="block">
              <span className="mb-1 block text-[11px] text-muted">{fields.appIdLabel}</span>
              <input
                {...NO_AUTOFILL}
                className={`${SETTINGS_INPUT} w-full font-mono`}
                value={draft.app_id}
                onChange={(e) => set({ app_id: e.target.value })}
                placeholder={fields.appIdPlaceholder}
              />
            </label>
          )}
          <label className="block">
            <span className="mb-1 block text-[11px] text-muted">{fields.secretLabel}</span>
            <input
              {...NO_AUTOFILL}
              className={`${SETTINGS_INPUT} w-full font-mono`}
              value={draft.secret}
              onChange={(e) => set({ secret: e.target.value })}
              placeholder={editing ? t("留空则不修改", "Leave blank to keep") : fields.secretPlaceholder}
            />
          </label>
          {!editing && scanKindOf(draft.platform) && (
            <p className="text-[10.5px] leading-relaxed text-faint">
              {t(
                "也可以先空着保存，再到卡片上点「扫码绑定」一键创建机器人。",
                "You can also save with these blank and use “Scan to bind” on the card to create the bot in one tap.",
              )}
            </p>
          )}
        </>
      )}

      {/* 默认对话设置：IM 那条路上没有「新对话页」，这几项是起对话唯一的依据。 */}
      <div className="space-y-3 rounded-xl border border-line bg-panel/40 p-3">
        <p className="text-[11px] leading-relaxed text-muted">
          {t(
            "收到消息时按这些设置新建对话。IM 里没有人能点审批卡，所以权限档位建议用「仅查看」或「工作区内修改」。",
            "New conversations use these settings. Nobody can tap an approval card in a chat, so “Read only” or “Workspace edit” is recommended.",
          )}
        </p>
        <label className="block">
          <span className="mb-1 block text-[11px] text-muted">{t("默认工作区", "Default workspace")}</span>
          {workspaceOptions.length === 0 || !workspaceOptions[0]?.value ? (
            <p className="text-[11px] text-danger">
              {t("还没有已授权的工作区，先在左侧「工作区」里添加一个。", "No authorized workspace yet; add one from the sidebar first.")}
            </p>
          ) : (
            <Select
              value={d.workspace ?? ""}
              ariaLabel={t("默认工作区", "Default workspace")}
              placeholder={t("选择工作区", "Pick a workspace")}
              options={workspaceOptions}
              onChange={(v) => setDefaults({ workspace: v })}
            />
          )}
        </label>
        <label className="block">
          <span className="mb-1 block text-[11px] text-muted">{t("默认权限", "Default permission")}</span>
          <Select
            value={d.permission_mode ?? ""}
            ariaLabel={t("默认权限", "Default permission")}
            // 显式给一个空值项：选过一次之后还要能改回「跟随全局默认」，否则
            // 这个下拉就是单向的（用户只能靠重配机器人清掉）。
            options={[
              { value: "", label: t("跟随设置里的默认", "Follow global default") },
              ...permModes.map((m) => ({
                value: m,
                label: permissionLabel(m, locale as "zh" | "en", sandboxEnabled),
                danger: isDangerousPermissionMode(m),
              })),
            ]}
            onChange={(v) => setDefaults({ permission_mode: v })}
          />
        </label>
        <label className="block">
          <span className="mb-1 block text-[11px] text-muted">{t("默认模型", "Default model")}</span>
          {modelOptions.length === 0 ? (
            <p className="text-[11px] text-muted">
              {t("还没有可用模型，先在「设置 → 模型」里添加提供商。", "No models yet; add a provider under Settings → Models.")}
            </p>
          ) : (
            <Select
              value={modelKey}
              ariaLabel={t("默认模型", "Default model")}
              options={[
                { value: "", label: t("跟随设置里的默认", "Follow global default") },
                ...modelOptions.map((o) => ({ value: `${o.provider}/${o.model}`, label: o.label })),
              ]}
              onChange={(v) => {
                if (!v) {
                  setDefaults({ provider: "", model: "", effort: EFFORT_DEFAULT });
                  return;
                }
                const [provider, ...rest] = v.split("/");
                const model = rest.join("/");
                // 换模型时清掉推理等级：档位是按模型声明的，留着上一家的值会让
                // 下拉显示一个这一家不认识的档。
                setDefaults({ provider, model, effort: EFFORT_DEFAULT });
              }}
            />
          )}
        </label>
        {efforts.length > 0 && (
          <label className="block">
            <span className="mb-1 block text-[11px] text-muted">{t("推理等级", "Reasoning level")}</span>
            <Select
              value={d.effort ?? ""}
              ariaLabel={t("推理等级", "Reasoning level")}
              options={[
                // 空值的含义跟着模型选择走，所以两种情况的标签不一样：
                //   - 模型跟随全局 → 空 = 「推理等级也跟随全局」（选一个具体档位会把它钉住）
                //   - 模型是自己选的 → 空 = 这一档的「默认」（不向 API 声明推理等级）
                {
                  value: EFFORT_DEFAULT,
                  label: d.model
                    ? t("默认", "Default")
                    : t(
                        `跟随设置里的默认${globalEffort ? `（${effortName(globalEffort)}）` : ""}`,
                        `Follow global default${globalEffort ? ` (${effortName(globalEffort)})` : ""}`,
                      ),
                },
                ...efforts
                  .filter((e) => e !== EFFORT_DEFAULT)
                  .map((e) => ({ value: e, label: effortName(e) })),
              ]}
              onChange={(v) => setDefaults({ effort: v })}
            />
          </label>
        )}
        <label className="block rounded-lg border border-line px-3 py-2">
          <span className="mb-1 block text-[12px] text-ink">{t("会话模式", "Session mode")}</span>
          <span className="mb-1.5 block text-[10.5px] text-muted">
            {t(
              "极简模式不加载 MCP 与项目指令；聊天模式只有联网搜索、不读写工作区文件。都适合问答类聊天。",
              "Minimal skips MCP and project instructions; Chat has web search only, with no workspace files. Both suit Q&A chats.",
            )}
          </span>
          <Select
            value={d.mode ?? ""}
            ariaLabel={t("会话模式", "Session mode")}
            options={[
              { value: "", label: t("标准模式", "Standard") },
              { value: "minimal", label: t("极简模式", "Minimal") },
              { value: "chat", label: t("聊天模式", "Chat") },
            ]}
            onChange={(v) => setDefaults({ mode: v })}
          />
        </label>

        {/* 单聊里审批：能发卡片的平台发按钮，钉钉 / 微信以及多选 / 多题提问用文字回复。
            **群聊永远只提醒**，所以这里写的是「单聊」。 */}
        <div className="rounded-lg border border-line px-3 py-2">
          <div className="flex items-center justify-between">
            <div className="min-w-0">
              <div className="text-[12px] text-ink">{t("单聊里审批", "Approve in DMs")}</div>
              <div className="text-[10.5px] text-muted">
                {supportsActions
                  ? t(
                      "单聊里发「允许 / 拒绝」按钮，也可以直接文字回复「批准 / 拒绝」或选项序号。群聊永远只发一句提醒、不发按钮——群里任何人点一下就是一次真实授权。",
                      "Send Allow / Deny buttons in direct chats, or reply with approve / deny or an option number. Groups only get a notice, never buttons — anyone in a group could otherwise authorize a write.",
                    )
                  : t(
                      "单聊里通过文字回复「批准 / 拒绝」或选项序号来处理审批与提问。群聊永远只发一句提醒、不接受审批。",
                      "Approve or answer in direct chats by replying with approve / deny or an option number. Groups only get a notice and never accept approvals.",
                    )}
              </div>
            </div>
            <Switch
              checked={!!d.approve_in_chat}
              onChange={(v) => setDefaults({ approve_in_chat: v })}
              label={t("单聊里审批", "Approve in DMs")}
            />
          </div>
          {/* **别在这里写「去后台开通消息按钮 / 勾 intents」**：QQ 群与单聊机器人
              的后台里没有这些配置项（按官方 FAQ，消息按钮已对所有机器人开放；
              INTERACTION 对这类机器人是默认授予的，不存在「没授予」这一档）。
              连不上就是普通连接失败、按退避重连并在卡片上写明原因；这里只需要
              说清按钮不需要任何开通动作。 */}
          {d.approve_in_chat && draft.platform === "feishu" && (
            <div className="mt-1.5 rounded-md bg-amber-50 px-2 py-1.5 text-[10.5px] leading-relaxed text-amber-800 dark:bg-amber-950/30 dark:text-amber-300">
              {t(
                "飞书还需要在开发者后台开启「卡片回调」权限。没开通时按钮能显示但点了没有反应（文字回复不受影响）。",
                "Feishu also needs card callbacks enabled in the developer console. Without it buttons render but do nothing (text replies still work).",
              )}
            </div>
          )}
        </div>

        {/* 入站媒体预算（对齐 dsh 的 media.maxBytes / media.maxItems）：IM 里发来的
            图片 / 文件 / 语音 / 视频。上限逐机器人可配：群聊与私聊的媒体体量差得远。 */}
        <div className="rounded-lg border border-line px-3 py-2">
          <div className="text-[12px] text-ink">{t("入站媒体", "Inbound media")}</div>
          <div className="mb-1.5 text-[10.5px] leading-relaxed text-muted">
            {t(
              "聊天里发来的图片 / 文件 / 语音 / 视频。图片进原生 image block，其余落成只读副本、消息里给路径。超过上限的会附一句说明，不会静默丢。",
              "Images, files, voice and video sent in chats. Images go into the native image block; the rest are stored as read-only copies and linked by path. Over-limit items get a note instead of being dropped silently.",
            )}
          </div>
          <div className="flex items-center gap-1.5 text-[11px] text-muted">
            <label className="flex items-center gap-1">
              <span>{t("单个上限", "Per item")}</span>
              <input
                {...NO_AUTOFILL}
                type="number"
                min={1}
                className={`${SETTINGS_INPUT} w-20`}
                value={mediaDraft.mb}
                onChange={(e) => setMediaDraft({ ...mediaDraft, mb: e.target.value })}
                onBlur={() => commitMediaDraft()}
                aria-label={t("单个媒体上限（MB）", "Per-item media limit (MB)")}
              />
              <span>MB</span>
            </label>
            <label className="flex items-center gap-1">
              <span>{t("每条最多", "Max per message")}</span>
              <input
                {...NO_AUTOFILL}
                type="number"
                min={1}
                max={50}
                className={`${SETTINGS_INPUT} w-14`}
                value={mediaDraft.items}
                onChange={(e) => setMediaDraft({ ...mediaDraft, items: e.target.value })}
                onBlur={() => commitMediaDraft()}
                aria-label={t("每条消息最多几个媒体", "Max items per message")}
              />
              <span>{t("个", "items")}</span>
            </label>
          </div>
        </div>
      </div>

      {/* 访问控制：默认开放（升级前的既有机器人行为不变）；切到白名单后可按
          发送者 / 聊天收口，并可单独关闭聊天命令。 */}
      <div className="space-y-3 rounded-xl border border-line bg-panel/40 p-3" data-access-section>
        <div>
          <div className="text-[12px] text-ink">{t("访问控制", "Access control")}</div>
          <div className="mt-0.5 text-[10.5px] leading-relaxed text-muted">
            {t(
              "默认允许所有人发消息。切到「仅白名单」后，只有列出的发送者和 / 或聊天能驱动机器人；未授权消息会被静默忽略。",
              "Everyone can message the bot by default. With “Allowlist only”, only listed senders and/or chats can drive it; others are silently ignored.",
            )}
          </div>
        </div>
        <label className="block">
          <span className="mb-1 block text-[11px] text-muted">{t("访问模式", "Access mode")}</span>
          <Select
            value={allowlist ? "allowlist" : "open"}
            ariaLabel={t("访问模式", "Access mode")}
            options={[
              { value: "open", label: t("允许所有人（默认）", "Everyone (default)") },
              { value: "allowlist", label: t("仅白名单", "Allowlist only") },
            ]}
            onChange={(v) => setAccess({ mode: v })}
          />
        </label>
        {draft.platform === "telegram" && (
          <label className="block">
            <span className="mb-1 block text-[11px] text-muted">{t("群聊触发方式", "Group trigger")}</span>
            <Select
              value={access.group_mode === "all" ? "all" : "mention"}
              ariaLabel={t("群聊触发方式", "Group trigger")}
              options={[
                { value: "mention", label: t("仅 @ 机器人或回复机器人（默认）", "Only @mentions or replies to the bot (default)") },
                { value: "all", label: t("群里所有消息（需关闭 Telegram 隐私模式）", "All group messages (requires Telegram privacy mode off)") },
              ]}
              onChange={(v) => setAccess({ group_mode: v })}
            />
            <span className="mt-1 block text-[10.5px] leading-relaxed text-faint">
              {t(
                "Telegram 群里默认只响应 @ 机器人或回复机器人消息；选「所有消息」时机器人必须是管理员或已在 @BotFather 关闭 Privacy Mode。",
                "In Telegram groups the bot responds only to @mentions or replies by default. For all messages it must be an admin or have Privacy Mode disabled in @BotFather.",
              )}
            </span>
          </label>
        )}
        {allowlist && (
          <>
            <label className="block">
              <span className="mb-1 block text-[11px] text-muted">
                {t("允许的发送者 ID（每行一个）", "Allowed sender IDs (one per line)")}
              </span>
              <textarea
                className={`${SETTINGS_INPUT} min-h-20 w-full font-mono text-[11px]`}
                value={(access.allowed_users ?? []).join("\n")}
                onChange={(e) => setAccess({ allowed_users: e.target.value.split(/\r?\n/) })}
                aria-label={t("允许的发送者 ID", "Allowed sender IDs")}
                placeholder={t("留空表示不限发送者", "Leave blank for any sender")}
              />
            </label>
            <label className="block">
              <span className="mb-1 block text-[11px] text-muted">
                {t("允许的聊天 ID（每行一个）", "Allowed chat IDs (one per line)")}
              </span>
              <textarea
                className={`${SETTINGS_INPUT} min-h-20 w-full font-mono text-[11px]`}
                value={(access.allowed_chats ?? []).join("\n")}
                onChange={(e) => setAccess({ allowed_chats: e.target.value.split(/\r?\n/) })}
                aria-label={t("允许的聊天 ID", "Allowed chat IDs")}
                placeholder={t("留空表示不限聊天", "Leave blank for any chat")}
              />
            </label>
            <p className="text-[10.5px] leading-relaxed text-faint">
              {t(
                "两份名单都填时需同时满足；都留空表示谁都不允许。发送者和聊天 ID 可在「已接入的聊天」里点眼睛查看最近说话的 ID 与聊天 ID。",
                "If both lists are filled, both must match; if both are empty, nobody is allowed. Reveal sender and chat IDs under Connected chats with the eye button.",
              )}
            </p>
          </>
        )}
        <div className="flex items-center justify-between rounded-lg border border-line px-3 py-2">
          <div className="min-w-0">
            <div className="text-[12px] text-ink">{t("允许聊天命令", "Allow chat commands")}</div>
            <div className="text-[10.5px] text-muted">
              {t(
                "/stop /help /new /status。关掉后这些命令不再响应（也不会交给模型）。",
                "/stop, /help, /new, /status. When off these commands are ignored (and not sent to the model).",
              )}
            </div>
          </div>
          <Switch
            checked={!access.deny_commands}
            onChange={(v) => setAccess({ deny_commands: !v })}
            label={t("允许聊天命令", "Allow chat commands")}
          />
        </div>
      </div>

      <div className="flex items-center justify-between rounded-lg border border-line px-3 py-2">
        <div className="min-w-0">
          <div className="text-[12.5px] text-ink">{t("启用", "Enabled")}</div>
          <div className="text-[10.5px] text-muted">{t("保存后立即按新配置连接，不用重启。", "Connects right after saving; no restart needed.")}</div>
        </div>
        <Switch checked={draft.enabled} onChange={(v) => set({ enabled: v })} label={t("启用", "Enabled")} />
      </div>
    </div>
  );
}
