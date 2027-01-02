// Webhook 表单字段（添加 / 编辑弹窗共用）：只做受控表单，提交与校验在页面层。
import { useState } from "react";
import { useLocale, useT } from "../../lib/i18n";
import { WEBHOOK_EVENTS, webhookEventLabel } from "../../lib/webhookEvents";
import type { WebhookInfo, WebhookInput } from "../../transport/types";
import { Button } from "../common/Button";
import { IconEye, IconEyeOff } from "../common/Icons";
import { Switch } from "../common/Switch";
import { SETTINGS_INPUT } from "./settings/Section";

export interface WebhookDraft {
  name: string;
  url: string;
  secret: string;
  clearSecret: boolean;
  events: string[];
  retries: number;
  includeContent: boolean;
  includeUserText: boolean;
  allowPrivate: boolean;
  enabled: boolean;
}

export const EMPTY_WEBHOOK_DRAFT: WebhookDraft = {
  name: "",
  url: "",
  secret: "",
  clearSecret: false,
  events: ["user.message.created", "run.started", "run.completed", "run.failed", "approval.requested", "approval.resolved"],
  retries: 3,
  includeContent: false,
  includeUserText: false,
  allowPrivate: false,
  enabled: true,
};

/** 从已保存的 Webhook 构造编辑草稿；密钥框永远留空（不回填明文 / 脱敏串）。 */
export function draftOfWebhook(w: WebhookInfo): WebhookDraft {
  return {
    name: w.name,
    url: w.url,
    secret: "",
    clearSecret: false,
    events: [...w.events],
    retries: w.retries,
    includeContent: w.include_content,
    includeUserText: w.include_user_text,
    allowPrivate: w.allow_private,
    enabled: w.enabled,
  };
}

/** 草稿 → 请求体。secret 留空表示不修改；clear_secret 显式清除。 */
export function inputOfWebhookDraft(d: WebhookDraft): WebhookInput {
  return {
    name: d.name.trim(),
    url: d.url.trim(),
    secret: d.secret.trim(),
    ...(d.clearSecret ? { clear_secret: true } : {}),
    events: [...d.events],
    retries: Math.max(0, Math.min(10, Math.round(d.retries))),
    include_content: d.includeContent,
    include_user_text: d.includeUserText,
    allow_private: d.allowPrivate,
    enabled: d.enabled,
  };
}

function ToggleRow({
  title,
  desc,
  checked,
  disabled,
  onChange,
}: {
  title: string;
  desc?: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (next: boolean) => void;
}) {
  return (
    <div className="flex items-start justify-between gap-3 py-2">
      <div className="min-w-0">
        <div className="text-[12.5px] font-medium text-ink">{title}</div>
        {desc && <div className="mt-0.5 text-[11px] leading-relaxed text-muted">{desc}</div>}
      </div>
      <Switch checked={checked} onChange={onChange} label={title} disabled={disabled} />
    </div>
  );
}

export function WebhookForm({
  draft,
  onChange,
  editing,
  editingSecretSet,
  error,
}: {
  draft: WebhookDraft;
  onChange: (next: WebhookDraft) => void;
  editing: boolean;
  /** 编辑时后端是否已存有密钥（决定是否显示「清除密钥」开关）。 */
  editingSecretSet: boolean;
  error?: string;
}) {
  const t = useT();
  const locale = useLocale();
  const [showSecret, setShowSecret] = useState(false);
  const set = (patch: Partial<WebhookDraft>) => onChange({ ...draft, ...patch });
  const toggleEvent = (id: string) => {
    const has = draft.events.includes(id);
    set({ events: has ? draft.events.filter((e) => e !== id) : [...draft.events, id] });
  };
  const clampRetries = (n: number) => {
    if (!Number.isFinite(n)) return 0;
    return Math.max(0, Math.min(10, Math.round(n)));
  };

  return (
    <div className="space-y-4">
      {error && (
        <div role="alert" className="rounded-xl border border-warn/40 bg-warn/10 px-3 py-2 text-[11.5px] text-warn">
          {error}
        </div>
      )}

      <label className="block">
        <span className="mb-1 block text-[11px] text-muted">
          {t("名称", "Name")}
          <span className="text-warn"> *</span>
        </span>
        <input
          value={draft.name}
          onChange={(e) => set({ name: e.target.value })}
          placeholder={t("例如：运营通知", "e.g. Ops notifications")}
          aria-label={t("名称", "Name")}
          className={`${SETTINGS_INPUT} w-full`}
        />
      </label>

      <label className="block">
        <span className="mb-1 block text-[11px] text-muted">
          {t("接收地址", "Endpoint URL")}
          <span className="text-warn"> *</span>
        </span>
        <input
          value={draft.url}
          onChange={(e) => set({ url: e.target.value })}
          placeholder="https://example.com/webhooks/ccweb"
          aria-label={t("接收地址", "Endpoint URL")}
          className={`${SETTINGS_INPUT} w-full`}
        />
        <span className="mt-1 block text-[11px] text-muted">
          {t(
            "支持 http:// 或 https://；本机测试接收器使用虚拟地址 ccweb://inbox",
            "Use http:// or https://; the built-in test receiver uses the virtual address ccweb://inbox",
          )}
        </span>
      </label>

      <div>
        <span className="mb-1 block text-[11px] text-muted">{t("签名密钥", "Signing secret")}</span>
        <div className="flex gap-1.5">
          <input
            type={showSecret ? "text" : "password"}
            value={draft.secret}
            onChange={(e) => set({ secret: e.target.value })}
            disabled={editing && draft.clearSecret}
            placeholder={
              editing && editingSecretSet
                ? t("留空保持不变", "Leave blank to keep unchanged")
                : t("可选，用于 HMAC-SHA256 签名", "Optional, for HMAC-SHA256 signing")
            }
            aria-label={t("签名密钥", "Signing secret")}
            autoComplete="off"
            className={`${SETTINGS_INPUT} min-w-0 flex-1 disabled:opacity-50`}
          />
          <button
            type="button"
            onClick={() => setShowSecret((v) => !v)}
            aria-label={showSecret ? t("隐藏签名密钥", "Hide signing secret") : t("显示签名密钥", "Show signing secret")}
            className="shrink-0 rounded-[10px] border border-line-strong px-2.5 text-muted transition hover:bg-panel-strong hover:text-ink"
          >
            {showSecret ? <IconEyeOff size={15} /> : <IconEye size={15} />}
          </button>
        </div>
        {editing && editingSecretSet && (
          <div className="mt-1.5">
            <ToggleRow
              title={t("清除已保存的签名密钥", "Clear the saved signing secret")}
              checked={draft.clearSecret}
              onChange={(v) => set({ clearSecret: v, ...(v ? { secret: "" } : {}) })}
            />
          </div>
        )}
      </div>

      <div>
        <span className="mb-1 block text-[11px] text-muted">
          {t("事件", "Events")}
          <span className="text-warn"> *</span>
        </span>
        <div role="group" aria-label={t("事件", "Events")} className="flex flex-wrap gap-1.5">
          {WEBHOOK_EVENTS.map((ev) => {
            const active = draft.events.includes(ev.id);
            return (
              <button
                key={ev.id}
                type="button"
                aria-pressed={active}
                title={ev.id}
                onClick={() => toggleEvent(ev.id)}
                className={`rounded-full border px-2.5 py-1 text-[11.5px] transition ${
                  active
                    ? "border-brand/50 bg-brand/10 text-ink"
                    : "border-line-strong text-muted hover:bg-panel-strong hover:text-ink"
                }`}
              >
                {webhookEventLabel(ev.id, locale === "zh")}
              </button>
            );
          })}
        </div>
        {/* 未知事件（例如后端升级后新增、前端缓存旧包）保留在已选集合里但不可见：
            不主动删除它们，避免编辑后把新事件静默订阅掉。 */}
        {draft.events.some((id) => !WEBHOOK_EVENTS.some((e) => e.id === id)) && (
          <span className="mt-1 block text-[11px] text-muted">
            {t("还包含当前页面不认识的事件，保存时会原样保留。", "This webhook also subscribes to events unknown to this page; they are kept as-is.")}
          </span>
        )}
        {draft.events.length === 0 && (
          <span className={`mt-1 block text-[11px] text-warn`}>{t("至少选择一个事件", "Select at least one event")}</span>
        )}
      </div>

      <div>
        <span className="mb-1 block text-[11px] text-muted">{t("首次失败后的重试次数（0–10）", "Retries after the first failure (0–10)")}</span>
        <div className="inline-flex items-center gap-1.5">
          <Button
            size="sm"
            variant="secondary"
            aria-label={t("减少重试次数", "Decrease retries")}
            onClick={() => set({ retries: clampRetries(draft.retries - 1) })}
          >
            −
          </Button>
          <input
            type="number"
            min={0}
            max={10}
            value={draft.retries}
            onChange={(e) => set({ retries: clampRetries(Number(e.target.value)) })}
            aria-label={t("重试次数", "Retries")}
            className={`${SETTINGS_INPUT} w-16 text-center`}
          />
          <Button
            size="sm"
            variant="secondary"
            aria-label={t("增加重试次数", "Increase retries")}
            onClick={() => set({ retries: clampRetries(draft.retries + 1) })}
          >
            +
          </Button>
        </div>
      </div>

      <div className="divide-y divide-line rounded-xl border border-line px-3">
        <ToggleRow
          title={t("包含回复与任务内容", "Include reply and task content")}
          desc={t("推送模型回复正文、工具入参等敏感内容；默认只发元数据。", "Include reply text and tool inputs; by default only metadata is sent.")}
          checked={draft.includeContent}
          onChange={(v) => set({ includeContent: v })}
        />
        <ToggleRow
          title={t("包含用户消息文本", "Include user message text")}
          desc={t("推送用户发送的消息正文；默认只发消息 id 等元数据。", "Include the user's message text; by default only metadata such as message id is sent.")}
          checked={draft.includeUserText}
          onChange={(v) => set({ includeUserText: v })}
        />
        <ToggleRow
          title={t("允许私网或本机地址", "Allow private or local addresses")}
          desc={t("默认只允许公网地址；打开后允许内网 / 本机服务（云元数据地址始终拒绝）。", "By default only public addresses are allowed; enable to reach private/local services (cloud metadata is always blocked).")}
          checked={draft.allowPrivate}
          onChange={(v) => set({ allowPrivate: v })}
        />
        <ToggleRow
          title={t("启用", "Enabled")}
          checked={draft.enabled}
          onChange={(v) => set({ enabled: v })}
        />
      </div>
    </div>
  );
}
