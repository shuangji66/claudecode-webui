import { describe, expect, it } from "vitest";
import {
  WEBHOOK_EVENTS,
  WEBHOOK_EVENT_IDS,
  sortWebhookEvents,
  validateWebhookDraft,
  webhookDraftErrorText,
  webhookEventLabel,
} from "./webhookEvents";

describe("Webhook 事件目录", () => {
  it("基础事件齐全且 id 唯一", () => {
    expect(WEBHOOK_EVENT_IDS).toEqual([
      "user.message.created",
      "run.started",
      "run.completed",
      "run.failed",
      "approval.requested",
      "approval.resolved",
    ]);
    expect(new Set(WEBHOOK_EVENT_IDS).size).toBe(WEBHOOK_EVENTS.length);
  });

  it("标签中英可切换，未知事件回落原始 id", () => {
    expect(webhookEventLabel("run.completed", true)).toBe("运行完成");
    expect(webhookEventLabel("run.completed", false)).toBe("Run completed");
    expect(webhookEventLabel("future.event", true)).toBe("future.event");
  });

  it("按目录顺序排序", () => {
    expect(sortWebhookEvents(["approval.resolved", "run.started", "unknown", "user.message.created"])).toEqual([
      "user.message.created",
      "run.started",
      "approval.resolved",
      "unknown",
    ]);
  });

  it("表单校验返回错误码，文案按界面语言生成", () => {
    const base = { name: "钩子", url: "https://example.com/h", events: ["run.started"], retries: 3 };
    expect(validateWebhookDraft(base)).toBe("");
    expect(validateWebhookDraft({ ...base, url: "ccweb://inbox" })).toBe("");
    expect(validateWebhookDraft({ ...base, name: " " })).toBe("name_required");
    expect(validateWebhookDraft({ ...base, url: "ftp://example.com/h" })).toBe("url_scheme");
    expect(validateWebhookDraft({ ...base, url: "https://u:p@example.com/h" })).toBe("url_credentials");
    expect(validateWebhookDraft({ ...base, url: "not a url" })).toBe("url_invalid");
    expect(validateWebhookDraft({ ...base, events: [] })).toBe("events_required");
    expect(validateWebhookDraft({ ...base, retries: 11 })).toBe("retries_range");
    const zh = (z: string) => z;
    const en = (_z: string, e?: string) => e ?? "";
    expect(webhookDraftErrorText("name_required", zh)).toContain("名称");
    expect(webhookDraftErrorText("url_scheme", en)).toContain("http");
    expect(webhookDraftErrorText("retries_range", en)).toContain("0 and 10");
    expect(webhookDraftErrorText("", zh)).toBe("");
  });
});
