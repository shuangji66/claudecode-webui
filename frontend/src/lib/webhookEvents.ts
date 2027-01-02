// Webhook 可订阅事件目录（与后端 internal/webhook/events.go 的 EventTypes 同序）。
//
// 事件 id 是协议的一部分，改后端时必须同步这里；标签走 useT，组件里按中英显示。
export interface WebhookEventDef {
  id: string;
  zh: string;
  en: string;
}

export const WEBHOOK_EVENTS: readonly WebhookEventDef[] = [
  { id: "user.message.created", zh: "用户消息已创建", en: "User message created" },
  { id: "run.started", zh: "运行已开始", en: "Run started" },
  { id: "run.completed", zh: "运行完成", en: "Run completed" },
  { id: "run.failed", zh: "运行失败", en: "Run failed" },
  { id: "approval.requested", zh: "请求授权", en: "Approval requested" },
  { id: "approval.resolved", zh: "授权已处理", en: "Approval resolved" },
];

export const WEBHOOK_EVENT_IDS: readonly string[] = WEBHOOK_EVENTS.map((e) => e.id);

/** 后端可能返回前端还不认识的事件 id：标签回落成原始 id，不隐藏该事件。 */
export function webhookEventLabel(id: string, zh: boolean): string {
  const hit = WEBHOOK_EVENTS.find((e) => e.id === id);
  if (!hit) return id;
  return zh ? hit.zh : hit.en;
}

/** 把事件 id 列表按目录顺序排好（未知的排最后，保持原顺序）。 */
export function sortWebhookEvents(events: readonly string[]): string[] {
  const order = new Map(WEBHOOK_EVENTS.map((e, i) => [e.id, i]));
  return [...events].sort((a, b) => (order.get(a) ?? 999) - (order.get(b) ?? 999));
}

export type WebhookDraftError =
  | "name_required"
  | "url_required"
  | "url_scheme"
  | "url_credentials"
  | "url_invalid"
  | "events_required"
  | "retries_range";

/** 校验表单：返回第一条错误的错误码（空串表示通过），文案交给调用方走 useT。 */
export function validateWebhookDraft(draft: {
  name: string;
  url: string;
  events: string[];
  retries: number;
}): WebhookDraftError | "" {
  if (!draft.name.trim()) return "name_required";
  if (!draft.url.trim()) return "url_required";
  const url = draft.url.trim();
  if (url !== "ccweb://inbox") {
    try {
      const u = new URL(url);
      if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.host) {
        return "url_scheme";
      }
      if (u.username || u.password) return "url_credentials";
    } catch {
      return "url_invalid";
    }
  }
  if (draft.events.length === 0) return "events_required";
  if (!Number.isInteger(draft.retries) || draft.retries < 0 || draft.retries > 10) {
    return "retries_range";
  }
  return "";
}

/** 把校验错误码翻成当前界面语言的提示。 */
export function webhookDraftErrorText(
  code: WebhookDraftError | "",
  t: (zh: string, en?: string) => string,
): string {
  switch (code) {
    case "name_required":
      return t("名称不能为空", "Name is required");
    case "url_required":
      return t("接收地址不能为空", "URL is required");
    case "url_scheme":
      return t("接收地址必须是 http:// 或 https:// 地址", "URL must be an http:// or https:// address");
    case "url_credentials":
      return t("接收地址里不要带用户名密码", "URL must not include credentials");
    case "url_invalid":
      return t("接收地址格式不正确", "Invalid URL");
    case "events_required":
      return t("至少选择一个事件", "Select at least one event");
    case "retries_range":
      return t("重试次数必须在 0–10 之间", "Retries must be between 0 and 10");
    default:
      return "";
  }
}
