import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ATTACHMENT_WARN_BYTES,
  ATTACHMENT_WARN_COUNT,
  checkAttachmentUsage,
  formatBytesShort,
  shouldWarnAttachments,
} from "./attachmentUsage";

function stubUsage(body: unknown, status = 200) {
  const urls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      urls.push(url);
      return new Response(JSON.stringify(body), {
        status,
        headers: { "content-type": "application/json" },
      });
    }),
  );
  return urls;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("shouldWarnAttachments", () => {
  it("份数到 1000 或字节到 1GB 才提醒", () => {
    expect(shouldWarnAttachments(0, 0)).toBe(false);
    expect(shouldWarnAttachments(999, ATTACHMENT_WARN_BYTES - 1)).toBe(false);
    // 两个条件是「或」：大量小文本可能份数先到，少量大图可能字节先到。
    expect(shouldWarnAttachments(ATTACHMENT_WARN_COUNT, 0)).toBe(true);
    expect(shouldWarnAttachments(0, ATTACHMENT_WARN_BYTES)).toBe(true);
    expect(shouldWarnAttachments(1001, 100)).toBe(true);
    expect(shouldWarnAttachments(1, ATTACHMENT_WARN_BYTES * 2)).toBe(true);
  });
});

describe("formatBytesShort", () => {
  it("按量级取单位，GB 只留一位小数", () => {
    expect(formatBytesShort(0)).toBe("0 B");
    expect(formatBytesShort(-1)).toBe("0 B");
    expect(formatBytesShort(512)).toBe("512 B");
    expect(formatBytesShort(2048)).toBe("2 KB");
    expect(formatBytesShort(2 << 20)).toBe("2.0 MB");
    expect(formatBytesShort(1.2 * 1024 * 1024 * 1024)).toBe("1.2 GB");
  });
});

describe("checkAttachmentUsage", () => {
  it("到阈值时返回一句带占用与份数的提醒", async () => {
    stubUsage({ total_count: 1200, total_bytes: 2048 });
    const text = await checkAttachmentUsage("zh");
    expect(text).toBeTruthy();
    expect(text).toContain("2 KB");
    expect(text).toContain("1200 份");
    // 提醒要指出去哪里清理（否则用户只知道「该清理了」却不知道点哪儿）。
    expect(text).toContain("设置 → 附件");
  });

  it("没到阈值返回 null", async () => {
    stubUsage({ total_count: 5, total_bytes: 1024 });
    expect(await checkAttachmentUsage("zh")).toBeNull();
  });

  it("只取 1 条（要的是 total_*，不是列表内容）", async () => {
    const urls = stubUsage({ total_count: 0, total_bytes: 0 });
    await checkAttachmentUsage("zh");
    expect(urls[0]).toContain("limit=1");
  });

  // 这条提醒是锦上添花：接口挂了不该在首屏弹错。
  it("接口失败时静默返回 null，不抛错", async () => {
    stubUsage({ error: "boom" }, 503);
    expect(await checkAttachmentUsage("zh")).toBeNull();
  });

  it("响应缺字段时按 0 处理", async () => {
    stubUsage({});
    expect(await checkAttachmentUsage("zh")).toBeNull();
  });

  it("英文界面给英文文案", async () => {
    stubUsage({ total_count: 2000, total_bytes: 100 });
    const text = await checkAttachmentUsage("en");
    expect(text).toContain("Settings → Attachments");
  });

  // **每次进前端都弹**，不做「已经提醒过」的记账：占用还在阈值以上就是持续状态，
  // 用户清理之前每次打开都看到它不算噪音。这条用例钉住「两次调用都返回文案」。
  it("连续两次调用都返回文案（不记「已提醒过」）", async () => {
    stubUsage({ total_count: 2000, total_bytes: 100 });
    expect(await checkAttachmentUsage("zh")).toBeTruthy();
    expect(await checkAttachmentUsage("zh")).toBeTruthy();
  });
});
