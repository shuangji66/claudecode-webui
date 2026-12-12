// 附件目录的占用提醒：阈值、判据与「进前端就查一次」的那条路。
//
// 为什么要有：附件**不再自动清理**（见 `internal/attachstore` 的包注释：附件进了
// 消息正文之后与转录同寿），而历史对话永久引用着它们。用户很容易在几个月后突然
// 发现数据目录涨到几个 G——设置页里那行「共 N 份，合计 X」是静态信息，不打开设置
// 根本看不到。
//
// 所以提醒放在**进前端时**（`App` 的 bootstrap 之后），而不是等用户去设置页。
//
// **不做「已经提醒过」的记账**（这是刻意的）：每次刷新页面都弹，只要占用还在阈值
// 以上。理由很简单——这条提醒是**状态**而不是**事件**：「你的附件目录占了 1.2 GB」
// 在用户清理之前一直为真，每次打开应用看到它都不算噪音，反而是一次持续的提醒。
// 反过来，记账会让「弹过一次之后再也不提」，用户清了一半又涨回去时收不到第二次。

import { apiFetch } from "./runtime";
import { tr, type Locale } from "./i18n";

/**
 * 「该清理了」的两条阈值：份数到 1000，或总字节到 1GB。
 *
 * 1000 份 / 1GB 是**量级判断**而不是精确预算：这个量级下 NAS 上的目录浏览与设置页
 * 翻页都还正常，再往上就该提醒了。**两个条件取「或」**——大量小文本可能份数先到，
 * 少量大图可能字节先到。
 */
export const ATTACHMENT_WARN_COUNT = 1000;
export const ATTACHMENT_WARN_BYTES = 1 << 30;

/** 这批占用该不该提醒（纯函数，单测直接喂数字）。 */
export function shouldWarnAttachments(count: number, bytes: number): boolean {
  return count >= ATTACHMENT_WARN_COUNT || bytes >= ATTACHMENT_WARN_BYTES;
}

/** `/api/attachments/all` 的响应里这条提醒要用的两个数。 */
interface AttachmentUsage {
  total_count: number;
  total_bytes: number;
}

/**
 * 进前端时查一次占用，需要提醒时返回文案；否则返回 null。
 *
 * **所有失败都静默**（返回 null）：这条提醒是锦上添花，附件接口 503 / 断线 / 老
 * 后端不认识这个路由时都不该在首屏弹一个错——那会把「打开应用」变成一次报错。
 *
 * 只取 1 条（`limit=1`）：这里要的是 `total_*`，不是列表内容。
 */
export async function checkAttachmentUsage(locale: Locale = "zh"): Promise<string | null> {
  try {
    const res = await apiFetch<AttachmentUsage>("/api/attachments/all?offset=0&limit=1");
    const count = Number(res?.total_count ?? 0);
    const bytes = Number(res?.total_bytes ?? 0);
    if (!shouldWarnAttachments(count, bytes)) return null;
    return tr(
      locale,
      `附件目录已占用 ${formatBytesShort(bytes)}（${count} 份），可在「设置 → 附件」里清理。`,
      `Attachments are using ${formatBytesShort(bytes)} (${count} files); clean up under Settings → Attachments.`,
    );
  } catch {
    return null;
  }
}

/**
 * 轻量体积格式化（提醒文案用）。
 *
 * 不复用 `lib/attachments` 的 `formatBytes`：那个精度到 0.1 位（`2.0 KB`），
 * 在这个量级上（GB）小数位没有意义，而这里要的是「1.2 GB」这种一眼能读的量级。
 */
export function formatBytesShort(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${Math.round(n / 1024)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(1)} GB`;
}
